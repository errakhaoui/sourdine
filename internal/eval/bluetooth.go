package eval

import (
	"math"
	"math/rand/v2"
)

// Channel is a transmission channel applied to a case after mixing: what a
// Bluetooth headset in a call (HFP) does to the microphone signal before
// the app sees it again at 48 kHz.
//
//	noisy ─► AGC-like level drift ─► down to Rate ─► μ-law 8 bit ─►
//	packet loss + concealment ─► back up to 48 kHz
//
// The clean reference and the noise reference go through the linear part
// only (level drift + band limit): a denoiser cannot undo the band limit,
// so it is not counted as damage, while codec noise and lost packets are.
type Channel struct {
	Name     string
	Rate     int     // codec sample rate: 16000 (mSBC, wide-band) or 8000 (CVSD)
	MuLaw    bool    // 8-bit μ-law companding (codec-like quantization)
	Loss     float64 // packet loss probability
	PacketMs float64 // packet length (mSBC: 7.5 ms)
	LevelDB  float64 // peak level drift, dB (slow, AGC-like)
	Desc     string
}

// BTChannels are the Bluetooth HFP channels of the report.
var BTChannels = []Channel{
	{Name: "bt16", Rate: 16000, MuLaw: true, Loss: 0.02, PacketMs: 7.5, LevelDB: 4,
		Desc: "HFP wide-band (mSBC-like): 16 kHz, μ-law 8 bit, 2% lost 7.5 ms packets (repeat+fade concealment), ±4 dB slow level drift"},
	{Name: "bt8", Rate: 8000, MuLaw: true, Loss: 0.02, PacketMs: 7.5, LevelDB: 4,
		Desc: "HFP narrow-band (CVSD-like): 8 kHz, μ-law 8 bit, 2% lost packets, ±4 dB level drift"},
}

// ApplyChannel degrades c in place through ch (see Channel).
func ApplyChannel(c *Case, ch Channel, rng *rand.Rand) {
	n := len(c.Noisy)
	// Slow level drift (two sines, like an AGC pumping), same on all parts.
	f1, f2 := 0.15+0.2*rng.Float64(), 0.6+0.4*rng.Float64()
	p1, p2 := 2*math.Pi*rng.Float64(), 2*math.Pi*rng.Float64()
	gain := make([]float64, n)
	for i := range gain {
		t := float64(i) / SampleRate
		d := ch.LevelDB * (0.7*math.Sin(2*math.Pi*f1*t+p1) + 0.3*math.Sin(2*math.Pi*f2*t+p2))
		gain[i] = math.Pow(10, d/20)
	}
	lin := func(x []float64) []float64 {
		y := make([]float64, n)
		for i := range x {
			y[i] = x[i] * gain[i]
		}
		y = resample(y, SampleRate, ch.Rate)
		return fit(resample(y, ch.Rate, SampleRate), n)
	}
	c.Clean = lin(c.Clean)
	c.NoiseSig = lin(c.NoiseSig)

	y := make([]float64, n)
	for i := range y {
		y[i] = c.Noisy[i] * gain[i]
	}
	y = resample(y, SampleRate, ch.Rate)
	if ch.MuLaw {
		for i, v := range y {
			y[i] = muLaw8(v)
		}
	}
	if ch.Loss > 0 && ch.PacketMs > 0 {
		pk := int(ch.PacketMs * float64(ch.Rate) / 1000)
		fade := 1.0
		for s := pk; s+pk <= len(y); s += pk {
			if rng.Float64() < ch.Loss {
				// Concealment: repeat the previous packet, fading out.
				fade *= 0.5
				for i := 0; i < pk; i++ {
					y[s+i] = y[s-pk+i] * fade
				}
			} else {
				fade = 1
			}
		}
	}
	c.Noisy = fit(resample(y, ch.Rate, SampleRate), n)
	c.Noise = ch.Name + ":" + c.Noise
	c.ID = ch.Name + "_" + c.ID
}

func fit(x []float64, n int) []float64 {
	if len(x) >= n {
		return x[:n]
	}
	return append(x, make([]float64, n-len(x))...)
}

// muLaw8 quantizes v (in [-1, 1]) like G.711 μ-law: 8 bits, companded.
func muLaw8(v float64) float64 {
	const mu = 255
	s := 1.0
	if v < 0 {
		s, v = -1, -v
	}
	v = math.Min(v, 1)
	c := math.Log1p(mu*v) / math.Log1p(mu) // 0..1
	c = math.Round(c*127) / 127
	return s * (math.Pow(1+mu, c) - 1) / mu
}
