package meetrec

import (
	"time"

	"sourdine/internal/audio"
	"sourdine/internal/meeting"
)

const (
	outRate = meeting.SampleRate // 16 kHz
	// gapSamples: when a chunk of audio belongs further than this after the
	// end of the file (late start, engine restarted, tap stalled), the
	// hole is filled with silence so that sample N means the same instant
	// in both files. Smaller differences are scheduling jitter.
	gapSamples = outRate / 10 // 100 ms
	maxChunk   = 4096         // resampler input per call
)

// track turns one source (mic or system) into one 16 kHz WAV file.
// Used by one goroutine only.
type track struct {
	w        *wavWriter
	res      *audio.Resampler
	srcRate  float64
	in       []float32 // samples read this tick, at the source rate
	out      []float32 // resampled to 16 kHz
	tmp      []float32
	captured int64 // real (non-padding) samples written
	padded   int64 // silence inserted
	err      error // first write error
}

func newTrack(w *wavWriter) *track {
	return &track{w: w, in: make([]float32, 0, 48000)}
}

// add writes src (mono, at rate) whose last sample arrived elapsed after
// the recording started. It pads with silence first if the file is behind
// where this audio belongs.
func (t *track) add(src []float32, rate float64, elapsed time.Duration) {
	if len(src) == 0 || rate <= 0 || t.err != nil {
		return
	}
	out := src
	if rate != outRate {
		if t.res == nil || rate != t.srcRate {
			t.res = audio.NewResampler(rate, outRate)
			t.srcRate = rate
			t.tmp = make([]float32, t.res.MaxOut(maxChunk))
		}
		t.out = t.out[:0]
		for len(src) > 0 {
			k := min(len(src), maxChunk)
			n := t.res.Process(src[:k], t.tmp)
			t.out = append(t.out, t.tmp[:n]...)
			src = src[k:]
		}
		out = t.out
	}
	start := int64(elapsed.Seconds()*outRate) - int64(len(out))
	if gap := start - t.w.Samples(); gap > gapSamples {
		if t.err = t.w.WriteSilence(gap); t.err != nil {
			return
		}
		t.padded += gap
	}
	if t.err = t.w.WriteFloat(out); t.err == nil {
		t.captured += int64(len(out))
	}
}

// padTo appends silence until the file holds n samples.
func (t *track) padTo(n int64) {
	if gap := n - t.w.Samples(); gap > 0 && t.err == nil {
		if t.err = t.w.WriteSilence(gap); t.err == nil {
			t.padded += gap
		}
	}
}

// pump reads everything read() has and writes it. now is the time since
// the recording started.
func (t *track) pump(read func([]float32) int, rate float64, now time.Duration) {
	t.in = t.in[:0]
	for {
		if cap(t.in)-len(t.in) < maxChunk {
			t.in = append(t.in, make([]float32, maxChunk)...)[:len(t.in)]
		}
		n := read(t.in[len(t.in) : len(t.in)+maxChunk])
		if n == 0 {
			break
		}
		t.in = t.in[:len(t.in)+n]
	}
	t.add(t.in, rate, now)
}
