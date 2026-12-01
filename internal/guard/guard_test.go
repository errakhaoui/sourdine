package guard

import (
	"math"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"

	"sourdine/internal/eval"
)

// fake denoiser: mode "erase" outputs silence, "clean" outputs the clean
// reference scaled, "off" is the passthrough. enabled=false -> passthrough.
type fakeInner struct {
	enabled atomic.Bool
	erase   bool
	clean   []float32 // reference clean signal (same indexing), nil = in*gain
	pos     int
}

func newInner(erase bool, clean []float32) *fakeInner {
	f := &fakeInner{erase: erase, clean: clean}
	f.enabled.Store(true)
	return f
}
func (f *fakeInner) SetEnabled(b bool) { f.enabled.Store(b) }
func (f *fakeInner) Enabled() bool     { return f.enabled.Load() }
func (f *fakeInner) ProcessBuffer(out, in []float32) {
	for i := range in {
		switch {
		case !f.enabled.Load():
			out[i] = in[i]
		case f.erase:
			out[i] = 0
		case f.clean != nil:
			out[i] = f.clean[(f.pos+i)%len(f.clean)] * 0.9
		default:
			out[i] = in[i] * 0.7
		}
	}
	f.pos += len(in)
}

func loadSpeech(t *testing.T, n int) []float32 {
	t.Helper()
	files, _ := filepath.Glob("../../testdata/generated/speech/*.wav")
	if len(files) == 0 {
		t.Skip("no generated speech (testdata/generated/speech)")
	}
	var all []float32
	for _, f := range files {
		if _, err := os.Stat(f); err != nil {
			continue
		}
		x, rate, err := eval.ReadWAV(f)
		if err != nil || rate != 48000 {
			continue
		}
		all = append(all, x...)
		if len(all) >= n {
			break
		}
	}
	if len(all) < n {
		t.Skip("not enough speech")
	}
	return all[:n]
}

// scaleActive scales x so that its RMS is `db` dBFS.
func scaleTo(x []float32, db float64) []float32 {
	var s float64
	for _, v := range x {
		s += float64(v) * float64(v)
	}
	r := math.Sqrt(s / float64(len(x)))
	g := math.Pow(10, db/20) / r
	out := make([]float32, len(x))
	for i, v := range x {
		out[i] = float32(float64(v) * g)
	}
	return out
}

func addNoise(x []float32, db float64, seed uint64) []float32 {
	n := scaleTo(toF32(eval.White(len(x), eval.NewRNG(seed))), db)
	out := make([]float32, len(x))
	for i := range x {
		out[i] = x[i] + n[i]
	}
	return out
}

func toF32(x []float64) []float32 {
	o := make([]float32, len(x))
	for i, v := range x {
		o[i] = float32(v)
	}
	return o
}

// run feeds x in 128-sample buffers; returns the second at which the guard
// tripped (-1 if never).
func run(g *Guard, x []float32) float64 {
	out := make([]float32, 128)
	for i := 0; i+128 <= len(x); i += 128 {
		g.ProcessBuffer(out, x[i:i+128])
		if g.Stats().Tripped {
			return float64(i+128) / 48000
		}
	}
	return -1
}

func TestErasedVoiceTrips(t *testing.T) {
	speech := scaleTo(loadSpeech(t, 48000*12), -34)
	in := addNoise(speech, -62, 1)
	inner := newInner(true, nil)
	g := New(inner)
	at := run(g, in)
	if at < 0 || at > 2.5 {
		t.Fatalf("tripped at %.2f s, want within 2.5 s", at)
	}
	st := g.Stats()
	if !st.Tripped || st.Since.IsZero() || inner.Enabled() {
		t.Fatalf("stats %+v, inner enabled %v", st, inner.Enabled())
	}
	// Bypassed: the output is the input, and it stays so.
	out := make([]float32, len(in[:4800]))
	g.ProcessBuffer(out, in[:4800])
	for i := range out {
		if out[i] != in[i] {
			t.Fatal("not passing through after the trip")
		}
	}
	if run(g, in); !g.Stats().Tripped || inner.Enabled() {
		t.Fatal("must stay bypassed until Reset")
	}
	g.Reset()
	if g.Stats().Tripped || !inner.Enabled() {
		t.Fatal("Reset must clear the trip and re-enable")
	}
	// Erasing again trips again.
	if at := run(g, in); at < 0 || at > 2.5 {
		t.Fatalf("second trip at %.2f", at)
	}
}

func TestErasedVoiceAfterNoiseOnlyLead(t *testing.T) {
	speech := scaleTo(loadSpeech(t, 48000*8), -34)
	lead := scaleTo(toF32(eval.Pink(48000*3, eval.NewRNG(5))), -60)
	in := append(lead, addNoise(speech, -62, 2)...)
	if at := run(New(newInner(true, nil)), in); at < 0 || at > 3+2.5 {
		t.Fatalf("tripped at %.2f s", at)
	}
}

func TestNormalDenoisingNeverTrips(t *testing.T) {
	speech := scaleTo(loadSpeech(t, 48000*20), -30)
	for _, nz := range []float64{-62, -50, -42} {
		noisy := addNoise(speech, nz, 3)
		g := New(newInner(false, speech)) // output = the clean speech
		if at := run(g, noisy); at >= 0 {
			t.Errorf("noise %v dB: tripped at %.2f s on normal denoising", nz, at)
		}
		g = New(newInner(false, nil)) // output = input * 0.7
		if at := run(g, noisy); at >= 0 {
			t.Errorf("noise %v dB: tripped at %.2f s (attenuated)", nz, at)
		}
	}
}

