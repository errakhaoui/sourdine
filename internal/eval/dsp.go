package eval

import (
	"math"
	"math/cmplx"
)

// Small DSP helpers shared by the generators and the metrics.

// fft computes an in-place radix-2 FFT. len(x) must be a power of two.
func fft(x []complex128) {
	n := len(x)
	if n&(n-1) != 0 {
		panic("eval: fft length must be a power of two")
	}
	for i, j := 1, 0; i < n; i++ {
		bit := n >> 1
		for ; j&bit != 0; bit >>= 1 {
			j ^= bit
		}
		j ^= bit
		if i < j {
			x[i], x[j] = x[j], x[i]
		}
	}
	for size := 2; size <= n; size <<= 1 {
		w := cmplx.Exp(complex(0, -2*math.Pi/float64(size)))
		for start := 0; start < n; start += size {
			wk := complex(1, 0)
			for k := 0; k < size/2; k++ {
				a := x[start+k]
				b := x[start+k+size/2] * wk
				x[start+k] = a + b
				x[start+k+size/2] = a - b
				wk *= w
			}
		}
	}
}

// nextPow2 returns the smallest power of two >= n.
func nextPow2(n int) int {
	p := 1
	for p < n {
		p <<= 1
	}
	return p
}

// hann returns a periodic-free (symmetric) Hann window of length n, as used
// by STOI's reference implementation (n+2 points, ends dropped).
func hann(n int) []float64 {
	w := make([]float64, n)
	for i := range w {
		w[i] = 0.5 - 0.5*math.Cos(2*math.Pi*float64(i+1)/float64(n+1))
	}
	return w
}

// biquad is a direct-form-I second-order IIR filter (RBJ audio EQ cookbook).
type biquad struct {
	b0, b1, b2, a1, a2 float64
	x1, x2, y1, y2     float64
}

func (f *biquad) step(x float64) float64 {
	y := f.b0*x + f.b1*f.x1 + f.b2*f.x2 - f.a1*f.y1 - f.a2*f.y2
	f.x2, f.x1 = f.x1, x
	f.y2, f.y1 = f.y1, y
	return y
}

func newBiquad(kind string, fc, q float64, rate int) *biquad {
	w0 := 2 * math.Pi * fc / float64(rate)
	cw, sw := math.Cos(w0), math.Sin(w0)
	alpha := sw / (2 * q)
	var b0, b1, b2 float64
	switch kind {
	case "lowpass":
		b0, b1, b2 = (1-cw)/2, 1-cw, (1-cw)/2
	case "highpass":
		b0, b1, b2 = (1+cw)/2, -(1 + cw), (1+cw)/2
	case "bandpass": // constant 0 dB peak gain
		b0, b1, b2 = alpha, 0, -alpha
	default:
		panic("eval: unknown biquad kind " + kind)
	}
	a0 := 1 + alpha
	return &biquad{b0: b0 / a0, b1: b1 / a0, b2: b2 / a0, a1: -2 * cw / a0, a2: (1 - alpha) / a0}
}

// filter runs x through the biquads in series, in place.
func filter(x []float64, fs ...*biquad) {
	for i, v := range x {
		for _, f := range fs {
			v = f.step(v)
		}
		x[i] = v
	}
}

// resample converts x from rate `from` to rate `to` with a windowed-sinc
// (Blackman) interpolator whose cutoff is 0.95 x the lower Nyquist
// frequency. The kernel is tabulated per fractional phase (the ratio is
// rational), so the cost is one multiply-add per tap.
func resample(x []float64, from, to int) []float64 {
	if from == to {
		return append([]float64(nil), x...)
	}
	g := gcd(from, to)
	up, down := to/g, from/g // output i sits at input position i*down/up
	ratio := float64(to) / float64(from)
	cut := 0.95 * math.Min(1, ratio) // cutoff relative to input Nyquist
	const half = 32                  // zero crossings per side
	width := int(math.Ceil(half / cut))
	taps := 2 * width
	table := make([][]float64, up)
	for p := 0; p < up; p++ {
		frac := float64(p) / float64(up)
		k := make([]float64, taps)
		for j := range k {
			d := frac + float64(width-1-j) // t - k, with k = c-width+1+j
			arg := d * cut
			s := 1.0
			if arg != 0 {
				s = math.Sin(math.Pi*arg) / (math.Pi * arg)
			}
			wpos := (d + float64(width)) / (2 * float64(width))
			w := 0.42 - 0.5*math.Cos(2*math.Pi*wpos) + 0.08*math.Cos(4*math.Pi*wpos)
			k[j] = cut * s * w
		}
		table[p] = k
	}
	n := len(x) * up / down
	out := make([]float64, n)
	for i := range out {
		num := i * down
		c, p := num/up, num%up
		k := table[p]
		base := c - width + 1
		var sum float64
		if base >= 0 && base+taps <= len(x) {
			xs := x[base : base+taps]
			for j, v := range xs {
				sum += v * k[j]
			}
		} else {
			for j := 0; j < taps; j++ {
				if idx := base + j; idx >= 0 && idx < len(x) {
					sum += x[idx] * k[j]
				}
			}
		}
		out[i] = sum
	}
	return out
}

func gcd(a, b int) int {
	for b != 0 {
		a, b = b, a%b
	}
	return a
}

func toF64(x []float32) []float64 {
	y := make([]float64, len(x))
	for i, v := range x {
		y[i] = float64(v)
	}
	return y
}

func toF32(x []float64) []float32 {
	y := make([]float32, len(x))
	for i, v := range x {
		y[i] = float32(v)
	}
	return y
}

func energy(x []float64) float64 {
	var e float64
	for _, v := range x {
		e += v * v
	}
	return e
}

func rms(x []float64) float64 {
	if len(x) == 0 {
		return 0
	}
	return math.Sqrt(energy(x) / float64(len(x)))
}

// db converts a power ratio to decibels, with tiny floors so silence does
// not give NaN.
func db(num, den float64) float64 {
	const tiny = 1e-20
	return 10 * math.Log10((num+tiny)/(den+tiny))
}

func scale(x []float64, g float64) {
	for i := range x {
		x[i] *= g
	}
}

func mean(x []float64) float64 {
	if len(x) == 0 {
		return math.NaN()
	}
	var s float64
	for _, v := range x {
		s += v
	}
	return s / float64(len(x))
}

// Resample converts x between sample rates with the harness's windowed-sinc
// resampler (aligned: no delay).
func Resample(x []float64, from, to int) []float64 { return resample(x, from, to) }
