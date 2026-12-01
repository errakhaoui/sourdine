package audio

import (
	"math"
	"sync/atomic"
	"testing"
)

// countSink records what the engine hands to a Sink, without allocating.
type countSink struct {
	n    int
	sum  float64
	rate float64
}

func (s *countSink) WriteProcessed(p []float32, rate float64) {
	s.n += len(p)
	s.rate = rate
	for _, v := range p {
		s.sum += float64(v)
	}
}

func TestSinkGetsProcessedAudio(t *testing.T) {
	var tap atomic.Pointer[sinkBox]
	r := newRig(gain(0.5), 1, MixFirstChannel)
	r.pl.tap = &tap
	r.pl.addSink(48000, 1, 0)
	in := [][]float32{make([]float32, 480)}
	for i := range in[0] {
		in[0][i] = 1
	}
	r.capture(in) // no sink yet: nothing happens
	s := &countSink{}
	e := &Engine{}
	e.SetSink(s)
	tap.Store(e.tap.Load())
	for k := 0; k < 10; k++ {
		r.capture(in)
	}
	if s.n != 4800 || s.rate != 48000 {
		t.Fatalf("sink got %d samples at %v Hz, want 4800 at 48000", s.n, s.rate)
	}
	if math.Abs(s.sum-2400) > 1e-3 { // gain 0.5 applied: processed audio
		t.Fatalf("sum = %v, want 2400 (denoised output, not raw input)", s.sum)
	}
	allocs := testing.AllocsPerRun(200, func() { r.capture(in) })
	if allocs != 0 {
		t.Fatalf("sink path allocates %.1f times per block", allocs)
	}
	e.SetSink(nil)
	tap.Store(e.tap.Load())
	n := s.n
	r.capture(in)
	if s.n != n {
		t.Fatal("sink still called after SetSink(nil)")
	}
}
