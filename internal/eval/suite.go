package eval

import (
	"fmt"
	"hash/fnv"
	"math"
	"path/filepath"
	"runtime"
	"sort"
	"sync"
)

// System is a denoiser under test. New must return a fresh instance (with
// clean internal state) and a function that releases it.
type System struct {
	Name string
	New  func() (Denoiser, func(), error)
}

// Config controls a suite run.
type Config struct {
	SNRs        []float64 // input SNRs in dB
	UttsPerCond int       // utterances per (noise, SNR) condition
	CleanUtts   int       // utterances evaluated with no noise at all
	WithSTOI    bool
	// WAVDir, if not empty, receives clean/noisy/<system> WAVs for the
	// first utterance of each condition (or all cases if AllWAVs).
	WAVDir  string
	AllWAVs bool
	Workers int
	// Channel, if set, degrades every case after mixing (Bluetooth HFP,
	// see ApplyChannel).
	Channel *Channel
}

// DefaultSNRs are the input SNRs of the standard run.
var DefaultSNRs = []float64{0, 5, 10, 20}

// CaseSpec identifies a case without holding its audio.
type CaseSpec struct {
	ID     string
	Utt    int // index into the corpus
	Noise  int // index into the noise list, -1 for clean
	SNR    float64
	Sample bool // first utterance of its condition (WAVs written)
}

// CaseResult is the score of one case for one system.
type CaseResult struct {
	Case      string
	Utterance string
	Voice     string
	Noise     string
	SNR       float64
	System    string
	Metrics   Metrics
}

// Plan lists the cases: every noise x SNR condition gets UttsPerCond
// utterances, rotating over voices and sentences so that each condition
// covers different talkers; plus CleanUtts noise-free cases.
func Plan(utts []Utterance, noises []NoiseType, cfg Config) []CaseSpec {
	nv := len(Voices)
	ns := len(utts) / nv
	pick := func(ci, k, per int) int {
		v := (ci + k*nv/max(1, per)) % nv
		s := (ci*3 + k) % ns
		return v*ns + s
	}
	var specs []CaseSpec
	ci := 0
	for ni, nt := range noises {
		for _, snr := range cfg.SNRs {
			for k := 0; k < cfg.UttsPerCond; k++ {
				u := pick(ci, k, cfg.UttsPerCond)
				specs = append(specs, CaseSpec{
					ID:     fmt.Sprintf("%s_%02gdB_%s", nt.Name, snr, utts[u].ID),
					Utt:    u,
					Noise:  ni,
					SNR:    snr,
					Sample: k == 0,
				})
			}
			ci++
		}
	}
	for k := 0; k < cfg.CleanUtts; k++ {
		u := pick(k, k, 1)
		specs = append(specs, CaseSpec{ID: "clean_" + utts[u].ID, Utt: u, Noise: -1, SNR: math.Inf(1), Sample: k == 0})
	}
	return specs
}

func seedOf(id string) uint64 {
	h := fnv.New64a()
	h.Write([]byte(id))
	return h.Sum64()
}

// BuildCase renders a case's audio.
func BuildCase(spec CaseSpec, utts []Utterance, noises []NoiseType) Case {
	nt := NoiseType{Name: "clean"}
	if spec.Noise >= 0 {
		nt = noises[spec.Noise]
	}
	c := MakeCase(spec.ID, utts[spec.Utt].Samples, nt, spec.SNR, NewRNG(seedOf(spec.ID)))
	c.Utterance = utts[spec.Utt].ID
	return c
}

// Run evaluates every system on every case and returns the results,
// ordered by case then system. progress (optional) is called after each
// case.
func Run(utts []Utterance, noises []NoiseType, systems []System, cfg Config, progress func(done, total int)) ([]CaseResult, error) {
	specs := Plan(utts, noises, cfg)
	workers := cfg.Workers
	if workers <= 0 {
		workers = runtime.NumCPU()
	}
	results := make([][]CaseResult, len(specs))
	jobs := make(chan int)
	var mu sync.Mutex
	var firstErr error
	done := 0
	var wg sync.WaitGroup
	for w := 0; w < workers; w++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := range jobs {
				res, err := runCase(specs[i], utts, noises, systems, cfg)
				mu.Lock()
				if err != nil && firstErr == nil {
					firstErr = err
				}
				results[i] = res
				done++
				if progress != nil {
					progress(done, len(specs))
				}
				mu.Unlock()
			}
		}()
	}
	for i := range specs {
		jobs <- i
	}
	close(jobs)
	wg.Wait()
	if firstErr != nil {
		return nil, firstErr
	}
	var all []CaseResult
	for _, r := range results {
		all = append(all, r...)
	}
	return all, nil
}

