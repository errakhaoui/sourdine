package audio

import (
	"math"
	"math/rand"
	"testing"
)

// Bluetooth regression tests. A Bluetooth headset mic (HFP, 16 kHz) hands
// over 20 ms at once, every 20 ms, on its own clock. The old drift
// controller took that saw-tooth for clock drift and "corrected" it ~26
// times a second by dropping/repeating samples: colleagues heard crackling
// (docs/audio.md, "Clock drift"). These tests feed a pure sine through the
// real C callbacks with such a clock for 10 simulated minutes and check
// that the output is a clean, continuous sine.

type burstCase struct {
	name     string
	devRate  float64 // mic's nominal rate (48000, or 16000: our resampler)
	ppm      float64 // mic clock error vs the output device (+ = faster)
	burstMs  float64 // the mic delivers this much at once...
	cbFrames int     // ...as callbacks of this many frames (at devRate)
	jitterMs float64 // delivery late by |N(0, jitter)|, plus rare 4 ms hiccups
	outN     int     // output (feed) callback size
	secs     float64
}

type burstResult struct {
	maxPredErr   float64 // worst sine-prediction error after warm-up (a click is ~0.06)
	predDB       float64 // prediction error energy vs signal (THD+N-like), dB
	minPPM       float64 // per-10 ms frequency deviation vs the source sine
	maxPPM       float64
	maxPPMStep   float64 // largest change of that between two 10 ms blocks
	underruns    uint64  // after warm-up
	overruns     uint64
	discont      uint64 // skips/pads after start
	ratioPPM     float64
	meanLatMs    float64 // RingLatencyMs at the end
	maxFill      int
	zeroesPlayed int // exact zeros after warm-up (dropouts)
}

func simulateBursty(t *testing.T, c burstCase) burstResult {
	t.Helper()
	const outRate = 48000.0
	const f0 = 997.0 // Hz, at the mic's rate
	const amp = 0.5
	const warm = 20.0 // s: start-up and the controller settling

	r := newRig(gain(1), 1, MixFirstChannel)
	if c.devRate != 48000 {
		r.pl.setInputRate(c.devRate)
	}
	s := r.pl.addSink(outRate, 1, 0)
	rng := rand.New(rand.NewSource(42))

	inRate := c.devRate * (1 + c.ppm*1e-6) // mic samples per (output-clock) second
	burst := int(math.Round(c.burstMs / 1000 * c.devRate))
	cb := make([]float32, c.cbFrames)
	in := [][]float32{nil}
	out := [][]float32{make([]float32, c.outN)}

	// Output analysis, streaming: a sine obeys y[n] = 2cos(w) y[n-1] - y[n-2].
	w := 2 * math.Pi * f0 / c.devRate * c.devRate / outRate // cycles/output sample at nominal
	k2 := 2 * math.Cos(w)
	var y1, y2 float64
	var nSeen int
	var errE, sigE float64
	var blkA, blkB float64 // per 480 outputs: least-squares cos(w)
	blkN := 0
	prevPPM := math.NaN()
	res := burstResult{minPPM: math.Inf(1), maxPPM: math.Inf(-1)}
	var underAtWarm uint64
	warmed := false

	idx := 0 // next mic sample
	nextIn := float64(burst) / inRate
	m := 0
	tc := 0.0071
	for tc < c.secs {
		if nextIn <= tc {
			// One burst: several callbacks at (almost) the same time.
			r.now = int64(nextIn * 1e6)
			for off := 0; off < burst; off += c.cbFrames {
				k := min(c.cbFrames, burst-off)
				for i := 0; i < k; i++ {
					cb[i] = float32(amp * math.Sin(2*math.Pi*f0*float64(idx+i)/c.devRate))
				}
				idx += k
				in[0] = cb[:k]
				r.workDelay = int64(rng.Float64() * 1000) // worker wakes up to 1 ms late
				r.capture(in)
				r.now += 20
			}
			late := math.Abs(rng.NormFloat64()) * c.jitterMs
			if rng.Float64() < 0.01 {
				late += 4 // a Bluetooth hiccup
			}
			nextIn = float64(idx+burst)/inRate + late/1000
			continue
		}
		r.now = int64(tc * 1e6)
		if !warmed && tc > warm {
			warmed, underAtWarm = true, s.ring.Underruns()
		}
		r.play(0, out)
		for _, v := range out[0] {
			y := float64(v)
			if warmed {
				if y == 0 {
					res.zeroesPlayed++
				}
				if nSeen >= 2 {
					e := y - k2*y1 + y2
					res.maxPredErr = max(res.maxPredErr, math.Abs(e))
					errE += e * e
					sigE += y * y
					blkA += y1 * (y + y2)
					blkB += 2 * y1 * y1
					if blkN++; blkN == 480 {
						cw := min(max(blkA/blkB, -1), 1)
						ppm := (math.Acos(cw)/w - 1) * 1e6
						res.minPPM = min(res.minPPM, ppm)
						res.maxPPM = max(res.maxPPM, ppm)
						if !math.IsNaN(prevPPM) {
							res.maxPPMStep = max(res.maxPPMStep, math.Abs(ppm-prevPPM))
						}
						prevPPM = ppm
						blkA, blkB, blkN = 0, 0, 0
					}
				}
				nSeen++
				res.maxFill = max(res.maxFill, s.ring.Len())
			}
			y2, y1 = y1, y
		}
		m++
		jit := math.Abs(rng.NormFloat64()) * 0.05e-3 // output callbacks: tiny jitter
		tc = 0.0071 + float64(m*c.outN)/outRate + jit
	}
	res.predDB = 10 * math.Log10(errE/sigE)
	res.underruns = s.ring.Underruns() - underAtWarm
	res.overruns = s.ring.Overflows()
	res.discont = s.corrections.Load()
	res.ratioPPM = s.corr * 1e6
	res.meanLatMs = s.ringLatencyMs()
	return res
}

