#include "rt.h"
#include <pa_mac_core.h>

#include <dispatch/dispatch.h>
#include <mach/mach_time.h>
#include <mach/mach.h>
#include <mach/thread_policy.h>
#include <pthread.h>
#include <pthread/qos.h>
#include <stdlib.h>
#include <string.h>

#define LD(p) __atomic_load_n((p), __ATOMIC_ACQUIRE)
#define ST(p, v) __atomic_store_n((p), (v), __ATOMIC_RELEASE)
#define ADD(p, v) __atomic_add_fetch((p), (v), __ATOMIC_RELAXED)

static double gTicksToUs;

int64_t sw_now_us(void) {
	if (gTicksToUs == 0) {
		mach_timebase_info_data_t tb;
		mach_timebase_info(&tb);
		gTicksToUs = (double)tb.numer / tb.denom / 1000.0;
	}
	return (int64_t)(mach_absolute_time() * gTicksToUs);
}

swring *sw_ring_new(int minCap, int nch, int mix, int withSem) {
	swring *r = calloc(1, sizeof(swring));
	uint64_t c = 1;
	while (c < (uint64_t)minCap) c <<= 1;
	r->data = calloc(c, sizeof(float));
	r->mask = c - 1;
	r->nch = nch > 0 ? nch : 1;
	r->mix = mix;
	if (withSem) r->sem = (void *)dispatch_semaphore_create(0);
	sw_now_us(); // initialise the timebase outside the real-time path
	return r;
}

void sw_ring_free(swring *r) {
	if (!r) return;
	if (r->sem) dispatch_release((dispatch_semaphore_t)r->sem);
	free(r->data);
	free(r);
}

int sw_ring_cap(swring *r) { return (int)(r->mask + 1); }
uint64_t sw_load(uint64_t *p) { return LD(p); }
void sw_store(uint64_t *p, uint64_t v) { ST(p, v); }
void sw_store_i64(int64_t *p, int64_t v) { ST(p, v); }

int64_t sw_ring_len(swring *r) {
	uint64_t rd = LD(&r->r); // reader first: then w >= rd
	return (int64_t)(LD(&r->w) - rd);
}

int sw_ring_write(swring *r, const float *p, int n) {
	uint64_t w = __atomic_load_n(&r->w, __ATOMIC_RELAXED);
	int64_t freeN = (int64_t)(r->mask + 1) - (int64_t)(w - LD(&r->r));
	if (n > freeN) {
		n = (int)freeN;
		ADD(&r->overflows, 1);
	}
	for (int i = 0; i < n; i++) r->data[(w + i) & r->mask] = p[i];
	ST(&r->w, w + n);
	return n;
}

int sw_ring_read_avail(swring *r, float *p, int n) {
	uint64_t rd = __atomic_load_n(&r->r, __ATOMIC_RELAXED);
	int64_t avail = (int64_t)(LD(&r->w) - rd);
	if (n > avail) n = (int)avail;
	for (int i = 0; i < n; i++) p[i] = r->data[(rd + i) & r->mask];
	ST(&r->r, rd + n);
	return n;
}

int sw_ring_read(swring *r, float *p, int n) {
	int got = sw_ring_read_avail(r, p, n);
	if (got < n) {
		memset(p + got, 0, (size_t)(n - got) * sizeof(float));
		ADD(&r->underruns, 1);
	}
	return got;
}

int sw_ring_drop_oldest(swring *r, int n) {
	uint64_t rd = __atomic_load_n(&r->r, __ATOMIC_RELAXED);
	int64_t avail = (int64_t)(LD(&r->w) - rd);
	if (n > avail) n = (int)avail;
	if (n <= 0) return 0;
	ST(&r->r, rd + n);
	ADD(&r->overflows, 1);
	return n;
}

static void note_callback(swring *r, int64_t now) {
	ADD(&r->callbacks, 1);
	int64_t last = r->lastCbUs;
	if (last != 0 && now - last > LD(&r->maxGapUs)) ST(&r->maxGapUs, now - last);
	r->lastCbUs = now;
}

static void store_peak(swring *r, const float *p, int n, int stride) {
	float peak = 0;
	for (int i = 0; i < n; i++) {
		float v = p[i * stride];
		if (v < 0) v = -v;
		if (v > peak) peak = v;
	}
	uint32_t bits;
	memcpy(&bits, &peak, 4);
	ST(&r->peakBits, bits);
}

