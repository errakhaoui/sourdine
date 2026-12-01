package eval

import (
	"fmt"
	"math"
	"math/rand/v2"
	"sort"
)

// A NoiseGen makes n samples of noise at 48 kHz. The level is arbitrary:
// the mixer rescales it to the requested SNR. The same rng seed always
// gives the same samples.
type NoiseGen func(n int, rng *rand.Rand) []float64

// NoiseType is a named noise generator.
type NoiseType struct {
	Name       string
	Stationary bool   // true for steady noises (white, pink, brown, hum, fan)
	Desc       string // one-line description for the report
	Gen        NoiseGen
}

// NewRNG returns a deterministic generator for a seed.
func NewRNG(seed uint64) *rand.Rand {
	return rand.New(rand.NewPCG(seed, seed^0x9E3779B97F4A7C15))
}

// SyntheticNoises returns the built-in noise types. babble holds long
// speech tracks (one per talker) used for the "babble" and "cafe" noises;
// if it is empty those two types are omitted.
func SyntheticNoises(babble [][]float64) []NoiseType {
	nt := []NoiseType{
		{"white", true, "white Gaussian noise (flat spectrum)", White},
		{"pink", true, "pink noise (-3 dB/octave), like rain or room hiss", Pink},
		{"brown", true, "brown noise (-6 dB/octave), rumble", Brown},
		{"hum", true, "50 Hz mains hum with 20 harmonics", Hum},
		{"fan", true, "fan/HVAC: low-passed noise, slow modulation, blade tone", Fan},
		{"keyboard", false, "keyboard typing: random click transients in bursts", Keyboard},
	}
	if len(babble) > 0 {
		nt = append(nt,
			NoiseType{"babble", false, fmt.Sprintf("babble: %d other `say` talkers at once", len(babble)), Babble(babble)},
			NoiseType{"cafe", false, "cafe: babble + room rumble + dish clinks", Cafe(babble)},
		)
	}
	nt = append(nt,
		NoiseType{"bark", false, "intermittent dog-bark-like harmonic bursts", Bark},
		NoiseType{"siren", false, "siren wail sweeping 500-1400 Hz", Siren},
	)
	return nt
}

// RecordedNoise wraps a real noise recording: each call takes a random
// excerpt (looping if needed).
func RecordedNoise(name, desc string, rec []float64) NoiseType {
	return NoiseType{Name: name, Desc: desc, Gen: func(n int, rng *rand.Rand) []float64 {
		return excerpt(rec, n, rng)
	}}
}

func excerpt(rec []float64, n int, rng *rand.Rand) []float64 {
	out := make([]float64, n)
	if len(rec) == 0 {
		return out
	}
	off := rng.IntN(len(rec))
	for i := range out {
		out[i] = rec[(off+i)%len(rec)]
	}
	return out
}

// White is white Gaussian noise.
func White(n int, rng *rand.Rand) []float64 {
	x := make([]float64, n)
	for i := range x {
		x[i] = rng.NormFloat64()
	}
	return x
}

// Pink is pink noise using Paul Kellet's refined filter (accurate to
// +/-0.05 dB above 9 Hz at 44.1/48 kHz).
func Pink(n int, rng *rand.Rand) []float64 {
	x := make([]float64, n)
	var b0, b1, b2, b3, b4, b5, b6 float64
	for i := range x {
		w := rng.NormFloat64()
		b0 = 0.99886*b0 + w*0.0555179
		b1 = 0.99332*b1 + w*0.0750759
		b2 = 0.96900*b2 + w*0.1538520
		b3 = 0.86650*b3 + w*0.3104856
		b4 = 0.55000*b4 + w*0.5329522
		b5 = -0.7616*b5 - w*0.0168980
		x[i] = b0 + b1 + b2 + b3 + b4 + b5 + b6 + w*0.5362
		b6 = w * 0.115926
	}
	return x
}

// Brown is brown (red) noise: leaky-integrated white noise, high-passed at
// 20 Hz to remove DC drift.
func Brown(n int, rng *rand.Rand) []float64 {
	x := make([]float64, n)
	var y float64
	for i := range x {
		y = 0.999*y + 0.05*rng.NormFloat64()
		x[i] = y
	}
	filter(x, newBiquad("highpass", 20, 0.707, SampleRate))
	return x
}

