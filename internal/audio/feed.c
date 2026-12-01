#include "feed.h"

#include <CoreFoundation/CoreFoundation.h>
#include <stdlib.h>
#include <string.h>
#include <unistd.h>

#define FEED_CAP 8192

static AudioObjectPropertyAddress addr(AudioObjectPropertySelector s, AudioObjectPropertyScope sc) {
	AudioObjectPropertyAddress a = {s, sc, kAudioObjectPropertyElementMain};
	return a;
}

AudioObjectID sw_find_uid(const char *uid) {
	CFStringRef s = CFStringCreateWithCString(NULL, uid, kCFStringEncodingUTF8);
	if (!s) return kAudioObjectUnknown;
	AudioObjectPropertyAddress a = addr(kAudioHardwarePropertyTranslateUIDToDevice, kAudioObjectPropertyScopeGlobal);
	AudioObjectID dev = kAudioObjectUnknown;
	UInt32 sz = sizeof dev;
	OSStatus st = AudioObjectGetPropertyData(kAudioObjectSystemObject, &a, sizeof s, &s, &sz, &dev);
	CFRelease(s);
	if (st != noErr) return kAudioObjectUnknown;
	if (dev != kAudioObjectUnknown) {
		UInt32 alive = 1;
		sz = sizeof alive;
		AudioObjectPropertyAddress la = addr(kAudioDevicePropertyDeviceIsAlive, kAudioObjectPropertyScopeGlobal);
		if (AudioObjectGetPropertyData(dev, &la, 0, NULL, &sz, &alive) == noErr && !alive) return kAudioObjectUnknown;
	}
	return dev;
}

int sw_out_channels(AudioObjectID dev) {
	AudioObjectPropertyAddress a = addr(kAudioDevicePropertyStreamConfiguration, kAudioObjectPropertyScopeOutput);
	UInt32 sz = 0;
	if (AudioObjectGetPropertyDataSize(dev, &a, 0, NULL, &sz) != noErr || sz == 0) return 0;
	AudioBufferList *bl = malloc(sz);
	if (!bl) return 0;
	int n = 0;
	if (AudioObjectGetPropertyData(dev, &a, 0, NULL, &sz, bl) == noErr) {
		for (UInt32 i = 0; i < bl->mNumberBuffers; i++) n += (int)bl->mBuffers[i].mNumberChannels;
	}
	free(bl);
	return n;
}

static double nominal_rate(AudioObjectID dev) {
	AudioObjectPropertyAddress a = addr(kAudioDevicePropertyNominalSampleRate, kAudioObjectPropertyScopeGlobal);
	Float64 r = 0;
	UInt32 sz = sizeof r;
	if (AudioObjectGetPropertyData(dev, &a, 0, NULL, &sz, &r) != noErr) return 0;
	return r;
}

double sw_prepare_rate(AudioObjectID dev, double want, int waitMs) {
	double r = nominal_rate(dev);
	if (r == want || want <= 0) return r;
	AudioObjectPropertyAddress a = addr(kAudioDevicePropertyNominalSampleRate, kAudioObjectPropertyScopeGlobal);
	Float64 w = want;
	if (AudioObjectSetPropertyData(dev, &a, 0, NULL, sizeof w, &w) != noErr) return r;
	for (int t = 0; t < waitMs; t += 10) { // the change is asynchronous
		usleep(10000);
		r = nominal_rate(dev);
		if (r == want) break;
	}
	return r;
}

int sw_out_is_float(AudioObjectID dev) {
	AudioObjectPropertyAddress a = addr(kAudioDevicePropertyStreams, kAudioObjectPropertyScopeOutput);
	AudioObjectID streams[16];
	UInt32 sz = sizeof streams;
	if (AudioObjectGetPropertyData(dev, &a, 0, NULL, &sz, streams) != noErr || sz < sizeof(AudioObjectID)) return 1;
	AudioStreamBasicDescription f;
	memset(&f, 0, sizeof f);
	UInt32 fs = sizeof f;
	AudioObjectPropertyAddress fa = addr(kAudioStreamPropertyVirtualFormat, kAudioObjectPropertyScopeGlobal);
	if (AudioObjectGetPropertyData(streams[0], &fa, 0, NULL, &fs, &f) != noErr) return 1;
	return f.mFormatID == kAudioFormatLinearPCM && (f.mFormatFlags & kAudioFormatFlagIsFloat) && f.mBitsPerChannel == 32;
}

static UInt32 u32prop(AudioObjectID dev, AudioObjectPropertySelector s, AudioObjectPropertyScope sc) {
	AudioObjectPropertyAddress a = addr(s, sc);
	UInt32 v = 0, sz = sizeof v;
	if (AudioObjectGetPropertyData(dev, &a, 0, NULL, &sz, &v) != noErr) return 0;
	return v;
}