func TestBluetoothBurstsNoDiscontinuity(t *testing.T) {
	secs := 600.0 // 10 minutes
	if testing.Short() {
		secs = 90
	}
	cases := []burstCase{
		{"48k 20ms bursts +100ppm", 48000, +100, 20, 480, 0.3, 128, secs},
		{"48k 20ms bursts -100ppm", 48000, -100, 20, 480, 0.3, 128, secs},
		{"48k 20ms bursts 0ppm, 1ms jitter", 48000, 0, 20, 480, 1, 128, secs},
		{"16k 20ms bursts (own resampler) +100ppm", 16000, +100, 20, 160, 0.3, 128, secs},
		{"16k 20ms bursts (own resampler) -100ppm, out 480", 16000, -100, 20, 160, 0.3, 480, secs},
		{"48k 10ms blocks (built-in mic) +100ppm", 48000, +100, 10, 480, 0.1, 128, secs},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			r := simulateBursty(t, c)
			t.Logf("%.0f s: max click %.2g, prediction error %.1f dB, freq %+.1f..%+.1f ppm (max step %.2f ppm/10ms), ratio %+.1f ppm, "+
				"ring latency %.1f ms, max fill %d, underruns %d overruns %d discontinuities %d zeros %d",
				c.secs, r.maxPredErr, r.predDB, r.minPPM, r.maxPPM, r.maxPPMStep, r.ratioPPM,
				r.meanLatMs, r.maxFill, r.underruns, r.overruns, r.discont, r.zeroesPlayed)
			// A dropped/repeated sample on this sine is an error of ~0.06;
			// the resampler's own noise is ~1e-5.
			if r.maxPredErr > 1e-3 {
				t.Errorf("discontinuity in the output: prediction error %.3g", r.maxPredErr)
			}
			if r.predDB > -80 {
				t.Errorf("THD+N-like prediction error %.1f dB, want < -80 dB", r.predDB)
			}
			// Pitch: only the clock mismatch (+-100 ppm), changing smoothly.
			if lim := math.Abs(c.ppm) + 150; r.minPPM < -lim || r.maxPPM > lim {
				t.Errorf("frequency deviation %+.1f..%+.1f ppm, want within +-%.0f", r.minPPM, r.maxPPM, lim)
			}
			if r.maxPPMStep > 5 {
				t.Errorf("frequency jumps by %.1f ppm between 10 ms blocks", r.maxPPMStep)
			}
			if want := c.ppm; math.Abs(r.ratioPPM-want) > 15 {
				t.Errorf("ratio correction %+.1f ppm, want about %+.1f", r.ratioPPM, want)
			}
			if r.underruns != 0 || r.overruns != 0 || r.discont != 0 || r.zeroesPlayed != 0 {
				t.Errorf("after warm-up: underruns %d, overruns %d, discontinuities %d, zeros %d; want all 0",
					r.underruns, r.overruns, r.discont, r.zeroesPlayed)
			}
			// Bounded latency: margin + burst saw-tooth, nothing creeping.
			maxLat := 16.0
			if c.burstMs > 10 {
				maxLat = 50
			}
			if r.meanLatMs > maxLat || r.maxFill > int(48*(maxLat+c.burstMs+5)) {
				t.Errorf("latency: ring %.1f ms (max %.0f), max fill %d", r.meanLatMs, maxLat, r.maxFill)
			}
		})
	}
}

