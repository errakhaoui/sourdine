package audio

import (
	"math"
	"testing"
)

// fitSine fits a*sin + b*cos + c at frequency f (cycles/sample) and returns
// the amplitude and the residual (THD+N) relative to the fitted sine in dB.
func fitSine(x []float32, f float64) (amp, residualDB float64) {
	var ss, cc, sc, sy, cy float64
	for i, v := range x {
		s, c := math.Sincos(2 * math.Pi * f * float64(i))
		ss += s * s
		cc += c * c
		sc += s * c
		sy += s * float64(v)
		cy += c * float64(v)
	}
	det := ss*cc - sc*sc
	a := (sy*cc - cy*sc) / det
	b := (cy*ss - sy*sc) / det
	var res float64
	for i, v := range x {
		s, c := math.Sincos(2 * math.Pi * f * float64(i))
		d := float64(v) - a*s - b*c
		res += d * d
	}
	amp = math.Hypot(a, b)
	sig := amp * amp / 2 * float64(len(x))
	return amp, 10 * math.Log10(res/sig)
}

// zeroCrossFreq estimates frequency (cycles/sample) from rising zero
// crossings with linear interpolation.
func zeroCrossFreq(x []float32) float64 {
	first, last := -1.0, -1.0
	n := 0
	for i := 1; i < len(x); i++ {
		if x[i-1] < 0 && x[i] >= 0 {
			t := float64(i-1) + float64(-x[i-1]/(x[i]-x[i-1]))
			if first < 0 {
				first = t
			} else {
				n++
			}
			last = t
		}
	}
	return float64(n) / (last - first)
}

func TestResamplerSine(t *testing.T) {
	cases := []struct{ in, out, tone float64 }{
		{16000, 48000, 1000},
		{24000, 48000, 3000},
		{44100, 48000, 1000},
		{48000, 44100, 1000},
		{48000, 16000, 440},
		{8000, 48000, 440},
	}
	for _, c := range cases {
		r := newResampler(c.in, c.out)
		const secs = 2
		nIn := int(c.in * secs)
		in := make([]float32, nIn)
		for i := range in {
			in[i] = float32(0.5 * math.Sin(2*math.Pi*c.tone*float64(i)/c.in))
		}
		var out []float32
		buf := make([]float32, r.MaxOut(480))
		// Feed in irregular chunks like real callbacks.
		for off, k := 0, 0; off < nIn; k++ {
			sz := []int{480, 160, 333, 1, 512}[k%5]
			end := min(off+sz, nIn)
			n := r.Process(in[off:end], buf)
			out = append(out, buf[:n]...)
			off = end
		}
		wantN := float64(nIn) * c.out / c.in
		// The filter holds back rsHalf input samples (its group delay).
		tol := float64(rsHalf)*c.out/c.in + 4
		if math.Abs(float64(len(out))-wantN) > tol {
			t.Errorf("%v->%v: got %d samples, want ~%.0f", c.in, c.out, len(out), wantN)
		}
		seg := out[int(c.out*0.1):int(c.out*1.9)] // skip edges
		f := zeroCrossFreq(seg) * c.out
		if math.Abs(f-c.tone)/c.tone > 0.001 {
			t.Errorf("%v->%v: frequency %.2f Hz, want %.0f", c.in, c.out, f, c.tone)
		}
		amp, thd := fitSine(seg, c.tone/c.out)
		if math.Abs(amp-0.5) > 0.005 {
			t.Errorf("%v->%v: amplitude %.4f, want 0.5", c.in, c.out, amp)
		}
		if thd > -70 {
			t.Errorf("%v->%v: THD+N %.1f dB, want < -70 dB", c.in, c.out, thd)
		}
		t.Logf("%6.0f -> %6.0f Hz: tone %.0f Hz -> %.3f Hz, amp %.4f, THD+N %.1f dB",
			c.in, c.out, c.tone, f, amp, thd)
	}
}

func TestResamplerNoAlloc(t *testing.T) {
	r := newResampler(16000, 48000)
	in := make([]float32, 160)
	out := make([]float32, r.MaxOut(len(in)))
	allocs := testing.AllocsPerRun(100, func() { r.Process(in, out) })
	if allocs != 0 {
		t.Fatalf("Process allocates %.1f times per call", allocs)
	}
}
