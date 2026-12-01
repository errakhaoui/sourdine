package audio

/*
#cgo LDFLAGS: -framework CoreAudio -framework CoreFoundation
#include <CoreAudio/CoreAudio.h>
#include <string.h>
#include <stdlib.h>

// Returns 1 if a device whose name equals `name` is running in any process,
// 0 if not, -1 if not found, -2 on CoreAudio error.
static int sw_device_running_somewhere(const char *name) {
	AudioObjectPropertyAddress addr = {
		kAudioHardwarePropertyDevices,
		kAudioObjectPropertyScopeGlobal,
		kAudioObjectPropertyElementMain
	};
	UInt32 size = 0;
	if (AudioObjectGetPropertyDataSize(kAudioObjectSystemObject, &addr, 0, NULL, &size) != noErr) return -2;
	int n = size / sizeof(AudioObjectID);
	if (n <= 0 || n > 512) return -1;
	AudioObjectID ids[512];
	if (AudioObjectGetPropertyData(kAudioObjectSystemObject, &addr, 0, NULL, &size, ids) != noErr) return -2;
	for (int i = 0; i < n; i++) {
		CFStringRef cf = NULL;
		UInt32 sz = sizeof(cf);
		AudioObjectPropertyAddress na = {
			kAudioObjectPropertyName,
			kAudioObjectPropertyScopeGlobal,
			kAudioObjectPropertyElementMain
		};
		if (AudioObjectGetPropertyData(ids[i], &na, 0, NULL, &sz, &cf) != noErr || cf == NULL) continue;
		char buf[256];
		Boolean ok = CFStringGetCString(cf, buf, sizeof(buf), kCFStringEncodingUTF8);
		CFRelease(cf);
		if (!ok || strcmp(buf, name) != 0) continue;
		UInt32 running = 0;
		sz = sizeof(running);
		AudioObjectPropertyAddress ra = {
			kAudioDevicePropertyDeviceIsRunningSomewhere,
			kAudioObjectPropertyScopeGlobal,
			kAudioObjectPropertyElementMain
		};
		if (AudioObjectGetPropertyData(ids[i], &ra, 0, NULL, &sz, &running) != noErr) return -2;
		return running ? 1 : 0;
	}
	return -1;
}

// Current output format of the device named `name`: nominal sample rate and
// number of output channels (sum over its output streams). 0 ok, -1 not
// found, -2 CoreAudio error.
// sw_same_name compares device names ignoring leading/trailing spaces
// (CoreAudio names can end with a space that PortAudio trims).
static int sw_same_name(const char *a, const char *b) {
	while (*a == ' ') a++;
	while (*b == ' ') b++;
	size_t la = strlen(a), lb = strlen(b);
	while (la > 0 && a[la-1] == ' ') la--;
	while (lb > 0 && b[lb-1] == ' ') lb--;
	return la == lb && strncmp(a, b, la) == 0;
}

static int sw_device_output_format(const char *name, double *rate, int *nch) {
	AudioObjectPropertyAddress addr = {
		kAudioHardwarePropertyDevices,
		kAudioObjectPropertyScopeGlobal,
		kAudioObjectPropertyElementMain
	};
	UInt32 size = 0;
	if (AudioObjectGetPropertyDataSize(kAudioObjectSystemObject, &addr, 0, NULL, &size) != noErr) return -2;
	int n = size / sizeof(AudioObjectID);
	if (n <= 0 || n > 512) return -1;
	AudioObjectID ids[512];
	if (AudioObjectGetPropertyData(kAudioObjectSystemObject, &addr, 0, NULL, &size, ids) != noErr) return -2;
	for (int i = 0; i < n; i++) {
		CFStringRef cf = NULL;
		UInt32 sz = sizeof(cf);
		AudioObjectPropertyAddress na = {
			kAudioObjectPropertyName,
			kAudioObjectPropertyScopeGlobal,
			kAudioObjectPropertyElementMain
		};
		if (AudioObjectGetPropertyData(ids[i], &na, 0, NULL, &sz, &cf) != noErr || cf == NULL) continue;
		char buf[256];
		Boolean ok = CFStringGetCString(cf, buf, sizeof(buf), kCFStringEncodingUTF8);
		CFRelease(cf);
		if (!ok || !sw_same_name(buf, name)) continue;
		Float64 nr = 0;
		sz = sizeof(nr);
		AudioObjectPropertyAddress ra = {
			kAudioDevicePropertyNominalSampleRate,
			kAudioDevicePropertyScopeOutput,
			kAudioObjectPropertyElementMain
		};
		if (AudioObjectGetPropertyData(ids[i], &ra, 0, NULL, &sz, &nr) != noErr) return -2;
		AudioObjectPropertyAddress ca = {
			kAudioDevicePropertyStreamConfiguration,
			kAudioDevicePropertyScopeOutput,
			kAudioObjectPropertyElementMain
		};
		UInt32 csz = 0;
		// Bluetooth headsets show up as two devices with the same name
		// (mic and output): skip the one without output streams.
		if (AudioObjectGetPropertyDataSize(ids[i], &ca, 0, NULL, &csz) != noErr || csz == 0) continue;
		AudioBufferList *bl = (AudioBufferList *)malloc(csz);
		if (!bl) return -2;
		if (AudioObjectGetPropertyData(ids[i], &ca, 0, NULL, &csz, bl) != noErr) { free(bl); return -2; }
		int ch = 0;
		for (UInt32 b = 0; b < bl->mNumberBuffers; b++) ch += (int)bl->mBuffers[b].mNumberChannels;
		free(bl);
		if (ch == 0) continue;
		*rate = nr;
		*nch = ch;
		return 0;
	}
	return -1;
}
*/
import "C"

import (
	"fmt"
	"unsafe"
)

// DeviceInUse reports whether any process (including this one) currently
// runs audio IO on the named device. Before Start, true for the virtual
// output means another app (e.g. Zoom) is reading it as its microphone,
// or another program is also feeding it. Read-only: changes nothing.
func DeviceInUse(name string) (bool, error) {
	cs := C.CString(name)
	defer C.free(unsafe.Pointer(cs))
	switch r := C.sw_device_running_somewhere(cs); r {
	case 1:
		return true, nil
	case 0:
		return false, nil
	case -1:
		return false, fmt.Errorf("audio: device %q not found", name)
	default:
		return false, fmt.Errorf("audio: CoreAudio query failed for %q", name)
	}
}

// OutputFormat is the CURRENT nominal sample rate and output channel count
// of the named device (a Bluetooth headset in call mode reports 16000 Hz and
// 1 channel). Read-only: it never changes the device.
func OutputFormat(name string) (rate float64, channels int, err error) {
	cs := C.CString(name)
	defer C.free(unsafe.Pointer(cs))
	var r C.double
	var n C.int
	switch c := C.sw_device_output_format(cs, &r, &n); c {
	case 0:
		return float64(r), int(n), nil
	case -1:
		return 0, 0, fmt.Errorf("audio: device %q not found", name)
	default:
		return 0, 0, fmt.Errorf("audio: CoreAudio format query failed for %q", name)
	}
}
