// Package meetrec records a call as two aligned 16 kHz mono WAV files
// (docs/meetings.md, docs/capture.md):
//
//	mic.wav     your voice: the denoised audio the engine sends to the
//	            "Sourdine" mic (an audio.Sink on the engine)
//	system.wav  the others: what the other apps play (internal/systap)
//
// Both files start at the instant Start was called; a source that starts
// late (or pauses) is padded with silence, so sample N is the same instant
// in both files. Headers are kept valid while recording (crash-safe).
package meetrec

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"time"

	"sourdine/internal/audio"
	"sourdine/internal/meeting"
	"sourdine/internal/systap"
)

// Errors returned by Start and Stop. Test with errors.Is.
var (
	ErrRecording    = errors.New("meetrec: already recording")
	ErrNotRecording = errors.New("meetrec: not recording")
)

// MicSource is where the mic track comes from: *audio.Engine.
type MicSource interface {
	SetSink(s audio.Sink)
}

// SystemSource is where the system track comes from: *systap.Tap.
type SystemSource interface {
	Start() error
	Rate() float64
	Read(p []float32) int
	Dropped() uint64
	Close() error
}

// Recorder records calls. Its methods are safe for concurrent use.
type Recorder struct {
	mic MicSource

	// SystemOptions configures the system-audio tap (zero value: every
	// app except Sourdine). Set before Start; tests tap one muted process.
	SystemOptions systap.Options
	// OpenSystem replaces the system-audio source (tests). nil = systap.
	OpenSystem func() (SystemSource, error)
	// Tick is how often the files are written (default 20 ms).
	Tick time.Duration

	mu   sync.Mutex
	sess *session
}

type session struct {
	dir  string
	t0   time.Time
	ring *micRing
	mic  *track
	sys  *track
	stop chan struct{}
	wg   sync.WaitGroup

	sysMu      sync.Mutex
	sysErr     error // why system audio is not recorded (nil = OK so far)
	sysOK      bool  // the tap started
	sysDropped uint64
}

// New returns a recorder taking the mic track from engine (nil: the mic
// track is silence).
func New(engine MicSource) *Recorder { return &Recorder{mic: engine} }

// Start creates dir and its mic.wav and system.wav, and starts recording.
// It returns quickly: the system-audio tap is opened in the background
// (see SystemErr). Only file errors make it fail.
func (r *Recorder) Start(dir string) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.sess != nil {
		return ErrRecording
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return fmt.Errorf("meetrec: %w", err)
	}
	mw, err := createWAV(filepath.Join(dir, meeting.MicFile), outRate)
	if err != nil {
		return fmt.Errorf("meetrec: %w", err)
	}
	sw, err := createWAV(filepath.Join(dir, meeting.SystemFile), outRate)
	if err != nil {
		mw.Close()
		return fmt.Errorf("meetrec: %w", err)
	}
	tick := r.Tick
	if tick <= 0 {
		tick = 20 * time.Millisecond
	}
	s := &session{
		dir:  dir,
		t0:   time.Now(),
		ring: newMicRing(1 << 18), // 5.4 s at 48 kHz
		mic:  newTrack(mw),
		sys:  newTrack(sw),
		stop: make(chan struct{}),
	}
	if r.mic != nil {
		r.mic.SetSink(s.ring)
	}
	open := r.OpenSystem
	if open == nil {
		opts := r.SystemOptions
		open = func() (SystemSource, error) {
			t, err := systap.Open(opts)
			if err != nil {
				return nil, err
			}
			return t, nil
		}
	}
	s.wg.Add(2)
	go s.runMic(tick)
	go s.runSystem(open, tick)
	r.sess = s
	return nil
}

func (s *session) runMic(tick time.Duration) {
	defer s.wg.Done()
	t := time.NewTicker(tick)
	defer t.Stop()
	for {
		final := false
		select {
		case <-s.stop:
			final = true
		case <-t.C:
		}
		s.mic.pump(s.ring.Read, s.ring.Rate(), time.Since(s.t0))
		if final {
			return
		}
	}
}

func (s *session) runSystem(open func() (SystemSource, error), tick time.Duration) {
	defer s.wg.Done()
	src, err := open()
	if err == nil {
		if err = src.Start(); err != nil {
			_ = src.Close()
		}
	}
	s.sysMu.Lock()
	s.sysErr, s.sysOK = err, err == nil
	s.sysMu.Unlock()
	if err != nil {
		<-s.stop
		return
	}
	t := time.NewTicker(tick)
	defer t.Stop()
	for {
		final := false
		select {
		case <-s.stop:
			final = true
		case <-t.C:
		}
		s.sys.pump(src.Read, src.Rate(), time.Since(s.t0))
		if final {
			s.sysMu.Lock()
			s.sysDropped = src.Dropped()
			if err := src.Close(); err != nil && s.sysErr == nil {
				s.sysErr = err
			}
			s.sysMu.Unlock()
			return
		}
	}
}

// Recording reports whether a recording is in progress.
func (r *Recorder) Recording() bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.sess != nil
}

// StartedAt is when the current recording started (zero when idle).
// Use it as meeting.Meeting.StartedAt: both WAVs start at this instant.
func (r *Recorder) StartedAt() time.Time {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.sess == nil {
		return time.Time{}
	}
	return r.sess.t0
}

// SystemErr is why the system track is not being recorded (e.g.
// systap.ErrPermission), nil while all is well or when idle.
func (r *Recorder) SystemErr() error {
	r.mu.Lock()
	s := r.sess
	r.mu.Unlock()
	if s == nil {
		return nil
	}
	s.sysMu.Lock()
	defer s.sysMu.Unlock()
	return s.sysErr
}

// Stop ends the recording: both files are padded to the same length and
// their headers finalized. The error reports file problems only; a missing
// system track is reported in the stats (SystemOK false, SystemError).
func (r *Recorder) Stop() (meeting.RecordStats, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	s := r.sess
	if s == nil {
		return meeting.RecordStats{}, ErrNotRecording
	}
	r.sess = nil
	if r.mic != nil {
		r.mic.SetSink(nil)
	}
	close(s.stop)
	s.wg.Wait()

	end := int64(time.Since(s.t0).Seconds() * outRate)
	n := max(end, s.mic.w.Samples(), s.sys.w.Samples())
	s.mic.padTo(n)
	s.sys.padTo(n)
	errs := []error{s.mic.err, s.sys.err}
	errs = append(errs, s.mic.w.Close(), s.sys.w.Close())

	s.sysMu.Lock()
	st := meeting.RecordStats{
		MicSeconds:    float64(s.mic.captured) / outRate,
		SystemSeconds: float64(s.sys.captured) / outRate,
		SystemOK:      s.sysOK && s.sysErr == nil,
		Dropped:       s.ring.Dropped() + s.sysDropped,
	}
	if s.sysErr != nil {
		st.SystemError = s.sysErr.Error()
	}
	s.sysMu.Unlock()
	if err := errors.Join(errs...); err != nil {
		return st, fmt.Errorf("meetrec: %w", err)
	}
	return st, nil
}