// TestBurstTargetMargin: the safety margin grows with the burst size (a
// late Bluetooth burst must not empty the ring), and stays at 7.5 ms for a
// mic that delivers every 10 ms.
func TestBurstTargetMargin(t *testing.T) {
	for _, c := range []struct {
		burstMs float64
		want    float64 // target lowest level, frames
	}{{10, 360}, {20, 1440}, {40, 1920}} {
		r := newRig(gain(1), 1, MixFirstChannel)
		s := r.pl.addSink(48000, 1, 0)
		n := int(c.burstMs * 48)
		in := [][]float32{make([]float32, 480)}
		out := [][]float32{make([]float32, 128)}
		tc := 0.0
		for k := 1; k <= 200; k++ {
			tin := float64(k) * c.burstMs / 1000
			for ; tc < tin; tc += 128.0 / 48000 {
				r.now = int64(tc * 1e6)
				r.play(0, out)
			}
			r.now = int64(tin * 1e6)
			for off := 0; off < n; off += 480 {
				r.capture(in)
			}
		}
		if math.Abs(s.target-c.want) > 10 {
			t.Errorf("%v ms bursts: target %.0f frames, want %.0f", c.burstMs, s.target, c.want)
		}
		if got := math.Float64frombits(r.pl.burstBits.Load()) / 1000; math.Abs(got-c.burstMs) > 0.5 {
			t.Errorf("measured burst period %.1f ms, want %.0f", got, c.burstMs)
		}
	}
}

// TestDriftRatioOneIsBitExact: when both clocks agree the output is the
// processed input, sample for sample (the resampler passes through).
func TestDriftRatioOneIsBitExact(t *testing.T) {
	r := newRig(gain(1), 1, MixFirstChannel)
	s := r.pl.addSink(48000, 1, 0)
	rng := rand.New(rand.NewSource(3))
	in := [][]float32{make([]float32, 480)}
	out := [][]float32{make([]float32, 128)}
	var src, got []float32
	tc := 0.0021
	for k := 0; k < 3000; k++ { // 30 s
		for i := range in[0] {
			in[0][i] = float32(rng.NormFloat64() * 0.1)
		}
		src = append(src, in[0]...)
		for ; tc < float64(k+1)/100; tc += 128.0 / 48000 { // events in time order
			r.now = int64(tc * 1e6)
			r.play(0, out)
			got = append(got, out[0]...)
		}
		r.now = int64(k+1) * 10_000
		r.capture(in)
	}
	if s.corr != 0 || s.corrections.Load() != 0 {
		t.Fatalf("equal clocks: ratio %g, discontinuities %d", s.corr, s.corrections.Load())
	}
	// Align one second after the output started (past the start-up trim),
	// then compare everything after that.
	start := -1
	for i, v := range got {
		if v != 0 {
			start = i + 48000
			break
		}
	}
	if start < 0 || start+2 >= len(got) {
		t.Fatal("no output")
	}
	off := -1
	for j := 0; j+2 < len(src); j++ {
		if src[j] == got[start] && src[j+1] == got[start+1] && src[j+2] == got[start+2] {
			off = j
			break
		}
	}
	if off < 0 {
		t.Fatal("output does not match the input")
	}
	n := 0
	for i := start; i < len(got) && off+i-start < len(src); i++ {
		if got[i] != src[off+i-start] {
			t.Fatalf("sample %d differs: %v vs %v", i, got[i], src[off+i-start])
		}
		n++
	}
	if n < 48000*20 {
		t.Fatalf("only %d samples compared", n)
	}
}

// TestBluetoothRadioGapRecovers: the headset sends nothing for a while (a
// radio gap), then catches up with the audio it held back. That one
// dropout cannot be avoided; it must fade out and in (no click), restart at
// the target (no stale audio followed by a jump), drop any late catch-up
// excess with a crossfade (not drain it for seconds at 1000 ppm), and leave
// the latency and the learned drift as they were.
func TestBluetoothRadioGapRecovers(t *testing.T) {
	cases := []struct {
		name                   string
		gapMs, holdMs, catchMs float64 // silence; then normal pace still behind; then catch-up time
	}{
		{"120 ms gap, catch-up at once", 120, 0, 0},
		{"40 ms gap, catch-up 100 ms later over 200 ms", 40, 100, 200},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) { radioGap(t, c.gapMs, c.holdMs, c.catchMs) })
	}
}

