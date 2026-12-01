package denoise

import (
	"math"
	"sync/atomic"
)

// Delayer is an optional interface for a Processor whose output lags its
// input (RNNoise: 2 frames). The Suppressor adds this delay to the dry path
// so that dry and wet stay sample-aligned when mixed.
type Delayer interface {
	DelaySamples() int
}

// rampSamples is the length of the bypass / strength crossfade (10 ms).
const rampSamples = FrameSize

// minDBFS is the floor of the level meters.
const minDBFS = -100

// Suppressor adapts any buffer size to FrameSize frames and adds bypass,
// wet/dry strength and level/VAD stats.
//
// ProcessBuffer is meant for the real-time audio thread: no allocation, no
// lock, no syscall. The setters and Stats may be called from any goroutine.
type Suppressor struct {
	p       Processor
	latency int // FrameSize + processor delay

	// Audio-thread state (only touched by ProcessBuffer).
	inFrame  [FrameSize]float32 // input being collected
	wetFrame [FrameSize]float32 // processed previous frame, played out now
	pos      int                // position inside the current frame
	dry      []float32          // ring buffer: input delayed by latency
	dpos     int
	mix      float32 // current wet amount 0..1 (ramps towards target)
	primed   bool    // false until the first ProcessBuffer call
	outSq    float64 // sum of squares of output over the current frame
	closed   bool

	// Control (any goroutine).
	disabled atomic.Bool   // stored inverted so the zero value means "on"
	strength atomic.Uint32 // float32 bits

	// Stats, published once per frame with a seqlock (writer never waits).
	seq     atomic.Uint64
	vad     atomic.Uint32
	inDBFS  atomic.Uint32
	outDBFS atomic.Uint32
}

// NewSuppressor wraps p. The Suppressor owns p (Close closes it).
// It starts enabled with strength 1.
func NewSuppressor(p Processor) *Suppressor {
	d := 0
	if dl, ok := p.(Delayer); ok {
		d = dl.DelaySamples()
	}
	s := &Suppressor{p: p, latency: FrameSize + d}
	s.dry = make([]float32, s.latency)
	s.strength.Store(math.Float32bits(1))
	s.publish(0, minDBFS, minDBFS)
	return s
}

// LatencySamples is the constant delay from input to output, in samples:
// FrameSize for the frame buffering plus the processor's own delay.
func (s *Suppressor) LatencySamples() int { return s.latency }

// SetEnabled turns noise suppression on or off. The change is applied with
// a ~10 ms crossfade; when off, the output is the input delayed by
// LatencySamples (same latency, so no jump in timing).
func (s *Suppressor) SetEnabled(on bool) { s.disabled.Store(!on) }

// Enabled reports whether suppression is on.
func (s *Suppressor) Enabled() bool { return !s.disabled.Load() }

// SetStrength sets the wet/dry mix, clamped to 0..1:
// out = v*wet + (1-v)*dry_delayed. Default 1.
func (s *Suppressor) SetStrength(v float32) {
	if !(v >= 0) { // also catches NaN
		v = 0
	} else if v > 1 {
		v = 1
	}
	s.strength.Store(math.Float32bits(v))
}

// Strength returns the current strength setting.
func (s *Suppressor) Strength() float32 { return math.Float32frombits(s.strength.Load()) }

// Stats returns the values of the last completed frame.
func (s *Suppressor) Stats() Stats {
	for i := 0; ; i++ {
		s1 := s.seq.Load()
		st := Stats{
			VAD:        math.Float32frombits(s.vad.Load()),
			InputDBFS:  math.Float32frombits(s.inDBFS.Load()),
			OutputDBFS: math.Float32frombits(s.outDBFS.Load()),
		}
		// Consistent if no write happened meanwhile; after a few tries
		// accept a mixed snapshot rather than spin (fields are each valid).
		if (s1&1 == 0 && s.seq.Load() == s1) || i >= 3 {
			return st
		}
	}
}

func (s *Suppressor) publish(vad, in, out float32) {
	s.seq.Add(1)
	s.vad.Store(math.Float32bits(vad))
	s.inDBFS.Store(math.Float32bits(in))
	s.outDBFS.Store(math.Float32bits(out))
	s.seq.Add(1)
}

// ProcessBuffer processes in into out (same length, any length; out may be
// the same slice as in). Output sample n is built from input sample
// n-LatencySamples(). Call it from one goroutine only.
func (s *Suppressor) ProcessBuffer(out, in []float32) {
	if s.closed {
		clear(out[:len(in)])
		return
	}
	out = out[:len(in)]

	target := float32(0)
	if !s.disabled.Load() {
		target = math.Float32frombits(s.strength.Load())
	}
	if !s.primed {
		s.mix, s.primed = target, true
	}
	const step = 1.0 / rampSamples
	mix, pos, dpos := s.mix, s.pos, s.dpos
	dry := s.dry

	for n, x := range in {
		// Ramp the wet amount towards its target (linear, 10 ms full scale).
		if mix < target {
			mix = min(mix+step, target)
		} else if mix > target {
			mix = max(mix-step, target)
		}

		d := dry[dpos] // input from `latency` samples ago
		dry[dpos] = x
		if dpos++; dpos == len(dry) {
			dpos = 0
		}

		w := s.wetFrame[pos] // processed sample aligned with d
		s.inFrame[pos] = x
		var y float32
		switch mix {
		case 1:
			y = w // exact wet (bit-identical to the processor output)
		case 0:
			y = d // exact delayed dry
		default:
			y = d + mix*(w-d)
		}
		out[n] = y // after reading in[n]: safe when out aliases in
		s.outSq += float64(y) * float64(y)

		if pos++; pos == FrameSize {
			pos = 0
			s.endFrame()
		}
	}
	s.mix, s.pos, s.dpos = mix, pos, dpos
}

// endFrame runs the processor on the collected frame and publishes stats.
func (s *Suppressor) endFrame() {
	var inSq float64
	for _, v := range s.inFrame {
		inSq += float64(v) * float64(v)
	}
	vad := s.p.Process(s.wetFrame[:], s.inFrame[:])
	s.publish(vad, dbfs(inSq), dbfs(s.outSq))
	s.outSq = 0
}

// dbfs converts a sum of squares over one frame to an RMS level in dBFS,
// clamped to [-100, 0].
func dbfs(sumSq float64) float32 {
	ms := sumSq / FrameSize
	if ms <= 1e-10 { // -100 dB
		return minDBFS
	}
	db := 10 * math.Log10(ms)
	if db > 0 {
		db = 0
	}
	return float32(db)
}

// Close closes the Processor. Call it after the audio thread stopped calling
// ProcessBuffer; afterwards ProcessBuffer outputs silence.
func (s *Suppressor) Close() error {
	if s.closed {
		return nil
	}
	s.closed = true
	return s.p.Close()
}

// passthrough is an identity Processor, handy for tests.
type passthrough struct{}

// NewPassthrough returns a Processor that copies input to output and reports
// VAD 0. It has no delay, so a Suppressor around it has latency FrameSize.
func NewPassthrough() Processor { return passthrough{} }

func (passthrough) Process(out, in []float32) float32 {
	copy(out[:FrameSize], in[:FrameSize])
	return 0
}

func (passthrough) Close() error { return nil }
