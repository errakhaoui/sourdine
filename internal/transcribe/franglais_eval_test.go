//go:build asreval

package transcribe

// Franglais dictation eval (docs/dictation-asr.md):
//
//	go test -tags asreval -run FranglaisEval -v -timeout 30m ./internal/transcribe/
//
// Synthetic clips are generated with `say` (never played) from
// testdata/franglais/synthetic.tsv into ~/Library/Caches/Sourdine-eval/franglais/synthetic.
// The real (owner) clips and their silver references stay outside the repo:
// ~/Library/Caches/Sourdine-eval/franglais/real/{ref.tsv,*.wav}.
// FG_ONLY=name1,name2 runs a subset of configs; FG_DUMP=dir writes hypotheses.

import (
	"bufio"
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"testing"
	"time"
	"unicode"
)

type fgClip struct {
	ID, Set, Ref string
	Terms        []string
	PCM          []float32
}

// fgVocab simulates vocab.Store.Prompt("fr") for a user who added their
// usual words (DefaultHint + list).
const fgVocab = "Réunion sur le déploiement Kubernetes, la PR et le sprint. " +
	"Pixelstore, Kubernetes, Datadog, Grafana, Jira, Terraform, GitHub, Slack, TypeScript, Claude, " +
	"UPS, DHL, retailer, shipping, GMV, KPI, CSE, standup, daily, PR, rollback, staging, hotfix, " +
	"onboarding, roadmap, board, backlog, pipeline, feature flag, Google Meet, lay-off, IA."

func fgCache() string {
	h, _ := os.UserHomeDir()
	return filepath.Join(h, "Library/Caches/Sourdine-eval/franglais")
}

func fgLoad(t *testing.T) []fgClip {
	var clips []fgClip
	synth := filepath.Join(fgCache(), "synthetic")
	_ = os.MkdirAll(synth, 0o755)
	for _, r := range fgTSV(t, "testdata/franglais/synthetic.tsv") { // id voice ref terms
		wav := filepath.Join(synth, r[0]+".wav")
		if _, err := os.Stat(wav); err != nil {
			aiff := filepath.Join(t.TempDir(), r[0]+".aiff")
			if out, err := exec.Command("say", "-v", r[1], "-o", aiff, r[2]).CombinedOutput(); err != nil {
				t.Skipf("say: %v %s", err, out)
			}
			if out, err := exec.Command("afconvert", "-f", "WAVE", "-d", "LEI16@16000", "-c", "1", aiff, wav).CombinedOutput(); err != nil {
				t.Skipf("afconvert: %v %s", err, out)
			}
		}
		clips = append(clips, fgClip{ID: r[0], Set: "synthetic", Ref: r[2], Terms: fgTerms(r[3])})
	}
	real := filepath.Join(fgCache(), "real")
	if _, err := os.Stat(filepath.Join(real, "ref.tsv")); err == nil {
		for _, r := range fgTSV(t, filepath.Join(real, "ref.tsv")) { // id set ref terms
			set := "real-" + r[1]
			clips = append(clips, fgClip{ID: r[0], Set: set, Ref: r[2], Terms: fgTerms(r[3])})
		}
	} else {
		t.Logf("no real clips (%s): synthetic only", real)
	}
	for i := range clips {
		dir := synth
		if clips[i].Set != "synthetic" {
			dir = real
		}
		pcm, err := ReadWAV(filepath.Join(dir, clips[i].ID+".wav"))
		if err != nil {
			t.Fatal(err)
		}
		clips[i].PCM = pcm
	}
	return clips
}

func fgTerms(s string) []string {
	var out []string
	for _, f := range strings.Split(s, ",") {
		if f = strings.TrimSpace(f); f != "" {
			out = append(out, f)
		}
	}
	return out
}

func fgTSV(t *testing.T, path string) [][]string {
	f, err := os.Open(path)
	if err != nil {
		t.Skip(err)
	}
	defer f.Close()
	var rows [][]string
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		l := sc.Text()
		if l == "" || strings.HasPrefix(l, "#") {
			continue
		}
		r := strings.Split(l, "\t")
		for len(r) < 4 {
			r = append(r, "")
		}
		rows = append(rows, r)
	}
	return rows
}

// fgNorm lowercases and splits on anything that is not a letter or digit
// ("l'API" -> "l api", "back-office" -> "back office").
func fgNorm(s string) []string {
	return strings.FieldsFunc(strings.ToLower(s), func(r rune) bool { return !unicode.IsLetter(r) && !unicode.IsDigit(r) })
}

func fgEdits(ref, hyp []string) int {
	prev := make([]int, len(hyp)+1)
	cur := make([]int, len(hyp)+1)
	for j := range prev {
		prev[j] = j
	}
	for i := 1; i <= len(ref); i++ {
		cur[0] = i
		for j := 1; j <= len(hyp); j++ {
			c := prev[j-1]
			if ref[i-1] != hyp[j-1] {
				c++
			}
			cur[j] = min(c, prev[j]+1, cur[j-1]+1)
		}
		prev, cur = cur, prev
	}
	return prev[len(hyp)]
}

func fgHasTerm(hyp, term string) bool {
	h := " " + strings.Join(fgNorm(hyp), " ") + " "
	return strings.Contains(h, " "+strings.Join(fgNorm(term), " ")+" ")
}

type fgConfig struct {
	Name   string
	Cfg    dictConfig
	Prompt string // caller prompt (vocab)
}

