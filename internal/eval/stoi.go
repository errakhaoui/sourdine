package eval

import "math"

// STOI parameters from Taal et al., "An Algorithm for Intelligibility
// Prediction of Time-Frequency Weighted Noisy Speech", IEEE TASLP 2011,
// as in the reference MATLAB code and pystoi.
const (
	stoiFS       = 10000
	stoiFrame    = 256
	stoiNFFT     = 512
	stoiBands    = 15
	stoiMinFreq  = 150.0
	stoiSegment  = 30   // frames per intermediate intelligibility segment (384 ms)
	stoiBeta     = -15. // lower SDR bound for clipping, dB
	stoiDynRange = 40.0 // silent-frame removal range, dB
)

// STOI returns the short-time objective intelligibility of y given the
// clean reference s (both at rate fs). The result is roughly in [0, 1]
// (higher is better; 1 for y == s). Steps:
//  1. resample to 10 kHz;
//  2. drop frames (256 samples, 50% overlap, Hann) whose clean energy is
//     more than 40 dB below the loudest frame, and rebuild both signals;
//  3. 512-point STFT, group bins into 15 one-third-octave bands from
//     150 Hz (band amplitude = sqrt of summed power);
//  4. for every 30-frame segment and band, scale y's envelope to s's
//     energy, clip it to at most s*(1+10^(-beta/20)), and take the
//     correlation coefficient with s's envelope;
//  5. average over bands and segments.
//
// It returns NaN if the speech is shorter than one segment.
func STOI(s, y []float64, fs int) float64 {
	x := resample(s, fs, stoiFS)
	z := resample(y, fs, stoiFS)
	n := min(len(x), len(z))
	x, z = x[:n], z[:n]
	x, z = removeSilentFrames(x, z)
	xs := stftMag2(x)
	zs := stftMag2(z)
	frames := min(len(xs), len(zs))
	if frames < stoiSegment {
		return math.NaN()
	}
	obm := thirdOctBands()
	xt := bandEnvelopes(xs[:frames], obm)
	zt := bandEnvelopes(zs[:frames], obm)
	clip := math.Pow(10, -stoiBeta/20)
	var total float64
	var count int
	xseg := make([]float64, stoiSegment)
	yseg := make([]float64, stoiSegment)
	for m := stoiSegment; m <= frames; m++ {
		for j := 0; j < stoiBands; j++ {
			var nx, ny float64
			for k := 0; k < stoiSegment; k++ {
				xseg[k] = xt[j][m-stoiSegment+k]
				yseg[k] = zt[j][m-stoiSegment+k]
				nx += xseg[k] * xseg[k]
				ny += yseg[k] * yseg[k]
			}
			g := math.Sqrt(nx) / (math.Sqrt(ny) + 1e-12)
			for k := range yseg {
				yseg[k] = math.Min(yseg[k]*g, xseg[k]*(1+clip))
			}
			total += corrCoef(xseg, yseg)
			count++
		}
	}
	return total / float64(count)
}

func corrCoef(a, b []float64) float64 {
	ma, mb := mean(a), mean(b)
	var ab, aa, bb float64
	for i := range a {
		x, y := a[i]-ma, b[i]-mb
		ab += x * y
		aa += x * x
		bb += y * y
	}
	const eps = 1e-12
	return ab / (math.Sqrt(aa)*math.Sqrt(bb) + eps)
}

// removeSilentFrames keeps the frames where the clean signal is within
// stoiDynRange dB of its loudest frame and overlap-adds them back.
func removeSilentFrames(x, y []float64) ([]float64, []float64) {
	const hop = stoiFrame / 2
	w := hann(stoiFrame)
	var keep []int
	var energies []float64
	maxE := math.Inf(-1)
	for i := 0; i+stoiFrame <= len(x); i += hop {
		var e float64
		for k := 0; k < stoiFrame; k++ {
			v := x[i+k] * w[k]
			e += v * v
		}
		edb := 20 * math.Log10(math.Sqrt(e)+1e-12)
		energies = append(energies, edb)
		keep = append(keep, i)
		maxE = math.Max(maxE, edb)
	}
	var kept []int
	for k, e := range energies {
		if e > maxE-stoiDynRange {
			kept = append(kept, keep[k])
		}
	}
	if len(kept) == 0 {
		return nil, nil
	}
	outLen := (len(kept)-1)*hop + stoiFrame
	xo := make([]float64, outLen)
	yo := make([]float64, outLen)
	for j, at := range kept {
		for k := 0; k < stoiFrame; k++ {
			xo[j*hop+k] += x[at+k] * w[k]
			yo[j*hop+k] += y[at+k] * w[k]
		}
	}
	return xo, yo
}

// stftMag2 returns per-frame power spectra (bins 0..NFFT/2).
func stftMag2(x []float64) [][]float64 {
	const hop = stoiFrame / 2
	w := hann(stoiFrame)
	buf := make([]complex128, stoiNFFT)
	var out [][]float64
	for i := 0; i+stoiFrame <= len(x); i += hop {
		for k := range buf {
			buf[k] = 0
		}
		for k := 0; k < stoiFrame; k++ {
			buf[k] = complex(x[i+k]*w[k], 0)
		}
		fft(buf)
		p := make([]float64, stoiNFFT/2+1)
		for k := range p {
			p[k] = real(buf[k])*real(buf[k]) + imag(buf[k])*imag(buf[k])
		}
		out = append(out, p)
	}
	return out
}

// thirdOctBands returns, for each band, the [lo, hi) FFT bin range.
func thirdOctBands() [][2]int {
	nb := stoiNFFT/2 + 1
	freq := make([]float64, nb)
	for i := range freq {
		freq[i] = float64(i) * stoiFS / stoiNFFT
	}
	closest := func(f float64) int {
		best, bd := 0, math.Inf(1)
		for i, v := range freq {
			if d := math.Abs(v - f); d < bd {
				best, bd = i, d
			}
		}
		return best
	}
	bands := make([][2]int, stoiBands)
	for k := 0; k < stoiBands; k++ {
		fl := stoiMinFreq * math.Pow(2, float64(2*k-1)/6)
		fh := stoiMinFreq * math.Pow(2, float64(2*k+1)/6)
		bands[k] = [2]int{closest(fl), closest(fh)}
	}
	return bands
}

// bandEnvelopes returns env[band][frame] = sqrt(sum of power in band).
func bandEnvelopes(spec [][]float64, bands [][2]int) [][]float64 {
	env := make([][]float64, len(bands))
	for j, b := range bands {
		env[j] = make([]float64, len(spec))
		for t, p := range spec {
			var s float64
			for k := b[0]; k < b[1]; k++ {
				s += p[k]
			}
			env[j][t] = math.Sqrt(s)
		}
	}
	return env
}
