package denoise

import (
	"math"
	"math/rand/v2"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"
)

// ---------- signal helpers ----------

// voiced makes a speech-like signal: a harmonic tone (f0 ~ 120-160 Hz with
// vibrato, 1/k spectral tilt, two formant bumps) with a 4 Hz syllable
// envelope. active(t) decides where "speech" is present.
func voiced(n int, active func(t float64) bool) []float32 {
	out := make([]float32, n)
	phase := 0.0
	for i := range out {
		t := float64(i) / SampleRate
		f0 := 140 + 20*math.Sin(2*math.Pi*0.7*t) + 5*math.Sin(2*math.Pi*5*t)
		phase += 2 * math.Pi * f0 / SampleRate
		if !active(t) {
			continue
		}
		var v float64
		for k := 1; k*int(f0) < 7000; k++ {
			f := float64(k) * f0
			formant := 1 + 2*math.Exp(-sq((f-600)/250)) + 1.5*math.Exp(-sq((f-1800)/400))
			v += formant / float64(k) * math.Sin(float64(k)*phase)
		}
		env := 0.55 + 0.45*math.Sin(2*math.Pi*4*t)
		out[i] = float32(0.08 * env * v)
	}
	return out
}

func abs(x int) int {
	if x < 0 {
		return -x
	}
	return x
}

func sq(x float64) float64 { return x * x }

func whiteNoise(n int, seed uint64) []float32 {
	r := rand.New(rand.NewPCG(seed, 1))
	out := make([]float32, n)
	for i := range out {
		out[i] = float32(r.NormFloat64())
	}
	return out
}

func energy(x []float32) float64 {
	var e float64
	for _, v := range x {
		e += float64(v) * float64(v)
	}
	return e
}

func sine(n int, freq, amp float64) []float32 {
	out := make([]float32, n)
	for i := range out {
		out[i] = float32(amp * math.Sin(2*math.Pi*freq*float64(i)/SampleRate))
	}
	return out
}

// run processes x through s in chunks of size bs.
func run(s *Suppressor, x []float32, bs int) []float32 {
	out := make([]float32, len(x))
	for i := 0; i < len(x); i += bs {
		j := min(i+bs, len(x))
		s.ProcessBuffer(out[i:j], x[i:j])
	}
	return out
}

func newRN(t testing.TB) Processor {
	t.Helper()
	p, err := NewRNNoise()
	if err != nil {
		t.Fatalf("NewRNNoise: %v", err)
	}
	return p
}

// muteProc outputs silence: wet = 0, so toggling shows the crossfade clearly.
type muteProc struct{}

func (muteProc) Process(out, in []float32) float32 { clear(out[:FrameSize]); return 0.5 }
func (muteProc) Close() error                      { return nil }

// ---------- tests ----------

// RNNoise's output is its input from 2 frames earlier: check with
// cross-correlation on a voiced signal (no noise, so gains are ~1).
func TestRNNoiseDelay(t *testing.T) {
	p := newRN(t)
	defer p.Close()
	x := voiced(SampleRate, func(float64) bool { return true })
	y := make([]float32, len(x))
	for i := 0; i+FrameSize <= len(x); i += FrameSize {
		p.Process(y[i:i+FrameSize], x[i:i+FrameSize])
	}
	best, bestLag := -1.0, -1
	for lag := 0; lag <= 4*FrameSize; lag++ {
		var c float64
		for i := 2 * SampleRate / 10; i+lag < len(x); i++ {
			c += float64(x[i]) * float64(y[i+lag])
		}
		if c > best {
			best, bestLag = c, lag
		}
	}
	// The structural delay is exactly 2 frames; the input high-pass filter
	// shifts the correlation peak by about one sample.
	if abs(bestLag-rnnoiseDelay) > 2 {
		t.Fatalf("measured RNNoise delay %d samples, code assumes %d", bestLag, rnnoiseDelay)
	}
	t.Logf("RNNoise delay: correlation peak at %d samples (structural %d)", bestLag, rnnoiseDelay)
}

func TestLatencyExactPassthrough(t *testing.T) {
	s := NewSuppressor(NewPassthrough())
	if s.LatencySamples() != FrameSize {
		t.Fatalf("latency %d, want %d", s.LatencySamples(), FrameSize)
	}
	x := whiteNoise(5000, 1)
	y := run(s, x, 333)
	for i := range y {
		want := float32(0)
		if i >= FrameSize {
			want = x[i-FrameSize]
		}
		if y[i] != want {
			t.Fatalf("sample %d: got %v want %v", i, y[i], want)
		}
	}
}

