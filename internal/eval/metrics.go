package eval

import (
	"math"
)

// Metric formulas. Notation: s = clean reference, y = signal under test
// (noisy input or denoised output, already aligned to s), n = len(s).
// All levels are in dB. See docs/eval.md for plain-language explanations.

const (
	segFrame      = SampleRate / 50 // 20 ms frames for segmental metrics
	activeRangeDB = 40.0            // a frame is "speech-active" if within 40 dB of the loudest clean frame
	segSNRMin     = -10.0
	segSNRMax     = 35.0
	// NoiseGuardStart skips the start of the file (denoiser warm-up) when
	// measuring noise-only attenuation; NoiseGuardSpeech skips the region
	// right before/after the speech (onset/hangover).
	NoiseGuardStart  = 0.5
	NoiseGuardSpeech = 0.25
)

// SNR = 10 log10( sum s^2 / sum (s - y)^2 ).
func SNR(s, y []float64) float64 {
	var num, den float64
	for i := range s {
		d := s[i] - y[i]
		num += s[i] * s[i]
		den += d * d
	}
	return db(num, den)
}

// activeFrames returns the start indices of 20 ms frames of s (within
// [from, to)) whose power is within activeRangeDB of the loudest frame.
func activeFrames(s []float64, from, to int) []int {
	var starts []int
	var pw []float64
	maxp := 0.0
	for i := from; i+segFrame <= to; i += segFrame {
		p := energy(s[i : i+segFrame])
		starts = append(starts, i)
		pw = append(pw, p)
		maxp = math.Max(maxp, p)
	}
	thr := maxp * math.Pow(10, -activeRangeDB/10)
	var out []int
	for k, p := range pw {
		if p > thr && p > 0 {
			out = append(out, starts[k])
		}
	}
	return out
}

// SegSNR is the mean over speech-active 20 ms frames of the per-frame SNR,
// each clamped to [-10, 35] dB:
//
//	SegSNR = mean_f clamp( 10 log10( sum_f s^2 / sum_f (s-y)^2 ), -10, 35 ).
func SegSNR(s, y []float64) float64 {
	frames := activeFrames(s, 0, len(s))
	if len(frames) == 0 {
		return math.NaN()
	}
	var sum float64
	for _, f := range frames {
		v := SNR(s[f:f+segFrame], y[f:f+segFrame])
		sum += math.Max(segSNRMin, math.Min(segSNRMax, v))
	}
	return sum / float64(len(frames))
}

// SISDR is the scale-invariant signal-to-distortion ratio (Le Roux et al.
// 2019). With zero-mean s and y:
//
//	alpha = <y, s> / <s, s>,  t = alpha s,  e = y - t
//	SI-SDR = 10 log10( |t|^2 / |e|^2 ).
//
// It does not change if y is scaled, so a pure gain change scores very
// high (limited only by float precision).
func SISDR(s, y []float64) float64 {
	ms, my := mean(s), mean(y)
	var sy, ss float64
	for i := range s {
		a, b := s[i]-ms, y[i]-my
		sy += a * b
		ss += a * a
	}
	if ss == 0 {
		return math.NaN()
	}
	alpha := sy / ss
	var te, ee float64
	for i := range s {
		t := alpha * (s[i] - ms)
		e := (y[i] - my) - t
		te += t * t
		ee += e * e
	}
	return db(te, ee)
}

// NoiseOnlyRanges returns the [start, end) sample ranges of a case that
// contain only noise, minus the guard intervals.
func NoiseOnlyRanges(c *Case) [][2]int {
	g0 := int(NoiseGuardStart * SampleRate)
	gs := int(NoiseGuardSpeech * SampleRate)
	var r [][2]int
	if a, b := g0, c.SpeechStart-gs; b > a {
		r = append(r, [2]int{a, b})
	}
	if a, b := c.SpeechEnd+gs, len(c.Clean); b > a {
		r = append(r, [2]int{a, b})
	}
	return r
}

// NoiseAttenuation is how much quieter the noise-only parts got:
//
//	NoiseAtt = 10 log10( sum_noiseonly x^2 / sum_noiseonly y^2 )
//
// where x is the noisy input and y the output. Higher is better; a
// passthrough gives 0 dB.
func NoiseAttenuation(c *Case, y []float64) float64 {
	var ex, ey float64
	for _, r := range NoiseOnlyRanges(c) {
		ex += energy(c.Noisy[r[0]:r[1]])
		ey += energy(y[r[0]:r[1]])
	}
	return db(ex, ey)
}

