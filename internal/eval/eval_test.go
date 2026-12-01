package eval

import (
	"bytes"
	"encoding/binary"
	"math"
	"path/filepath"
	"testing"
)

func sine(n int, f, amp float64, rate int) []float64 {
	x := make([]float64, n)
	for i := range x {
		x[i] = amp * math.Sin(2*math.Pi*f*float64(i)/float64(rate))
	}
	return x
}

func near(t *testing.T, name string, got, want, tol float64) {
	t.Helper()
	if math.IsNaN(got) || math.Abs(got-want) > tol {
		t.Errorf("%s = %.4f, want %.4f ± %.4f", name, got, want, tol)
	}
}

// speechLike is a deterministic voiced-ish test signal: harmonic tones with
// a syllable-rate envelope and pauses.
func speechLike(n int, seed uint64) []float64 {
	rng := NewRNG(seed)
	x := make([]float64, n)
	f0 := 120 + 80*rng.Float64()
	for i := range x {
		t := float64(i) / SampleRate
		env := math.Max(0, math.Sin(2*math.Pi*3*t)) // 3 syllables/s, half the time silent
		var v float64
		for k := 1; k <= 15; k++ {
			v += math.Sin(2*math.Pi*f0*float64(k)*t*(1+0.02*math.Sin(2*math.Pi*0.7*t))) / float64(k)
		}
		x[i] = 0.1 * env * v
	}
	return x
}

func TestWAVRoundTrip(t *testing.T) {
	x := toF32(sine(1000, 440, 0.5, SampleRate))
	dir := t.TempDir()
	for _, asFloat := range []bool{true, false} {
		p := filepath.Join(dir, "a.wav")
		if err := WriteWAV(p, x, SampleRate, asFloat); err != nil {
			t.Fatal(err)
		}
		y, rate, err := ReadWAV(p)
		if err != nil || rate != SampleRate || len(y) != len(x) {
			t.Fatalf("float=%v: err=%v rate=%d len=%d", asFloat, err, rate, len(y))
		}
		tol := 0.0
		if !asFloat {
			tol = 1.0 / 32767
		}
		for i := range x {
			if math.Abs(float64(x[i]-y[i])) > tol {
				t.Fatalf("float=%v: sample %d: %v vs %v", asFloat, i, x[i], y[i])
			}
		}
	}
}

func TestWAVSkipsUnknownChunksAndStereo(t *testing.T) {
	var b bytes.Buffer
	le := func(v any) { binary.Write(&b, binary.LittleEndian, v) }
	b.WriteString("RIFF")
	le(uint32(0)) // size is not checked
	b.WriteString("WAVE")
	b.WriteString("FLLR")
	le(uint32(3))
	b.Write([]byte{0, 0, 0, 0}) // 3 bytes + pad
	b.WriteString("fmt ")
	le(uint32(16))
	le(uint16(1))
	le(uint16(2))
	le(uint32(48000))
	le(uint32(48000 * 4))
	le(uint16(4))
	le(uint16(16))
	b.WriteString("data")
	le(uint32(8))
	le([]int16{16384, 0, -16384, -16384})
	y, rate, err := DecodeWAV(&b)
	if err != nil || rate != 48000 || len(y) != 2 {
		t.Fatalf("err=%v rate=%d len=%d", err, rate, len(y))
	}
	near(t, "y0", float64(y[0]), 0.25, 1e-6)
	near(t, "y1", float64(y[1]), -0.5, 1e-6)
}

func TestSNRKnown(t *testing.T) {
	s := sine(48000, 300, 0.3, SampleRate)
	n := White(48000, NewRNG(1))
	g := math.Sqrt(energy(s) / energy(n) / 10) // 10 dB
	y := make([]float64, len(s))
	for i := range s {
		y[i] = s[i] + g*n[i]
	}
	near(t, "SNR", SNR(s, y), 10, 1e-9)
	if v := SNR(s, s); v < 100 {
		t.Errorf("SNR of identical signals = %.1f, want > 100", v)
	}
}