func TestLatencyRNNoise(t *testing.T) {
	s := NewSuppressor(newRN(t))
	defer s.Close()
	L := s.LatencySamples()
	if L != 3*FrameSize {
		t.Fatalf("latency %d, want %d", L, 3*FrameSize)
	}
	// Bypass output must be exactly the input delayed by L.
	s.SetEnabled(false)
	x := voiced(SampleRate/2, func(float64) bool { return true })
	y := run(s, x, 256)
	for i := L; i < len(y); i++ {
		if y[i] != x[i-L] {
			t.Fatalf("bypass sample %d: got %v want %v", i, y[i], x[i-L])
		}
	}
	// Wet output must peak in cross-correlation at the same lag.
	s2 := NewSuppressor(newRN(t))
	defer s2.Close()
	x = voiced(SampleRate, func(float64) bool { return true })
	y = run(s2, x, 256)
	best, bestLag := -1.0, -1
	for lag := 0; lag <= 5*FrameSize; lag++ {
		var c float64
		for i := SampleRate / 5; i+lag < len(x); i++ {
			c += float64(x[i]) * float64(y[i+lag])
		}
		if c > best {
			best, bestLag = c, lag
		}
	}
	if abs(bestLag-L) > 2 { // ±1 sample from RNNoise's high-pass filter phase
		t.Fatalf("wet path lag %d, want %d", bestLag, L)
	}
}

// Any buffer size must give bit-identical output to processing whole frames
// one by one with the bare Processor (delayed by FrameSize).
func TestChunkingMatchesFrameByFrame(t *testing.T) {
	n := 3*SampleRate + 123
	x := voiced(n, func(t float64) bool { return math.Mod(t, 1) < 0.6 })
	nz := whiteNoise(n, 7)
	for i := range x {
		x[i] += 0.03 * nz[i]
	}
	// Reference: Processor frame by frame.
	p := newRN(t)
	ref := make([]float32, n)
	frame := make([]float32, FrameSize)
	for i := 0; i+FrameSize <= n; i += FrameSize {
		p.Process(frame, x[i:i+FrameSize])
		if i+FrameSize < n {
			copy(ref[i+FrameSize:], frame)
		}
	}
	p.Close()
	full := (n / FrameSize) * FrameSize // samples whose frame completed
	for _, bs := range []int{1, 7, 480, 1000, 4096} {
		s := NewSuppressor(newRN(t))
		y := run(s, x, bs)
		s.Close()
		for i := 0; i < full; i++ {
			if y[i] != ref[i] {
				t.Fatalf("bs=%d: sample %d differs: %v vs %v", bs, i, y[i], ref[i])
			}
		}
	}
}

func TestAliasOutIn(t *testing.T) {
	x := voiced(SampleRate, func(float64) bool { return true })
	a := NewSuppressor(newRN(t))
	defer a.Close()
	want := run(a, x, 441)

	b := NewSuppressor(newRN(t))
	defer b.Close()
	buf := append([]float32(nil), x...)
	for i := 0; i < len(buf); i += 441 {
		j := min(i+441, len(buf))
		b.ProcessBuffer(buf[i:j], buf[i:j])
	}
	for i := range want {
		if buf[i] != want[i] {
			t.Fatalf("alias differs at %d", i)
		}
	}
}

func TestStrengthZeroIsDelayedInput(t *testing.T) {
	s := NewSuppressor(newRN(t))
	defer s.Close()
	s.SetStrength(0)
	x := whiteNoise(SampleRate, 3)
	for i := range x {
		x[i] *= 0.1
	}
	y := run(s, x, 300)
	L := s.LatencySamples()
	for i := range y {
		want := float32(0)
		if i >= L {
			want = x[i-L]
		}
		if y[i] != want {
			t.Fatalf("sample %d: %v want %v", i, y[i], want)
		}
	}
}

func TestStrengthClamp(t *testing.T) {
	s := NewSuppressor(NewPassthrough())
	for in, want := range map[float32]float32{-1: 0, 0.25: 0.25, 2: 1, float32(math.NaN()): 0} {
		s.SetStrength(in)
		if got := s.Strength(); got != want {
			t.Errorf("SetStrength(%v) -> %v, want %v", in, got, want)
		}
	}
}

// Toggling bypass must not create a click: with a muted wet path, a hard
// switch would jump by the full sine amplitude.
func TestCrossfadeContinuity(t *testing.T) {
	const amp = 0.5
	x := sine(2*SampleRate, 440, amp)
	maxSlope := amp * 2 * math.Pi * 440 / SampleRate // natural max |Δ| of the sine
	thr := maxSlope + amp/rampSamples + 1e-4

	s := NewSuppressor(muteProc{})
	s.SetEnabled(false)
	y := make([]float32, len(x))
	bs := 256
	toggles := 0
	for i := 0; i < len(x); i += bs {
		if i > 0 && (i/bs)%13 == 0 { // toggle every 13 buffers (~70 ms)
			s.SetEnabled(!s.Enabled())
			toggles++
		}
		j := min(i+bs, len(x))
		s.ProcessBuffer(y[i:j], x[i:j])
	}
	if toggles < 5 {
		t.Fatal("test did not toggle")
	}
	worst := 0.0
	for i := 1; i < len(y); i++ {
		worst = max(worst, math.Abs(float64(y[i]-y[i-1])))
	}
	if worst > thr {
		t.Fatalf("max sample jump %.4f > %.4f (click)", worst, thr)
	}
	// And a hard switch would have failed this threshold (sanity of the test).
	if amp/2 < thr {
		t.Fatal("threshold too loose")
	}
}