int sw_out_latency_frames(AudioObjectID dev) {
	return (int)(u32prop(dev, kAudioDevicePropertyLatency, kAudioObjectPropertyScopeOutput) +
		u32prop(dev, kAudioDevicePropertySafetyOffset, kAudioObjectPropertyScopeOutput) +
		u32prop(dev, kAudioDevicePropertyBufferFrameSize, kAudioObjectPropertyScopeGlobal));
}

void sw_feed_render(swfeed *f, AudioBufferList *out, int64_t nowUs) {
	if (!out || out->mNumberBuffers == 0) return;
	const AudioBuffer *b0 = &out->mBuffers[0];
	UInt32 ch0 = b0->mNumberChannels ? b0->mNumberChannels : 1;
	int frames = (int)(b0->mDataByteSize / (sizeof(float) * ch0));
	for (int done = 0; done < frames;) {
		int k = frames - done < f->cap ? frames - done : f->cap;
		sw_consume(f->ring, f->mono, k, nowUs);
		for (UInt32 b = 0; b < out->mNumberBuffers; b++) {
			AudioBuffer *ab = &out->mBuffers[b];
			if (!ab->mData) continue;
			UInt32 ch = ab->mNumberChannels ? ab->mNumberChannels : 1;
			int bf = (int)(ab->mDataByteSize / (sizeof(float) * ch));
			float *p = (float *)ab->mData;
			for (int i = 0; i < k && done + i < bf; i++) {
				float v = f->mono[i];
				for (UInt32 c = 0; c < ch; c++) p[(size_t)(done + i) * ch + c] = v;
			}
		}
		done += k;
	}
}

static OSStatus feed_io(AudioObjectID dev, const AudioTimeStamp *now, const AudioBufferList *in,
		const AudioTimeStamp *inTime, AudioBufferList *out, const AudioTimeStamp *outTime, void *ud) {
	sw_feed_render((swfeed *)ud, out, sw_now_us());
	return noErr;
}

static swfeed *feed_alloc(swring *r) {
	swfeed *f = calloc(1, sizeof(swfeed));
	if (!f) return NULL;
	f->ring = r;
	f->cap = FEED_CAP;
	f->mono = calloc(FEED_CAP, sizeof(float));
	if (!f->mono) {
		free(f);
		return NULL;
	}
	return f;
}

int sw_feed_open(AudioObjectID dev, swring *r, int bufFrames, swfeed **out) {
	*out = NULL;
	if (bufFrames > 0) {
		AudioObjectPropertyAddress ra = addr(kAudioDevicePropertyBufferFrameSizeRange, kAudioObjectPropertyScopeGlobal);
		AudioValueRange rng = {0, 0};
		UInt32 sz = sizeof rng;
		if (AudioObjectGetPropertyData(dev, &ra, 0, NULL, &sz, &rng) == noErr && rng.mMaximum > 0) {
			if (bufFrames < rng.mMinimum) bufFrames = (int)rng.mMinimum;
			if (bufFrames > rng.mMaximum) bufFrames = (int)rng.mMaximum;
		}
		AudioObjectPropertyAddress a = addr(kAudioDevicePropertyBufferFrameSize, kAudioObjectPropertyScopeGlobal);
		UInt32 v = (UInt32)bufFrames;
		AudioObjectSetPropertyData(dev, &a, 0, NULL, sizeof v, &v); // best effort
	}
	swfeed *f = feed_alloc(r);
	if (!f) return -1;
	f->dev = dev;
	OSStatus st = AudioDeviceCreateIOProcID(dev, feed_io, f, &f->proc);
	if (st != noErr) {
		free(f->mono);
		free(f);
		return (int)st;
	}
	*out = f;
	return 0;
}

int sw_feed_start(swfeed *f) {
	OSStatus st = AudioDeviceStart(f->dev, f->proc);
	if (st == noErr) f->started = 1;
	return (int)st;
}

int sw_feed_close(swfeed *f) {
	if (!f) return 0;
	OSStatus st = noErr;
	if (f->started) st = AudioDeviceStop(f->dev, f->proc);
	if (st != noErr) return (int)st;
	f->started = 0;
	st = AudioDeviceDestroyIOProcID(f->dev, f->proc);
	if (st != noErr) return (int)st;
	free(f->mono);
	free(f);
	return 0;
}

swfeed *sw_feed_fake(swring *r) { return feed_alloc(r); }

void sw_feed_free_fake(swfeed *f) {
	if (!f) return;
	free(f->mono);
	free(f);
}

