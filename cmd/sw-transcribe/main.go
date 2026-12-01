// Command sw-transcribe transcribes a recorded meeting directory, or runs
// the synthetic benchmark.
//
//	go run ./cmd/sw-transcribe <meeting-dir>        print the transcript
//	go run ./cmd/sw-transcribe -w <meeting-dir>     also write transcript.json
//	go run ./cmd/sw-transcribe -download            fetch the models
//	go run ./cmd/sw-transcribe -eval [-docs]        synthetic benchmark
package main

import (
	"bytes"
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"sourdine/internal/meeting"
	"sourdine/internal/transcribe"
	"sourdine/internal/transcribe/bench"
)

func main() {
	var (
		model    = flag.String("model", "", "whisper model file (default "+transcribe.DefaultModel+")")
		lang     = flag.String("lang", "", "force language (fr, en...); default auto")
		speakers = flag.Int("speakers", 0, "number of remote speakers (0 = auto)")
		thresh   = flag.Float64("threshold", 0, "diarization clustering threshold (0 = default)")
		cpu      = flag.Bool("cpu", false, "disable Metal")
		write    = flag.Bool("w", false, "write transcript.json into the meeting dir")
		jsonOut  = flag.Bool("json", false, "print JSON instead of text")
		download = flag.Bool("download", false, "download the default models and exit")
		eval     = flag.Bool("eval", false, "run the synthetic benchmark")
		evalDir  = flag.String("evaldir", filepath.Join(os.TempDir(), "sw-transcribe-eval"), "where -eval builds its meetings")
		docs     = flag.Bool("docs", false, "with -eval: update the numbers in docs/transcribe.md")
		evalRun  = flag.String("eval-run", "", "internal: run one benchmark config (JSON)")
	)
	flag.Parse()
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	opts := transcribe.Options{Model: *model, Language: *lang, NumSpeakers: *speakers,
		ClusterThreshold: float32(*thresh), CPUOnly: *cpu}
	switch {
	case *evalRun != "":
		must(runOne(ctx, *evalRun))
	case *download:
		must(transcribe.EnsureModelsFor(ctx, opts, bar))
		fmt.Fprintln(os.Stderr)
	case *eval:
		must(runEval(ctx, *evalDir, *docs))
	default:
		if flag.NArg() != 1 {
			flag.Usage()
			os.Exit(2)
		}
		dir := flag.Arg(0)
		if !transcribe.ModelsReady() || *model != "" {
			must(transcribe.EnsureModelsFor(ctx, opts, bar))
		}
		var st transcribe.Stats
		opts.Stats = &st
		t, err := transcribe.Transcribe(ctx, dir, opts, bar)
		fmt.Fprintln(os.Stderr)
		must(err)
		if *jsonOut {
			b, _ := json.MarshalIndent(t, "", "  ")
			fmt.Println(string(b))
		} else {
			fmt.Print(bench.Format(t))
		}
		fmt.Fprintf(os.Stderr, "%s, language %s, %.0f s audio in %.1f s (RTF %.3f): load %.1f s, VAD %.1f s, diarization %.1f s (parallel), whisper %.1f s over %d chunks; echo dropped %d, invented dropped %d; %s\n",
			t.Model, t.Language, st.AudioSeconds, st.Total.Seconds(), st.Total.Seconds()/max(st.AudioSeconds, 1e-9),
			st.Load.Seconds(), st.VAD.Seconds(), st.Diarize.Seconds(), st.ASR.Seconds(), st.Chunks,
			st.EchoDropped, st.Hallucination, strings.Join(st.Devices, ", "))
		if *write {
			b, _ := json.MarshalIndent(t, "", "  ")
			must(os.WriteFile(filepath.Join(dir, meeting.TranscriptFile), b, 0o644))
		}
	}
}

func bar(stage string, f float64) {
	fmt.Fprintf(os.Stderr, "\r%-40s %3.0f%%", stage, f*100)
}

func must(err error) {
	if err != nil {
		fmt.Fprintln(os.Stderr, "sw-transcribe:", err)
		os.Exit(1)
	}
}

// ---------------------------------------------------------------- eval

type config struct {
	Name     string `json:"name"`
	Meeting  string `json:"meeting"` // dir
	Model    string `json:"model"`
	CPU      bool   `json:"cpu"`
	NoEcho   bool   `json:"no_echo_filter"`
	Threshld float32
}

type result struct {
	Config  config        `json:"config"`
	Metrics bench.Metrics `json:"metrics"`
	Text    string        `json:"text"`
}