func TestStatsAndVAD(t *testing.T) {
	s := NewSuppressor(newRN(t))
	defer s.Close()
	st := s.Stats()
	if st.InputDBFS != minDBFS || st.OutputDBFS != minDBFS {
		t.Fatalf("initial stats %+v", st)
	}
	x := voiced(SampleRate, func(float64) bool { return true })
	run(s, x, 512)
	st = s.Stats()
	if st.InputDBFS < -40 || st.InputDBFS > 0 || st.OutputDBFS > 0 || st.OutputDBFS < -100 {
		t.Fatalf("bad levels %+v", st)
	}
	if st.VAD < 0 || st.VAD > 1 {
		t.Fatalf("bad VAD %+v", st)
	}
	run(s, make([]float32, SampleRate), 512)
	if st = s.Stats(); st.InputDBFS != minDBFS {
		t.Fatalf("silence input level %v", st.InputDBFS)
	}
}

// Run with -race: control and stats from other goroutines while audio runs.
func TestConcurrentControl(t *testing.T) {
	s := NewSuppressor(newRN(t))
	defer s.Close()
	x := voiced(SampleRate/4, func(float64) bool { return true })
	buf := make([]float32, 512)
	stop := make(chan struct{})
	var wg sync.WaitGroup
	wg.Add(1)
	go func() { // audio thread
		defer wg.Done()
		for i := 0; ; i = (i + 512) % (len(x) - 512) {
			select {
			case <-stop:
				return
			default:
			}
			s.ProcessBuffer(buf, x[i:i+512])
		}
	}()
	for g := 0; g < 3; g++ {
		wg.Add(1)
		go func(g int) {
			defer wg.Done()
			for k := 0; k < 2000; k++ {
				s.SetEnabled(k%2 == 0)
				s.SetStrength(float32(k%10) / 10)
				_ = s.Enabled()
				if st := s.Stats(); st.VAD < 0 || st.VAD > 1 {
					t.Errorf("bad VAD %v", st.VAD)
				}
			}
		}(g)
	}
	time.Sleep(50 * time.Millisecond)
	close(stop)
	wg.Wait()
}

func TestZeroAlloc(t *testing.T) {
	s := NewSuppressor(newRN(t))
	defer s.Close()
	x := voiced(4096, func(float64) bool { return true })
	buf := make([]float32, 4096)
	for _, bs := range []int{1, 7, 512, 4096} {
		allocs := testing.AllocsPerRun(50, func() {
			s.SetEnabled(true)
			s.ProcessBuffer(buf[:bs], x[:bs])
			_ = s.Stats()
		})
		if allocs != 0 {
			t.Fatalf("bs=%d: %v allocs per ProcessBuffer", bs, allocs)
		}
	}
}

func TestPassthrough(t *testing.T) {
	p := NewPassthrough()
	in := whiteNoise(FrameSize, 9)
	out := make([]float32, FrameSize)
	if vad := p.Process(out, in); vad != 0 {
		t.Fatalf("vad %v", vad)
	}
	for i := range in {
		if out[i] != in[i] {
			t.Fatal("not identity")
		}
	}
}

// ---------- quality ----------

type quality struct {
	noiseAttenDB  float64 // noise-only segments: input energy / output energy
	speechKeptDB  float64 // speech segments: output / input energy (0 = kept)
	secsPerSecond float64 // processing time per second of audio
}