// Input callback body: interleaved nch channels -> mono -> ring.
void sw_produce(swring *r, const float *in, int frames, int64_t nowUs) {
	note_callback(r, nowUs);
	if (!in) return;
	float tmp[256];
	int nch = r->nch;
	for (int off = 0; off < frames; off += 256) {
		int k = frames - off < 256 ? frames - off : 256;
		for (int i = 0; i < k; i++) {
			const float *f = in + (size_t)(off + i) * nch;
			if (r->mix && nch > 1) {
				float s = 0;
				for (int c = 0; c < nch; c++) s += f[c];
				tmp[i] = s / nch;
			} else {
				tmp[i] = f[0];
			}
		}
		sw_ring_write(r, tmp, k);
	}
	if (r->sem) dispatch_semaphore_signal((dispatch_semaphore_t)r->sem);
}

// Output callback body: ring -> every channel of an interleaved buffer.
void sw_consume(swring *r, float *out, int frames, int64_t now) {
	note_callback(r, now);
	int nch = r->nch;
	int64_t fill = sw_ring_len(r);
	uint64_t skip = __atomic_exchange_n(&r->skipReq, 0, __ATOMIC_ACQ_REL);
	int64_t xk = 0; // crossfaded skip, done while copying below
	if (skip & SW_SKIP_XFADE) {
		xk = (int64_t)(skip & ~(SW_SKIP_QUIET | SW_SKIP_START | SW_SKIP_XFADE));
		skip = 0;
	}
	if (skip != 0) {
		int quiet = (skip & SW_SKIP_QUIET) != 0; // start-up trim: not an overflow
		int start = (skip & SW_SKIP_START) != 0;
		skip &= ~(SW_SKIP_QUIET | SW_SKIP_START);
		if (start) {
			// skip = excess at the producer's reference time; also drop what a
			// continuously running consumer would have read since then, and
			// keep the chunk read right now inside the target.
			int64_t ref = LD(&r->startRefUs);
			int64_t s2 = (int64_t)skip - frames;
			if (ref > 0 && now > ref) s2 += (int64_t)((double)(now - ref) * r->perUs);
			skip = s2 > 0 ? (uint64_t)s2 : 0;
		}
		int k = skip > (uint64_t)fill ? (int)fill : (int)skip;
		if (quiet) {
			ST(&r->r, __atomic_load_n(&r->r, __ATOMIC_RELAXED) + k);
		} else {
			k = sw_ring_drop_oldest(r, k);
		}
		fill -= k;
		if (start && fill > 0 && !LD(&r->primed)) { // skip and start in one go: no jump
			ST(&r->primed, 1);
			r->fadeIn = SW_FADE;
		}
	}
	int got = 0;
	if (!LD(&r->primed)) {
		int64_t pl = LD(&r->primeLevel);
		if (pl > 0 && fill >= pl) ST(&r->primed, 1);
	}
	if (LD(&r->primed)) {
		uint64_t rd = __atomic_load_n(&r->r, __ATOMIC_RELAXED);
		// A crossfaded skip keeps a whole callback after the jump.
		if (xk > fill - frames) xk = fill - frames;
		if (xk < SW_FADE) xk = 0;
		fill -= xk;
		got = frames < fill ? frames : (int)fill;
		// dropout ahead: fade the tail. With fewer than SW_FADE real samples left
		// they are played as is and a ramp from the last value follows (below),
		// instead of scaling them abruptly.
		int fadeOut = got < frames ? (got >= SW_FADE ? got - SW_FADE : -1) : got;
		for (int i = 0; i < got; i++) {
			float v = r->data[(rd + xk + i) & r->mask];
			if (xk > 0 && i < SW_FADE) { // splice: fade the old stream into the new
				float w = (float)(i + 1) / (SW_FADE + 1);
				v = r->data[(rd + i) & r->mask] * (1 - w) + v * w;
			}
			if (r->fadeIn > 0) {
				v *= (float)(SW_FADE - r->fadeIn) / SW_FADE;
				r->fadeIn--;
			}
			if (i > fadeOut && got >= SW_FADE) v *= (float)(got - i) / SW_FADE;
			for (int c = 0; c < nch; c++) out[(size_t)i * nch + c] = v;
		}
		ST(&r->r, rd + xk + got);
		if (got < frames) {
			ADD(&r->underruns, 1);
			ST(&r->primed, 0);
		}
	}
	if (got < frames) {
		memset(out + (size_t)got * nch, 0, (size_t)(frames - got) * nch * sizeof(float));
		if (got < SW_FADE) { // ramp down from the last value played (no click)
			float base = got > 0 ? out[(size_t)(got - 1) * nch] : r->lastV;
			float d = got > 1 ? base - out[(size_t)(got - 2) * nch] : (got == 1 ? base - r->lastV : r->lastD);
			for (int j = 0; j < SW_FADE && got + j < frames; j++) { // keeps the slope, then fades
				float v = (base + d * (float)(j + 1)) * (float)(SW_FADE - 1 - j) / SW_FADE;
				for (int c = 0; c < nch; c++) out[(size_t)(got + j) * nch + c] = v;
			}
		}
	}
	r->lastV = frames > 0 ? out[(size_t)(frames - 1) * nch] : 0;
	r->lastD = frames > 1 ? r->lastV - out[(size_t)(frames - 2) * nch] : 0;
	ST(&r->lastRead, ((uint64_t)now << 16) | (uint64_t)(frames & 0xffff));
	store_peak(r, out, frames, nch);
}

