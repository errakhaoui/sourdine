//go:build darwin

package meetrec

/*
#cgo LDFLAGS: -framework CoreAudio -framework CoreFoundation
#include <CoreAudio/CoreAudio.h>
#include <libproc.h>
#include <stdlib.h>
#include <string.h>
#include <unistd.h>

static AudioObjectPropertyAddress mr_addr(AudioObjectPropertySelector s, AudioObjectPropertyScope sc) {
	AudioObjectPropertyAddress a = { s, sc, kAudioObjectPropertyElementMain };
	return a;
}

static AudioObjectID mr_find_uid(const char *uid) {
	CFStringRef s = CFStringCreateWithCString(NULL, uid, kCFStringEncodingUTF8);
	if (!s) return kAudioObjectUnknown;
	AudioObjectPropertyAddress a = mr_addr(kAudioHardwarePropertyTranslateUIDToDevice, kAudioObjectPropertyScopeGlobal);
	AudioObjectID dev = kAudioObjectUnknown;
	UInt32 sz = sizeof dev;
	OSStatus st = AudioObjectGetPropertyData(kAudioObjectSystemObject, &a, sizeof s, &s, &sz, &dev);
	CFRelease(s);
	return st == noErr ? dev : kAudioObjectUnknown;
}

// 1 running somewhere, 0 not, -1 device not found, other < 0: OSStatus error.
static int mr_running_somewhere(const char *uid, AudioObjectID *outDev) {
	AudioObjectID dev = mr_find_uid(uid);
	*outDev = dev;
	if (dev == kAudioObjectUnknown) return -1;
	UInt32 v = 0, sz = sizeof v;
	AudioObjectPropertyAddress a = mr_addr(kAudioDevicePropertyDeviceIsRunningSomewhere, kAudioObjectPropertyScopeGlobal);
	OSStatus st = AudioObjectGetPropertyData(dev, &a, 0, NULL, &sz, &v);
	if (st != noErr) return st < 0 ? (int)st : -2;
	return v ? 1 : 0;
}

static UInt32 mr_u32(AudioObjectID obj, AudioObjectPropertySelector s) {
	UInt32 v = 0, sz = sizeof v;
	AudioObjectPropertyAddress a = mr_addr(s, kAudioObjectPropertyScopeGlobal);
	if (AudioObjectGetPropertyData(obj, &a, 0, NULL, &sz, &v) != noErr) return 0;
	return v;
}

// Fills pids (cap n) with the processes (other than this one) running
// input IO on dev; *self = 1 if this process does. Returns the count, or
// -1 on error. macOS 14+.
static int mr_input_pids(AudioObjectID dev, pid_t *pids, int n, int *selfUses) {
	*selfUses = 0;
	AudioObjectPropertyAddress a = mr_addr(kAudioHardwarePropertyProcessObjectList, kAudioObjectPropertyScopeGlobal);
	UInt32 sz = 0;
	if (AudioObjectGetPropertyDataSize(kAudioObjectSystemObject, &a, 0, NULL, &sz) != noErr) return -1;
	int count = sz / sizeof(AudioObjectID);
	if (count <= 0) return 0;
	AudioObjectID *objs = malloc(sz);
	if (!objs) return -1;
	if (AudioObjectGetPropertyData(kAudioObjectSystemObject, &a, 0, NULL, &sz, objs) != noErr) { free(objs); return -1; }
	count = sz / sizeof(AudioObjectID);
	int found = 0;
	pid_t self = getpid();
	for (int i = 0; i < count && found < n; i++) {
		if (!mr_u32(objs[i], kAudioProcessPropertyIsRunningInput)) continue;
		pid_t pid = -1;
		UInt32 psz = sizeof pid;
		AudioObjectPropertyAddress pa = mr_addr(kAudioProcessPropertyPID, kAudioObjectPropertyScopeGlobal);
		if (AudioObjectGetPropertyData(objs[i], &pa, 0, NULL, &psz, &pid) != noErr || pid <= 0) continue;
		AudioObjectPropertyAddress da = mr_addr(kAudioProcessPropertyDevices, kAudioObjectPropertyScopeInput);
		UInt32 dsz = 0;
		if (AudioObjectGetPropertyDataSize(objs[i], &da, 0, NULL, &dsz) != noErr || dsz == 0) continue;
		AudioObjectID *devs = malloc(dsz);
		if (!devs) continue;
		int uses = 0;
		if (AudioObjectGetPropertyData(objs[i], &da, 0, NULL, &dsz, devs) == noErr) {
			for (UInt32 k = 0; k < dsz / sizeof(AudioObjectID); k++) if (devs[k] == dev) uses = 1;
		}
		free(devs);
		if (uses && pid == self) *selfUses = 1;
		else if (uses) pids[found++] = pid;
	}
	free(objs);
	return found;
}

// Bundle ID of a process object for pid into out ("" if none).
static void mr_bundle_id(pid_t pid, char *out, int cap) {
	out[0] = 0;
	AudioObjectPropertyAddress a = mr_addr(kAudioHardwarePropertyTranslatePIDToProcessObject, kAudioObjectPropertyScopeGlobal);
	AudioObjectID obj = kAudioObjectUnknown;
	UInt32 sz = sizeof obj;
	if (AudioObjectGetPropertyData(kAudioObjectSystemObject, &a, sizeof pid, &pid, &sz, &obj) != noErr || !obj) return;
	CFStringRef s = NULL;
	sz = sizeof s;
	AudioObjectPropertyAddress ba = mr_addr(kAudioProcessPropertyBundleID, kAudioObjectPropertyScopeGlobal);
	if (AudioObjectGetPropertyData(obj, &ba, 0, NULL, &sz, &s) != noErr || !s) return;
	CFStringGetCString(s, out, cap, kCFStringEncodingUTF8);
	CFRelease(s);
}

static int mr_pid_path(pid_t pid, char *out, int cap) {
	return proc_pidpath(pid, out, (uint32_t)cap);
}
*/
import "C"

