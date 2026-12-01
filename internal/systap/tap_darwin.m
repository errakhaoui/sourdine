// Core Audio process tap -> private aggregate device -> C IOProc -> ring.
// Compiled without ARC (see systap_darwin.go): every alloc is released.
#import <Foundation/Foundation.h>
#import <CoreAudio/CoreAudio.h>
#import <CoreAudio/AudioHardwareTapping.h>
#import <CoreAudio/CATapDescription.h>
#include <dlfcn.h>
#include <stdlib.h>
#include <string.h>
#include <stdio.h>
#include "tap_darwin.h"

uint64_t st_load(uint64_t *p) { return __atomic_load_n(p, __ATOMIC_ACQUIRE); }
static void st_store(uint64_t *p, uint64_t v) { __atomic_store_n(p, v, __ATOMIC_RELEASE); }
static void st_add(uint64_t *p, uint64_t v) { __atomic_fetch_add(p, v, __ATOMIC_RELAXED); }

static sttap *st_alloc(int ringCap) {
	uint64_t cap = 1;
	while (cap < (uint64_t)ringCap) cap <<= 1;
	sttap *t = calloc(1, sizeof *t);
	if (!t) return NULL;
	t->data = calloc(cap, sizeof(float));
	if (!t->data) { free(t); return NULL; }
	t->mask = cap - 1;
	return t;
}

static void st_free(sttap *t) {
	if (!t) return;
	free(t->data);
	free(t);
}

// ---- real-time part -------------------------------------------------------

// st_tap_input mixes every channel of every buffer to mono and appends the
// result to the ring. Frames that do not fit are dropped (counted).
void st_tap_input(sttap *t, const AudioBufferList *in) {
	st_add(&t->callbacks, 1);
	if (!in || in->mNumberBuffers == 0) return;
	UInt32 nbuf = in->mNumberBuffers;
	// frames = bytes / (4 * channels) of the first buffer
	UInt32 ch0 = in->mBuffers[0].mNumberChannels ? in->mBuffers[0].mNumberChannels : 1;
	uint64_t frames = in->mBuffers[0].mDataByteSize / (sizeof(float) * ch0);
	if (frames == 0) return;
	st_add(&t->frames, frames);
	int totalCh = 0;
	for (UInt32 b = 0; b < nbuf; b++) {
		if (in->mBuffers[b].mData) totalCh += in->mBuffers[b].mNumberChannels ? in->mBuffers[b].mNumberChannels : 1;
	}
	if (totalCh == 0) return;
	float scale = 1.0f / (float)totalCh;

	uint64_t w = t->w; // producer owns w
	uint64_t r = st_load(&t->r);
	uint64_t cap = t->mask + 1;
	uint64_t room = cap - (w - r);
	uint64_t n = frames;
	if (n > room) {
		st_add(&t->dropped, n - room);
		n = room;
	}
	for (uint64_t i = 0; i < n; i++) {
		float s = 0;
		for (UInt32 b = 0; b < nbuf; b++) {
			const float *d = (const float *)in->mBuffers[b].mData;
			if (!d) continue;
			UInt32 ch = in->mBuffers[b].mNumberChannels ? in->mBuffers[b].mNumberChannels : 1;
			if (in->mBuffers[b].mDataByteSize < (i + 1) * ch * sizeof(float)) continue;
			for (UInt32 c = 0; c < ch; c++) s += d[i * ch + c];
		}
		t->data[(w + i) & t->mask] = s * scale;
	}
	st_store(&t->w, w + n);
}

static OSStatus st_ioproc(AudioObjectID dev, const AudioTimeStamp *now,
	const AudioBufferList *in, const AudioTimeStamp *inTime,
	AudioBufferList *out, const AudioTimeStamp *outTime, void *ctx) {
	(void)dev; (void)now; (void)inTime; (void)out; (void)outTime;
	st_tap_input((sttap *)ctx, in);
	return noErr;
}

// ---- consumer ---------------------------------------------------------------

int st_ring_read(sttap *t, float *dst, int n) {
	uint64_t r = t->r; // consumer owns r
	uint64_t w = st_load(&t->w);
	uint64_t avail = w - r;
	if ((uint64_t)n > avail) n = (int)avail;
	for (int i = 0; i < n; i++) dst[i] = t->data[(r + i) & t->mask];
	st_store(&t->r, r + n);
	return n;
}

// ---- setup / teardown ---------------------------------------------------------

static AudioObjectPropertyAddress st_addr(AudioObjectPropertySelector s) {
	AudioObjectPropertyAddress a = { s, kAudioObjectPropertyScopeGlobal, kAudioObjectPropertyElementMain };
	return a;
}