int sw_wait(swring *r, int ms) {
	if (!r->sem) return 0;
	dispatch_time_t t = dispatch_time(DISPATCH_TIME_NOW, (int64_t)ms * 1000000);
	int ok = dispatch_semaphore_wait((dispatch_semaphore_t)r->sem, t) == 0;
	if (ok && r->lastCbUs) {
		int64_t d = sw_now_us() - r->lastCbUs;
		if (d > r->maxWakeUs) r->maxWakeUs = d;
	}
	return ok;
}

static int in_cb(const void *in, void *out, unsigned long frames, const PaStreamCallbackTimeInfo *ti,
		PaStreamCallbackFlags fl, void *ud) {
	sw_produce((swring *)ud, (const float *)in, (int)frames, sw_now_us());
	return paContinue;
}

static int out_cb(const void *in, void *out, unsigned long frames, const PaStreamCallbackTimeInfo *ti,
		PaStreamCallbackFlags fl, void *ud) {
	sw_consume((swring *)ud, (float *)out, (int)frames, sw_now_us());
	return paContinue;
}

PaError sw_open(int input, int dev, int nch, double rate, int frames, double latency, swring *r, PaStream **s) {
	PaStreamParameters p = {dev, nch, paFloat32, latency, NULL};
	return Pa_OpenStream(s, input ? &p : NULL, input ? NULL : &p, rate, (unsigned long)frames,
		paNoFlag, input ? in_cb : out_cb, r);
}

// Like sw_open for an output, but "plays nice" with CoreAudio: the device's
// sample rate and format are never changed (a Bluetooth headset in call mode
// stays mono 16 kHz); the stream is converted to the device format instead.
PaError sw_open_nice_out(int dev, int nch, double rate, int frames, double latency, swring *r, PaStream **s) {
	PaMacCoreStreamInfo mi;
	PaMacCore_SetupStreamInfo(&mi, paMacCorePlayNice);
	PaStreamParameters p = {dev, nch, paFloat32, latency, &mi};
	return Pa_OpenStream(s, NULL, &p, rate, (unsigned long)frames, paNoFlag, out_cb, r);
}

// Makes the calling (Go worker) thread a real-time "time constraint"
// thread like CoreAudio's own IO threads: it is woken within microseconds
// even when the machine is busy. periodUs is the block period, computeUs
// the CPU time it may need per period. Falls back to user-interactive QoS.
int sw_boost_thread(int periodUs, int computeUs) {
	mach_timebase_info_data_t tb;
	mach_timebase_info(&tb);
	double usToAbs = 1000.0 * tb.denom / tb.numer;
	thread_time_constraint_policy_data_t pol;
	pol.period = (uint32_t)(periodUs * usToAbs);
	pol.computation = (uint32_t)(computeUs * usToAbs);
	pol.constraint = (uint32_t)(periodUs * usToAbs);
	pol.preemptible = 1;
	kern_return_t kr = thread_policy_set(pthread_mach_thread_np(pthread_self()),
		THREAD_TIME_CONSTRAINT_POLICY, (thread_policy_t)&pol, THREAD_TIME_CONSTRAINT_POLICY_COUNT);
	if (kr != KERN_SUCCESS) {
		pthread_set_qos_class_self_np(QOS_CLASS_USER_INTERACTIVE, 0);
		return 0;
	}
	return 1;
}