void sw_feed_render_test(swfeed *f, int nbuf, const int *chans, int frames, float *dst) {
	AudioBufferList *bl = calloc(1, sizeof(AudioBufferList) + (size_t)nbuf * sizeof(AudioBuffer));
	bl->mNumberBuffers = (UInt32)nbuf;
	for (int i = 0; i < nbuf; i++) {
		int ch = chans[i];
		int nch = ch ? ch : 1;
		bl->mBuffers[i].mNumberChannels = (UInt32)ch;
		bl->mBuffers[i].mDataByteSize = (UInt32)((size_t)frames * nch * sizeof(float));
		bl->mBuffers[i].mData = calloc((size_t)frames * nch, sizeof(float));
	}
	sw_feed_render(f, bl, sw_now_us());
	size_t off = 0;
	for (int i = 0; i < nbuf; i++) {
		int nch = chans[i] ? chans[i] : 1;
		memcpy(dst + off, bl->mBuffers[i].mData, (size_t)frames * nch * sizeof(float));
		off += (size_t)frames * nch;
		free(bl->mBuffers[i].mData);
	}
	free(bl);
}

int sw_plist_version(const void *data, long n, char *out, int cap) {
	if (cap > 0) out[0] = 0;
	CFDataRef d = CFDataCreate(NULL, (const UInt8 *)data, n);
	if (!d) return 0;
	CFPropertyListRef pl = CFPropertyListCreateWithData(NULL, d, kCFPropertyListImmutable, NULL, NULL);
	CFRelease(d);
	if (!pl) return 0;
	int ok = 0;
	if (CFGetTypeID(pl) == CFDictionaryGetTypeID()) {
		CFTypeRef v = CFDictionaryGetValue((CFDictionaryRef)pl, CFSTR("CFBundleShortVersionString"));
		if (v && CFGetTypeID(v) == CFStringGetTypeID()) {
			ok = CFStringGetCString((CFStringRef)v, out, cap, kCFStringEncodingUTF8) ? 1 : 0;
		}
	}
	CFRelease(pl);
	return ok;
}

static int is_virtual_tt(UInt32 tt) {
	return tt == kAudioDeviceTransportTypeVirtual || tt == kAudioDeviceTransportTypeAggregate ||
		tt == kAudioDeviceTransportTypeAutoAggregate;
}

static int is_bluetooth_tt(UInt32 tt) {
	return tt == kAudioDeviceTransportTypeBluetooth || tt == kAudioDeviceTransportTypeBluetoothLE;
}

char *sw_virtual_device_names(void) { return sw_device_names_by_transport(0); }
char *sw_bluetooth_device_names(void) { return sw_device_names_by_transport(1); }

char *sw_device_names_by_transport(int bluetooth) {
	AudioObjectPropertyAddress a = addr(kAudioHardwarePropertyDevices, kAudioObjectPropertyScopeGlobal);
	UInt32 sz = 0;
	if (AudioObjectGetPropertyDataSize(kAudioObjectSystemObject, &a, 0, NULL, &sz) != noErr) return NULL;
	int n = (int)(sz / sizeof(AudioObjectID));
	AudioObjectID *ids = calloc(n > 0 ? n : 1, sizeof(AudioObjectID));
	if (!ids) return NULL;
	if (n > 0 && AudioObjectGetPropertyData(kAudioObjectSystemObject, &a, 0, NULL, &sz, ids) != noErr) {
		free(ids);
		return NULL;
	}
	n = (int)(sz / sizeof(AudioObjectID));
	size_t cap = 4096, len = 0;
	char *buf = calloc(cap, 1);
	for (int i = 0; buf && i < n; i++) {
		UInt32 tt = u32prop(ids[i], kAudioDevicePropertyTransportType, kAudioObjectPropertyScopeGlobal);
		if (bluetooth ? !is_bluetooth_tt(tt) : !is_virtual_tt(tt)) continue;
		CFStringRef cf = NULL;
		UInt32 s2 = sizeof cf;
		AudioObjectPropertyAddress na = addr(kAudioObjectPropertyName, kAudioObjectPropertyScopeGlobal);
		if (AudioObjectGetPropertyData(ids[i], &na, 0, NULL, &s2, &cf) != noErr || !cf) continue;
		char name[256];
		Boolean ok = CFStringGetCString(cf, name, sizeof name, kCFStringEncodingUTF8);
		CFRelease(cf);
		if (!ok) continue;
		size_t k = strlen(name) + 1;
		if (len + k + 1 > cap) {
			cap = (len + k + 1) * 2;
			char *nb = realloc(buf, cap);
			if (!nb) { free(buf); buf = NULL; break; }
			buf = nb;
		}
		memcpy(buf + len, name, k);
		len += k;
		buf[len] = 0;
	}
	free(ids);
	return buf;
}
