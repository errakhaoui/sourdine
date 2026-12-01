package denoise

import (
	"errors"
	"math"
)

// Narrowband path (docs/denoise.md, "Bluetooth headsets").
//
// A Bluetooth headset in a call (HFP) sends 16 kHz (mSBC) or 8 kHz (CVSD)
// compressed audio: nothing above 8 kHz. RNNoise is trained on full-band
// 48 kHz speech and reads such a signal as "not voice", so it erased it.
// The narrowband Processor runs a 16 kHz model (GTCRN) instead:
//
//	48 kHz frame (480) ─► low-pass + /3 ─► 160 @16k ─► model ─► FIFO ─►
//	160 @16k ─► x3 + low-pass ─► 480 @48k
//
// The model emits audio in its own chunks (GTCRN: 256 samples once its
// 512-sample window is full), so its output goes through a FIFO pre-filled
// with modelPrime zeros: one 160-sample frame can always be read. The total
// delay is constant and exact, see DelaySamples.

// NarrowRate is the internal sample rate of the narrowband path.
const NarrowRate = 16000

const (
	nbRatio = SampleRate / NarrowRate // 3
	nbFrame = FrameSize / nbRatio     // 160 samples @16k per 10 ms
	// rsTaps is the length of the anti-alias / anti-image FIR at 48 kHz.
	// (rsTaps-1)/2 is a multiple of 3 so the decimator delay is a whole
	// number of 16 kHz samples.
	rsTaps  = 145
	rsDelay = (rsTaps - 1) / 2 // 72 samples @48k = 1.5 ms per stage
	// rsCutoff is the FIR cutoff in Hz (passband ~6.5 kHz, stopband 8 kHz).
	rsCutoff = 7200
)

// nbModel is a streaming 16 kHz speech-enhancement model.
type nbModel interface {
	// Run pushes 16 kHz samples and returns the enhanced samples ready so
	// far (any count; may be 0). The returned slice is only valid until the
	// next call.
	Run(in []float32) []float32
	// Prime is the number of zeros the FIFO needs so that nbFrame samples
	// can always be read after each Run of nbFrame samples.
	Prime() int
	// Lag is the delay (16 kHz samples) of the model's output stream
	// relative to its input stream (0 for GTCRN: output n is input n).
	Lag() int
	Close() error
}

// rsKernel is the shared Kaiser-windowed sinc low-pass (unity DC gain).
var rsKernel = func() [rsTaps]float32 {
	var h [rsTaps]float32
	const beta = 7.0
	fc := float64(rsCutoff) / SampleRate
	var sum float64
	tmp := make([]float64, rsTaps)
	for i := range tmp {
		n := float64(i - rsDelay)
		s := 2 * fc
		if n != 0 {
			s = math.Sin(2*math.Pi*fc*n) / (math.Pi * n)
		}
		r := n / rsDelay
		w := bessel0(beta*math.Sqrt(math.Max(0, 1-r*r))) / bessel0(beta)
		tmp[i] = s * w
		sum += tmp[i]
	}
	for i := range tmp {
		h[i] = float32(tmp[i] / sum)
	}
	return h
}()

func bessel0(x float64) float64 {
	s, t := 1.0, 1.0
	for k := 1; k < 50; k++ {
		t *= (x / 2) / float64(k)
		s += t * t
	}
	return s
}

// Narrowband is a Processor that denoises at 16 kHz with a streaming model.
// It never allocates in Process (apart from what the model runtime does).
type Narrowband struct {
	m nbModel

	// Decimator: the last rsTaps-1 input samples (48k) + the new frame.
	dhist [rsTaps - 1 + FrameSize]float32
	// Interpolator: the last (rsTaps-1)/3+1 16k samples + the new frame.
	ihist [rsDelay*2/nbRatio + nbFrame]float32

	in16 [nbFrame]float32
	// fifo holds model output waiting to be played (16 kHz).
	fifo       []float32
	head, size int

	vad float32
}

// newNarrowband wraps a model. The Narrowband owns m.
func newNarrowband(m nbModel) *Narrowband {
	n := &Narrowband{m: m}
	n.fifo = make([]float32, m.Prime()+4*nbFrame+4096)
	n.size = m.Prime() // zeros
	return n
}

// DelaySamples is the exact delay (48 kHz samples) from Process input to
// output: decimator + model FIFO + model lag + interpolator.
func (n *Narrowband) DelaySamples() int {
	return rsDelay + nbRatio*(n.m.Prime()+n.m.Lag()) + rsDelay
}