func runCase(spec CaseSpec, utts []Utterance, noises []NoiseType, systems []System, cfg Config) ([]CaseResult, error) {
	c := BuildCase(spec, utts, noises)
	if cfg.Channel != nil {
		ApplyChannel(&c, *cfg.Channel, NewRNG(seedOf(cfg.Channel.Name+spec.ID)))
		spec.ID = c.ID
	}
	writeWAV := cfg.WAVDir != "" && (spec.Sample || cfg.AllWAVs)
	dir := filepath.Join(cfg.WAVDir, spec.ID)
	if writeWAV {
		if err := WriteWAV(filepath.Join(dir, "clean.wav"), toF32(c.Clean), SampleRate, false); err != nil {
			return nil, err
		}
		if err := WriteWAV(filepath.Join(dir, "noisy.wav"), toF32(c.Noisy), SampleRate, false); err != nil {
			return nil, err
		}
	}
	var out []CaseResult
	for _, sys := range systems {
		d, release, err := sys.New()
		if err != nil {
			return nil, fmt.Errorf("%s: %w", sys.Name, err)
		}
		y := Process(d, c.Noisy)
		release()
		if writeWAV {
			if err := WriteWAV(filepath.Join(dir, sys.Name+".wav"), toF32(y), SampleRate, false); err != nil {
				return nil, err
			}
		}
		u := utts[spec.Utt]
		out = append(out, CaseResult{
			Case: spec.ID, Utterance: u.ID, Voice: u.Voice.Name, Noise: c.Noise, SNR: spec.SNR,
			System: sys.Name, Metrics: Score(&c, y, cfg.WithSTOI),
		})
	}
	return out, nil
}

// Agg is the mean of the metrics over a group of cases.
type Agg struct {
	N int
	Metrics
	MaxAbsLag int
}

// Aggregate averages results grouped by key(result). NaN values (e.g.
// STOI when disabled) are skipped per field.
func Aggregate(rs []CaseResult, key func(CaseResult) string) (map[string]*Agg, []string) {
	groups := map[string][]CaseResult{}
	var keys []string
	for _, r := range rs {
		k := key(r)
		if _, ok := groups[k]; !ok {
			keys = append(keys, k)
		}
		groups[k] = append(groups[k], r)
	}
	out := map[string]*Agg{}
	for k, g := range groups {
		a := &Agg{N: len(g)}
		f := func(get func(Metrics) float64) float64 {
			var s float64
			var n int
			for _, r := range g {
				v := get(r.Metrics)
				if math.IsNaN(v) || math.IsInf(v, 0) {
					continue
				}
				s += v
				n++
			}
			if n == 0 {
				return math.NaN()
			}
			return s / float64(n)
		}
		a.SNRIn = f(func(m Metrics) float64 { return m.SNRIn })
		a.SNROut = f(func(m Metrics) float64 { return m.SNROut })
		a.SegSNRIn = f(func(m Metrics) float64 { return m.SegSNRIn })
		a.SegSNROut = f(func(m Metrics) float64 { return m.SegSNROut })
		a.SISDRIn = f(func(m Metrics) float64 { return m.SISDRIn })
		a.SISDROut = f(func(m Metrics) float64 { return m.SISDROut })
		a.SISDRImp = f(func(m Metrics) float64 { return m.SISDRImp })
		a.NoiseAtt = f(func(m Metrics) float64 { return m.NoiseAtt })
		a.SpeechGain = f(func(m Metrics) float64 { return m.SpeechGain })
		a.SpeechLevel = f(func(m Metrics) float64 { return m.SpeechLevel })
		a.LSDIn = f(func(m Metrics) float64 { return m.LSDIn })
		a.LSDOut = f(func(m Metrics) float64 { return m.LSDOut })
		a.STOIIn = f(func(m Metrics) float64 { return m.STOIIn })
		a.STOIOut = f(func(m Metrics) float64 { return m.STOIOut })
		for _, r := range g {
			if l := abs(r.Metrics.Lag); l > a.MaxAbsLag {
				a.MaxAbsLag = l
			}
		}
		out[k] = a
	}
	return out, keys
}

func abs(x int) int {
	if x < 0 {
		return -x
	}
	return x
}

// Filter returns the results matching pred.
func Filter(rs []CaseResult, pred func(CaseResult) bool) []CaseResult {
	var out []CaseResult
	for _, r := range rs {
		if pred(r) {
			out = append(out, r)
		}
	}
	return out
}

// SystemNames returns the distinct system names in order of appearance.
func SystemNames(rs []CaseResult) []string {
	seen := map[string]bool{}
	var out []string
	for _, r := range rs {
		if !seen[r.System] {
			seen[r.System] = true
			out = append(out, r.System)
		}
	}
	return out
}

func sortedSNRs(rs []CaseResult) []float64 {
	seen := map[float64]bool{}
	var out []float64
	for _, r := range rs {
		if !math.IsInf(r.SNR, 0) && !seen[r.SNR] {
			seen[r.SNR] = true
			out = append(out, r.SNR)
		}
	}
	sort.Float64s(out)
	return out
}
