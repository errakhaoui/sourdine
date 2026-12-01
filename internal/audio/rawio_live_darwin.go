//go:build live

package audio

// Raw CoreAudio IOProc writer/reader used only by the live diagnostics: no
// PortAudio, no Go code on the real-time thread. It lets us tell whether
// BlackHole dropouts come from our engine, from PortAudio, or from
// BlackHole/CoreAudio itself.

/*
#cgo LDFLAGS: -framework CoreAudio -framework CoreFoundation
#cgo pkg-config: portaudio-2.0
#include <portaudio.h>
#include <CoreAudio/CoreAudio.h>
#include <mach/mach_time.h>
#include <math.h>
#include <stdlib.h>
#include <string.h>

#define SWR_MAXCYC 4096

typedef struct {
	AudioObjectID dev;
	AudioDeviceIOProcID proc;
	int writer;           // 1 = write a sine, 0 = record channel 0
	double phase;
	float *rec; long recCap; long recN;
	long ncyc;
	double cycNow[SWR_MAXCYC], cycIn[SWR_MAXCYC], cycOut[SWR_MAXCYC];
	UInt64 cycHost[SWR_MAXCYC];
	unsigned int frames[SWR_MAXCYC];
} swr_t;

static AudioObjectID swr_find(const char *name) {
	AudioObjectPropertyAddress a = {kAudioHardwarePropertyDevices, kAudioObjectPropertyScopeGlobal, kAudioObjectPropertyElementMain};
	UInt32 sz = 0;
	if (AudioObjectGetPropertyDataSize(kAudioObjectSystemObject, &a, 0, NULL, &sz)) return 0;
	int n = sz / sizeof(AudioObjectID);
	if (n > 512) n = 512;
	AudioObjectID ids[512];
	sz = n * sizeof(AudioObjectID);
	if (AudioObjectGetPropertyData(kAudioObjectSystemObject, &a, 0, NULL, &sz, ids)) return 0;
	for (int i = 0; i < n; i++) {
		CFStringRef cf = NULL; UInt32 s2 = sizeof(cf);
		AudioObjectPropertyAddress na = {kAudioObjectPropertyName, kAudioObjectPropertyScopeGlobal, kAudioObjectPropertyElementMain};
		if (AudioObjectGetPropertyData(ids[i], &na, 0, NULL, &s2, &cf) || !cf) continue;
		char buf[256]; Boolean ok = CFStringGetCString(cf, buf, sizeof buf, kCFStringEncodingUTF8);
		CFRelease(cf);
		if (ok && strcmp(buf, name) == 0) return ids[i];
	}
	return 0;
}

static UInt32 swr_u32(AudioObjectID d, AudioObjectPropertySelector sel, AudioObjectPropertyScope sc) {
	AudioObjectPropertyAddress a = {sel, sc, kAudioObjectPropertyElementMain};
	UInt32 v = 0xffffffff, sz = sizeof v;
	AudioObjectGetPropertyData(d, &a, 0, NULL, &sz, &v);
	return v;
}

// props: [bufferFrameSize, safetyIn, safetyOut, latencyIn, latencyOut, zeroTSPeriod, rangeMin, rangeMax]
static int swr_props(const char *name, double *out) {
	AudioObjectID d = swr_find(name);
	if (!d) return -1;
	out[0] = swr_u32(d, kAudioDevicePropertyBufferFrameSize, kAudioObjectPropertyScopeGlobal);
	out[1] = swr_u32(d, kAudioDevicePropertySafetyOffset, kAudioObjectPropertyScopeInput);
	out[2] = swr_u32(d, kAudioDevicePropertySafetyOffset, kAudioObjectPropertyScopeOutput);
	out[3] = swr_u32(d, kAudioDevicePropertyLatency, kAudioObjectPropertyScopeInput);
	out[4] = swr_u32(d, kAudioDevicePropertyLatency, kAudioObjectPropertyScopeOutput);
	out[5] = swr_u32(d, 'ring', kAudioObjectPropertyScopeGlobal);
	AudioObjectPropertyAddress a = {kAudioDevicePropertyBufferFrameSizeRange, kAudioObjectPropertyScopeGlobal, kAudioObjectPropertyElementMain};
	AudioValueRange r = {0, 0}; UInt32 sz = sizeof r;
	AudioObjectGetPropertyData(d, &a, 0, NULL, &sz, &r);
	out[6] = r.mMinimum; out[7] = r.mMaximum;
	return 0;
}

static OSStatus swr_io(AudioObjectID dev, const AudioTimeStamp *now, const AudioBufferList *in,
		const AudioTimeStamp *inTime, AudioBufferList *out, const AudioTimeStamp *outTime, void *ud) {
	swr_t *s = (swr_t *)ud;
	unsigned int frames = 0;
	if (s->writer) {
		for (UInt32 b = 0; b < out->mNumberBuffers; b++) {
			AudioBuffer *ab = &out->mBuffers[b];
			UInt32 ch = ab->mNumberChannels; if (!ch) ch = 1;
			frames = ab->mDataByteSize / (4 * ch);
			float *p = (float *)ab->mData;
			double ph = s->phase;
			for (unsigned int i = 0; i < frames; i++) {
				float v = (float)(0.3 * sin(ph));
				ph += 2 * M_PI * 440.0 / 48000.0;
				for (UInt32 c = 0; c < ch; c++) p[i * ch + c] = v;
			}
			if (b == out->mNumberBuffers - 1) s->phase = fmod(ph, 2 * M_PI);
		}
	} else if (in->mNumberBuffers > 0) {
		const AudioBuffer *ab = &in->mBuffers[0];
		UInt32 ch = ab->mNumberChannels; if (!ch) ch = 1;
		frames = ab->mDataByteSize / (4 * ch);
		const float *p = (const float *)ab->mData;
		for (unsigned int i = 0; i < frames && s->recN < s->recCap; i++) s->rec[s->recN++] = p[i * ch];
	}
	if (s->ncyc < SWR_MAXCYC) {
		long k = s->ncyc++;
		s->cycNow[k] = now->mSampleTime;
		s->cycIn[k] = inTime ? inTime->mSampleTime : -1;
		s->cycOut[k] = outTime ? outTime->mSampleTime : -1;
		s->cycHost[k] = mach_absolute_time();
		s->frames[k] = frames;
	}
	return noErr;
}

// bufFrames > 0 sets this process's IO buffer size for the device
// (a per-process client setting, like PortAudio does; not persistent).
static swr_t *swr_start(const char *name, int writer, int bufFrames, double recSecs, int *err) {
	AudioObjectID d = swr_find(name);
	if (!d) { *err = -1; return NULL; }
	if (bufFrames > 0) {
		AudioObjectPropertyAddress a = {kAudioDevicePropertyBufferFrameSize, kAudioObjectPropertyScopeGlobal, kAudioObjectPropertyElementMain};
		UInt32 v = bufFrames;
		AudioObjectSetPropertyData(d, &a, 0, NULL, sizeof v, &v);
	}
	swr_t *s = calloc(1, sizeof(swr_t));
	s->dev = d; s->writer = writer;
	if (!writer) { s->recCap = (long)(recSecs * 48000); s->rec = calloc(s->recCap, sizeof(float)); }
	OSStatus st = AudioDeviceCreateIOProcID(d, swr_io, s, &s->proc);
	if (st == noErr) st = AudioDeviceStart(d, s->proc);
	if (st != noErr) { *err = (int)st; free(s->rec); free(s); return NULL; }
	*err = 0;
	return s;
}

static void swr_stop(swr_t *s) {
	AudioDeviceStop(s->dev, s->proc);
	AudioDeviceDestroyIOProcID(s->dev, s->proc);
}

// PortAudio stream with a C callback (no Go on the real-time thread).
static double gPaPhase;
static int swr_pa_cb(const void *in, void *out, unsigned long frames,
		const PaStreamCallbackTimeInfo *ti, PaStreamCallbackFlags fl, void *ud) {
	float *p = (float *)out;
	for (unsigned long i = 0; i < frames; i++) {
		float v = (float)(0.3 * sin(gPaPhase));
		gPaPhase += 2 * M_PI * 440.0 / 48000.0;
		p[2 * i] = v; p[2 * i + 1] = v;
	}
	gPaPhase = fmod(gPaPhase, 2 * M_PI);
	return paContinue;
}

static PaStream *swr_pa_start(int devIndex, int frames, double latency, int *err) {
	PaStreamParameters op = {devIndex, 2, paFloat32, latency, NULL};
	PaStream *s = NULL;
	PaError e = Pa_OpenStream(&s, NULL, &op, 48000, frames, paNoFlag, swr_pa_cb, NULL);
	if (e == paNoError) e = Pa_StartStream(s);
	*err = e;
	return e == paNoError ? s : NULL;
}

static void swr_pa_stop(PaStream *s) { Pa_AbortStream(s); Pa_CloseStream(s); }

static double swr_ticks_ns(void) {
	mach_timebase_info_data_t tb; mach_timebase_info(&tb);
	return (double)tb.numer / tb.denom;
}
*/
import "C"