AudioObjectID st_process_object(pid_t pid) {
	AudioObjectPropertyAddress a = st_addr(kAudioHardwarePropertyTranslatePIDToProcessObject);
	AudioObjectID obj = kAudioObjectUnknown;
	UInt32 sz = sizeof obj;
	if (AudioObjectGetPropertyData(kAudioObjectSystemObject, &a, sizeof pid, &pid, &sz, &obj) != noErr) return kAudioObjectUnknown;
	return obj;
}

static void st_seterr(char *err, int cap, const char *step, OSStatus st) {
	if (!err || cap <= 0) return;
	snprintf(err, cap, "%s", step);
	(void)st;
}

int st_tap_open(const pid_t *pids, int npids, int mute, int ringCap, sttap **out, char *err, int errcap) {
	*out = NULL;
	if (@available(macOS 14.2, *)) {
	} else {
		st_seterr(err, errcap, "macOS 14.2 or later is required", -1);
		return -1;
	}
	sttap *t = st_alloc(ringCap);
	if (!t) { st_seterr(err, errcap, "out of memory", -1); return -1; }

	OSStatus st = noErr;
	@autoreleasepool {
		CATapDescription *desc = nil;
		if (npids > 0) {
			NSMutableArray *objs = [NSMutableArray array];
			for (int i = 0; i < npids; i++) {
				AudioObjectID obj = st_process_object(pids[i]);
				if (obj != kAudioObjectUnknown) [objs addObject:@(obj)];
			}
			if ([objs count] == 0) {
				st_free(t);
				st_seterr(err, errcap, "process has no Core Audio object (not playing audio yet)", -1);
				return -1;
			}
			desc = [[CATapDescription alloc] initMonoMixdownOfProcesses:objs];
			desc.muteBehavior = mute ? CATapMutedWhenTapped : CATapUnmuted;
		} else {
			NSMutableArray *excl = [NSMutableArray array];
			AudioObjectID self = st_process_object(getpid());
			if (self != kAudioObjectUnknown) [excl addObject:@(self)];
			desc = [[CATapDescription alloc] initMonoGlobalTapButExcludeProcesses:excl];
			desc.muteBehavior = CATapUnmuted;
		}
		desc.name = @"Sourdine call recording";
		desc.privateTap = YES;
		NSString *tapUID = [[desc.UUID UUIDString] retain];

		AudioObjectID tap = kAudioObjectUnknown;
		st = AudioHardwareCreateProcessTap(desc, &tap);
		[desc release];
		if (st != noErr || tap == kAudioObjectUnknown) {
			[tapUID release];
			st_free(t);
			st_seterr(err, errcap, "AudioHardwareCreateProcessTap", st);
			return st ? st : -1;
		}
		t->tap = tap;

		AudioStreamBasicDescription fmt = {0};
		UInt32 sz = sizeof fmt;
		AudioObjectPropertyAddress fa = st_addr(kAudioTapPropertyFormat);
		if (AudioObjectGetPropertyData(tap, &fa, 0, NULL, &sz, &fmt) == noErr) {
			t->rate = fmt.mSampleRate;
			t->channels = (int)fmt.mChannelsPerFrame;
		}

		NSString *aggUID = [[NSUUID UUID] UUIDString];
		NSDictionary *agg = @{
			@kAudioAggregateDeviceNameKey: @"Sourdine Call Recording",
			@kAudioAggregateDeviceUIDKey: aggUID,
			@kAudioAggregateDeviceIsPrivateKey: @YES,
			@kAudioAggregateDeviceIsStackedKey: @NO,
			@kAudioAggregateDeviceTapAutoStartKey: @YES,
			@kAudioAggregateDeviceSubDeviceListKey: @[],
			@kAudioAggregateDeviceTapListKey: @[ @{
				@kAudioSubTapUIDKey: tapUID,
				@kAudioSubTapDriftCompensationKey: @YES,
			} ],
		};
		[tapUID release];
		AudioObjectID aggID = kAudioObjectUnknown;
		st = AudioHardwareCreateAggregateDevice((CFDictionaryRef)agg, &aggID);
		if (st != noErr || aggID == kAudioObjectUnknown) {
			AudioHardwareDestroyProcessTap(tap);
			st_free(t);
			st_seterr(err, errcap, "AudioHardwareCreateAggregateDevice", st);
			return st ? st : -1;
		}
		t->agg = aggID;

		if (t->rate <= 0) {
			Float64 rate = 0;
			sz = sizeof rate;
			AudioObjectPropertyAddress ra = st_addr(kAudioDevicePropertyNominalSampleRate);
			if (AudioObjectGetPropertyData(aggID, &ra, 0, NULL, &sz, &rate) == noErr) t->rate = rate;
		}

		st = AudioDeviceCreateIOProcID(aggID, st_ioproc, t, &t->proc);
		if (st != noErr) {
			AudioHardwareDestroyAggregateDevice(aggID);
			AudioHardwareDestroyProcessTap(tap);
			st_free(t);
			st_seterr(err, errcap, "AudioDeviceCreateIOProcID", st);
			return st;
		}
	}
	*out = t;
	return 0;
}

