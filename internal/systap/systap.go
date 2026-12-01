// Package systap captures the sound other apps play (the people you talk
// to in Meet, Zoom, Teams...) with a Core Audio process tap (macOS 14.2+).
//
//	every app's output ──► process tap (mono mixdown, Sourdine excluded)
//	   ──► private aggregate device ──► C IOProc ──► lock-free ring ──► Read
//
// The IOProc is C and only copies samples into the ring; the caller reads
// them from a Go goroutine (Read) at the tap's own sample rate (Rate).
// Recording system audio needs the "System Audio Recording" permission
// (Info.plist key NSAudioCaptureUsageDescription). See docs/capture.md.
package systap

import (
	"errors"
	"fmt"
)

// Errors. Test with errors.Is.
var (
	// ErrPermission: the user refused "System Audio Recording" for this app
	// (System Settings > Privacy & Security > Screen & System Audio Recording).
	ErrPermission = errors.New("systap: system audio recording is not allowed (System Settings > Privacy & Security > Screen & System Audio Recording)")
	// ErrUnsupported: macOS older than 14.2, or not macOS.
	ErrUnsupported = errors.New("systap: system audio capture needs macOS 14.2 or later")
	// ErrNoProcess: Options.PID has no Core Audio process object (it has
	// not started playing audio yet).
	ErrNoProcess = errors.New("systap: that process is not using Core Audio yet")
	// ErrClosed is returned by Start after Close.
	ErrClosed = errors.New("systap: tap is closed")
)

// Permission is the state of macOS "System Audio Recording" for this app.
type Permission int

const (
	PermissionUnknown    Permission = iota // could not be read
	PermissionGranted                      // allowed
	PermissionDenied                       // refused by the user
	PermissionNotDecided                   // macOS will ask on the first capture
)

func (p Permission) String() string {
	switch p {
	case PermissionGranted:
		return "granted"
	case PermissionDenied:
		return "denied"
	case PermissionNotDecided:
		return "not decided"
	}
	return "unknown"
}

// Options select what to tap. The zero value is what the call recorder
// wants: every app's output except Sourdine itself, mixed down to mono.
type Options struct {
	// PID, when > 0, taps only this process (tests).
	PID int
	// PIDs taps several processes at once (mixed to mono); with PID too,
	// both are tapped.
	PIDs []int
	// Mute silences those processes on the speakers while it is tapped, so a
	// test can capture a sound without anyone hearing it. Only with PID or PIDs.
	Mute bool
	// RingSeconds is the buffer between the IOProc and Read (default 4 s).
	RingSeconds float64
}

// Stats are counters since Open.
type Stats struct {
	Callbacks uint64 // IOProc calls (0 after a while: the tap is not running)
	Frames    uint64 // frames received
	Dropped   uint64 // samples lost because Read was not called often enough
}

func statusErr(step string, st int) error {
	if st == -1 {
		return fmt.Errorf("systap: %s", step)
	}
	return fmt.Errorf("systap: %s failed: %s", step, osStatus(st))
}

// osStatus renders an OSStatus as its four-character code when printable.
func osStatus(st int) string {
	u := uint32(int32(st))
	b := []byte{byte(u >> 24), byte(u >> 16), byte(u >> 8), byte(u)}
	for _, c := range b {
		if c < 32 || c > 126 {
			return fmt.Sprintf("OSStatus %d", st)
		}
	}
	return fmt.Sprintf("OSStatus %d ('%s')", st, b)
}