// Hum is 50 Hz mains hum: 20 harmonics (odd ones stronger, like a
// transformer buzz), random phases, slight amplitude wobble and a very
// low white floor.
func Hum(n int, rng *rand.Rand) []float64 {
	x := make([]float64, n)
	const f0 = 50.0
	type h struct{ amp, ph float64 }
	hs := make([]h, 20)
	for k := range hs {
		m := float64(k + 1)
		a := 1 / m
		if (k+1)%2 == 1 {
			a *= 1.6
		}
		hs[k] = h{a, rng.Float64() * 2 * math.Pi}
	}
	wob := rng.Float64() * 2 * math.Pi
	for i := range x {
		t := float64(i) / SampleRate
		var v float64
		for k, hh := range hs {
			v += hh.amp * math.Sin(2*math.Pi*f0*float64(k+1)*t+hh.ph)
		}
		v *= 1 + 0.05*math.Sin(2*math.Pi*0.5*t+wob)
		x[i] = v + 0.002*rng.NormFloat64()
	}
	return x
}

// Fan is fan/HVAC noise: low-passed noise with slow amplitude modulation,
// a weak blade-pass tone and some broadband air hiss.
func Fan(n int, rng *rand.Rand) []float64 {
	body := White(n, rng)
	filter(body, newBiquad("lowpass", 700, 0.707, SampleRate), newBiquad("lowpass", 700, 0.707, SampleRate),
		newBiquad("highpass", 40, 0.707, SampleRate))
	hiss := Pink(n, rng)
	filter(hiss, newBiquad("highpass", 2000, 0.707, SampleRate))
	nb, nh := rms(body), rms(hiss)
	blade := 80 + 40*rng.Float64()
	p1, p2, p3 := rng.Float64()*6.28, rng.Float64()*6.28, rng.Float64()*6.28
	x := make([]float64, n)
	for i := range x {
		t := float64(i) / SampleRate
		g := 1 + 0.15*math.Sin(2*math.Pi*0.23*t+p1) + 0.1*math.Sin(2*math.Pi*0.07*t+p2)
		tone := 0.25*math.Sin(2*math.Pi*blade*t+p3) + 0.1*math.Sin(4*math.Pi*blade*t)
		x[i] = g * (body[i]/nb + 0.3*hiss[i]/nh + tone)
	}
	return x
}

// Keyboard is typing noise: bursts of keystrokes (about 8 keys/s) with
// pauses; each key is a short press click and a quieter release click.
func Keyboard(n int, rng *rand.Rand) []float64 {
	x := make([]float64, n)
	for i := range x {
		x[i] = 1e-4 * rng.NormFloat64()
	}
	t := 0.05 + 0.2*rng.Float64()
	end := float64(n) / SampleRate
	burstEnd := t + 1.5 + 2*rng.Float64()
	for t < end {
		amp := 0.5 + 0.5*rng.Float64()
		addClick(x, int(t*SampleRate), amp, rng)
		addClick(x, int((t+0.06+0.06*rng.Float64())*SampleRate), 0.4*amp, rng)
		t += 0.08 + 0.15*rng.ExpFloat64()*0.5
		if t > burstEnd {
			t += 0.4 + 1.0*rng.Float64()
			burstEnd = t + 1.5 + 2*rng.Float64()
		}
	}
	return x
}

func addClick(x []float64, at int, amp float64, rng *rand.Rand) {
	const length = 960 // 20 ms
	if at < 0 || at >= len(x) {
		return
	}
	n := min(length, len(x)-at)
	click := make([]float64, n)
	thump := make([]float64, n)
	for i := range click {
		w := rng.NormFloat64()
		click[i] = w
		thump[i] = w
	}
	filter(click, newBiquad("bandpass", 2000+3000*rng.Float64(), 1, SampleRate))
	filter(thump, newBiquad("bandpass", 150+150*rng.Float64(), 2, SampleRate))
	tc := (1.5 + 2*rng.Float64()) * 1e-3 * SampleRate
	tt := 6e-3 * SampleRate
	for i := 0; i < n; i++ {
		fi := float64(i)
		x[at+i] += amp * (3*click[i]*math.Exp(-fi/tc) + 2*thump[i]*math.Exp(-fi/tt))
	}
}