int st_tap_start(sttap *t) {
	OSStatus st = AudioDeviceStart(t->agg, t->proc);
	if (st == noErr) t->started = 1;
	return st;
}

int st_tap_close(sttap *t) {
	if (!t) return 0;
	OSStatus first = noErr;
	if (t->started) {
		OSStatus st = AudioDeviceStop(t->agg, t->proc);
		if (st != noErr) first = st;
		t->started = 0;
	}
	if (t->proc) {
		// After this returns no callback runs any more.
		OSStatus st = AudioDeviceDestroyIOProcID(t->agg, t->proc);
		if (st != noErr) return st; // keep t: a callback may still run
		t->proc = NULL;
	}
	if (t->agg) {
		OSStatus st = AudioHardwareDestroyAggregateDevice(t->agg);
		if (st != noErr && first == noErr) first = st;
		t->agg = 0;
	}
	if (t->tap) {
		if (@available(macOS 14.2, *)) {
			OSStatus st = AudioHardwareDestroyProcessTap(t->tap);
			if (st != noErr && first == noErr) first = st;
		}
		t->tap = 0;
	}
	st_free(t);
	return first;
}

// ---- tests --------------------------------------------------------------------

sttap *st_fake(int ringCap, int channels) {
	sttap *t = st_alloc(ringCap);
	if (t) { t->rate = 48000; t->channels = channels; }
	return t;
}

void st_fake_free(sttap *t) { st_free(t); }

// Feeds frames of interleaved audio (nbuf * chPerBuf channels per frame,
// buffer-major: buffer b holds channels b*chPerBuf..) through st_tap_input.
void st_fake_feed(sttap *t, int nbuf, int chPerBuf, int frames, const float *interleaved) {
	int total = nbuf * chPerBuf;
	AudioBufferList *bl = calloc(1, sizeof(AudioBufferList) + (size_t)nbuf * sizeof(AudioBuffer));
	float **bufs = calloc(nbuf, sizeof(float *));
	for (int b = 0; b < nbuf; b++) {
		bufs[b] = calloc((size_t)frames * chPerBuf, sizeof(float));
		for (int i = 0; i < frames; i++)
			for (int c = 0; c < chPerBuf; c++)
				bufs[b][i * chPerBuf + c] = interleaved[i * total + b * chPerBuf + c];
		bl->mBuffers[b].mNumberChannels = chPerBuf;
		bl->mBuffers[b].mDataByteSize = (UInt32)(frames * chPerBuf * sizeof(float));
		bl->mBuffers[b].mData = bufs[b];
	}
	bl->mNumberBuffers = nbuf;
	st_tap_input(t, bl);
	for (int b = 0; b < nbuf; b++) free(bufs[b]);
	free(bufs);
	free(bl);
}

// ---- permission (TCC "System Audio Recording") --------------------------------

static void *st_tcc(void) {
	static void *h;
	static dispatch_once_t once;
	dispatch_once(&once, ^{
		h = dlopen("/System/Library/PrivateFrameworks/TCC.framework/Versions/A/TCC", RTLD_LAZY);
	});
	return h;
}

int st_preflight(const char *service) {
	void *h = st_tcc();
	if (!h) return -1;
	typedef long (*preflight_t)(CFStringRef, CFDictionaryRef);
	preflight_t f = (preflight_t)dlsym(h, "TCCAccessPreflight");
	if (!f) return -1;
	CFStringRef s = CFStringCreateWithCString(NULL, service, kCFStringEncodingUTF8);
	if (!s) return -1;
	long r = f(s, NULL);
	CFRelease(s);
	if (r == 0) return 0;
	if (r == 1) return 1;
	return 2;
}

int st_permission(void) { return st_preflight("kTCCServiceAudioCapture"); }

int st_request_permission(int timeoutMs) {
	void *h = st_tcc();
	if (!h) return 0;
	typedef void (*request_t)(CFStringRef, CFDictionaryRef, void (^)(Boolean));
	request_t f = (request_t)dlsym(h, "TCCAccessRequest");
	if (!f) return 0;
	__block int granted = 0;
	dispatch_semaphore_t sem = dispatch_semaphore_create(0);
	f(CFSTR("kTCCServiceAudioCapture"), NULL, ^(Boolean ok) {
		granted = ok ? 1 : 0;
		dispatch_semaphore_signal(sem);
	});
	dispatch_semaphore_wait(sem, dispatch_time(DISPATCH_TIME_NOW, (int64_t)timeoutMs * 1000000));
	dispatch_release(sem);
	return granted;
}
