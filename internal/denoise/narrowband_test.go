package denoise

import (
	"fmt"
	"math"
	"math/rand/v2"
	"os"
	"sort"
	"strconv"
	"strings"
	"testing"
	"time"

	"sourdine/internal/eval"
)

func newNB(t testing.TB) *Narrowband {
	t.Helper()
	p, err := NewNarrowband()
	if err != nil {
		t.Skipf("narrowband model unavailable: %v", err)
	}
	return p
}

// The resampling chain alone (identity model) must be transparent below
// 6 kHz and have exactly the delay it reports.
type identityModel struct{ buf [nbFrame]float32 }

func (m *identityModel) Run(in []float32) []float32 { copy(m.buf[:], in); return m.buf[:len(in)] }
func (*identityModel) Prime() int                   { return 0 }
func (*identityModel) Lag() int                     { return 0 }
func (*identityModel) Close() error                 { return nil }

func TestNarrowbandResamplerExact(t *testing.T) {
	p := newNarrowband(&identityModel{})
	d := p.DelaySamples()
	n := SampleRate
	x := make([]float32, n)
	for i := range x {
		ti := float64(i) / SampleRate
		x[i] = float32(0.3*math.Sin(2*math.Pi*440*ti) + 0.2*math.Sin(2*math.Pi*3100*ti) + 0.1*math.Sin(2*math.Pi*5900*ti))
	}
	y := make([]float32, n)
	for i := 0; i+FrameSize <= n; i += FrameSize {
		p.Process(y[i:i+FrameSize], x[i:i+FrameSize])
	}
	var e, s float64
	for i := 2000; i < n; i++ {
		r := float64(y[i]) - float64(x[i-d])
		e += r * r
		s += float64(x[i-d]) * float64(x[i-d])
	}
	if snr := 10 * math.Log10(s/e); snr < 40 {
		t.Fatalf("resampler round trip SNR %.1f dB (delay %d), want > 40", snr, d)
	}
	// 12 kHz must be removed (anti-alias).
	for i := range x {
		x[i] = float32(0.5 * math.Sin(2*math.Pi*12000*float64(i)/SampleRate))
	}
	for i := 0; i+FrameSize <= n; i += FrameSize {
		p.Process(y[i:i+FrameSize], x[i:i+FrameSize])
	}
	if r := rms32(y[4000:]); r > 0.005 {
		t.Fatalf("12 kHz leaked: rms %.4f", r)
	}
}

func rms32(x []float32) float64 {
	var s float64
	for _, v := range x {
		s += float64(v) * float64(v)
	}
	return math.Sqrt(s / float64(len(x)))
}

// lowpass16k band-limits x like a 16 kHz Bluetooth link does.
func lowpass16k(x []float32) []float32 {
	y := eval.Resample(eval.Resample(f64(x), SampleRate, 16000), 16000, SampleRate)
	out := make([]float32, len(x))
	for i := range out {
		if i < len(y) {
			out[i] = float32(y[i])
		}
	}
	return out
}

func f64(x []float32) []float64 {
	y := make([]float64, len(x))
	for i, v := range x {
		y[i] = float64(v)
	}
	return y
}

// TestNarrowbandLatency: the Suppressor's LatencySamples must be exact with
// the real model (cross-correlation peak at 0 after alignment).
func TestNarrowbandLatency(t *testing.T) {
	s := NewSuppressor(newNB(t))
	defer s.Close()
	x := lowpass16k(voiced(2*SampleRate, func(float64) bool { return true }))
	y := eval.Process(s, f64(x))
	lag := eval.EstimateLag(f64(x[SampleRate/2:]), y[SampleRate/2:], 400)
	t.Logf("latency %d samples (%.1f ms), residual lag %d", s.LatencySamples(), 1000*float64(s.LatencySamples())/SampleRate, lag)
	if lag != 0 {
		t.Fatalf("residual lag %d samples: LatencySamples is wrong", lag)
	}
	if ms := 1000 * float64(s.LatencySamples()) / SampleRate; ms > 45 {
		t.Fatalf("latency %.1f ms, want <= 45", ms)
	}
}

