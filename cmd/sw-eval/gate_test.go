//go:build quality

// Quality gate: runs the quick evaluation with the real RNNoise and checks
// thresholds. Run with:
//
//	go test -tags quality ./cmd/sw-eval/
//
// Needs macOS `say` the first time (the speech corpus is then cached in
// testdata/generated). DEMAND noises are used only if already cached (run
// `go run ./cmd/sw-eval` once to download them); the test never downloads.
//
// Thresholds were set from measured quick-mode results (docs/eval.md) with
// a margin. Measured values are logged on every run. Known weaknesses
// (babble, cafe) are NOT hidden: they are reported and only guarded
// against getting even worse.
package main

import (
	"maps"
	"math"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"

	"sourdine/internal/eval"
)

var (
	stationary = []string{"white", "pink", "brown", "hum", "fan"}
	// Non-speech noises RNNoise is expected to handle (stationary or not).
	handled = append(slices.Clone(stationary), "keyboard", "bark", "siren")
	// Noises made of other voices: RNNoise cannot tell them from the talker.
	voiceLike = []string{"babble", "cafe"}
)

func TestQualityGate(t *testing.T) {
	out := t.TempDir()
	o := options{
		Out: out, Data: filepath.Join("..", "..", "testdata", "generated"), Quick: true, Strength: 1,
		STOI: true, WAVs: "none", Demand: true, Fetch: false, Systems: "passthrough,rnnoise",
	}
	if !eval.TTSAvailable() {
		t.Skip("macOS say/afconvert not available")
	}
	rs, meta, err := run(o, "go test -tags quality ./cmd/sw-eval/")
	if err != nil {
		t.Fatal(err)
	}
	if err := eval.WriteMarkdown(filepath.Join(out, "report.md"), meta, rs); err != nil {
		t.Fatal(err)
	}

	pass := eval.Summarize(rs, "passthrough")
	rn := eval.Summarize(rs, "rnnoise")

	// 1. Harness sanity: a passthrough must score exactly "no change".
	if pass.All.MaxAbsLag != 0 {
		t.Errorf("passthrough: residual lag %d samples, want 0 (LatencySamples wrong?)", pass.All.MaxAbsLag)
	}
	for name, v := range map[string]float64{"ΔSI-SDR": pass.All.SISDRImp, "noise atten": pass.All.NoiseAtt, "speech gain": pass.All.SpeechGain} {
		if math.Abs(v) > 0.01 {
			t.Errorf("passthrough %s = %.3f dB, want 0", name, v)
		}
	}

	// 2. Alignment: RNNoise output must line up with the input once
	// LatencySamples() is removed. Measured: 0 or -1 sample (a sub-sample
	// phase shift of the band filters), so allow 1.
	if rn.All.MaxAbsLag > 1 {
		t.Errorf("rnnoise: residual lag %d samples after removing LatencySamples()=%d, want <= 1",
			rn.All.MaxAbsLag, meta.Latency["rnnoise"])
	}

	// 3. Clean speech (no noise) must pass almost untouched.
	// Measured: gain -0.1 dB, STOI 1.00, SI-SDR 16.9 dB.
	if c := rn.Clean; c != nil {
		t.Logf("clean speech: gain %+.2f dB, STOI %.3f, SI-SDR %.1f dB, LSD %.2f dB", c.SpeechGain, c.STOIOut, c.SISDROut, c.LSDOut)
		if math.Abs(c.SpeechGain) > 1 {
			t.Errorf("clean speech gain %+.2f dB, want within ±1 dB", c.SpeechGain)
		}
		if c.STOIOut < 0.95 {
			t.Errorf("clean speech STOI %.3f, want >= 0.95", c.STOIOut)
		}
		if c.SISDROut < 12 {
			t.Errorf("clean speech SI-SDR %.1f dB, want >= 12 (distortion)", c.SISDROut)
		}
	}

	// 4. Per condition (noise x SNR) checks.
	keys := slices.Collect(maps.Keys(rn.ByCond))
	slices.SortFunc(keys, func(a, b string) int { // by noise, then numeric SNR
		na, sa, _ := strings.Cut(a, "|")
		nb, sb, _ := strings.Cut(b, "|")
		if na != nb {
			return strings.Compare(na, nb)
		}
		fa, _ := strconv.ParseFloat(sa, 64)
		fb, _ := strconv.ParseFloat(sb, 64)
		return int(fa - fb)
	})
	for _, key := range keys {
		a := rn.ByCond[key]
		noise, snrS, _ := strings.Cut(key, "|")
		snr, err := strconv.ParseFloat(snrS, 64)
		if err != nil {
			t.Fatalf("bad condition key %q", key)
		}
		t.Logf("%-16s %4.0f dB: ΔSI-SDR %+6.1f  atten %5.1f  speech gain %+5.1f  STOI %.2f→%.2f",
			noise, snr, a.SISDRImp, a.NoiseAtt, a.SpeechGain, a.STOIIn, a.STOIOut)
		switch {
		case slices.Contains(stationary, noise):
			// Measured min 34 dB (hum @20), typically 45-75 dB.
			if a.NoiseAtt < 20 {
				t.Errorf("%s: stationary noise-only attenuation %.1f dB, want >= 20", key, a.NoiseAtt)
			}
		}
		if slices.Contains(handled, noise) {
			// Measured min +4.7 dB (fan @10).
			if snr <= 10 && a.SISDRImp < 2 {
				t.Errorf("%s: ΔSI-SDR %+.1f dB at %g dB input SNR, want >= +2", key, a.SISDRImp, snr)
			}
			// Measured worst -2.4 dB (fan @0).
			if math.Abs(a.SpeechGain) > 3 {
				t.Errorf("%s: speech gain %+.1f dB, want within ±3 dB", key, a.SpeechGain)
			}
			// Measured: STOI never drops by more than 0.01.
			if a.STOIOut < a.STOIIn-0.03 {
				t.Errorf("%s: STOI dropped %.2f -> %.2f", key, a.STOIIn, a.STOIOut)
			}
		}
		if strings.HasPrefix(noise, "demand_") {
			// Real recordings: only the basics.
			if snr <= 10 && a.SISDRImp < 0 {
				t.Errorf("%s: ΔSI-SDR %+.1f dB on real noise, want > 0", key, a.SISDRImp)
			}
		}
	}

	// 5. Known weakness: babble / cafe (background voices). RNNoise removes
	// part of the talker too (measured speech gain down to -17 dB and
	// ΔSI-SDR -2..-8 dB). Not a pass criterion, only a guard against
	// getting worse than measured.
	for _, n := range voiceLike {
		a := rn.ByNoise[n]
		if a == nil {
			continue
		}
		t.Logf("KNOWN WEAKNESS %s: ΔSI-SDR %+.1f dB, speech gain %+.1f dB, STOI %.2f→%.2f",
			n, a.SISDRImp, a.SpeechGain, a.STOIIn, a.STOIOut)
		if a.SISDRImp < -9 || a.SpeechGain < -14 {
			t.Errorf("%s got worse than the measured baseline: ΔSI-SDR %+.1f (baseline -4.6), speech gain %+.1f (baseline -8.7)",
				n, a.SISDRImp, a.SpeechGain)
		}
	}
}
