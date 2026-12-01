//go:build darwin

package meetrec

/*
#cgo LDFLAGS: -framework CoreAudio -framework CoreFoundation
#include <CoreAudio/CoreAudio.h>
#include <stdlib.h>

static OSStatus mr_null_ioproc(AudioObjectID dev, const AudioTimeStamp *now,
	const AudioBufferList *in, const AudioTimeStamp *inTime,
	AudioBufferList *out, const AudioTimeStamp *outTime, void *ctx) {
	return noErr;
}

static int mr_hold_start(AudioObjectID dev, AudioDeviceIOProcID *proc) {
	OSStatus st = AudioDeviceCreateIOProcID(dev, mr_null_ioproc, NULL, proc);
	if (st != noErr) return st;
	st = AudioDeviceStart(dev, *proc);
	if (st != noErr) { AudioDeviceDestroyIOProcID(dev, *proc); return st; }
	return 0;
}

static int mr_hold_stop(AudioObjectID dev, AudioDeviceIOProcID proc) {
	AudioDeviceStop(dev, proc);
	return AudioDeviceDestroyIOProcID(dev, proc);
}

static AudioObjectID mr_find_uid2(const char *uid) {
	CFStringRef s = CFStringCreateWithCString(NULL, uid, kCFStringEncodingUTF8);
	if (!s) return kAudioObjectUnknown;
	AudioObjectPropertyAddress a = { kAudioHardwarePropertyTranslateUIDToDevice, kAudioObjectPropertyScopeGlobal, kAudioObjectPropertyElementMain };
	AudioObjectID dev = kAudioObjectUnknown;
	UInt32 sz = sizeof dev;
	OSStatus st = AudioObjectGetPropertyData(kAudioObjectSystemObject, &a, sizeof s, &s, &sz, &dev);
	CFRelease(s);
	return st == noErr ? dev : kAudioObjectUnknown;
}
*/
import "C"

import (
	"fmt"
	"unsafe"
)

// holdDevice runs an IOProc that ignores its data on the device with this
// UID, like a meeting app opening the mic. Live tests only.
func holdDevice(uid string) (release func() error, err error) {
	cs := C.CString(uid)
	defer C.free(unsafe.Pointer(cs))
	dev := C.mr_find_uid2(cs)
	if dev == 0 {
		return nil, ErrNoMic
	}
	var proc C.AudioDeviceIOProcID
	if st := C.mr_hold_start(dev, &proc); st != 0 {
		return nil, fmt.Errorf("meetrec: start IO on %s: OSStatus %d", uid, int(st))
	}
	return func() error {
		if st := C.mr_hold_stop(dev, proc); st != 0 {
			return fmt.Errorf("meetrec: stop IO: OSStatus %d", int(st))
		}
		return nil
	}, nil
}