func TestSISDR(t *testing.T) {
	s := speechLike(48000, 2)
	half := append([]float64(nil), s...)
	scale(half, 0.5)
	if v := SISDR(s, half); v < 100 {
		t.Errorf("SI-SDR of scaled copy = %.1f, want > 100 (scale invariant)", v)
	}
	// Orthogonal noise at a known level: SI-SDR == SNR when <s,n> = 0.
	n := White(48000, NewRNG(3))
	ms, mn := mean(s), mean(n)
	for i := range s {
		s[i] -= ms
		n[i] -= mn
	}
	proj := 0.0
	for i := range s {
		proj += s[i] * n[i]
	}
	es := energy(s)
	for i := range n {
		n[i] -= proj / es * s[i]
	}
	g := math.Sqrt(es / energy(n) / math.Pow(10, 0.5)) // 5 dB
	y := make([]float64, len(s))
	for i := range s {
		y[i] = 2 * (s[i] + g*n[i])
	}
	near(t, "SI-SDR at 5 dB", SISDR(s, y), 5, 1e-6)
	// SNR is not scale invariant: 2*(s+n) is far from s.
	if SNR(s, y) > 0 {
		t.Errorf("SNR of 2x-scaled mix should be < 0, got %.2f", SNR(s, y))
	}
}

func TestSegSNRClampsAndRanks(t *testing.T) {
	s := speechLike(48000, 4)
	near(t, "SegSNR identical", SegSNR(s, s), segSNRMax, 1e-9)
	zero := make([]float64, len(s))
	near(t, "SegSNR zero output", SegSNR(s, zero), 0, 1e-6) // every frame exactly 0 dB
	n := White(len(s), NewRNG(5))
	mk := func(g float64) []float64 {
		y := make([]float64, len(s))
		for i := range s {
			y[i] = s[i] + g*n[i]
		}
		return y
	}
	if a, b := SegSNR(s, mk(0.01)), SegSNR(s, mk(0.1)); !(a > b) {
		t.Errorf("SegSNR should drop with more noise: %.2f vs %.2f", a, b)
	}
}

func TestEstimateLag(t *testing.T) {
	s := speechLike(30000, 6)
	for _, lag := range []int{0, 1, 123, 480, 1440, -77} {
		y := make([]float64, len(s))
		for i := range y {
			if j := i - lag; j >= 0 && j < len(s) {
				y[i] = s[j]
			}
		}
		if got := EstimateLag(s, y, MaxLagSearch); got != lag {
			t.Errorf("lag %d: got %d", lag, got)
		}
	}
}

func TestResample(t *testing.T) {
	x := sine(48000, 1000, 0.5, SampleRate)
	y := resample(x, SampleRate, 10000)
	if len(y) != 10000 {
		t.Fatalf("len %d", len(y))
	}
	ref := sine(10000, 1000, 0.5, 10000)
	mid := y[500:9500]
	if v := SNR(ref[500:9500], mid); v < 40 {
		t.Errorf("1 kHz tone after 48k->10k: SNR %.1f dB, want > 40", v)
	}
	// 7 kHz is above the new Nyquist and must be removed.
	z := resample(sine(48000, 7000, 0.5, SampleRate), SampleRate, 10000)
	if r := rms(z[500:9500]); r > 0.005 {
		t.Errorf("7 kHz leaked through: rms %.4f", r)
	}
}

func TestSTOIProperties(t *testing.T) {
	s := speechLike(3*SampleRate, 7)
	near(t, "STOI(s,s)", STOI(s, s, SampleRate), 1, 1e-6)
	scaled := append([]float64(nil), s...)
	scale(scaled, 0.3)
	near(t, "STOI scale invariant", STOI(s, scaled, SampleRate), 1, 1e-6)
	n := White(len(s), NewRNG(8))
	prev := 1.0
	for _, snr := range []float64{20, 10, 0, -10} {
		g := math.Sqrt(energy(s) / energy(n) / math.Pow(10, snr/10))
		y := make([]float64, len(s))
		for i := range s {
			y[i] = s[i] + g*n[i]
		}
		v := STOI(s, y, SampleRate)
		if !(v < prev) {
			t.Errorf("STOI should drop with SNR: %.3f at %g dB (prev %.3f)", v, snr, prev)
		}
		prev = v
	}
	// Unrelated noise is not exactly 0 (the clipping step correlates the
	// envelopes a bit) but far below speech at -10 dB SNR.
	if v := STOI(s, n, SampleRate); v > 0.5 || v > prev-0.1 {
		t.Errorf("STOI of unrelated noise = %.3f, want < 0.5 and < %.3f", v, prev-0.1)
	}
	if v := STOI(s[:1000], s[:1000], SampleRate); !math.IsNaN(v) {
		t.Errorf("too short input should give NaN, got %v", v)
	}
}

