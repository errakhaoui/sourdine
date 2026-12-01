package audio

import "sync/atomic"

// Sink receives a copy of the processed (denoised) microphone audio: what
// the "Sourdine" mic carries, mono, at the engine rate (48 kHz). Used by
// the call recorder (internal/meetrec).
//
// WriteProcessed is called on the engine's worker goroutine, which runs on
// a real-time thread right after each 10 ms block is denoised. It must
// return quickly and must not block, lock, allocate or do I/O: copy p into
// a lock-free ring and let another goroutine do the rest. p is only valid
// during the call.
type Sink interface {
	WriteProcessed(p []float32, sampleRate float64)
}

type sinkBox struct{ s Sink }

// SetSink installs s (nil removes it). Safe at any time, running or not;
// it stays installed across Stop/Start. After SetSink returns, the old sink
// may still receive at most one last in-flight block.
func (e *Engine) SetSink(s Sink) {
	if s == nil {
		e.tap.Store(nil)
		return
	}
	e.tap.Store(&sinkBox{s})
}

// emit hands the processed block to the installed sink, if any.
// One atomic load when no sink is set; no allocation.
func emit(tap *atomic.Pointer[sinkBox], p []float32, rate float64) {
	if tap == nil {
		return
	}
	if b := tap.Load(); b != nil {
		b.s.WriteProcessed(p, rate)
	}
}

// Resampler is the engine's windowed-sinc sample-rate converter, exported
// for the call recorder (48 kHz -> 16 kHz). Not safe for concurrent use;
// it does not allocate after NewResampler.
type Resampler struct{ r *resampler }

// NewResampler converts mono audio from inRate to outRate.
func NewResampler(inRate, outRate float64) *Resampler {
	return &Resampler{newResampler(inRate, outRate)}
}

// MaxOut is the largest number of outputs Process returns for n inputs.
func (r *Resampler) MaxOut(n int) int { return r.r.MaxOut(n) }

// Process consumes all of in (at most 4096 samples per call for a full
// result) and writes the ready outputs into out, returning their count.
// Size out with MaxOut(len(in)).
func (r *Resampler) Process(in, out []float32) int { return r.r.Process(in, out) }

// SetStep changes the ratio (input samples per output sample) smoothly:
// used to follow clock drift by a few ppm.
func (r *Resampler) SetStep(step float64) { r.r.SetStep(step) }

// Reset clears the history (start of a new stream).
func (r *Resampler) Reset() { r.r.Reset() }

// Mux fans the processed microphone out to two sinks (e.g. the call
// recorder and the dictation recorder). It is itself a Sink; Set may be
// called at any time and WriteProcessed is lock-free and allocation-free.
type Mux struct{ slot [2]atomic.Pointer[sinkBox] }

// Set installs s in slot i (0 or 1); nil removes it.
func (m *Mux) Set(i int, s Sink) {
	if s == nil {
		m.slot[i].Store(nil)
		return
	}
	m.slot[i].Store(&sinkBox{s})
}

// WriteProcessed implements Sink.
func (m *Mux) WriteProcessed(p []float32, rate float64) {
	for i := range m.slot {
		if b := m.slot[i].Load(); b != nil {
			b.s.WriteProcessed(p, rate)
		}
	}
}