import (
	"fmt"
	"unsafe"
)

// blackHoleProps returns CoreAudio timing properties of a device as seen by
// this process.
func blackHoleProps(name string) (map[string]float64, error) {
	cs := C.CString(name)
	defer C.free(unsafe.Pointer(cs))
	var v [8]C.double
	if C.swr_props(cs, &v[0]) != 0 {
		return nil, fmt.Errorf("device %q not found", name)
	}
	keys := []string{"bufferFrameSize", "safetyIn", "safetyOut", "latencyIn", "latencyOut", "zeroTSPeriod", "bufMin", "bufMax"}
	m := map[string]float64{}
	for i, k := range keys {
		m[k] = float64(v[i])
	}
	return m, nil
}

type rawIO struct{ s *C.swr_t }

type rawCycle struct {
	Now, In, Out float64 // sample times given to the IOProc
	HostNs       float64
	Frames       int
}

func startRawIO(name string, writer bool, bufFrames int, recSecs float64) (*rawIO, error) {
	cs := C.CString(name)
	defer C.free(unsafe.Pointer(cs))
	w := 0
	if writer {
		w = 1
	}
	var e C.int
	s := C.swr_start(cs, C.int(w), C.int(bufFrames), C.double(recSecs), &e)
	if s == nil {
		return nil, fmt.Errorf("raw CoreAudio start on %q failed: %d", name, int(e))
	}
	return &rawIO{s}, nil
}