// Babble mixes all talker tracks at equal level, each starting at a random
// offset, which sounds like a crowd of several people talking.
func Babble(tracks [][]float64) NoiseGen {
	return func(n int, rng *rand.Rand) []float64 {
		x := make([]float64, n)
		for _, tr := range tracks {
			e := excerpt(tr, n, rng)
			r := rms(tr)
			if r == 0 {
				continue
			}
			for i := range x {
				x[i] += e[i] / r
			}
		}
		return x
	}
}

// Cafe is babble plus room rumble and occasional dish/cutlery clinks.
func Cafe(tracks [][]float64) NoiseGen {
	bab := Babble(tracks)
	return func(n int, rng *rand.Rand) []float64 {
		b := bab(n, rng)
		room := Brown(n, rng)
		br, rr := rms(b), rms(room)
		x := make([]float64, n)
		for i := range x {
			x[i] = b[i]/br + 0.5*room[i]/rr
		}
		// Clinks: about one every 1.5 s, sums of decaying high partials.
		for t := rng.Float64() * 0.8; t < float64(n)/SampleRate; t += 0.3 + 2.4*rng.Float64() {
			at := int(t * SampleRate)
			f := 2000 + 3000*rng.Float64()
			tau := (0.04 + 0.1*rng.Float64()) * SampleRate
			amp := 1 + 2*rng.Float64()
			for i := 0; at+i < len(x) && i < int(5*tau); i++ {
				ti := float64(i) / SampleRate
				env := math.Exp(-float64(i) / tau)
				x[at+i] += amp * env * (math.Sin(2*math.Pi*f*ti) + 0.6*math.Sin(2*math.Pi*f*2.76*ti) + 0.3*math.Sin(2*math.Pi*f*5.4*ti))
			}
		}
		return x
	}
}

// Bark is a dog-bark-like noise: groups of 1-3 short harmonic bursts with a
// falling pitch and a noisy component, separated by quiet gaps.
func Bark(n int, rng *rand.Rand) []float64 {
	x := make([]float64, n)
	for i := range x {
		x[i] = 1e-4 * rng.NormFloat64()
	}
	end := float64(n) / SampleRate
	for t := 0.1 + 0.4*rng.Float64(); t < end; t += 1.2 + 2*rng.Float64() {
		barks := 1 + rng.IntN(3)
		bt := t
		for b := 0; b < barks; b++ {
			addBark(x, int(bt*SampleRate), rng)
			bt += 0.25 + 0.15*rng.Float64()
		}
	}
	return x
}

func addBark(x []float64, at int, rng *rand.Rand) {
	dur := 0.12 + 0.13*rng.Float64()
	n := int(dur * SampleRate)
	f0 := 450 + 250*rng.Float64()
	noise := make([]float64, n)
	for i := range noise {
		noise[i] = rng.NormFloat64()
	}
	filter(noise, newBiquad("bandpass", 1200, 0.8, SampleRate))
	var ph float64
	for i := 0; i < n && at+i < len(x); i++ {
		u := float64(i) / float64(n)
		env := math.Min(1, u/0.06) * math.Exp(-3*u)
		f := f0 * (1 - 0.4*u)
		ph += 2 * math.Pi * f / SampleRate
		var v float64
		for k := 1; k <= 8; k++ {
			v += math.Sin(float64(k)*ph) / float64(k)
		}
		x[at+i] += env * (v + 0.5*noise[i])
	}
}

// Siren is an emergency-siren wail: a continuous tone (with two
// harmonics) sweeping between about 500 and 1400 Hz every ~3 s.
func Siren(n int, rng *rand.Rand) []float64 {
	x := make([]float64, n)
	period := 2.5 + rng.Float64()
	p0 := rng.Float64() * 2 * math.Pi
	var ph float64
	for i := range x {
		t := float64(i) / SampleRate
		f := 950 + 450*math.Sin(2*math.Pi*t/period+p0)
		ph += 2 * math.Pi * f / SampleRate
		x[i] = math.Sin(ph) + 0.4*math.Sin(2*ph) + 0.2*math.Sin(3*ph) + 0.01*rng.NormFloat64()
	}
	return x
}

// NoiseNames returns the names of the given noise types, sorted.
func NoiseNames(nts []NoiseType) []string {
	s := make([]string, len(nts))
	for i, n := range nts {
		s[i] = n.Name
	}
	sort.Strings(s)
	return s
}
