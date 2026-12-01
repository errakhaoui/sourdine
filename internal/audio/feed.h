// Output path to the hidden "Sourdine Feed" device of the Sourdine driver
// (docs/driver.md). PortAudio cannot see hidden devices, so this opens it by
// UID with raw CoreAudio. The IOProc is pure C and follows the same
// real-time rules as rt.c: no allocation, no locks, no Go.
#ifndef SW_FEED_H
#define SW_FEED_H

#include <CoreAudio/CoreAudio.h>
#include "rt.h"

typedef struct swfeed {
	AudioObjectID dev;
	AudioDeviceIOProcID proc;
	swring *ring;    // mono ring filled by the Go worker (nch = 1)
	float *mono;     // scratch block, cap frames
	int cap;
	int started;
} swfeed;

// Device lookup by UID (kAudioHardwarePropertyTranslateUIDToDevice).
// Works for hidden devices. 0 = not found.
AudioObjectID sw_find_uid(const char *uid);

// Total output channels of dev (any layout). 0 = not an output device.
int sw_out_channels(AudioObjectID dev);

// Nominal sample rate; when it differs from want, asks for want and waits
// up to waitMs for the change. Returns the rate in effect (0 on error).
double sw_prepare_rate(AudioObjectID dev, double want, int waitMs);

// 1 if the output stream's virtual format is 32-bit float linear PCM (or
// cannot be read: CoreAudio IOProcs use float), 0 otherwise.
int sw_out_is_float(AudioObjectID dev);

// Output latency (device latency + safety offset + buffer), in frames.
int sw_out_latency_frames(AudioObjectID dev);

// Creates the IOProc (not started). bufFrames > 0 asks this process for
// that IO buffer size (a per-process client setting). 0 = ok, else OSStatus.
int sw_feed_open(AudioObjectID dev, swring *r, int bufFrames, swfeed **out);
int sw_feed_start(swfeed *f);
// Stops and destroys the IOProc. After it returns 0 no callback runs any
// more and f is freed; on error f is kept (a callback may still run).
int sw_feed_close(swfeed *f);

// IOProc body (also called by the tests): ring -> every channel of every
// buffer of out.
void sw_feed_render(swfeed *f, AudioBufferList *out, int64_t nowUs);

// Test helper: renders `frames` into a C-allocated buffer list with
// nbuf buffers of chans[i] interleaved channels, then copies buffer i to
// dst + i*frames*chans[i] offsets (packed one after the other).
void sw_feed_render_test(swfeed *f, int nbuf, const int *chans, int frames, float *dst);

// Test helper: a feed with no device, just a ring and scratch.
swfeed *sw_feed_fake(swring *r);
void sw_feed_free_fake(swfeed *f);

// Reads CFBundleShortVersionString from Info.plist bytes (XML or binary).
// Writes a NUL-terminated string into out (cap bytes). 1 = found.
int sw_plist_version(const void *data, long n, char *out, int cap);

// Names of devices whose transport type is virtual or aggregate, as one
// malloc'd NUL-separated, double-NUL-terminated list (free it). NULL on error.
char *sw_virtual_device_names(void);
// Same for Bluetooth (classic or LE) devices; bluetooth=0 gives the
// virtual/aggregate list.
char *sw_bluetooth_device_names(void);
char *sw_device_names_by_transport(int bluetooth);

#endif
