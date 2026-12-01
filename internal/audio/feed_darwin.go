package audio

/*
#cgo LDFLAGS: -framework CoreAudio -framework CoreFoundation
#cgo pkg-config: portaudio-2.0
#include <stdlib.h>
#include "feed.h"
*/
import "C"

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"unsafe"
)

// The Sourdine virtual microphone (docs/driver.md, THE CONTRACT).
const (
	// MicName is what meeting apps list: users pick it in Zoom / Meet.
	MicName = "Sourdine"
	// MicUID is the UID of the visible input device.
	MicUID = "io.sourdine.mic"
	// FeedName is the hidden output device the engine writes to.
	FeedName = "Sourdine Feed"
	// FeedUID is the UID of the hidden output device.
	FeedUID = "io.sourdine.feed"
	// DriverBundleName is the AudioServerPlugIn bundle.
	DriverBundleName = "Sourdine.driver"
)

// DriverInstallPath is where the driver lives once installed. A variable
// for tests.
var DriverInstallPath = "/Library/Audio/Plug-Ins/HAL/" + DriverBundleName

// ErrNoDriver means the hidden "Sourdine Feed" device was not found: the
// driver is not installed (or coreaudiod has not loaded it yet).
var ErrNoDriver = errors.New("audio: the Sourdine microphone is not installed")

// DriverStatus reports whether the Sourdine driver is usable (its hidden
// feed device exists in CoreAudio) and the installed bundle version
// (CFBundleShortVersionString, "" when the bundle is absent). The version
// can be known while installed is false: right after an install, until
// coreaudiod has restarted and loaded it.
func DriverStatus() (installed bool, version string) {
	return feedPresent(), DriverVersion(DriverInstallPath)
}

// feedPresent is replaced in tests.
var feedPresent = func() bool { return findUID(FeedUID) != 0 }

func findUID(uid string) C.AudioObjectID {
	cs := C.CString(uid)
	defer C.free(unsafe.Pointer(cs))
	return C.sw_find_uid(cs)
}

// DriverVersion returns CFBundleShortVersionString of the driver bundle at
// path (".../Sourdine.driver"), "" when unreadable.
func DriverVersion(bundlePath string) string {
	data, err := os.ReadFile(filepath.Join(bundlePath, "Contents", "Info.plist"))
	if err != nil {
		return ""
	}
	return plistVersion(data)
}

// plistVersion reads CFBundleShortVersionString from Info.plist bytes
// (XML or binary).
func plistVersion(data []byte) string {
	if len(data) == 0 {
		return ""
	}
	var buf [128]C.char
	if C.sw_plist_version(unsafe.Pointer(&data[0]), C.long(len(data)), &buf[0], C.int(len(buf))) == 0 {
		return ""
	}
	return strings.TrimSpace(C.GoString(&buf[0]))
}

// coreAudioVirtualNames returns the names of devices CoreAudio reports as
// virtual or aggregate (BlackHole, Sourdine, Teams, Zoom...), whatever
// their name. nil on error.
func coreAudioVirtualNames() map[string]bool { return cNameList(C.sw_virtual_device_names()) }

// coreAudioBluetoothNames returns the names of Bluetooth (classic or LE)
// devices. nil on error.
func coreAudioBluetoothNames() map[string]bool { return cNameList(C.sw_bluetooth_device_names()) }

// cNameList converts (and frees) a NUL-separated, double-NUL-terminated list.
func cNameList(p *C.char) map[string]bool {
	if p == nil {
		return nil
	}
	defer C.free(unsafe.Pointer(p))
	out := map[string]bool{}
	for s := p; *s != 0; {
		name := C.GoString(s)
		out[strings.TrimSpace(name)] = true
		s = (*C.char)(unsafe.Add(unsafe.Pointer(s), len(name)+1))
	}
	return out
}

// stream is one open device stream (PortAudio or raw CoreAudio).
type stream interface {
	start() error
	close() error
	latencyMs(input bool) float64
}

// feedDevice is the Sourdine Feed found in CoreAudio, ready to open.
// Replaced in tests by a fake that consumes the ring itself.
type feedDevice interface {
	rate() float64
	open(r *ring, frames int) (stream, error)
}

// findFeed locates the feed by UID and prepares its sample rate.
var findFeed = func(wantRate float64) (feedDevice, error) {
	dev := findUID(FeedUID)
	if dev == 0 {
		return nil, ErrNoDriver
	}
	if C.sw_out_channels(dev) <= 0 {
		return nil, fmt.Errorf("audio: %q has no output channels", FeedName)
	}
	if C.sw_out_is_float(dev) == 0 {
		return nil, fmt.Errorf("audio: %q does not use 32-bit float samples", FeedName)
	}
	var rate float64
	err := withTimeout(openTimeout, func() error {
		rate = float64(C.sw_prepare_rate(dev, C.double(wantRate), 500))
		return nil
	})
	if err != nil {
		return nil, err
	}
	if rate <= 0 {
		return nil, fmt.Errorf("audio: cannot read the sample rate of %q", FeedName)
	}
	return &caFeed{dev: dev, sr: rate}, nil
}

type caFeed struct {
	dev C.AudioObjectID
	sr  float64
}

func (f *caFeed) rate() float64 { return f.sr }

func (f *caFeed) open(r *ring, frames int) (stream, error) {
	s := &feedStream{ring: r}
	err := withTimeout(openTimeout, func() error {
		if st := C.sw_feed_open(f.dev, r.c, C.int(frames), &s.f); st != 0 {
			return fmt.Errorf("audio: open %q: OSStatus %d", FeedName, int(st))
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	s.latMs = float64(C.sw_out_latency_frames(f.dev)) / f.sr * 1000
	return s, nil
}

// feedStream is the raw CoreAudio IOProc on the feed. Its callback is C
// (sw_feed_render): it only copies from the ring.
type feedStream struct {
	f     *C.swfeed
	ring  *ring // kept alive while the IOProc may run
	latMs float64
}

func (s *feedStream) start() error {
	return withTimeout(openTimeout, func() error {
		if st := C.sw_feed_start(s.f); st != 0 {
			return fmt.Errorf("audio: start %q: OSStatus %d", FeedName, int(st))
		}
		return nil
	})
}

func (s *feedStream) close() error {
	return withTimeout(closeTimeout, func() error {
		if s.f == nil {
			return nil
		}
		if st := C.sw_feed_close(s.f); st != 0 {
			return fmt.Errorf("audio: close %q: OSStatus %d", FeedName, int(st))
		}
		s.f = nil
		return nil
	})
}

func (s *feedStream) latencyMs(bool) float64 { return s.latMs }

// renderFeed runs the feed IOProc body on a fake buffer list with one
// buffer per entry of chans (each with that many interleaved channels;
// 0 is treated as 1). Tests only.
func renderFeed(r *ring, chans []int, frames int) [][]float32 {
	f := C.sw_feed_fake(r.c)
	defer C.sw_feed_free_fake(f)
	total := 0
	cch := make([]C.int, len(chans))
	for i, c := range chans {
		cch[i] = C.int(c)
		total += frames * max(c, 1)
	}
	dst := make([]float32, total)
	C.sw_feed_render_test(f, C.int(len(chans)), &cch[0], C.int(frames), fptr(dst))
	out := make([][]float32, len(chans))
	off := 0
	for i, c := range chans {
		n := frames * max(c, 1)
		out[i] = dst[off : off+n]
		off += n
	}
	return out
}