import (
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"unsafe"

	"sourdine/internal/audio"
)

// ErrNoMic means the "Sourdine" microphone is not installed (driver missing).
var ErrNoMic = errors.New("meetrec: the Sourdine microphone is not installed")

// CallActive reports whether another app is using the "Sourdine"
// microphone right now (kAudioDevicePropertyDeviceIsRunningSomewhere on
// UID io.sourdine.mic): a call is in progress. When only Sourdine itself
// reads its mic (e.g. a mic test), it is false. Cheap: poll it every second
// or so. See docs/capture.md for its limits.
func CallActive() (bool, error) {
	cs := C.CString(audio.MicUID)
	defer C.free(unsafe.Pointer(cs))
	var dev C.AudioObjectID
	switch v := C.mr_running_somewhere(cs, &dev); {
	case v == 1:
		var pids [32]C.pid_t
		var self C.int
		n := C.mr_input_pids(dev, &pids[0], C.int(len(pids)), &self)
		if n == 0 && self != 0 {
			return false, nil // only us
		}
		return true, nil
	case v == 0:
		return false, nil
	case v == -1:
		return false, ErrNoMic
	default:
		return false, fmt.Errorf("meetrec: read the Sourdine mic state: OSStatus %d", int(v))
	}
}

// CallApps returns the names of the apps reading the "Sourdine" microphone
// (e.g. "Google Chrome", "zoom.us"), Sourdine itself excluded. Empty when
// unknown (macOS 14+ only).
func CallApps() ([]string, error) {
	cs := C.CString(audio.MicUID)
	defer C.free(unsafe.Pointer(cs))
	var dev C.AudioObjectID
	if C.mr_running_somewhere(cs, &dev) == -1 {
		return nil, ErrNoMic
	}
	var pids [32]C.pid_t
	var self C.int
	n := int(C.mr_input_pids(dev, &pids[0], C.int(len(pids)), &self))
	if n < 0 {
		return nil, errors.New("meetrec: cannot list the processes using audio")
	}
	var names []string
	seen := map[string]bool{}
	for _, pid := range pids[:n] {
		var path [4096]C.char
		var bid [256]C.char
		p := ""
		if C.mr_pid_path(pid, &path[0], C.int(len(path))) > 0 {
			p = C.GoString(&path[0])
		}
		C.mr_bundle_id(pid, &bid[0], C.int(len(bid)))
		name := appName(p, C.GoString(&bid[0]))
		if name != "" && !seen[name] {
			seen[name] = true
			names = append(names, name)
		}
	}
	return names, nil
}

// CallApp is the first of CallApps, "" if unknown.
func CallApp() string {
	names, _ := CallApps()
	if len(names) == 0 {
		return ""
	}
	return names[0]
}

// appName turns an executable path and bundle ID into a user-facing app
// name: the outermost "X.app" of the path ("Google Chrome" for a Chrome
// helper), else a known bundle ID, else the bundle ID, else the file name.
func appName(path, bundleID string) string {
	for _, part := range strings.Split(path, "/") {
		if strings.HasSuffix(part, ".app") && len(part) > 4 {
			return strings.TrimSuffix(part, ".app")
		}
	}
	switch {
	case strings.HasPrefix(bundleID, "com.apple.WebKit"):
		return "Safari"
	case bundleID != "":
		return bundleID
	case path != "":
		return filepath.Base(path)
	}
	return ""
}

// CallActive is the package function, for convenience on a Recorder.
func (r *Recorder) CallActive() (bool, error) { return CallActive() }

// CallApp is the package function, for convenience on a Recorder.
func (r *Recorder) CallApp() string { return CallApp() }