func TestFranglaisEval(t *testing.T) {
	needModel(t)
	clips := fgLoad(t)
	style := "Ok, point rapide : la story est en QA, les specs sont validées, je te ping après le workshop."
	list := DictStylePrompt
	configs := []fgConfig{
		{Name: "today (auto, greedy, no prompt)", Cfg: dictConfig{}},
		{Name: "fr", Cfg: dictConfig{Language: "fr"}},
		{Name: "auto + style", Cfg: dictConfig{Style: style}},
		{Name: "fr + style", Cfg: dictConfig{Language: "fr", Style: style}},
		{Name: "auto + vocab", Cfg: dictConfig{}, Prompt: fgVocab},
		{Name: "fr + vocab", Cfg: dictConfig{Language: "fr"}, Prompt: fgVocab},
		{Name: "fr + style; no fallback", Cfg: dictConfig{Language: "fr", Style: style, NoFallback: true}},
		{Name: "fr + style; beam 3", Cfg: dictConfig{Language: "fr", Style: style, Beam: 3}},
		{Name: "fr + style; beam 5", Cfg: dictConfig{Language: "fr", Style: style, Beam: 5}},
		{Name: "auto + vocab; beam 5", Cfg: dictConfig{Beam: 5}, Prompt: fgVocab},
		{Name: "auto + generic list", Cfg: dictConfig{Style: list}},
		{Name: "auto + generic list; beam 3", Cfg: dictConfig{Style: list, Beam: 3}},
		{Name: "auto + generic list; no fallback", Cfg: dictConfig{Style: list, NoFallback: true}},
		{Name: "auto + vocab; beam 3", Cfg: dictConfig{Beam: 3}, Prompt: fgVocab},
		{Name: "default (NewDictator)", Cfg: defaultDictConfig("")},
		{Name: "default + vocab", Cfg: defaultDictConfig(""), Prompt: fgVocab},
	}
	if only := os.Getenv("FG_ONLY"); only != "" {
		configs = slices.DeleteFunc(configs, func(c fgConfig) bool { return !strings.Contains(","+only+",", ","+c.Name+",") })
	}
	d := NewDictator(Options{})
	defer d.Close()
	ctx := context.Background()
	if _, err := d.load(ctx); err != nil {
		t.Skip(err)
	}
	// 5 s latency clip: synthetic s03 + s04 (~5 s of speech).
	var lat5 []float32
	for _, c := range clips {
		if c.ID == "s03" || c.ID == "s04" {
			lat5 = append(lat5, c.PCM...)
		}
	}
	if n := 5 * 16000; len(lat5) > n {
		lat5 = lat5[:n]
	}
	sets := []string{"synthetic", "real-franglais", "real-fr", "real-en"}
	var b strings.Builder
	fmt.Fprintf(&b, "| config | %s | 5 s clip latency |\n|---|", strings.Join(sets, " WER / terms | ")+" WER / terms")
	for range sets {
		b.WriteString("---|")
	}
	b.WriteString("---|\n")
	dump := os.Getenv("FG_DUMP")
	for _, cf := range configs {
		d.cfg = cf.Cfg
		type acc struct{ edits, words, hit, terms int }
		res := map[string]*acc{}
		var lines []string
		for _, c := range clips {
			hyp, _, err := d.DictatePrompt(ctx, c.PCM, cf.Prompt)
			if err != nil {
				t.Fatal(err)
			}
			a := res[c.Set]
			if a == nil {
				a = &acc{}
				res[c.Set] = a
			}
			r := fgNorm(c.Ref)
			a.edits += fgEdits(r, fgNorm(hyp))
			a.words += len(r)
			var miss []string
			for _, term := range c.Terms {
				a.terms++
				if fgHasTerm(hyp, term) {
					a.hit++
				} else {
					miss = append(miss, term)
				}
			}
			lines = append(lines, fmt.Sprintf("%s\t%s\t%s", c.ID, hyp, strings.Join(miss, ",")))
		}
		var ls []time.Duration
		for range 5 {
			t0 := time.Now()
			if _, _, err := d.DictatePrompt(ctx, lat5, cf.Prompt); err != nil {
				t.Fatal(err)
			}
			ls = append(ls, time.Since(t0))
		}
		sort.Slice(ls, func(i, j int) bool { return ls[i] < ls[j] })
		fmt.Fprintf(&b, "| %s |", cf.Name)
		for _, s := range sets {
			a := res[s]
			if a == nil || a.words == 0 {
				b.WriteString(" – |")
				continue
			}
			tp := "–"
			if a.terms > 0 {
				tp = fmt.Sprintf("%.0f %%", 100*float64(a.hit)/float64(a.terms))
			}
			fmt.Fprintf(&b, " %.1f %% / %s |", 100*float64(a.edits)/float64(a.words), tp)
		}
		fmt.Fprintf(&b, " %d ms |\n", ls[len(ls)/2].Milliseconds())
		t.Logf("ROW %s", b.String()[strings.LastIndex(strings.TrimSuffix(b.String(), "\n"), "\n")+1:])
		if dump != "" {
			_ = os.MkdirAll(dump, 0o755)
			name := strings.Map(func(r rune) rune {
				if unicode.IsLetter(r) || unicode.IsDigit(r) {
					return r
				}
				return '_'
			}, cf.Name)
			_ = os.WriteFile(filepath.Join(dump, name+".tsv"), []byte(strings.Join(lines, "\n")+"\n"), 0o644)
		}
	}
	t.Logf("\n%s", b.String())
}
