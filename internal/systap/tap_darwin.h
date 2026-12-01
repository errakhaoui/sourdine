// System audio capture with a Core Audio process tap (macOS 14.2+).
// See docs/capture.md. The IOProc is pure C: it only mixes to mono and
// copies into a lock-free ring (no allocation, no locks, no Go).
#ifndef ST_TAP_H
#define ST_TAP_H

#include <stdint.h>
#include <sys/types.h>
#include <CoreAudio/CoreAudio.h>

typedef struct sttap {
	// ring: single producer (IOProc) / single consumer (Go)
	uint64_t w;
	char pad1[56];
	uint64_t r;
	char pad2[56];
	uint64_t dropped;   // samples lost because the ring was full
	uint64_t callbacks; // IOProc calls
	uint64_t frames;    // frames received
	uint64_t mask;
	float *data;

	double rate;        // tap sample rate
	int channels;       // tap channels (1 for a mono mixdown)

	AudioObjectID tap;
	AudioObjectID agg;
	AudioDeviceIOProcID proc;
	int started;
} sttap;

// Opens a tap. pid == 0: global tap of every process except this one
// (mono mixdown). pid > 0: only that process, muted while tapped when
// mute != 0. Nothing runs until st_tap_start. On error returns an
// OSStatus (or -1) and writes the failing step into err.
int st_tap_open(const pid_t *pids, int npids, int mute, int ringCap, sttap **out, char *err, int errcap);
int st_tap_start(sttap *t);
// Stops IO and destroys IOProc, aggregate device and tap, in that order.
// Frees t when everything went well (returns 0). On error t is kept alive
// (a callback may still run) and the first error is returned.
int st_tap_close(sttap *t);

// Consumer side.
int st_ring_read(sttap *t, float *dst, int n);
uint64_t st_load(uint64_t *p);

// IOProc body, exposed for tests (fake buffer lists).
void st_tap_input(sttap *t, const AudioBufferList *in);
sttap *st_fake(int ringCap, int channels);
void st_fake_free(sttap *t);
void st_fake_feed(sttap *t, int nbuf, int chPerBuf, int frames, const float *interleaved);

// "System Audio Recording" permission without prompting (private TCC
// preflight, read-only): 0 granted, 1 denied, 2 not decided yet,
// -1 unknown (API unavailable).
int st_permission(void);
// Same for any TCC service (e.g. "kTCCServiceMicrophone").
int st_preflight(const char *service);
// Shows the macOS prompt if not decided yet. Returns 1 granted, 0 not.
// Blocks until the user answers (or up to timeoutMs).
int st_request_permission(int timeoutMs);

// Process object ID for a pid (0 = not known to Core Audio yet).
AudioObjectID st_process_object(pid_t pid);

#endif
