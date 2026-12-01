package eval

import (
	"math"
)

// Denoiser is what the evaluation needs from a noise suppressor. It is
// satisfied by *denoise.Suppressor. ProcessBuffer must accept any buffer
// length and delay the signal by exactly LatencySamples() samples.
type Denoiser interface {
	ProcessBuffer(out, in []float32)
	LatencySamples() int
}

// BlockSize is the buffer size used to feed the denoiser. It is not a
// multiple of the 480-sample frame on purpose, like a real audio callback.
const BlockSize = 512

// Process runs x through d in BlockSize chunks and returns the output
// aligned with x: the input is followed by LatencySamples() zeros and the
// first LatencySamples() output samples are dropped.
func Process(d Denoiser, x []float64) []float64 {
	lat := d.LatencySamples()
	in := make([]float32, len(x)+lat)
	for i, v := range x {
		in[i] = float32(v)
	}
	out := make([]float32, len(in))
	for i := 0; i < len(in); i += BlockSize {
		j := min(i+BlockSize, len(in))
		d.ProcessBuffer(out[i:j], in[i:j])
	}
	return toF64(out[lat:])
}

// Metrics are the scores of one case. "In" values compare the noisy input
// to the clean speech, "Out" values compare the denoised output.
type Metrics struct {
	SNRIn, SNROut       float64
	SegSNRIn, SegSNROut float64
	SISDRIn, SISDROut   float64
	SISDRImp            float64 // SISDROut - SISDRIn
	NoiseAtt            float64 // noise-only attenuation, dB (0 for a passthrough)
	SpeechGain          float64 // dB, 0 = speech kept at its level
	SpeechLevel         float64 // dB, energy change on speech frames vs clean
	LSDIn, LSDOut       float64
	STOIIn, STOIOut     float64
	// Lag is the residual delay (samples) between the clean speech and the
	// aligned output, measured by cross-correlation. It must be 0 if
	// LatencySamples() is honest.
	Lag int
}

// MaxLagSearch is the cross-correlation search range (+/- 50 ms).
const MaxLagSearch = SampleRate / 20

// Score computes all metrics for case c with aligned output y. If withSTOI
// is false, STOI fields are NaN (STOI is the slowest metric).
func Score(c *Case, y []float64, withSTOI bool) Metrics {
	m := Metrics{
		SNRIn:       SNR(c.Clean, c.Noisy),
		SNROut:      SNR(c.Clean, y),
		SegSNRIn:    SegSNR(c.Clean, c.Noisy),
		SegSNROut:   SegSNR(c.Clean, y),
		SISDRIn:     SISDR(c.Clean, c.Noisy),
		SISDROut:    SISDR(c.Clean, y),
		SpeechGain:  SpeechGain(c, y),
		SpeechLevel: SpeechLevel(c, y),
		LSDIn:       LSD(c.Clean, c.Noisy, c.SpeechStart, c.SpeechEnd),
		LSDOut:      LSD(c.Clean, y, c.SpeechStart, c.SpeechEnd),
		STOIIn:      math.NaN(),
		STOIOut:     math.NaN(),
	}
	m.SISDRImp = m.SISDROut - m.SISDRIn
	if math.IsInf(c.SNR, 1) {
		m.NoiseAtt = math.NaN() // no noise to attenuate
	} else {
		m.NoiseAtt = NoiseAttenuation(c, y)
	}
	if withSTOI {
		a, b := c.SpeechStart, c.SpeechEnd
		m.STOIIn = STOI(c.Clean[a:b], c.Noisy[a:b], SampleRate)
		m.STOIOut = STOI(c.Clean[a:b], y[a:b], SampleRate)
	}
	m.Lag = EstimateLag(c.Clean, y, MaxLagSearch)
	return m
}
