// Package playback plays a recorded meeting (mic.wav + system.wav of a
// meeting directory) to the system default output device.
//
// The two tracks are mixed (sum with a soft limiter) once at Open into a
// 16 kHz mono int16 buffer (115 MB per hour), then resampled to the output
// device rate while playing. Speeds other than 1.0 use WSOLA time-stretching
// (pitch preserving); SetSpeed accepts 0.5..2.0. The output device is
// abstracted by the sink interface so tests run without audio hardware.
package playback

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"sourdine/internal/meeting"
)

// ErrNoAudio is returned by Open when the meeting's audio was deleted.
var ErrNoAudio = errors.New("playback: this meeting's audio is no longer kept")

const srcRate = meeting.SampleRate

// sink is the output device: it pulls mono float32 at Rate() Hz via fill.
type sink interface {
	Rate() int
	Start(fill func(out []float32)) error
	Stop() error
	Close() error
}

// Player plays one meeting. Safe for concurrent use.
type Player struct {
	mu      sync.Mutex
	src     []int16
	out     sink
	rate    int
	playing bool
	speed   float64
	onEnd   func()
	ended   bool

	genIn float64   // input position (src samples) at the end of pend
	pend  []float32 // generated 16 kHz audio not yet resampled
	cur   float64   // read cursor into pend (fractional)
	ws    *wsola
}

// Open loads the meeting in dir for playback to the default output device.
func Open(dir string) (*Player, error) {
	src, err := loadMix(dir)
	if err != nil {
		return nil, err
	}
	s, err := newPortAudioSink("")
	if err != nil {
		return nil, err
	}
	return newPlayer(src, s), nil
}

func loadMix(dir string) ([]int16, error) {
	if b, err := os.ReadFile(filepath.Join(dir, meeting.MetaFile)); err == nil {
		var m meeting.Meeting
		if json.Unmarshal(b, &m) == nil && !m.AudioKept {
			return nil, ErrNoAudio
		}
	}
	var tracks [2][]int16
	found := 0
	var firstErr error
	for i, name := range []string{meeting.MicFile, meeting.SystemFile} {
		s, rate, err := readWAV16(filepath.Join(dir, name))
		if err != nil {
			if !errors.Is(err, os.ErrNotExist) && firstErr == nil {
				firstErr = fmt.Errorf("%s: %w", name, err)
			}
			continue
		}
		if rate != srcRate {
			return nil, fmt.Errorf("playback: %s is %d Hz, want %d", name, rate, srcRate)
		}
		tracks[i] = s
		found++
	}
	if found == 0 {
		if firstErr != nil {
			return nil, firstErr
		}
		return nil, ErrNoAudio
	}
	return mix(tracks[0], tracks[1]), nil
}

func newPlayer(src []int16, s sink) *Player {
	return &Player{src: src, out: s, rate: s.Rate(), speed: 1}
}

// Play starts or resumes playback (from the start if the end was reached).
func (p *Player) Play() error {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.playing {
		return nil
	}
	if p.ended {
		p.resetLocked(0)
	}
	if err := p.out.Start(p.fill); err != nil {
		return err
	}
	p.playing = true
	return nil
}

// Pause stops playback, keeping the position.
func (p *Player) Pause() {
	p.mu.Lock()
	was := p.playing
	p.playing = false
	p.mu.Unlock()
	if was {
		p.out.Stop() // outside the lock: Stop waits for the callback
	}
}

// Seek moves to d from the start (clamped to the track).
func (p *Player) Seek(d time.Duration) {
	p.mu.Lock()
	defer p.mu.Unlock()
	pos := int(d.Seconds() * srcRate)
	if pos < 0 {
		pos = 0
	}
	if pos > len(p.src) {
		pos = len(p.src)
	}
	p.resetLocked(pos)
}

func (p *Player) resetLocked(pos int) {
	p.genIn = float64(pos)
	p.pend = p.pend[:0]
	p.cur = 0
	p.ended = false
	p.ws = nil
}

// Position is the current playback position.
func (p *Player) Position() time.Duration {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.posLocked()
}