func radioGap(t *testing.T, gapMs, holdMs, catchMs float64) {
	const f0, amp, tGap = 997.0, 0.5, 30.0
	r := newRig(gain(1), 1, MixFirstChannel)
	s := r.pl.addSink(48000, 1, 0)
	cb := make([]float32, 480)
	in := [][]float32{cb}
	out := [][]float32{make([]float32, 128)}
	var got []float32
	// available: mic samples the headset has handed over by time x.
	gap, hold, catch := gapMs/1000, holdMs/1000, catchMs/1000
	available := func(x float64) int {
		back := 0.0
		switch {
		case x < tGap:
		case x < tGap+gap:
			back = (x - tGap) // nothing new
		case x < tGap+gap+hold:
			back = gap
		case x < tGap+gap+hold+catch:
			back = gap * (1 - (x-tGap-gap-hold)/catch)
		}
		return int((x - back) * 48000)
	}
	idx, k := 0, 1
	nextIn, tc := 0.02, 0.0071
	m := 0
	for tc < 60 {
		if nextIn <= tc {
			r.now = int64(nextIn * 1e6)
			for due := available(nextIn+1e-9) - idx; due >= 480; due -= 480 {
				for i := range cb {
					cb[i] = float32(amp * math.Sin(2*math.Pi*f0*float64(idx+i)/48000))
				}
				idx += 480
				r.capture(in)
			}
			k++
			nextIn = float64(k) * 0.02
			continue
		}
		r.now = int64(tc * 1e6)
		r.play(0, out)
		got = append(got, out[0]...)
		m++
		tc = 0.0071 + float64(m*128)/48000
	}
	if u := s.ring.Underruns(); u != 1 {
		t.Fatalf("underruns = %d, want exactly 1 (the gap)", u)
	}
	// Zero runs after the start: exactly one (the gap).
	warm := 48000 * 5
	var runs [][2]int
	for i := warm; i < len(got); i++ {
		if got[i] == 0 && got[i-1] != 0 {
			j := i
			for j < len(got) && got[j] == 0 {
				j++
			}
			runs = append(runs, [2]int{i, j})
			i = j
		}
	}
	if len(runs) != 1 {
		t.Fatalf("%d silent stretches after warm-up, want 1: %v", len(runs), runs)
	}
	silMs := float64(runs[0][1]-runs[0][0]) / 48
	// Everywhere else the sine must be continuous, fades and splices
	// included (a 1 ms fade or crossfade is smooth; a jump is ~0.06+).
	w := 2 * math.Pi * f0 / 48000
	k2 := 2 * math.Cos(w)
	worst, at := 0.0, 0
	for i := warm; i < len(got); i++ {
		if i >= runs[0][0]-2 && i < runs[0][1]+2 {
			continue
		}
		e := math.Abs(float64(got[i]) - k2*float64(got[i-1]) + float64(got[i-2]))
		if e > worst {
			worst, at = e, i
		}
	}
	t.Logf("gap played as %.1f ms of silence; worst prediction error elsewhere %.2g at %.3f s; splices %d; margin %d, ring latency %.1f ms, ratio %+.1f ppm",
		silMs, worst, float64(at)/48000, s.corrections.Load(), s.margin, s.ringLatencyMs(), s.corr*1e6)
	if worst > 0.03 {
		t.Errorf("jump in the waveform at %.3f s (error %.3g)", float64(at)/48000, worst)
	}
	if silMs > gapMs+40 {
		t.Errorf("silence lasted %.1f ms for a %.0f ms gap", silMs, gapMs)
	}
	if s.corrections.Load() > 1 {
		t.Errorf("%d splices, want at most 1", s.corrections.Load())
	}
	if s.ringLatencyMs() > 55 {
		t.Errorf("latency stayed high after the gap: %.1f ms", s.ringLatencyMs())
	}
	if math.Abs(s.corr*1e6) > 20 {
		t.Errorf("drift estimate wound up by the gap: %+.1f ppm (clocks are equal)", s.corr*1e6)
	}
}
