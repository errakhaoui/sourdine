package main

import (
	"math"
	"testing"
)

// The comparison must accept smooth drift resampling (what the engine does
// when the clocks differ) and still catch what the listener would hear.
func TestCompare(t *testing.T) {
	ref := synth(8 * rate)
	ref64 := f64(ref)
	const delay = 1234.0
	lo, hi := rate/2, len(ref)-rate/2
	mk := func(pos func(j int) float64) []float32 {
		rec := make([]float32, len(ref)+3000)
		for j := range rec {
			rec[j] = float32(interp(ref64, pos(j)))
		}
		return rec
	}
	cases := []struct {
		name string
		rec  []float32
		ok   bool
	}{
		{"bit-exact delay", mk(func(j int) float64 { return float64(j) - delay }), true},
		{"drift ramping to 300 ppm", mk(func(j int) float64 {
			x := float64(j) / float64(len(ref)) // 0..1
			return float64(j) - delay - 300e-6*float64(len(ref))*x*x/2
		}), true},
		{"constant -150 ppm", mk(func(j int) float64 { return (float64(j) - delay) * (1 - 150e-6) }), true},
	}
	// The old controller: one sample dropped or repeated every 40 ms.
	old := make([]float32, 0, len(ref)+3000)
	old = append(old, make([]float32, int(delay))...)
	for i, v := range ref {
		if i%1920 == 0 && i > 0 && (i/1920)%2 == 0 {
			continue // drop
		}
		old = append(old, v)
		if i%1920 == 0 && (i/1920)%2 == 1 {
			old = append(old, v) // repeat
		}
	}
	cases = append(cases, struct {
		name string
		rec  []float32
		ok   bool
	}{"drop/repeat every 40 ms (old controller)", old, false})
	gap := mk(func(j int) float64 { return float64(j) - delay })
	clear(gap[3*rate : 3*rate+rate*30/1000])
	cases = append(cases, struct {
		name string
		rec  []float32
		ok   bool
	}{"30 ms dropout", gap, false})

	// A dropout that shifts the timeline: 30 ms of silence inserted.
	ins := mk(func(j int) float64 { return float64(j) - delay })
	at := 4 * rate
	shifted := append(append(append([]float32{}, ins[:at]...), make([]float32, rate*30/1000)...), ins[at:]...)
	r, err := compare(ref, shifted, lo, hi, false)
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("%-42s residual %6.1f dB, glitches %3d, dropped %d, shifts %d", "30 ms inserted (timeline shift)", r.resDB, r.glitches, r.dropped, r.shifts)
	if r.shifts != 1 || r.glitches > 30 || r.dropped == 0 {
		t.Errorf("inserted silence: want 1 shift, a few glitch/dropped blocks around it; got %d shifts, %d glitches, %d dropped",
			r.shifts, r.glitches, r.dropped)
	}

	for _, c := range cases {
		r, err := compare(ref, c.rec, lo, hi, false)
		if err != nil {
			t.Fatalf("%s: %v", c.name, err)
		}
		pass := r.glitches == 0 && r.dropped == 0 && r.shifts == 0 && r.resDB <= -40
		t.Logf("%-42s residual %6.1f dB, glitches %3d, dropped %d, shifts %d, moved %.2f samples",
			c.name, r.resDB, r.glitches, r.dropped, r.shifts, r.moved)
		if pass != c.ok {
			t.Errorf("%s: pass = %v, want %v", c.name, pass, c.ok)
		}
		if c.name == "bit-exact delay" && !math.IsInf(r.resDB, -1) {
			t.Errorf("integer delay should compare bit-exact, residual %.1f dB", r.resDB)
		}
	}
}