func TestForInput(t *testing.T) {
	cases := []struct {
		rate, bw float64
		nb       bool
	}{
		{16000, 0, true}, {8000, 0, true}, {24000, 0, true},
		{48000, 0, false}, {44100, 0, false}, {48000, 7800, true}, {48000, 20000, false}, {0, 0, false},
	}
	for _, c := range cases {
		if got := IsNarrowband(c.rate, c.bw); got != c.nb {
			t.Errorf("IsNarrowband(%g, %g) = %v", c.rate, c.bw, got)
		}
	}
	p, err := ForInput(16000, 0)
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := p.(*Narrowband); !ok {
		t.Errorf("ForInput(16k) = %T, want *Narrowband", p)
	}
	p.Close()
	p, err = ForInput(48000, 0)
	if err != nil {
		t.Skip(err)
	}
	if _, ok := p.(*rnnoise); !ok {
		t.Errorf("ForInput(48k) = %T, want RNNoise", p)
	}
	p.Close()
}

func TestBandwidth(t *testing.T) {
	rng := rand.New(rand.NewPCG(1, 2))
	x := make([]float32, SampleRate)
	for i := range x {
		x[i] = float32(rng.NormFloat64() * 0.1)
	}
	if bw := Bandwidth(x); bw < 20000 {
		t.Errorf("white noise bandwidth %.0f Hz", bw)
	}
	if bw := Bandwidth(lowpass16k(x)); bw > NarrowbandMaxBandwidth {
		t.Errorf("16 kHz link bandwidth %.0f Hz, want <= %d", bw, NarrowbandMaxBandwidth)
	}
}

// ---------- real Bluetooth recordings ----------

// btClip is a real recording of the owner's voice through a Bluetooth
// headset in a call (16 kHz, denoise off). Set SOURDINE_BT_CLIPS to
// "file.wav[@startSec[-endSec]],..." (the recordings are private and not in
// the repository).
type btClip struct {
	name string
	x    []float64 // 48 kHz
}

func loadBTClips(t testing.TB) []btClip {
	env := os.Getenv("SOURDINE_BT_CLIPS")
	if env == "" {
		t.Skip("SOURDINE_BT_CLIPS not set")
	}
	var out []btClip
	for _, spec := range strings.Split(env, ",") {
		path, rng, _ := strings.Cut(spec, "@")
		x, rate, err := eval.ReadWAV(path)
		if err != nil {
			t.Fatalf("%s: %v", path, err)
		}
		a, b := 0, len(x)
		if rng != "" {
			s, e, _ := strings.Cut(rng, "-")
			if v, err := strconv.ParseFloat(s, 64); err == nil {
				a = min(len(x), int(v*float64(rate)))
			}
			if v, err := strconv.ParseFloat(e, 64); err == nil {
				b = min(len(x), int(v*float64(rate)))
			}
		}
		// Upsampled to 48 kHz like CoreAudio does for the engine.
		up := eval.Resample(f64(x[a:b]), rate, SampleRate)
		out = append(out, btClip{name: fmt.Sprintf("%s@%s", path[strings.LastIndex(path, "/")+1:], rng), x: up})
	}
	return out
}

// speechStats compares the output y with the input x (aligned) on real
// audio without a clean reference: speech frames are those well above the
// noise floor of the input.
type speechStats struct {
	speechChange float64 // dB, output vs input energy on speech frames
	noiseChange  float64 // dB, on the quietest (noise-only) frames
	windows      int     // 300 ms windows of clear speech (>= voice level - 20 dB)
	erased       int     // ... of which output < input - 20 dB
	quietErased  int     // erased windows of quieter voiced sound (-20..-25 dB)
	inDBFS       float64 // input speech level
	outDBFS      float64
}

var debugWindows = os.Getenv("SOURDINE_DEBUG_WINDOWS") != ""