func TestMakeCaseSNRAndLayout(t *testing.T) {
	speech := toF32(speechLike(3*SampleRate, 9))
	for _, snr := range []float64{0, 10} {
		c := MakeCase("x", speech, NoiseType{Name: "white", Gen: White}, snr, NewRNG(10))
		got := 10 * math.Log10(activeLevel(c.Clean[c.SpeechStart:c.SpeechEnd])/(energy(c.NoiseSig)/float64(len(c.NoiseSig))))
		near(t, "mixed SNR", got, snr, 1e-6)
		if c.SpeechStart != int(LeadSeconds*SampleRate) || len(c.Clean)-c.SpeechEnd != int(TrailSeconds*SampleRate) {
			t.Errorf("bad layout %d %d %d", c.SpeechStart, c.SpeechEnd, len(c.Clean))
		}
		if e := energy(c.Clean[:c.SpeechStart]); e != 0 {
			t.Errorf("clean must be silent in the lead, energy %g", e)
		}
		// Speech normalized to -26 dBFS active level (unless clipping forced a rescale).
		near(t, "speech level", 10*math.Log10(activeLevel(c.Clean[c.SpeechStart:c.SpeechEnd])), SpeechRMSdBFS, 1e-6)
	}
	c := MakeCase("c", speech, NoiseType{Name: "clean"}, math.Inf(1), NewRNG(1))
	if energy(c.NoiseSig) != 0 {
		t.Error("clean case must have no noise")
	}
}

func TestCaseMetrics(t *testing.T) {
	speech := toF32(speechLike(3*SampleRate, 11))
	c := MakeCase("x", speech, NoiseType{Name: "pink", Gen: Pink}, 5, NewRNG(12))
	// "Ideal" output: clean speech + noise at -20 dB.
	y := make([]float64, len(c.Clean))
	for i := range y {
		y[i] = c.Clean[i] + 0.1*c.NoiseSig[i]
	}
	near(t, "NoiseAtt", NoiseAttenuation(&c, y), 20, 1e-6)
	near(t, "SpeechGain ideal", SpeechGain(&c, y), 0, 0.1)
	half := append([]float64(nil), c.Clean...)
	scale(half, 0.5)
	near(t, "SpeechGain half", SpeechGain(&c, half), -6.02, 0.01)
	near(t, "SpeechLevel half", SpeechLevel(&c, half), -6.02, 0.01)
	near(t, "LSD identical", LSD(c.Clean, c.Clean, c.SpeechStart, c.SpeechEnd), 0, 1e-9)
	// A 0.5 gain moves every (non-empty) bin by 6.02 dB. Use the noisy
	// signal so no bin is empty.
	halfNoisy := append([]float64(nil), c.Noisy...)
	scale(halfNoisy, 0.5)
	near(t, "LSD half", LSD(c.Noisy, halfNoisy, c.SpeechStart, c.SpeechEnd), 6.02, 0.01)
	m := Score(&c, c.Noisy, true)
	near(t, "passthrough SI-SDR imp", m.SISDRImp, 0, 1e-9)
	near(t, "passthrough NoiseAtt", m.NoiseAtt, 0, 1e-9)
	if m.Lag != 0 {
		t.Errorf("lag %d", m.Lag)
	}
}

// delayLine is a fake Denoiser: it delays the signal by lat samples and
// optionally lies about its latency.
type delayLine struct {
	buf      []float32
	lat, rep int
}

func (d *delayLine) LatencySamples() int { return d.rep }
func (d *delayLine) ProcessBuffer(out, in []float32) {
	for i, v := range in {
		d.buf = append(d.buf, v)
		out[i] = d.buf[0]
		if len(d.buf) > d.lat {
			d.buf = d.buf[1:]
		} else {
			out[i] = 0
		}
	}
}