// runOne runs a single config in this process (so memory is per config).
func runOne(ctx context.Context, js string) error {
	var c config
	if err := json.Unmarshal([]byte(js), &c); err != nil {
		return err
	}
	refs, err := bench.LoadRefs(c.Meeting)
	if err != nil {
		return err
	}
	var st transcribe.Stats
	t, err := transcribe.Transcribe(ctx, c.Meeting, transcribe.Options{
		Model: c.Model, CPUOnly: c.CPU, NoEchoFilter: c.NoEcho, ClusterThreshold: c.Threshld, Stats: &st,
	}, nil)
	if err != nil {
		return err
	}
	m := bench.Score(t, refs, &st)
	var ru syscall.Rusage
	syscall.Getrusage(syscall.RUSAGE_SELF, &ru)
	m.PeakRSSMB = float64(ru.Maxrss) / (1 << 20) // bytes on darwin
	return json.NewEncoder(os.Stdout).Encode(result{Config: c, Metrics: m, Text: bench.Format(t)})
}

func runEval(ctx context.Context, dir string, docs bool) error {
	clean, echo, en := filepath.Join(dir, "clean"), filepath.Join(dir, "echo"), filepath.Join(dir, "en")
	fmt.Fprintln(os.Stderr, "building synthetic meetings in", dir)
	if _, err := bench.Build(clean, bench.Script(), nil); err != nil {
		return err
	}
	if _, err := bench.Build(echo, bench.Script(), &bench.Echo{Gain: 0.35, Delay: 60 * time.Millisecond}); err != nil {
		return err
	}
	if _, err := bench.Build(en, bench.ScriptEN(), nil); err != nil {
		return err
	}
	all := []transcribe.Options{{}}
	if err := transcribe.EnsureModelsFor(ctx, all[0], bar); err != nil {
		return err
	}
	fmt.Fprintln(os.Stderr)
	const turbo, small = transcribe.DefaultModel, "ggml-small-q5_1.bin"
	cfgs := []config{
		{Name: "FR: turbo-q5_0, Metal", Meeting: clean, Model: turbo},
		{Name: "FR + echo: turbo-q5_0, Metal", Meeting: echo, Model: turbo},
		{Name: "FR + echo: turbo-q5_0, echo filter OFF", Meeting: echo, Model: turbo, NoEcho: true},
		{Name: "EN: turbo-q5_0, Metal", Meeting: en, Model: turbo},
		{Name: "FR: small-q5_1, Metal", Meeting: clean, Model: small},
		{Name: "EN: small-q5_1, Metal", Meeting: en, Model: small},
		{Name: "FR: turbo-q5_0, CPU only", Meeting: clean, Model: turbo, CPU: true},
	}
	self, err := os.Executable()
	if err != nil {
		return err
	}
	var results []result
	for _, c := range cfgs {
		if err := transcribe.EnsureModelsFor(ctx, transcribe.Options{Model: c.Model}, bar); err != nil {
			return err
		}
		js, _ := json.Marshal(c)
		fmt.Fprintf(os.Stderr, "\rrunning %-50s\n", c.Name)
		cmd := exec.CommandContext(ctx, self, "-eval-run", string(js))
		var out bytes.Buffer
		cmd.Stdout, cmd.Stderr = &out, os.Stderr
		if err := cmd.Run(); err != nil {
			return fmt.Errorf("%s: %w", c.Name, err)
		}
		var r result
		if err := json.Unmarshal(out.Bytes(), &r); err != nil {
			return err
		}
		results = append(results, r)
		fmt.Fprintln(os.Stderr, r.Text)
	}
	table := markdown(results)
	fmt.Print(table)
	if docs {
		return updateDocs(table)
	}
	return nil
}

func markdown(rs []result) string {
	var b strings.Builder
	fmt.Fprintf(&b, "Measured %s, Apple M1 Pro, `go run ./cmd/sw-transcribe -eval -docs`.\n\n", time.Now().Format("2006-01-02"))
	b.WriteString("| Run | Audio | WER me | WER remote | DER (diarization) | Lines right speaker | Remote speakers found | Time | RTF | Peak RSS |\n")
	b.WriteString("|---|---|---|---|---|---|---|---|---|---|\n")
	for _, r := range rs {
		m := r.Metrics
		fmt.Fprintf(&b, "| %s | %.0f s | %.1f%% | %.1f%% | %.1f%% (conf %.1f%%) | %.0f%% | %d / %d | %.1f s | %.3f | %.0f MB |\n",
			r.Config.Name, m.AudioSeconds, 100*m.WERMe, 100*m.WERRemote, 100*m.DER, 100*m.Confusion, 100*m.Attribution,
			m.SpeakersFound, m.SpeakersRef, m.TotalSeconds, m.RTF, m.PeakRSSMB)
	}
	return b.String()
}

const beginMark, endMark = "<!-- eval:begin -->", "<!-- eval:end -->"

func updateDocs(table string) error {
	p := filepath.Join("docs", "transcribe.md")
	b, err := os.ReadFile(p)
	if err != nil {
		return err
	}
	s := string(b)
	i, j := strings.Index(s, beginMark), strings.Index(s, endMark)
	if i < 0 || j < i {
		return fmt.Errorf("%s: markers %s / %s not found", p, beginMark, endMark)
	}
	s = s[:i+len(beginMark)] + "\n" + table + s[j:]
	return os.WriteFile(p, []byte(s), 0o644)
}