func measureSpeech(x, y []float64) speechStats {
	const fl = SampleRate / 50 // 20 ms
	nf := len(x) / fl
	lx := make([]float64, nf)
	ex := make([]float64, nf)
	ey := make([]float64, nf)
	for f := 0; f < nf; f++ {
		for i := f * fl; i < (f+1)*fl; i++ {
			ex[f] += x[i] * x[i]
			ey[f] += y[i] * y[i]
		}
		lx[f] = 10 * math.Log10(ex[f]/fl+1e-12)
	}
	sorted := append([]float64(nil), lx...)
	sort.Float64s(sorted)
	floor := sorted[nf/10]
	// Speech: 15 dB over the noise floor and within 25 dB of the loud
	// voice frames (95th percentile), so breaths and far background
	// sounds do not count as the owner's speech.
	thr := math.Max(math.Max(floor+15, sorted[nf*95/100]-25), -60)
	var sx, sy, nx, ny float64
	var ns int
	sp := make([]bool, nf)
	for f := range lx {
		if lx[f] >= thr {
			sp[f] = true
			sx += ex[f]
			sy += ey[f]
			ns++
		} else if lx[f] < floor+3 {
			nx += ex[f]
			ny += ey[f]
		}
	}
	st := speechStats{
		speechChange: 10 * math.Log10((sy+1e-12)/(sx+1e-12)),
		noiseChange:  10 * math.Log10((ny+1e-12)/(nx+1e-12)),
		inDBFS:       10 * math.Log10(sx/float64(max(1, ns*fl))+1e-12),
		outDBFS:      10 * math.Log10(sy/float64(max(1, ns*fl))+1e-12),
	}
	const w = 15 // 300 ms
	for f := 0; f+w <= nf; f += w {
		var k int
		var wx, wy float64
		for g := f; g < f+w; g++ {
			if sp[g] {
				k++
				wx += ex[g]
				wy += ey[g]
			}
		}
		if k*2 >= w {
			if 10*math.Log10(wx/float64(k*fl)) < sorted[nf*95/100]-20 {
				if wy < wx*0.01 {
					st.quietErased++
				}
				continue
			}
			st.windows++
			if wy < wx*0.01 {
				st.erased++
				if debugWindows {
					fmt.Printf("erased window at %.1f s: in %.1f dB, out %.1f dB\n", float64(f*fl)/SampleRate,
						10*math.Log10(wx/float64(k*fl)), 10*math.Log10(wy/float64(k*fl)+1e-12))
				}
			}
		}
	}
	return st
}

// TestRealBluetoothSpeechPreserved is the gate on the owner's recordings:
// the narrowband path keeps the voice (level change within -6 dB, no
// erased 300 ms speech window); RNNoise numbers are logged (the bug).
func TestRealBluetoothSpeechPreserved(t *testing.T) {
	clips := loadBTClips(t)
	systems := []struct {
		name string
		mk   func() (Processor, error)
	}{
		{"rnnoise", NewRNNoise},
		{"narrowband", func() (Processor, error) { return NewNarrowband() }},
	}
	if p := os.Getenv("SOURDINE_DPDFNET"); p != "" {
		systems = append(systems, struct {
			name string
			mk   func() (Processor, error)
		}{"dpdfnet", func() (Processor, error) {
			m, err := newDPDFNet(p)
			if err != nil {
				return nil, err
			}
			return newNarrowband(m), nil
		}})
	}
	for _, c := range clips {
		bw := Bandwidth(f32(c.x[:min(len(c.x), 30*SampleRate)]))
		for _, sys := range systems {
			p, err := sys.mk()
			if err != nil {
				t.Fatal(err)
			}
			s := NewSuppressor(p)
			start := time.Now()
			y := eval.Process(s, c.x)
			el := time.Since(start)
			s.Close()
			st := measureSpeech(c.x, y)
			t.Logf("%-28s bw %5.0f Hz %-10s speech %5.1f -> %6.1f dBFS (%+6.1f dB), noise %+6.1f dB, erased %d/%d windows (+%d quiet), cpu %.1f%%",
				c.name, bw, sys.name, st.inDBFS, st.outDBFS, st.speechChange, st.noiseChange, st.erased, st.windows, st.quietErased,
				100*el.Seconds()/(float64(len(c.x))/SampleRate))
			if sys.name == "narrowband" {
				if st.speechChange < -6 {
					t.Errorf("%s: speech level change %.1f dB, want >= -6", c.name, st.speechChange)
				}
				if st.erased > 0 {
					t.Errorf("%s: %d erased speech windows", c.name, st.erased)
				}
			}
		}
	}
}

