package audio

import "math"

// resampler converts a mono stream from one sample rate to another with a
// windowed-sinc (Kaiser) interpolator. It is a streaming, push-style
// converter: give it any number of input samples, it returns the output
// samples that are ready. Every output sink has one: it converts 48 kHz to
// the device rate when a device refuses 48 kHz, and it follows clock drift
// by changing its ratio by a few ppm (SetStep), smoothly, instead of
// dropping or repeating samples (docs/audio.md, "Clock drift").
//
// At a ratio of exactly 1 with no fractional phase (the usual case when the
// two clocks agree) it copies samples unchanged (bit-exact), with the same
// delay as the filter, so leaving or entering that path is seamless.
//
// After construction it never allocates, so it is safe on the real-time path.
type resampler struct {
	step   float64   // input samples advanced per output sample (inRate/outRate)
	half   int       // W: kernel half width in input samples (2W taps)
	phases int       // sub-sample resolution of the kernel table
	table  []float32 // (phases+1) rows of 2W taps
	hist   []float32 // input history + new samples
	nhist  int
	pos    float64 // position of the next output sample, in hist index units
}

// SetStep changes the conversion ratio (input samples per output sample).
// The phase stays continuous: only the speed changes.
func (r *resampler) SetStep(step float64) { r.step = step }

const (
	rsHalf   = 16  // 32 taps
	rsPhases = 256 // table rows; linear interpolation between rows
	rsBeta   = 8.6 // Kaiser beta: ~-85 dB stopband
	rsChunk  = 4096
)

func newResampler(inRate, outRate float64) *resampler {
	r := &resampler{
		step:   inRate / outRate,
		half:   rsHalf,
		phases: rsPhases,
	}
	// Cutoff relative to the input Nyquist frequency. When downsampling it
	// must also stay below the output Nyquist (anti-aliasing).
	fc := 0.95
	if outRate < inRate {
		fc *= outRate / inRate
	}
	taps := 2 * r.half
	r.table = make([]float32, (r.phases+1)*taps)
	i0b := besselI0(rsBeta)
	for p := 0; p <= r.phases; p++ {
		frac := float64(p) / float64(r.phases)
		row := r.table[p*taps : (p+1)*taps]
		sum := 0.0
		vals := make([]float64, taps)
		for j := 0; j < taps; j++ {
			x := frac + float64(r.half-1-j) // distance from output point to tap
			v := 0.0
			if math.Abs(x) < float64(r.half) {
				t := x / float64(r.half)
				w := besselI0(rsBeta*math.Sqrt(1-t*t)) / i0b
				v = fc * sinc(fc*x) * w
			}
			vals[j] = v
			sum += v
		}
		for j := range row {
			row[j] = float32(vals[j] / sum) // unity DC gain for every phase
		}
	}
	r.hist = make([]float32, taps+rsChunk)
	r.Reset()
	return r
}

// Reset clears the history (start of a new stream).
func (r *resampler) Reset() {
	clear(r.hist)
	r.nhist = r.half // W zeros of history
	r.pos = float64(r.half - 1)
}

// MaxOut is the largest number of outputs Process can return for n inputs,
// allowing for drift corrections of up to 1 % (SetStep).
func (r *resampler) MaxOut(n int) int { return int(float64(n)/(r.step*0.99)) + 2 }

// Process consumes all of in and writes up to len(out) samples, returning
// how many were written. Size out with MaxOut(len(in)).
func (r *resampler) Process(in, out []float32) int {
	taps := 2 * r.half
	produced := 0
	for len(in) > 0 {
		n := copy(r.hist[r.nhist:], in)
		in = in[n:]
		r.nhist += n
		for produced < len(out) {
			i0 := int(r.pos)
			if i0+r.half > r.nhist-1 {
				break
			}
			if r.step == 1 && r.pos == float64(i0) {
				out[produced] = r.hist[i0] // bit-exact pass-through
				produced++
				r.pos++
				continue
			}
			fp := (r.pos - float64(i0)) * float64(r.phases)
			p := int(fp)
			a := float32(fp - float64(p))
			k0 := r.table[p*taps : (p+1)*taps]
			k1 := r.table[(p+1)*taps : (p+2)*taps]
			x := r.hist[i0-r.half+1 : i0+r.half+1]
			var s0, s1 float32
			for j, v := range x {
				s0 += v * k0[j]
				s1 += v * k1[j]
			}
			out[produced] = s0 + a*(s1-s0)
			produced++
			r.pos += r.step
		}
		// Drop history that no future output needs.
		d := int(r.pos) - r.half + 1
		if d > r.nhist {
			d = r.nhist
		}
		if d > 0 {
			copy(r.hist, r.hist[d:r.nhist])
			r.nhist -= d
			r.pos -= float64(d)
		}
		if r.nhist == len(r.hist) { // out too small: avoid spinning forever
			break
		}
	}
	return produced
}

func sinc(x float64) float64 {
	if x == 0 {
		return 1
	}
	return math.Sin(math.Pi*x) / (math.Pi * x)
}

func besselI0(x float64) float64 {
	sum, term := 1.0, 1.0
	for k := 1; k < 50; k++ {
		term *= (x / (2 * float64(k))) * (x / (2 * float64(k)))
		sum += term
		if term < 1e-12*sum {
			break
		}
	}
	return sum
}
