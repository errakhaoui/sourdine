package eval

import (
	"math"
	"math/rand/v2"
)

// Mix layout (in seconds).
const (
	LeadSeconds  = 2.0 // noise-only before the speech
	TrailSeconds = 1.5 // noise-only after the speech
	// SpeechRMSdBFS is the level the clean speech is normalized to,
	// measured over its active (non-silent) frames.
	SpeechRMSdBFS = -26.0
)

// Case is one test item: clean speech placed in the middle of a noise
// signal at a given SNR. All slices have the same length.
type Case struct {
	ID        string
	Utterance string
	Noise     string
	SNR       float64 // requested SNR in dB; +Inf means no noise
	Clean     []float64
	NoiseSig  []float64 // the scaled noise actually added
	Noisy     []float64 // Clean + NoiseSig
	// SpeechStart/SpeechEnd delimit the speech clip inside the signal;
	// everything outside is noise only.
	SpeechStart, SpeechEnd int
}

// activeLevel returns the mean power of the frames of x whose power is
// within 40 dB of the loudest frame (20 ms frames). This ignores pauses.
func activeLevel(x []float64) float64 {
	const fl = SampleRate / 50
	var pw []float64
	maxp := 0.0
	for i := 0; i+fl <= len(x); i += fl {
		p := energy(x[i:i+fl]) / fl
		pw = append(pw, p)
		maxp = math.Max(maxp, p)
	}
	var sum float64
	var n int
	for _, p := range pw {
		if p > maxp*1e-4 {
			sum += p
			n++
		}
	}
	if n == 0 {
		return 0
	}
	return sum / float64(n)
}

// MakeCase builds a case. SNR is defined as
//
//	SNR = 10 log10( P_speech / P_noise )
//
// where P_speech is the mean power of the clean speech over its active
// frames (pauses excluded, see activeLevel) and P_noise is the mean power
// of the noise over the whole mixture. snr = +Inf gives a clean case
// (no noise added). If the mix would clip, everything is scaled down.
func MakeCase(id string, speech []float32, noise NoiseType, snr float64, rng *rand.Rand) Case {
	lead := int(LeadSeconds * SampleRate)
	trail := int(TrailSeconds * SampleRate)
	n := lead + len(speech) + trail
	c := Case{ID: id, Noise: noise.Name, SNR: snr, SpeechStart: lead, SpeechEnd: lead + len(speech)}
	c.Clean = make([]float64, n)
	for i, v := range speech {
		c.Clean[lead+i] = float64(v)
	}
	ps := activeLevel(c.Clean[c.SpeechStart:c.SpeechEnd])
	if ps > 0 {
		scale(c.Clean, math.Sqrt(math.Pow(10, SpeechRMSdBFS/10)/ps))
		ps = activeLevel(c.Clean[c.SpeechStart:c.SpeechEnd])
	}
	c.NoiseSig = make([]float64, n)
	if !math.IsInf(snr, 1) && noise.Gen != nil {
		nz := noise.Gen(n, rng)
		pn := energy(nz) / float64(n)
		if pn > 0 {
			g := math.Sqrt(ps / math.Pow(10, snr/10) / pn)
			for i := range nz {
				c.NoiseSig[i] = nz[i] * g
			}
		}
	}
	c.Noisy = make([]float64, n)
	peak := 0.0
	for i := range c.Noisy {
		c.Noisy[i] = c.Clean[i] + c.NoiseSig[i]
		peak = math.Max(peak, math.Abs(c.Noisy[i]))
	}
	if peak > 0.98 {
		g := 0.98 / peak
		scale(c.Clean, g)
		scale(c.NoiseSig, g)
		scale(c.Noisy, g)
	}
	return c
}
