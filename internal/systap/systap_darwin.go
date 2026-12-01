//go:build darwin

package systap

/*
#cgo CFLAGS: -fno-objc-arc -mmacosx-version-min=14.0 -Wno-unguarded-availability-new
#cgo LDFLAGS: -framework CoreAudio -framework Foundation -framework CoreFoundation
#include <stdlib.h>
#include "tap_darwin.h"
*/
import "C"

import (
	"errors"
	"fmt"
	"runtime"
	"strings"
	"sync"
	"time"
	"unsafe"
)

// Tap is an open process tap. Read is for one goroutine at a time; Close,
// Stats and Rate are safe from any goroutine.
type Tap struct {
	mu     sync.Mutex
	t      *C.sttap
	closed bool
	rate   float64
	readMu sync.Mutex
}

// leaked keeps taps whose teardown failed: a callback may still use them.
var (
	leakedMu sync.Mutex
	leaked   []*C.sttap
)

// CheckPermission reads the "System Audio Recording" state without ever
// showing a prompt.
func CheckPermission() Permission { return permission(C.st_permission()) }

// CheckMicrophonePermission reads the microphone permission the same way
// (no prompt). Used by live tests before opening an input device.
func CheckMicrophonePermission() Permission {
	cs := C.CString("kTCCServiceMicrophone")
	defer C.free(unsafe.Pointer(cs))
	return permission(C.st_preflight(cs))
}

func permission(v C.int) Permission {
	switch v {
	case 0:
		return PermissionGranted
	case 1:
		return PermissionDenied
	case 2:
		return PermissionNotDecided
	}
	return PermissionUnknown
}

// RequestPermission shows the macOS prompt when the user has not decided
// yet and waits (up to timeout) for the answer. true = granted.
func RequestPermission(timeout time.Duration) bool {
	return C.st_request_permission(C.int(timeout.Milliseconds())) != 0
}

// Open creates the tap and its private aggregate device. Audio flows after
// Start. A denied permission is reported as ErrPermission before anything
// is created (no prompt is shown then).
func Open(o Options) (*Tap, error) {
	if CheckPermission() == PermissionDenied {
		return nil, ErrPermission
	}
	if o.RingSeconds <= 0 {
		o.RingSeconds = 4
	}
	capSamples := int(o.RingSeconds * 96000) // rates up to 96 kHz
	var t *C.sttap
	var errBuf [256]C.char
	mute := 0
	pids := o.PIDs
	if o.PID > 0 {
		pids = append([]int{o.PID}, pids...)
	}
	if o.Mute && len(pids) > 0 {
		mute = 1
	}
	cp := make([]C.pid_t, len(pids)+1) // +1: never an empty slice
	for i, p := range pids {
		cp[i] = C.pid_t(p)
	}
	var st C.int
	err := withTimeout(5*time.Second, func() {
		st = C.st_tap_open(&cp[0], C.int(len(pids)), C.int(mute), C.int(capSamples), &t, &errBuf[0], C.int(len(errBuf)))
	})
	if err != nil {
		return nil, err
	}
	if st != 0 {
		step := C.GoString(&errBuf[0])
		switch {
		case strings.Contains(step, "14.2"):
			return nil, ErrUnsupported
		case strings.Contains(step, "no Core Audio object"):
			return nil, ErrNoProcess
		}
		if CheckPermission() == PermissionDenied {
			return nil, ErrPermission
		}
		return nil, statusErr(step, int(st))
	}
	tp := &Tap{t: t, rate: float64(t.rate)}
	if tp.rate <= 0 {
		_ = tp.Close()
		return nil, errors.New("systap: cannot read the tap sample rate")
	}
	runtime.SetFinalizer(tp, func(tp *Tap) { _ = tp.Close() })
	return tp, nil
}

// Start starts the IOProc.
func (tp *Tap) Start() error {
	tp.mu.Lock()
	defer tp.mu.Unlock()
	if tp.closed {
		return ErrClosed
	}
	var st C.int
	if err := withTimeout(5*time.Second, func() { st = C.st_tap_start(tp.t) }); err != nil {
		return err
	}
	if st != 0 {
		if CheckPermission() == PermissionDenied {
			return ErrPermission
		}
		return statusErr("AudioDeviceStart", int(st))
	}
	return nil
}

