package app

// playback.go: listening to a recorded meeting (internal/playback). The
// controller only finds the meeting's directory and opens a Player; the
// UI drives it (play, pause, seek, speed).

import (
	"errors"
	"time"
)

// Player plays the audio of one meeting (both tracks mixed). Methods are
// called from the UI goroutine and must return quickly.
type Player interface {
	Play() error
	Pause()
	Seek(time.Duration)
	Position() time.Duration
	Duration() time.Duration
	Playing() bool
	// SetSpeed sets the playback rate (1 = normal). Players that cannot
	// change it ignore it.
	SetSpeed(float64)
	// OnEnd is called (any goroutine) when playback reaches the end.
	OnEnd(func())
	Close() error
}

// PlayerOpener opens the audio files of the meeting directory dir.
type PlayerOpener func(dir string) (Player, error)

// ErrNoPlayback: this build cannot play meetings, or the audio of the
// meeting was deleted.
var ErrNoPlayback = errors.New("playback is not available")

// CanPlay reports whether meetings can be played in this build.
func (c *Controller) CanPlay() bool {
	return c.opts.Player != nil && c.meet != nil
}

// OpenPlayer opens the audio of meeting id. It fails with ErrNoPlayback
// when the build has no player or the audio was deleted (AudioKept=false).
func (c *Controller) OpenPlayer(id string) (Player, error) {
	if !c.CanPlay() {
		return nil, ErrNoPlayback
	}
	m, err := c.meet.o.Store.Load(id)
	if err != nil {
		return nil, err
	}
	if !m.AudioKept {
		return nil, ErrNoPlayback
	}
	return c.opts.Player(c.meet.o.Store.Dir(id))
}