// measureQuality: speech-like signal 1 s on / 1 s off (starting with 1 s of
// noise), white noise at 5 dB SNR (vs active speech power).
func measureQuality(t testing.TB, p Processor) quality {
	const secs = 10
	n := secs * SampleRate
	on := func(t float64) bool { return math.Mod(t, 2) >= 1 }
	speech := voiced(n, on)
	var es float64
	var ns int
	for i, v := range speech {
		if on(float64(i) / SampleRate) {
			es += float64(v) * float64(v)
			ns++
		}
	}
	noise := whiteNoise(n, 42)
	g := math.Sqrt(es / float64(ns) / math.Pow(10, 5.0/10)) // unit-variance noise
	x := make([]float32, n)
	for i := range x {
		noise[i] *= float32(g)
		x[i] = speech[i] + noise[i]
	}
	s := NewSuppressor(p)
	start := time.Now()
	y := run(s, x, 512)
	el := time.Since(start).Seconds()
	L := s.LatencySamples()

	var nin, nout, sin, sout float64
	for sec := 0; sec < secs; sec++ {
		// Skip 300 ms after each transition and the first 0.5 s (warm-up).
		a := sec*SampleRate + 3*SampleRate/10
		if sec == 0 {
			a = SampleRate / 2
		}
		b := (sec+1)*SampleRate - SampleRate/10
		in := x[a:b]
		out := y[a+L : min(b+L, n)]
		if on(float64(sec) + 0.5) {
			sin += energy(speech[a:b])
			sout += energy(out)
		} else {
			nin += energy(in)
			nout += energy(out)
		}
	}
	s.Close()
	return quality{
		noiseAttenDB:  10 * math.Log10(nin/nout),
		speechKeptDB:  10 * math.Log10(sout/sin),
		secsPerSecond: el / secs,
	}
}

func TestQualitySyntheticNoise5dB(t *testing.T) {
	q := measureQuality(t, newRN(t))
	t.Logf("full model: noise-only attenuation %.1f dB, speech level change %.1f dB",
		q.noiseAttenDB, q.speechKeptDB)
	if q.noiseAttenDB < 15 {
		t.Fatalf("noise-only attenuation %.1f dB < 15 dB", q.noiseAttenDB)
	}
	if q.speechKeptDB < -12 {
		t.Fatalf("speech segments lost %.1f dB", -q.speechKeptDB)
	}
}

// TestCompareModels compares the full and little models when both blobs were
// built by scripts/fetch-model.sh (build/rnnoise). Informational.
func TestCompareModels(t *testing.T) {
	if testing.Short() {
		t.Skip("short")
	}
	dir := filepath.Join("..", "..", "build", "rnnoise")
	for _, name := range []string{"full", "little"} {
		blob, err := os.ReadFile(filepath.Join(dir, "rnnoise_weights_"+name+".bin"))
		if err != nil {
			t.Skipf("no %s blob: %v", name, err)
		}
		p, err := newRNNoiseFromBlob(blob)
		if err != nil {
			t.Fatal(err)
		}
		q := measureQuality(t, p)
		t.Logf("%-6s blob %7d B: noise atten %.1f dB, speech change %.1f dB, %.2f%% of one core",
			name, len(blob), q.noiseAttenDB, q.speechKeptDB, 100*q.secsPerSecond)
	}
}

// ---------- benchmarks ----------

// BenchmarkRNNoiseFrame: one 10 ms frame. "%core" = share of one CPU core
// needed in real time at 48 kHz (ns per frame / 10 ms).
func BenchmarkRNNoiseFrame(b *testing.B) {
	p := newRN(b)
	defer p.Close()
	in := voiced(FrameSize*100, func(float64) bool { return true })
	nz := whiteNoise(len(in), 5)
	for i := range in {
		in[i] += 0.05 * nz[i]
	}
	out := make([]float32, FrameSize)
	b.ReportAllocs()
	i := 0
	for b.Loop() {
		p.Process(out, in[i*FrameSize:(i+1)*FrameSize])
		i = (i + 1) % 100
	}
	nsPerFrame := float64(b.Elapsed().Nanoseconds()) / float64(b.N)
	b.ReportMetric(nsPerFrame/1e7*100, "%core")
	b.ReportMetric(1e7/nsPerFrame, "x-realtime")
}

// BenchmarkSuppressor512: full Suppressor with 512-sample host buffers.
func BenchmarkSuppressor512(b *testing.B) {
	s := NewSuppressor(newRN(b))
	defer s.Close()
	x := voiced(512*100, func(float64) bool { return true })
	buf := make([]float32, 512)
	b.ReportAllocs()
	i := 0
	for b.Loop() {
		s.ProcessBuffer(buf, x[i*512:(i+1)*512])
		i = (i + 1) % 100
	}
	nsPerSample := float64(b.Elapsed().Nanoseconds()) / float64(b.N) / 512
	b.ReportMetric(nsPerSample*SampleRate/1e9*100, "%core")
}

// BenchmarkSuppressorOverhead512: Suppressor around NewPassthrough, i.e. the
// cost of the Go framing/mixing alone.
func BenchmarkSuppressorOverhead512(b *testing.B) {
	s := NewSuppressor(NewPassthrough())
	x := voiced(512*100, func(float64) bool { return true })
	buf := make([]float32, 512)
	b.ReportAllocs()
	i := 0
	for b.Loop() {
		s.ProcessBuffer(buf, x[i*512:(i+1)*512])
		i = (i + 1) % 100
	}
	nsPerSample := float64(b.Elapsed().Nanoseconds()) / float64(b.N) / 512
	b.ReportMetric(nsPerSample*SampleRate/1e9*100, "%core")
}