func (r *rawIO) stop() { C.swr_stop(r.s) }

func (r *rawIO) recording() []float32 {
	n := int(r.s.recN)
	out := make([]float32, n)
	if n > 0 {
		copy(out, unsafe.Slice((*float32)(unsafe.Pointer(r.s.rec)), n))
	}
	return out
}

func (r *rawIO) cycles() []rawCycle {
	tn := float64(C.swr_ticks_ns())
	n := int(r.s.ncyc)
	out := make([]rawCycle, n)
	for i := range out {
		out[i] = rawCycle{float64(r.s.cycNow[i]), float64(r.s.cycIn[i]), float64(r.s.cycOut[i]),
			float64(r.s.cycHost[i]) * tn, int(r.s.frames[i])}
	}
	return out
}

// startPACWriter: PortAudio output stream on BlackHole with a C callback.
func startPACWriter(n int) (func(), error) {
	info, err := findPA("BlackHole 2ch") // literal: bhName lives in a _test file
	if err != nil {
		return nil, err
	}
	var e C.int
	s := C.swr_pa_start(C.int(info.Index), C.int(n), C.double(info.DefaultLowOutputLatency.Seconds()), &e)
	if s == nil {
		return nil, fmt.Errorf("Pa_OpenStream: %d", int(e))
	}
	return func() { C.swr_pa_stop(s) }, nil
}