func TestNoiseOnlyNeverTrips(t *testing.T) {
	const n = 48000 * 30
	gens := map[string]eval.NoiseGen{
		"white": eval.White, "pink": eval.Pink, "brown": eval.Brown, "hum": eval.Hum, "fan": eval.Fan,
	}
	for name, gen := range gens {
		for _, lvl := range []float64{-30, -42, -55} {
			noise := scaleTo(toF32(gen(n, eval.NewRNG(9))), lvl)
			// Noise present from the start.
			if at := run(New(newInner(true, nil)), noise); at >= 0 {
				t.Errorf("%s %v dB: tripped at %.2f s", name, lvl, at)
			}
			// Noise appearing after digital silence (unmute, device switch).
			stepped := append(make([]float32, 48000*2), noise...)
			if at := run(New(newInner(true, nil)), stepped); at >= 0 {
				t.Errorf("%s %v dB after silence: tripped at %.2f s", name, lvl, at)
			}
		}
	}
}

func TestDisabledByUserNeverTrips(t *testing.T) {
	speech := scaleTo(loadSpeech(t, 48000*8), -34)
	inner := newInner(true, nil)
	inner.SetEnabled(false)
	g := New(inner)
	if at := run(g, speech); at >= 0 {
		t.Fatalf("tripped at %.2f while the user had it off", at)
	}
}

func TestZeroAllocs(t *testing.T) {
	g := New(newInner(true, nil))
	in := make([]float32, 480)
	out := make([]float32, 480)
	for i := range in {
		in[i] = float32(math.Sin(float64(i)*0.1)) * 0.1
	}
	if a := testing.AllocsPerRun(200, func() { g.ProcessBuffer(out, in) }); a != 0 {
		t.Fatalf("allocs/op = %v", a)
	}
	_ = g.Stats()
}

// Typing next to the mic (MacBook): loud clicks with speech-like level
// swings. The denoiser removing them is not an erased voice.
func TestKeyboardNeverTrips(t *testing.T) {
	const n = 48000 * 60
	for seed := uint64(1); seed <= 4; seed++ {
		for _, lvl := range []float64{-25, -35, -45} {
			kb := scaleTo(toF32(eval.Keyboard(n, eval.NewRNG(seed))), lvl)
			kb = addNoise(kb, -70, seed)
			if at := run(New(newInner(true, nil)), kb); at >= 0 {
				t.Errorf("seed %d, keyboard %v dB: tripped at %.2f s", seed, lvl, at)
			}
		}
	}
}

// Typing while talking: if the denoiser erased the voice, the guard must
// still see the voice and trip.
func TestErasedVoiceWithTypingTrips(t *testing.T) {
	speech := scaleTo(loadSpeech(t, 48000*12), -34)
	kb := scaleTo(toF32(eval.Keyboard(len(speech), eval.NewRNG(7))), -34)
	in := addNoise(speech, -62, 1)
	for i := range in {
		in[i] += kb[i]
	}
	if at := run(New(newInner(true, nil)), in); at < 0 || at > 3 {
		t.Fatalf("tripped at %.2f s, want within 3 s", at)
	}
}

// After a trip the denoiser is tried again by itself: 1 min, then 2 min.
func TestAutomaticRetry(t *testing.T) {
	speech := scaleTo(loadSpeech(t, 48000*12), -34)
	in := addNoise(speech, -62, 1)
	inner := newInner(true, nil)
	g := New(inner)
	if run(g, in) < 0 {
		t.Fatal("no trip")
	}
	quiet := addNoise(make([]float32, 48000*59), -62, 2)
	if feed(g, quiet); !g.Stats().Tripped {
		t.Fatal("retried before 1 min")
	}
	feed(g, addNoise(make([]float32, 48000*2), -62, 3))
	if g.Stats().Tripped || !inner.Enabled() {
		t.Fatal("no retry after 1 min")
	}
	if run(g, in) < 0 {
		t.Fatal("no second trip")
	}
	feed(g, addNoise(make([]float32, 48000*90), -62, 4))
	if !g.Stats().Tripped {
		t.Fatal("second retry must wait 2 min")
	}
	feed(g, addNoise(make([]float32, 48000*35), -62, 5))
	if g.Stats().Tripped {
		t.Fatal("no retry after 2 min")
	}
	// A manual Reset sets the delay back to 1 min.
	if run(g, in) < 0 {
		t.Fatal("no third trip")
	}
	g.Reset()
	if run(g, in) < 0 {
		t.Fatal("no trip after Reset")
	}
	feed(g, addNoise(make([]float32, 48000*62), -62, 6))
	if g.Stats().Tripped {
		t.Fatal("after Reset the retry delay must be 1 min again")
	}
}

// feed processes all of x (run stops at the first trip).
func feed(g *Guard, x []float32) {
	out := make([]float32, 128)
	for i := 0; i+128 <= len(x); i += 128 {
		g.ProcessBuffer(out, x[i:i+128])
	}
}