func (p *Player) posLocked() time.Duration {
	if p.ended {
		return p.durationLocked()
	}
	buffered := float64(len(p.pend)) - p.cur
	pos := p.genIn - buffered*p.speed
	if pos < 0 {
		pos = 0
	}
	if max := float64(len(p.src)); pos > max {
		pos = max
	}
	return time.Duration(pos / srcRate * float64(time.Second))
}

// Duration is the length of the mixed audio.
func (p *Player) Duration() time.Duration {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.durationLocked()
}

func (p *Player) durationLocked() time.Duration {
	return time.Duration(float64(len(p.src)) / srcRate * float64(time.Second))
}

// Playing reports whether audio is being played.
func (p *Player) Playing() bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.playing
}

// SetSpeed sets the playback speed (0.5..2.0; 1.0, 1.25, 1.5, 2.0 are the
// intended values), preserving pitch via WSOLA. Out-of-range values clamp.
func (p *Player) SetSpeed(s float64) {
	if s < 0.5 {
		s = 0.5
	}
	if s > 2 {
		s = 2
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if s == p.speed {
		return
	}
	pos := int(p.posLocked().Seconds() * srcRate)
	p.speed = s
	p.resetLocked(pos)
}

// OnEnd sets the callback invoked (in its own goroutine) when playback
// reaches the end. Playback is then paused at Duration().
func (p *Player) OnEnd(f func()) {
	p.mu.Lock()
	p.onEnd = f
	p.mu.Unlock()
}

// Close stops playback and releases the output device.
func (p *Player) Close() error {
	p.mu.Lock()
	p.playing = false
	p.mu.Unlock()
	p.out.Stop()
	return p.out.Close()
}

// generate appends source-rate audio to pend; false when the source is done.
func (p *Player) generate() bool {
	if p.speed == 1 {
		start := int(p.genIn)
		if start >= len(p.src) {
			return false
		}
		end := start + 1024
		if end > len(p.src) {
			end = len(p.src)
		}
		for _, v := range p.src[start:end] {
			p.pend = append(p.pend, float32(v)/32768)
		}
		p.genIn = float64(end)
		return true
	}
	if p.ws == nil {
		p.ws = newWSOLA(p.src, p.speed, int(p.genIn))
	}
	var done bool
	var c float64
	p.pend, c, done = p.ws.next(p.pend)
	if done {
		return false
	}
	p.genIn += c
	return true
}

func hermite(y0, y1, y2, y3, f float32) float32 {
	c0, c1 := y1, 0.5*(y2-y0)
	c2 := y0 - 2.5*y1 + 2*y2 - 0.5*y3
	c3 := 0.5*(y3-y0) + 1.5*(y1-y2)
	return ((c3*f+c2)*f+c1)*f + c0
}

// fill is the device callback.
func (p *Player) fill(out []float32) {
	p.mu.Lock()
	var cb func()
	if !p.playing {
		p.mu.Unlock()
		clear(out)
		return
	}
	step := float64(srcRate) / float64(p.rate)
	for i := range out {
		for int(p.cur)+3 >= len(p.pend) {
			// compact consumed samples (keep one for interpolation history)
			if k := int(p.cur) - 1; k > 0 {
				p.pend = append(p.pend[:0], p.pend[k:]...)
				p.cur -= float64(k)
			}
			if !p.generate() {
				break
			}
		}
		k := int(p.cur)
		if k+2 >= len(p.pend) {
			// source exhausted: end
			clear(out[i:])
			p.ended, p.playing = true, false
			cb = p.onEnd
			break
		}
		y0 := float32(0)
		if k > 0 {
			y0 = p.pend[k-1]
		}
		y3 := p.pend[k+2]
		if k+2 >= len(p.pend) {
			y3 = p.pend[k+1]
		}
		out[i] = hermite(y0, p.pend[k], p.pend[k+1], y3, float32(p.cur-float64(k)))
		p.cur += step
	}
	p.mu.Unlock()
	if cb != nil {
		go cb()
	}
}

// virtual output devices must never be the playback target.
func isVirtual(name string) bool {
	n := strings.ToLower(name)
	return strings.Contains(n, "sourdine") || strings.Contains(n, "blackhole")
}
