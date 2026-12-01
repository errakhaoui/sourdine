// Command sw-eval measures the Sourdine denoiser offline.
//
// It synthesizes clean speech with macOS `say` (cached), mixes it with
// generated and (optionally) real DEMAND noises at several SNRs, runs a
// passthrough baseline and RNNoise, and writes:
//
//	<out>/report.md    tables per noise type x SNR, averages
//	<out>/report.json  every case and the summaries
//	<out>/wav/<case>/{clean,noisy,passthrough,rnnoise}.wav  (listen to them)
//
// Usage:
//
//	go run ./cmd/sw-eval -out eval-out            # full run (~1-2 min)
//	go run ./cmd/sw-eval -out eval-out -quick     # quick run (~15 s)
//	go run ./cmd/sw-eval -strength 0.5            # wet/dry strength
//	go run ./cmd/sw-eval -channel bt16 -systems passthrough,rnnoise,narrowband -out eval-out/bt16
package main

import (
	"flag"
	"fmt"
	"log"
	"maps"
	"math"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"sourdine/internal/denoise"
	"sourdine/internal/eval"
)

type options struct {
	Out      string
	Data     string
	Quick    bool
	Strength float64
	STOI     bool
	WAVs     string // sample | all | none
	Demand   bool
	Fetch    bool
	Utts     int
	Workers  int
	Systems  string
	Channel  string
	Verbose  bool
}

func main() {
	var o options
	flag.StringVar(&o.Out, "out", "eval-out", "output directory for report.md, report.json and WAVs")
	flag.StringVar(&o.Data, "data", "testdata/generated", "cache directory for generated speech and downloaded noise")
	flag.BoolVar(&o.Quick, "quick", false, "quick mode: 3 utterances per condition, 3 clean clips")
	flag.Float64Var(&o.Strength, "strength", 1, "suppression strength 0..1 (Suppressor.SetStrength)")
	flag.BoolVar(&o.STOI, "stoi", true, "compute STOI (slowest metric)")
	flag.StringVar(&o.WAVs, "wavs", "sample", "which WAVs to write: sample (1 per noise x SNR), all, none")
	flag.BoolVar(&o.Demand, "demand", true, "include real DEMAND noise recordings (cached in -data)")
	flag.BoolVar(&o.Fetch, "fetch", true, "download missing DEMAND excerpts (~12 MB, HTTP range requests to zenodo.org)")
	flag.IntVar(&o.Utts, "utts", 0, "utterances per noise x SNR condition (default 6, quick 3)")
	flag.IntVar(&o.Workers, "workers", 0, "parallel workers (default: number of CPUs)")
	flag.StringVar(&o.Systems, "systems", "passthrough,rnnoise", "comma-separated systems to evaluate")
	flag.StringVar(&o.Channel, "channel", "", "degrade every case through a Bluetooth HFP channel: bt16 (mSBC-like) or bt8 (CVSD-like); empty = none")
	flag.BoolVar(&o.Verbose, "v", false, "print progress")
	flag.Parse()

	start := time.Now()
	rs, meta, err := run(o, "go run ./cmd/sw-eval "+strings.Join(os.Args[1:], " "))
	if err != nil {
		log.Fatal(err)
	}
	meta.Elapsed = time.Since(start)
	if err := eval.WriteMarkdown(filepath.Join(o.Out, "report.md"), meta, rs); err != nil {
		log.Fatal(err)
	}
	if err := eval.WriteJSON(filepath.Join(o.Out, "report.json"), meta, rs); err != nil {
		log.Fatal(err)
	}
	printSummary(rs)
	fmt.Printf("\nwrote %s and report.json (%d rows) in %s\n", filepath.Join(o.Out, "report.md"), len(rs), meta.Elapsed.Round(time.Second))
}

// systems builds the requested systems with the given strength.
func systems(names string, strength float64) ([]eval.System, error) {
	var out []eval.System
	for _, n := range strings.Split(names, ",") {
		n = strings.TrimSpace(n)
		var mk func() (denoise.Processor, error)
		switch n {
		case "passthrough":
			mk = func() (denoise.Processor, error) { return denoise.NewPassthrough(), nil }
		case "rnnoise":
			mk = denoise.NewRNNoise
		case "narrowband":
			mk = func() (denoise.Processor, error) { return denoise.NewNarrowband() }
		case "":
			continue
		default:
			return nil, fmt.Errorf("unknown system %q (want passthrough, rnnoise, narrowband)", n)
		}
		out = append(out, eval.System{Name: n, New: func() (eval.Denoiser, func(), error) {
			p, err := mk()
			if err != nil {
				return nil, nil, err
			}
			s := denoise.NewSuppressor(p)
			s.SetStrength(float32(strength))
			return s, func() { s.Close() }, nil
		}})
	}
	return out, nil
}