// Rate is the tap's sample rate (usually 48000), samples are mono.
func (tp *Tap) Rate() float64 { return tp.rate }

// Channels is the number of channels the tap delivers before the mono mix.
func (tp *Tap) Channels() int {
	tp.mu.Lock()
	defer tp.mu.Unlock()
	if tp.closed {
		return 0
	}
	return int(tp.t.channels)
}

// Read copies up to len(p) captured mono samples into p and returns how
// many. It never blocks; 0 means nothing new yet.
func (tp *Tap) Read(p []float32) int {
	if len(p) == 0 {
		return 0
	}
	tp.readMu.Lock()
	defer tp.readMu.Unlock()
	tp.mu.Lock()
	t, closed := tp.t, tp.closed
	tp.mu.Unlock()
	if closed {
		return 0
	}
	return int(C.st_ring_read(t, (*C.float)(unsafe.Pointer(&p[0])), C.int(len(p))))
}

// Stats returns the counters (zero after Close).
func (tp *Tap) Stats() Stats {
	tp.mu.Lock()
	defer tp.mu.Unlock()
	if tp.closed {
		return Stats{}
	}
	return Stats{
		Callbacks: uint64(C.st_load(&tp.t.callbacks)),
		Frames:    uint64(C.st_load(&tp.t.frames)),
		Dropped:   uint64(C.st_load(&tp.t.dropped)),
	}
}

// Dropped is the number of samples lost to a full ring.
func (tp *Tap) Dropped() uint64 { return tp.Stats().Dropped }

// Close stops the IOProc and destroys the IOProc, the aggregate device and
// the tap. Safe to call more than once.
func (tp *Tap) Close() error {
	tp.readMu.Lock() // no Read in flight
	defer tp.readMu.Unlock()
	tp.mu.Lock()
	defer tp.mu.Unlock()
	if tp.closed {
		return nil
	}
	tp.closed = true
	runtime.SetFinalizer(tp, nil)
	t := tp.t
	var st C.int
	err := withTimeout(3*time.Second, func() { st = C.st_tap_close(t) })
	if err != nil || st != 0 {
		leakedMu.Lock()
		leaked = append(leaked, t)
		leakedMu.Unlock()
	}
	if err != nil {
		return err
	}
	if st != 0 {
		return statusErr("teardown", int(st))
	}
	return nil
}

// ProcessKnown reports whether pid has a Core Audio process object
// (it has started using audio).
func ProcessKnown(pid int) bool { return C.st_process_object(C.pid_t(pid)) != 0 }

// withTimeout runs fn but stops waiting after d (Core Audio calls cannot be
// cancelled; fn keeps running in the background).
func withTimeout(d time.Duration, fn func()) error {
	done := make(chan struct{})
	go func() { fn(); close(done) }()
	select {
	case <-done:
		return nil
	case <-time.After(d):
		return fmt.Errorf("systap: Core Audio call timed out after %v", d)
	}
}

// fake taps for unit tests (no device).

type fakeTap struct{ t *C.sttap }

func newFake(capSamples, channels int) *fakeTap {
	return &fakeTap{C.st_fake(C.int(capSamples), C.int(channels))}
}

func (f *fakeTap) free() { C.st_fake_free(f.t) }

func (f *fakeTap) feed(nbuf, chPerBuf, frames int, interleaved []float32) {
	C.st_fake_feed(f.t, C.int(nbuf), C.int(chPerBuf), C.int(frames), (*C.float)(unsafe.Pointer(&interleaved[0])))
}

func (f *fakeTap) read(p []float32) int {
	return int(C.st_ring_read(f.t, (*C.float)(unsafe.Pointer(&p[0])), C.int(len(p))))
}

func (f *fakeTap) dropped() uint64 { return uint64(C.st_load(&f.t.dropped)) }
