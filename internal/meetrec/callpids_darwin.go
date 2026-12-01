//go:build darwin

package meetrec

/*
#cgo LDFLAGS: -framework CoreAudio -framework CoreFoundation
#include <CoreAudio/CoreAudio.h>
#include <stdlib.h>
#include <string.h>

typedef struct { int pid; int inMic; int runsIn; int runsOut; char bundle[200]; } mr2_proc;

static AudioObjectPropertyAddress mr2_addr(AudioObjectPropertySelector s, AudioObjectPropertyScope sc) {
	AudioObjectPropertyAddress a = { s, sc, kAudioObjectPropertyElementMain };
	return a;
}

static UInt32 mr2_u32(AudioObjectID obj, AudioObjectPropertySelector s) {
	UInt32 v = 0, sz = sizeof v;
	AudioObjectPropertyAddress a = mr2_addr(s, kAudioObjectPropertyScopeGlobal);
	if (AudioObjectGetPropertyData(obj, &a, 0, NULL, &sz, &v) != noErr) return 0;
	return v;
}

// Lists the audio processes (macOS 14+). micUID: the Sourdine mic.
// Returns the count or -1; -2 when the mic is not installed (list still filled).
static int mr2_list(const char *micUID, mr2_proc *out, int n) {
	AudioObjectID mic = kAudioObjectUnknown;
	CFStringRef s = CFStringCreateWithCString(NULL, micUID, kCFStringEncodingUTF8);
	if (s) {
		AudioObjectPropertyAddress ta = mr2_addr(kAudioHardwarePropertyTranslateUIDToDevice, kAudioObjectPropertyScopeGlobal);
		UInt32 tsz = sizeof mic;
		if (AudioObjectGetPropertyData(kAudioObjectSystemObject, &ta, sizeof s, &s, &tsz, &mic) != noErr) mic = kAudioObjectUnknown;
		CFRelease(s);
	}
	AudioObjectPropertyAddress a = mr2_addr(kAudioHardwarePropertyProcessObjectList, kAudioObjectPropertyScopeGlobal);
	UInt32 sz = 0;
	if (AudioObjectGetPropertyDataSize(kAudioObjectSystemObject, &a, 0, NULL, &sz) != noErr) return -1;
	int count = sz / sizeof(AudioObjectID);
	if (count <= 0) return 0;
	AudioObjectID *objs = malloc(sz);
	if (!objs) return -1;
	if (AudioObjectGetPropertyData(kAudioObjectSystemObject, &a, 0, NULL, &sz, objs) != noErr) { free(objs); return -1; }
	count = sz / sizeof(AudioObjectID);
	int k = 0;
	for (int i = 0; i < count && k < n; i++) {
		mr2_proc *p = &out[k];
		memset(p, 0, sizeof *p);
		pid_t pid = -1;
		UInt32 psz = sizeof pid;
		AudioObjectPropertyAddress pa = mr2_addr(kAudioProcessPropertyPID, kAudioObjectPropertyScopeGlobal);
		if (AudioObjectGetPropertyData(objs[i], &pa, 0, NULL, &psz, &pid) != noErr || pid <= 0) continue;
		p->pid = pid;
		p->runsIn = mr2_u32(objs[i], kAudioProcessPropertyIsRunningInput) != 0;
		p->runsOut = mr2_u32(objs[i], kAudioProcessPropertyIsRunningOutput) != 0;
		CFStringRef b = NULL;
		UInt32 bsz = sizeof b;
		AudioObjectPropertyAddress ba = mr2_addr(kAudioProcessPropertyBundleID, kAudioObjectPropertyScopeGlobal);
		if (AudioObjectGetPropertyData(objs[i], &ba, 0, NULL, &bsz, &b) == noErr && b) {
			CFStringGetCString(b, p->bundle, sizeof p->bundle, kCFStringEncodingUTF8);
			CFRelease(b);
		}
		if (p->runsIn && mic != kAudioObjectUnknown) {
			AudioObjectPropertyAddress da = mr2_addr(kAudioProcessPropertyDevices, kAudioObjectPropertyScopeInput);
			UInt32 dsz = 0;
			if (AudioObjectGetPropertyDataSize(objs[i], &da, 0, NULL, &dsz) == noErr && dsz > 0) {
				AudioObjectID *devs = malloc(dsz);
				if (devs) {
					if (AudioObjectGetPropertyData(objs[i], &da, 0, NULL, &dsz, devs) == noErr)
						for (UInt32 j = 0; j < dsz / sizeof(AudioObjectID); j++) if (devs[j] == mic) p->inMic = 1;
					free(devs);
				}
			}
		}
		k++;
	}
	free(objs);
	return mic == kAudioObjectUnknown ? -2 : k;
}
*/
import "C"

import (
	"errors"
	"os"
	"unsafe"

	"sourdine/internal/audio"
)

// CallPIDs returns the processes of the call in progress: those reading the
// "Sourdine" microphone, plus the audio-producing processes of the same app
// (Chrome plays call audio from "Google Chrome Helper"). Sourdine's own PID
// is never included. Empty when no call. macOS 14+.
func CallPIDs() ([]int, error) {
	cs := C.CString(audio.MicUID)
	defer C.free(unsafe.Pointer(cs))
	var buf [512]C.mr2_proc
	n := int(C.mr2_list(cs, &buf[0], C.int(len(buf))))
	switch n {
	case -2:
		return nil, ErrNoMic
	case -1:
		return nil, errors.New("meetrec: cannot list the processes using audio")
	}
	procs := make([]procInfo, 0, n)
	for _, p := range buf[:n] {
		procs = append(procs, procInfo{
			PID: int(p.pid), Bundle: C.GoString(&p.bundle[0]),
			InMic: p.inMic != 0, RunsInput: p.runsIn != 0, RunsOut: p.runsOut != 0,
		})
	}
	return selectCallPIDs(procs, os.Getpid()), nil
}