// SpeechGain measures how much of the speech is kept, ignoring residual
// noise: over speech-active frames, the least-squares gain of the clean
// speech inside y,
//
//	SpeechGain = 20 log10( <y, s> / <s, s> ).
//
// 0 dB means speech kept at its level; -6 dB means speech halved.
func SpeechGain(c *Case, y []float64) float64 {
	var sy, ss float64
	for _, f := range activeFrames(c.Clean, c.SpeechStart, c.SpeechEnd) {
		for i := f; i < f+segFrame; i++ {
			sy += y[i] * c.Clean[i]
			ss += c.Clean[i] * c.Clean[i]
		}
	}
	if sy <= 0 || ss == 0 {
		return math.Inf(-1)
	}
	return 20 * math.Log10(sy/ss)
}

// SpeechLevel is the energy change on speech-active frames relative to the
// clean speech:
//
//	SpeechLevel = 10 log10( sum_active y^2 / sum_active s^2 ).
//
// Unlike SpeechGain it includes residual noise (a passthrough at 0 dB SNR
// shows about +3 dB here).
func SpeechLevel(c *Case, y []float64) float64 {
	var ey, es float64
	for _, f := range activeFrames(c.Clean, c.SpeechStart, c.SpeechEnd) {
		ey += energy(y[f : f+segFrame])
		es += energy(c.Clean[f : f+segFrame])
	}
	return db(ey, es)
}

// LSD is the log-spectral distance between s and y on speech-active frames
// (1024-point Hann STFT, hop 512, 50 Hz - 8 kHz):
//
//	LSD = mean_frames sqrt( mean_bins ( 10 log10 (|S|^2+eps) - 10 log10 (|Y|^2+eps) )^2 )
//
// with eps = 1e-10. Lower is better; 0 means identical spectra.
func LSD(s, y []float64, from, to int) float64 {
	const nfft, hop = 1024, 512
	const eps = 1e-10
	w := hann(nfft)
	lo := 50 * nfft / SampleRate
	hi := 8000 * nfft / SampleRate
	// Active frames on this grid.
	type fr struct {
		at int
		e  float64
	}
	var frames []fr
	maxe := 0.0
	for i := from; i+nfft <= to; i += hop {
		e := energy(s[i : i+nfft])
		frames = append(frames, fr{i, e})
		maxe = math.Max(maxe, e)
	}
	thr := maxe * math.Pow(10, -activeRangeDB/10)
	bs := make([]complex128, nfft)
	by := make([]complex128, nfft)
	var sum float64
	var count int
	for _, f := range frames {
		if f.e <= thr || f.e == 0 {
			continue
		}
		for k := 0; k < nfft; k++ {
			bs[k] = complex(s[f.at+k]*w[k], 0)
			by[k] = complex(y[f.at+k]*w[k], 0)
		}
		fft(bs)
		fft(by)
		var d2 float64
		for k := lo; k <= hi; k++ {
			ps := real(bs[k])*real(bs[k]) + imag(bs[k])*imag(bs[k])
			py := real(by[k])*real(by[k]) + imag(by[k])*imag(by[k])
			d := 10*math.Log10(ps+eps) - 10*math.Log10(py+eps)
			d2 += d * d
		}
		sum += math.Sqrt(d2 / float64(hi-lo+1))
		count++
	}
	if count == 0 {
		return math.NaN()
	}
	return sum / float64(count)
}

// EstimateLag returns the lag (in samples, |lag| <= maxLag) that maximizes
// the cross-correlation r(l) = sum_i ref[i] * y[i+l], computed with an
// FFT. A positive lag means y is late compared to ref.
func EstimateLag(ref, y []float64, maxLag int) int {
	n := nextPow2(len(ref) + len(y))
	a := make([]complex128, n)
	b := make([]complex128, n)
	for i, v := range ref {
		a[i] = complex(v, 0)
	}
	for i, v := range y {
		b[i] = complex(v, 0)
	}
	fft(a)
	fft(b)
	// r(l) = IFFT( conj(A) * B ); compute IFFT via conj trick.
	for i := range a {
		a[i] = complex(real(a[i]), -imag(a[i])) * b[i]
		a[i] = complex(real(a[i]), -imag(a[i]))
	}
	fft(a)
	best, bestV := 0, math.Inf(-1)
	for l := -maxLag; l <= maxLag; l++ {
		idx := l
		if idx < 0 {
			idx += n
		}
		v := real(a[idx]) // conj of real part is itself; scale irrelevant
		if v > bestV {
			best, bestV = l, v
		}
	}
	return best
}