// Process implements Processor.
func (n *Narrowband) Process(out, in []float32) float32 {
	h := &rsKernel
	// 1. Decimate 480 -> 160: y[m] = sum_j h[j] x[3m-j].
	const keep = rsTaps - 1
	copy(n.dhist[keep:], in[:FrameSize])
	var inSq float64
	for m := 0; m < nbFrame; m++ {
		base := keep + nbRatio*m // index of x[3m]
		var acc float32
		for j := 0; j < rsTaps; j++ {
			acc += h[j] * n.dhist[base-j]
		}
		n.in16[m] = acc
		inSq += float64(acc) * float64(acc)
	}
	copy(n.dhist[:keep], n.dhist[FrameSize:])

	// 2. Model, then FIFO.
	for _, v := range n.m.Run(n.in16[:]) {
		if n.size == len(n.fifo) { // cannot happen with a sane model
			break
		}
		n.fifo[(n.head+n.size)%len(n.fifo)] = v
		n.size++
	}
	const ik = rsDelay * 2 / nbRatio // 16k history needed (48)
	var outSq float64
	for m := 0; m < nbFrame; m++ {
		var v float32
		if n.size > 0 {
			v = n.fifo[n.head]
			n.head = (n.head + 1) % len(n.fifo)
			n.size--
		}
		n.ihist[ik+m] = v
		outSq += float64(v) * float64(v)
	}

	// 3. Interpolate 160 -> 480: z[t] = 3 * sum_j h[j] u[t-j], u[3m]=y[m].
	// Output t = 480f + k uses u at 48k indices t-j that are multiples of 3.
	for k := 0; k < FrameSize; k++ {
		var acc float32
		// j such that (k - j) % 3 == 0, i.e. j = k%3, k%3+3, ...
		for j := k % nbRatio; j < rsTaps; j += nbRatio {
			idx := ik + (k-j)/nbRatio // 16k index (k-j is a multiple of 3)
			acc += h[j] * n.ihist[idx]
		}
		out[k] = nbRatio * acc
	}
	copy(n.ihist[:ik], n.ihist[nbFrame:])

	// VAD proxy: the share of energy the model keeps (a mask average),
	// smoothed. The model has no VAD output of its own.
	v := float32(0)
	if inSq > 1e-7*nbFrame { // ~ -70 dBFS
		v = float32(math.Min(1, math.Sqrt(outSq/inSq)))
	}
	n.vad += 0.3 * (v - n.vad)
	return n.vad
}

// Close implements Processor.
func (n *Narrowband) Close() error {
	if n.m == nil {
		return nil
	}
	err := n.m.Close()
	n.m = nil
	return err
}

// ErrNoNarrowband is returned where no narrowband model runtime exists
// (non-macOS builds for now).
var ErrNoNarrowband = errors.New("denoise: narrowband model not available on this platform")

// NewNarrowband returns the narrowband Processor (GTCRN, 16 kHz) for
// Bluetooth headsets and other band-limited microphones.
func NewNarrowband() (*Narrowband, error) {
	m, err := newGTCRN()
	if err != nil {
		return nil, err
	}
	return newNarrowband(m), nil
}

// NarrowbandMaxRate is the highest device rate treated as narrowband:
// a mic that runs at 24 kHz or less has nothing above 12 kHz, and HFP
// headsets run at 8 or 16 kHz.
const NarrowbandMaxRate = 24000

// NarrowbandMaxBandwidth: a mic whose measured bandwidth is at most this
// (Hz) is narrowband, whatever rate the stream runs at.
const NarrowbandMaxBandwidth = 8500

// IsNarrowband reports whether a microphone should use the narrowband
// model. rate is the device's native rate (0 if unknown); bandwidthHz is
// the measured audio bandwidth (0 if unknown, see Bandwidth).
func IsNarrowband(rate, bandwidthHz float64) bool {
	if rate > 0 && rate <= NarrowbandMaxRate {
		return true
	}
	return bandwidthHz > 0 && bandwidthHz <= NarrowbandMaxBandwidth
}

// ForInput returns the Processor suited to a microphone: the narrowband
// model for band-limited inputs (see IsNarrowband), RNNoise otherwise. If
// the narrowband model is not available it falls back to RNNoise.
func ForInput(rate, bandwidthHz float64) (Processor, error) {
	if IsNarrowband(rate, bandwidthHz) {
		if p, err := NewNarrowband(); err == nil {
			return p, nil
		}
	}
	return NewRNNoise()
}

// Bandwidth estimates the audio bandwidth (Hz) of 48 kHz audio x: the
// frequency below which 99.9% of the energy lies (-30 dB), from an
// averaged power spectrum. It returns 0 if x is too short or silent.
func Bandwidth(x []float32) float64 {
	const nfft = 1024
	if len(x) < nfft {
		return 0
	}
	spec := make([]float64, nfft/2+1)
	re := make([]float64, nfft)
	im := make([]float64, nfft)
	frames := 0
	for off := 0; off+nfft <= len(x); off += nfft / 2 {
		for i := 0; i < nfft; i++ {
			w := 0.5 - 0.5*math.Cos(2*math.Pi*float64(i)/nfft)
			re[i], im[i] = float64(x[off+i])*w, 0
		}
		fft64(re, im)
		for k := range spec {
			spec[k] += re[k]*re[k] + im[k]*im[k]
		}
		frames++
	}
	var total float64
	for _, v := range spec[1:] {
		total += v
	}
	if total < 1e-6*float64(frames) {
		return 0
	}
	var acc float64
	for k := 1; k < len(spec); k++ {
		acc += spec[k]
		if acc >= 0.999*total {
			return float64(k) * SampleRate / nfft
		}
	}
	return SampleRate / 2
}

// fft64 is an in-place radix-2 FFT (len must be a power of two).
func fft64(re, im []float64) {
	n := len(re)
	for i, j := 1, 0; i < n; i++ {
		bit := n >> 1
		for ; j&bit != 0; bit >>= 1 {
			j ^= bit
		}
		j ^= bit
		if i < j {
			re[i], re[j] = re[j], re[i]
			im[i], im[j] = im[j], im[i]
		}
	}
	for size := 2; size <= n; size <<= 1 {
		ang := -2 * math.Pi / float64(size)
		for s := 0; s < n; s += size {
			for k := 0; k < size/2; k++ {
				c, si := math.Cos(ang*float64(k)), math.Sin(ang*float64(k))
				a, b := s+k, s+k+size/2
				tr := re[b]*c - im[b]*si
				ti := re[b]*si + im[b]*c
				re[b], im[b] = re[a]-tr, im[a]-ti
				re[a] += tr
				im[a] += ti
			}
		}
	}
}