// run loads data, evaluates the systems and returns the results.
func run(o options, command string) ([]eval.CaseResult, eval.ReportMeta, error) {
	meta := eval.ReportMeta{Command: command, Strength: o.Strength, Quick: o.Quick, Latency: map[string]int{}}
	sys, err := systems(o.Systems, o.Strength)
	if err != nil {
		return nil, meta, err
	}
	for _, s := range sys {
		d, release, err := s.New()
		if err != nil {
			return nil, meta, fmt.Errorf("%s: %w", s.Name, err)
		}
		meta.Latency[s.Name] = d.LatencySamples()
		release()
	}
	logf := func(format string, a ...any) {
		if o.Verbose {
			log.Printf(format, a...)
		}
	}
	logf("synthesizing / loading speech corpus in %s", o.Data)
	utts, err := eval.LoadCorpus(o.Data)
	if err != nil {
		return nil, meta, err
	}
	babble, err := eval.LoadBabble(o.Data)
	if err != nil {
		return nil, meta, err
	}
	noises := eval.SyntheticNoises(babble)
	if o.Demand {
		dn, errs := eval.LoadDEMAND(o.Data, o.Fetch)
		noises = append(noises, dn...)
		for _, e := range errs {
			meta.Notes = append(meta.Notes, "skipped: "+e.Error())
			logf("%v", e)
		}
	}
	meta.Noises = noises
	cfg := eval.Config{SNRs: eval.DefaultSNRs, UttsPerCond: 6, CleanUtts: 12, WithSTOI: o.STOI, Workers: o.Workers}
	if o.Channel != "" {
		i := slices.IndexFunc(eval.BTChannels, func(c eval.Channel) bool { return c.Name == o.Channel })
		if i < 0 {
			return nil, meta, fmt.Errorf("-channel must be bt16 or bt8")
		}
		ch := eval.BTChannels[i]
		cfg.Channel = &ch
		meta.Title = "Sourdine denoiser quality report, Bluetooth channel " + ch.Name
		meta.Notes = append(meta.Notes, "Channel "+ch.Name+": "+ch.Desc+". Reference = clean speech through the same level drift and band limit.")
		meta.Noises = nil
		for _, n := range noises {
			n.Name = ch.Name + ":" + n.Name
			meta.Noises = append(meta.Noises, n)
		}
	}
	if o.Quick {
		cfg.UttsPerCond, cfg.CleanUtts = 3, 3
	}
	if o.Utts > 0 {
		cfg.UttsPerCond = o.Utts
	}
	switch o.WAVs {
	case "sample":
		cfg.WAVDir = filepath.Join(o.Out, "wav")
	case "all":
		cfg.WAVDir, cfg.AllWAVs = filepath.Join(o.Out, "wav"), true
	case "none":
	default:
		return nil, meta, fmt.Errorf("-wavs must be sample, all or none")
	}
	if cfg.WAVDir != "" {
		os.RemoveAll(cfg.WAVDir)
	}
	logf("running %d noise types x %d SNRs x %d utterances", len(noises), len(cfg.SNRs), cfg.UttsPerCond)
	rs, err := eval.Run(utts, noises, sys, cfg, func(done, total int) {
		if o.Verbose && (done%50 == 0 || done == total) {
			log.Printf("%d/%d cases", done, total)
		}
	})
	return rs, meta, err
}

func printSummary(rs []eval.CaseResult) {
	for _, sys := range eval.SystemNames(rs) {
		s := eval.Summarize(rs, sys)
		fmt.Printf("\n%s (averages over SNRs)\n%-18s %8s %8s %8s %8s\n", sys, "noise", "dSISDR", "atten", "spGain", "dSTOI")
		for _, nt := range slices.Sorted(maps.Keys(s.ByNoise)) {
			a := s.ByNoise[nt]
			stoi := "       -"
			if d := a.STOIOut - a.STOIIn; !math.IsNaN(d) {
				stoi = fmt.Sprintf("%+8.2f", d)
			}
			fmt.Printf("%-18s %+8.1f %8.1f %+8.1f %s\n", nt, a.SISDRImp, a.NoiseAtt, a.SpeechGain, stoi)
		}
		if s.Clean != nil && !math.IsNaN(s.Clean.SpeechGain) {
			fmt.Printf("%-18s %8s %8s %+8.1f   (no noise)\n", "clean", "", "", s.Clean.SpeechGain)
		}
	}
}
