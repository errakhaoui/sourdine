package dictation

import (
	"math"
	"sync/atomic"

	"sourdine/internal/audio"
)

// MaxSeconds caps one dictation (memory is allocated up front).
const MaxSeconds = 120

// MicRecorder records the denoised microphone into memory. It is an
// audio.Sink that stays installed on the engine: while not recording,
// WriteProcessed is one atomic load.
type MicRecorder struct {
	on    atomic.Bool
	n     atomic.Int64
	rate  atomic.Uint64 // float64 bits of the engine rate
	level atomic.Uint32 // float32 bits, 0..1
	buf   []float32     // MaxSeconds at 48 kHz, allocated on first Start
}

var _ audio.Sink = (*MicRecorder)(nil)
var _ Recorder = (*MicRecorder)(nil)

// WriteProcessed implements audio.Sink (real-time thread: no locks, no
// allocation).
func (r *MicRecorder) WriteProcessed(p []float32, rate float64) {
	if !r.on.Load() {
		return
	}
	var sum float64
	for _, v := range p {
		sum += float64(v) * float64(v)
	}
	if len(p) > 0 {
		r.level.Store(math.Float32bits(levelOf(sum / float64(len(p)))))
	}
	n := int(r.n.Load())
	if n+len(p) > len(r.buf) {
		return
	}
	copy(r.buf[n:], p)
	r.rate.Store(math.Float64bits(rate))
	r.n.Store(int64(n + len(p)))
}

// levelOf maps mean power to 0..1 over -55..-10 dBFS.
func levelOf(meanSq float64) float32 {
	if meanSq <= 1e-12 {
		return 0
	}
	db := 10 * math.Log10(meanSq)
	return float32(math.Min(1, math.Max(0, (db+55)/45)))
}

// Start begins a recording.
func (r *MicRecorder) Start() {
	if r.buf == nil {
		r.buf = make([]float32, 48000*MaxSeconds)
	}
	r.n.Store(0)
	r.rate.Store(0)
	r.level.Store(0)
	r.on.Store(true)
}

// Abort drops the recording.
func (r *MicRecorder) Abort() {
	r.on.Store(false)
	r.n.Store(0)
}

// Level is the latest 10 ms block's level, 0..1.
func (r *MicRecorder) Level() float32 { return math.Float32frombits(r.level.Load()) }

// Stop ends the recording and returns it at 16 kHz. nil if nothing came.
func (r *MicRecorder) Stop() []float32 {
	r.on.Store(false)
	n := int(r.n.Load())
	rate := math.Float64frombits(r.rate.Load())
	r.n.Store(0)
	if n == 0 || rate <= 0 {
		return nil
	}
	return resample(r.buf[:n], rate, SampleRate)
}

func resample(in []float32, from, to float64) []float32 {
	rs := audio.NewResampler(from, to)
	out := make([]float32, 0, int(float64(len(in))*to/from)+64)
	tmp := make([]float32, rs.MaxOut(4096))
	for i := 0; i < len(in); i += 4096 {
		j := min(i+4096, len(in))
		k := rs.Process(in[i:j], tmp)
		out = append(out, tmp[:k]...)
	}
	return out
}