func f32(x []float64) []float32 {
	y := make([]float32, len(x))
	for i, v := range x {
		y[i] = float32(v)
	}
	return y
}

// BenchmarkNarrowbandFrame: one 10 ms frame (budget 10 ms; target < 0.5 ms
// = 5% of a core).
func BenchmarkNarrowbandFrame(b *testing.B) {
	p := newNB(b)
	defer p.Close()
	x := lowpass16k(voiced(SampleRate, func(float64) bool { return true }))
	out := make([]float32, FrameSize)
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		o := (i % (len(x)/FrameSize - 1)) * FrameSize
		p.Process(out, x[o:o+FrameSize])
	}
	b.ReportMetric(float64(b.Elapsed().Microseconds())/float64(b.N)/100, "%core")
}

// TestSyntheticBluetoothGate runs the eval harness through the Bluetooth
// HFP channels (eval.BTChannels): the narrowband path must improve SI-SDR
// and remove >= 10 dB of noise on noise-only parts. Needs the cached `say`
// corpus (testdata/generated, made by sw-eval) or macOS `say`.
func TestSyntheticBluetoothGate(t *testing.T) {
	if testing.Short() {
		t.Skip("short")
	}
	data := "../../testdata/generated"
	if _, err := os.Stat(data + "/speech"); err != nil && !eval.TTSAvailable() {
		t.Skip("no speech corpus")
	}
	utts, err := eval.LoadCorpus(data)
	if err != nil {
		t.Skip(err)
	}
	babble, err := eval.LoadBabble(data)
	if err != nil {
		t.Skip(err)
	}
	var noises []eval.NoiseType
	for _, n := range eval.SyntheticNoises(babble) {
		switch n.Name {
		case "white", "pink", "fan", "keyboard", "babble", "cafe":
			noises = append(noises, n)
		}
	}
	mk := func(name string, f func() (Processor, error)) eval.System {
		return eval.System{Name: name, New: func() (eval.Denoiser, func(), error) {
			p, err := f()
			if err != nil {
				return nil, nil, err
			}
			s := NewSuppressor(p)
			return s, func() { s.Close() }, nil
		}}
	}
	systems := []eval.System{
		mk("rnnoise", NewRNNoise),
		mk("narrowband", func() (Processor, error) { return NewNarrowband() }),
	}
	for _, ch := range eval.BTChannels {
		cfg := eval.Config{SNRs: []float64{0, 5, 10}, UttsPerCond: 2, Channel: &ch}
		rs, err := eval.Run(utts, noises, systems, cfg, nil)
		if err != nil {
			t.Fatal(err)
		}
		for _, sys := range eval.SystemNames(rs) {
			a := eval.Summarize(rs, sys).All
			t.Logf("%s %-10s ΔSI-SDR %+5.1f dB, noise-only atten %5.1f dB, speech level %+5.1f dB, max lag %d (n=%d)",
				ch.Name, sys, a.SISDRImp, a.NoiseAtt, a.SpeechLevel, a.MaxAbsLag, a.N)
			if sys != "narrowband" {
				continue
			}
			if !(a.SISDRImp > 0) {
				t.Errorf("%s: ΔSI-SDR %.1f dB, want > 0", ch.Name, a.SISDRImp)
			}
			if !(a.NoiseAtt >= 10) {
				t.Errorf("%s: noise attenuation %.1f dB, want >= 10", ch.Name, a.NoiseAtt)
			}
			if a.MaxAbsLag != 0 {
				t.Errorf("%s: residual lag %d", ch.Name, a.MaxAbsLag)
			}
		}
	}
}

// BenchmarkNarrowbandResampler: the 48k<->16k chain alone (identity model).
func BenchmarkNarrowbandResampler(b *testing.B) {
	p := newNarrowband(&identityModel{})
	x := voiced(SampleRate, func(float64) bool { return true })
	out := make([]float32, FrameSize)
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		o := (i % (len(x)/FrameSize - 1)) * FrameSize
		p.Process(out, x[o:o+FrameSize])
	}
	b.ReportMetric(float64(b.Elapsed().Microseconds())/float64(b.N)/100, "%core")
}
