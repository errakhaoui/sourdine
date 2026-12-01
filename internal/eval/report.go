package eval

import (
	"encoding/json"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// ReportMeta describes a run for the report header.
type ReportMeta struct {
	Title    string
	Command  string
	Strength float64
	Quick    bool
	Noises   []NoiseType
	Latency  map[string]int // system -> LatencySamples()
	Elapsed  time.Duration
	Notes    []string
}

// jf makes a float JSON-safe (NaN/Inf -> null) and rounds to 3 decimals.
func jf(v float64) any {
	if math.IsNaN(v) || math.IsInf(v, 0) {
		return nil
	}
	return math.Round(v*1000) / 1000
}

func metricsJSON(m Metrics) map[string]any {
	return map[string]any{
		"snr_in": jf(m.SNRIn), "snr_out": jf(m.SNROut),
		"segsnr_in": jf(m.SegSNRIn), "segsnr_out": jf(m.SegSNROut),
		"sisdr_in": jf(m.SISDRIn), "sisdr_out": jf(m.SISDROut), "sisdr_imp": jf(m.SISDRImp),
		"noise_att_db": jf(m.NoiseAtt), "speech_gain_db": jf(m.SpeechGain), "speech_level_db": jf(m.SpeechLevel),
		"lsd_in": jf(m.LSDIn), "lsd_out": jf(m.LSDOut),
		"stoi_in": jf(m.STOIIn), "stoi_out": jf(m.STOIOut),
		"lag": m.Lag,
	}
}

// Summary groups results the way the report presents them.
type Summary struct {
	System  string
	ByNoise map[string]*Agg // noise -> mean over SNRs (noisy cases)
	ByCond  map[string]*Agg // "noise|snr" -> mean
	BySNR   map[string]*Agg // snr -> mean over noise types
	Clean   *Agg            // noise-free cases
	All     *Agg            // all noisy cases
}

func snrKey(v float64) string { return fmt.Sprintf("%g", v) }

// Summarize computes the Summary for one system.
func Summarize(rs []CaseResult, system string) Summary {
	mine := Filter(rs, func(r CaseResult) bool { return r.System == system })
	noisy := Filter(mine, func(r CaseResult) bool { return !math.IsInf(r.SNR, 1) })
	clean := Filter(mine, func(r CaseResult) bool { return math.IsInf(r.SNR, 1) })
	s := Summary{System: system}
	s.ByNoise, _ = Aggregate(noisy, func(r CaseResult) string { return r.Noise })
	s.ByCond, _ = Aggregate(noisy, func(r CaseResult) string { return r.Noise + "|" + snrKey(r.SNR) })
	s.BySNR, _ = Aggregate(noisy, func(r CaseResult) string { return snrKey(r.SNR) })
	if a, _ := Aggregate(clean, func(CaseResult) string { return "" }); a[""] != nil {
		s.Clean = a[""]
	}
	if a, _ := Aggregate(noisy, func(CaseResult) string { return "" }); a[""] != nil {
		s.All = a[""]
	}
	return s
}

func aggJSON(a *Agg) map[string]any {
	if a == nil {
		return nil
	}
	m := metricsJSON(a.Metrics)
	delete(m, "lag")
	m["n"] = a.N
	m["max_abs_lag"] = a.MaxAbsLag
	return m
}

// WriteJSON writes report.json.
func WriteJSON(path string, meta ReportMeta, rs []CaseResult) error {
	var cases []map[string]any
	for _, r := range rs {
		cases = append(cases, map[string]any{
			"case": r.Case, "utterance": r.Utterance, "voice": r.Voice, "noise": r.Noise,
			"snr": jf(r.SNR), "system": r.System, "metrics": metricsJSON(r.Metrics),
		})
	}
	summ := map[string]any{}
	for _, sys := range SystemNames(rs) {
		s := Summarize(rs, sys)
		bn := map[string]any{}
		for k, a := range s.ByNoise {
			bn[k] = aggJSON(a)
		}
		bc := map[string]any{}
		for k, a := range s.ByCond {
			bc[k] = aggJSON(a)
		}
		bs := map[string]any{}
		for k, a := range s.BySNR {
			bs[k] = aggJSON(a)
		}
		summ[sys] = map[string]any{"by_noise": bn, "by_condition": bc, "by_snr": bs, "clean": aggJSON(s.Clean), "all_noisy": aggJSON(s.All)}
	}
	doc := map[string]any{
		"generated": time.Now().Format(time.RFC3339),
		"command":   meta.Command,
		"strength":  meta.Strength,
		"quick":     meta.Quick,
		"latency":   meta.Latency,
		"summary":   summ,
		"cases":     cases,
	}
	b, err := json.MarshalIndent(doc, "", " ")
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	return os.WriteFile(path, b, 0o644)
}

func f1(v float64) string {
	if math.IsNaN(v) {
		return "–"
	}
	if math.IsInf(v, 0) {
		return "inf"
	}
	return fmt.Sprintf("%.1f", v)
}

func f2(v float64) string {
	if math.IsNaN(v) || math.IsInf(v, 0) {
		return "–"
	}
	return fmt.Sprintf("%.2f", v)
}

func sgn(v float64) string {
	if math.IsNaN(v) || math.IsInf(v, 0) {
		return f1(v)
	}
	return fmt.Sprintf("%+.1f", v)
}

// noiseTable renders the per-noise-type averages for one system.
func noiseTable(b *strings.Builder, s Summary, noises []string) {
	b.WriteString("| Noise | SI-SDR in | SI-SDR out | ΔSI-SDR | ΔSNR | ΔSegSNR | Noise-only atten. | Speech gain | Speech level | LSD in→out | STOI in→out |\n")
	b.WriteString("|---|---:|---:|---:|---:|---:|---:|---:|---:|---:|---:|\n")
	row := func(name string, a *Agg) {
		fmt.Fprintf(b, "| %s | %s | %s | %s | %s | %s | %s | %s | %s | %s→%s | %s→%s |\n", name,
			f1(a.SISDRIn), f1(a.SISDROut), sgn(a.SISDRImp), sgn(a.SNROut-a.SNRIn), sgn(a.SegSNROut-a.SegSNRIn),
			f1(a.NoiseAtt), sgn(a.SpeechGain), sgn(a.SpeechLevel), f1(a.LSDIn), f1(a.LSDOut), f2(a.STOIIn), f2(a.STOIOut))
	}
	for _, n := range noises {
		if a := s.ByNoise[n]; a != nil {
			row(n, a)
		}
	}
	if s.All != nil {
		row("**all noisy**", s.All)
	}
}

// WriteMarkdown writes report.md.
func WriteMarkdown(path string, meta ReportMeta, rs []CaseResult) error {
	var b strings.Builder
	title := meta.Title
	if title == "" {
		title = "Sourdine denoiser quality report"
	}
	fmt.Fprintf(&b, "# %s\n\n", title)
	fmt.Fprintf(&b, "Generated %s by `%s` in %s.\n\n", time.Now().Format("2006-01-02 15:04"), meta.Command, meta.Elapsed.Round(time.Second))
	mode := "full"
	if meta.Quick {
		mode = "quick"
	}
	fmt.Fprintf(&b, "Mode: **%s**, strength %.2f, %d result rows. Metric definitions: docs/eval.md.\n\n", mode, meta.Strength, len(rs))
	for _, n := range meta.Notes {
		fmt.Fprintf(&b, "> %s\n\n", n)
	}
	var noiseOrder []string
	b.WriteString("## Noise types\n\n| Name | Description |\n|---|---|\n")
	for _, n := range meta.Noises {
		noiseOrder = append(noiseOrder, n.Name)
		fmt.Fprintf(&b, "| %s | %s |\n", n.Name, n.Desc)
	}
	b.WriteString("\n")

	b.WriteString("## Alignment check\n\nOutput is shifted back by `LatencySamples()`; the residual lag is then measured by cross-correlation with the clean speech (should be 0).\n\n")
	b.WriteString("| System | LatencySamples | max abs residual lag (samples) |\n|---|---:|---:|\n")
	systems := SystemNames(rs)
	for _, sys := range systems {
		all, _ := Aggregate(Filter(rs, func(r CaseResult) bool { return r.System == sys }), func(CaseResult) string { return "" })
		fmt.Fprintf(&b, "| %s | %d | %d |\n", sys, meta.Latency[sys], all[""].MaxAbsLag)
	}
	b.WriteString("\n")

	for _, sys := range systems {
		s := Summarize(rs, sys)
		fmt.Fprintf(&b, "## %s: averages per noise type (over all SNRs)\n\n", sys)
		noiseTable(&b, s, noiseOrder)
		b.WriteString("\n")
		if s.Clean != nil {
			fmt.Fprintf(&b, "Clean speech, no noise (%d clips): speech gain %s dB, speech level %s dB, SI-SDR %s dB, LSD %s dB, STOI %s.\n\n",
				s.Clean.N, sgn(s.Clean.SpeechGain), sgn(s.Clean.SpeechLevel), f1(s.Clean.SISDROut), f1(s.Clean.LSDOut), f2(s.Clean.STOIOut))
		}
		fmt.Fprintf(&b, "### %s: averages per input SNR\n\n", sys)
		b.WriteString("| Input SNR | SI-SDR in | SI-SDR out | ΔSI-SDR | Noise-only atten. | Speech gain | STOI in→out |\n|---:|---:|---:|---:|---:|---:|---:|\n")
		for _, snr := range sortedSNRs(rs) {
			if a := s.BySNR[snrKey(snr)]; a != nil {
				fmt.Fprintf(&b, "| %g dB | %s | %s | %s | %s | %s | %s→%s |\n", snr, f1(a.SISDRIn), f1(a.SISDROut), sgn(a.SISDRImp), f1(a.NoiseAtt), sgn(a.SpeechGain), f2(a.STOIIn), f2(a.STOIOut))
			}
		}
		b.WriteString("\n")
		fmt.Fprintf(&b, "### %s: every noise type x SNR\n\n", sys)
		b.WriteString("| Noise | SNR | n | SI-SDR in | SI-SDR out | ΔSI-SDR | SegSNR in→out | Noise-only atten. | Speech gain | Speech level | LSD out | STOI in→out |\n")
		b.WriteString("|---|---:|---:|---:|---:|---:|---:|---:|---:|---:|---:|---:|\n")
		for _, n := range noiseOrder {
			for _, snr := range sortedSNRs(rs) {
				a := s.ByCond[n+"|"+snrKey(snr)]
				if a == nil {
					continue
				}
				fmt.Fprintf(&b, "| %s | %g | %d | %s | %s | %s | %s→%s | %s | %s | %s | %s | %s→%s |\n", n, snr, a.N,
					f1(a.SISDRIn), f1(a.SISDROut), sgn(a.SISDRImp), f1(a.SegSNRIn), f1(a.SegSNROut), f1(a.NoiseAtt),
					sgn(a.SpeechGain), sgn(a.SpeechLevel), f1(a.LSDOut), f2(a.STOIIn), f2(a.STOIOut))
			}
		}
		b.WriteString("\n")
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	return os.WriteFile(path, []byte(b.String()), 0o644)
}
