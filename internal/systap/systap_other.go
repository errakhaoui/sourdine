//go:build !darwin

package systap

import "time"

// Tap is unavailable outside macOS.
type Tap struct{}

func CheckPermission() Permission           { return PermissionUnknown }
func CheckMicrophonePermission() Permission { return PermissionUnknown }
func RequestPermission(time.Duration) bool  { return false }
func Open(Options) (*Tap, error)            { return nil, ErrUnsupported }
func (*Tap) Start() error                   { return ErrUnsupported }
func (*Tap) Rate() float64                  { return 0 }
func (*Tap) Channels() int                  { return 0 }
func (*Tap) Read([]float32) int             { return 0 }
func (*Tap) Stats() Stats                   { return Stats{} }
func (*Tap) Dropped() uint64                { return 0 }
func (*Tap) Close() error                   { return nil }
func ProcessKnown(int) bool                 { return false }