func TestProcessAlignment(t *testing.T) {
	speech := toF32(speechLike(2*SampleRate, 13))
	c := MakeCase("x", speech, NoiseType{Name: "white", Gen: White}, 10, NewRNG(14))
	honest := Process(&delayLine{lat: 1440, rep: 1440}, c.Noisy)
	for i := range honest {
		if math.Abs(honest[i]-float64(float32(c.Noisy[i]))) > 1e-7 {
			t.Fatalf("sample %d differs after alignment", i)
		}
	}
	if m := Score(&c, honest, false); m.Lag != 0 {
		t.Errorf("honest latency: lag %d", m.Lag)
	}
	liar := Process(&delayLine{lat: 1440, rep: 960}, c.Noisy)
	if m := Score(&c, liar, false); m.Lag != 480 {
		t.Errorf("under-reported latency should show lag 480, got %d", m.Lag)
	}
}

// bandPower returns the mean power spectral density in [lo, hi) Hz.
func bandPower(x []float64, lo, hi float64) float64 {
	const nfft = 4096
	w := hann(nfft)
	var sum float64
	var cnt int
	buf := make([]complex128, nfft)
	for at := 0; at+nfft <= len(x); at += nfft / 2 {
		for k := range buf {
			buf[k] = complex(x[at+k]*w[k], 0)
		}
		fft(buf)
		for k := int(lo * nfft / SampleRate); k < int(hi*nfft/SampleRate); k++ {
			sum += real(buf[k])*real(buf[k]) + imag(buf[k])*imag(buf[k])
			cnt++
		}
	}
	return sum / float64(cnt)
}

func TestNoiseSpectraAndDeterminism(t *testing.T) {
	const n = 4 * SampleRate
	slope := func(x []float64) float64 { // dB per octave between 500-1k and 4k-8k
		return db(bandPower(x, 4000, 8000), bandPower(x, 500, 1000)) / 3
	}
	near(t, "white slope", slope(White(n, NewRNG(1))), 0, 0.5)
	near(t, "pink slope", slope(Pink(n, NewRNG(1))), -3, 0.5)
	near(t, "brown slope", slope(Brown(n, NewRNG(1))), -6, 1)
	h := Hum(n, NewRNG(1))
	if db(bandPower(h, 48, 52), bandPower(h, 70, 80)) < 30 {
		t.Error("hum should have a strong 50 Hz line")
	}
	for _, nt := range SyntheticNoises([][]float64{speechLike(n, 1), speechLike(n, 2)}) {
		a, b := nt.Gen(20000, NewRNG(42)), nt.Gen(20000, NewRNG(42))
		for i := range a {
			if a[i] != b[i] {
				t.Fatalf("%s is not deterministic", nt.Name)
			}
			if math.IsNaN(a[i]) {
				t.Fatalf("%s produced NaN", nt.Name)
			}
		}
		if rms(a) == 0 {
			t.Errorf("%s is silent", nt.Name)
		}
	}
}

func TestPlanCoversVoices(t *testing.T) {
	var utts []Utterance
	for _, v := range Voices {
		for i := range Sentences[v.Lang] {
			utts = append(utts, Utterance{ID: v.Name + string(rune('0'+i)), Voice: v})
		}
	}
	noises := SyntheticNoises(nil)
	specs := Plan(utts, noises, Config{SNRs: DefaultSNRs, UttsPerCond: len(Voices), CleanUtts: 2})
	if want := len(noises)*len(DefaultSNRs)*len(Voices) + 2; len(specs) != want {
		t.Fatalf("%d specs, want %d", len(specs), want)
	}
	voices := map[string]bool{}
	ids := map[string]bool{}
	for _, s := range specs[:len(Voices)] {
		voices[utts[s.Utt].Voice.Name] = true
	}
	for _, s := range specs {
		if ids[s.ID] {
			t.Errorf("duplicate case id %s", s.ID)
		}
		ids[s.ID] = true
	}
	if len(voices) != len(Voices) {
		t.Errorf("one condition covers %d voices, want %d", len(voices), len(Voices))
	}
}
