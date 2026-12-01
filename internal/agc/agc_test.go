package agc

import (
	"math"
	"os"
	"path/filepath"
	"testing"

	"sourdine/internal/eval"
)

type pass struct{}

func (pass) ProcessBuffer(out, in []float32) { copy(out, in) }

func loadSpeech(t *testing.T, n int) []float32 {
	t.Helper()
	files, _ := filepath.Glob("../../testdata/generated/speech/*.wav")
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
		t.Skip("no generated speech (testdata/generated/speech)")
	}
	return all[:n]
}

func rmsDB(x []float32) float64 {
	var s float64
	for _, v := range x {
		s += float64(v) * float64(v)
	}
	return 10 * math.Log10(s/float64(len(x))+1e-20)
}

func scaleTo(x []float32, db float64) []float32 {
	g := math.Pow(10, (db-rmsDB(x))/20)
	out := make([]float32, len(x))
	for i, v := range x {
		out[i] = float32(float64(v) * g)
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

func process(a *AGC, x []float32) []float32 {
	out := make([]float32, len(x))
	for i := 0; i+128 <= len(x); i += 128 {
		a.ProcessBuffer(out[i:i+128], x[i:i+128])
	}
	return out
}

// A quiet or a loud voice ends up near the same level; a normal one is
// left alone.
func TestLevelsTheVoice(t *testing.T) {
	speech := loadSpeech(t, 48000*20)
	normal := rmsDB(process(New(pass{}), scaleTo(speech, -32)))
	for _, lvl := range []float64{-50, -42, -32, -24} {
		x := scaleTo(speech, lvl)
		a := New(pass{})
		y := process(a, x)
		tail := 48000 * 8 // after the first seconds
		got := rmsDB(y[tail:])
		t.Logf("voice %v dB -> %.1f dB (gain %.1f dB)", lvl, got, a.GainDB())
		if math.Abs(got-normal) > 6 {
			t.Errorf("voice at %v dB ends at %.1f dB, want within 6 dB of %.1f", lvl, got, normal)
		}
		for _, v := range y {
			if math.Abs(float64(v)) > ceiling+1e-6 {
				t.Fatalf("clipped: %v", v)
			}
		}
	}
	if math.Abs(normal-(-32)) > 3 {
		t.Errorf("a normal voice moved to %.1f dB", normal)
	}
}

// A quiet voice reaches a good level fast (the first sentence).
func TestFastStart(t *testing.T) {
	x := scaleTo(loadSpeech(t, 48000*6), -48)
	a := New(pass{})
	process(a, x[:48000*4])
	if g := a.GainDB(); g < 12 {
		t.Errorf("gain after 4 s of quiet voice: %.1f dB, want >= 12", g)
	}
}

// Noise, silence and typing never raise the gain.
func TestNoiseIsNotBoosted(t *testing.T) {
	const n = 48000 * 20
	for name, x := range map[string][]float32{
		"silence":  make([]float32, n),
		"white":    scaleTo(toF32(eval.White(n, eval.NewRNG(1))), -60),
		"pink":     scaleTo(toF32(eval.Pink(n, eval.NewRNG(2))), -50),
		"keyboard": scaleTo(toF32(eval.Keyboard(n, eval.NewRNG(3))), -45),
		"fan":      scaleTo(toF32(eval.Fan(n, eval.NewRNG(4))), -55),
	} {
		a := New(pass{})
		process(a, x)
		if g := a.GainDB(); g > 3 {
			t.Errorf("%s: gain %.1f dB", name, g)
		}
	}
}

// After talking, a long pause keeps the gain (no pumping).
func TestGainFrozenInPauses(t *testing.T) {
	x := scaleTo(loadSpeech(t, 48000*10), -46)
	a := New(pass{})
	process(a, x)
	g0 := a.GainDB()
	process(a, scaleTo(toF32(eval.Pink(48000*10, eval.NewRNG(5))), -75))
	if g := a.GainDB(); math.Abs(float64(g-g0)) > 0.5 {
		t.Errorf("gain moved in a pause: %.1f -> %.1f", g0, g)
	}
}

func TestDisabledIsIdentity(t *testing.T) {
	x := scaleTo(loadSpeech(t, 48000*5), -48)
	a := New(pass{})
	a.SetEnabled(false)
	y := process(a, x)
	for i := 0; i+128 <= len(x); i++ {
		if y[i] != x[i] {
			t.Fatal("disabled AGC changed the signal")
		}
	}
}

func TestZeroAllocs(t *testing.T) {
	a := New(pass{})
	in := make([]float32, 480)
	out := make([]float32, 480)
	for i := range in {
		in[i] = float32(math.Sin(float64(i)*0.05)) * 0.01
	}
	if n := testing.AllocsPerRun(200, func() { a.ProcessBuffer(out, in) }); n != 0 {
		t.Fatalf("allocs/op = %v", n)
	}
}
