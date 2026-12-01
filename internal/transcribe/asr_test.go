//go:build asr

// Integration tests on a synthetic meeting (macOS `say`) with the real
// models. Run: go test -tags asr ./internal/transcribe/
// Models must be downloaded (go run ./cmd/sw-transcribe -download) or set
// SOURDINE_FETCH_MODELS=1 to fetch them (~610 MB).
//
// Thresholds are the measured values (docs/transcribe.md) plus a margin.
package transcribe_test

import (
	"context"
	"errors"
	"math/rand/v2"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"sourdine/internal/meeting"
	"sourdine/internal/transcribe"
	"sourdine/internal/transcribe/bench"
)

func needModels(t *testing.T) {
	t.Helper()
	if transcribe.ModelsReady() {
		return
	}
	if os.Getenv("SOURDINE_FETCH_MODELS") == "" {
		t.Skip("models missing: run `go run ./cmd/sw-transcribe -download` or set SOURDINE_FETCH_MODELS=1")
	}
	if err := transcribe.EnsureModels(context.Background(), nil); err != nil {
		t.Fatal(err)
	}
}

func run(t *testing.T, dir string, opts transcribe.Options) (*meeting.Transcript, *transcribe.Stats) {
	t.Helper()
	var st transcribe.Stats
	opts.Stats = &st
	last := -1.0
	tr, err := transcribe.Transcribe(context.Background(), dir, opts, func(stage string, f float64) {
		if f < last || f > 1 {
			t.Errorf("progress not monotonic: %v after %v (%s)", f, last, stage)
		}
		last = f
	})
	if err != nil {
		t.Fatal(err)
	}
	if last != 1 {
		t.Errorf("progress ended at %v", last)
	}
	t.Logf("\n%s", bench.Format(tr))
	return tr, &st
}

func TestSyntheticMeetingFR(t *testing.T) {
	needModels(t)
	dir := t.TempDir()
	refs, err := bench.Build(dir, bench.Script(), nil)
	if err != nil {
		t.Skip("cannot build synthetic meeting:", err)
	}
	tr, st := run(t, dir, transcribe.Options{})
	m := bench.Score(tr, refs, st)
	t.Logf("%+v", m)
	if tr.Language != "fr" {
		t.Errorf("language %q", tr.Language)
	}
	if m.WERMe > 0.08 {
		t.Errorf("WER me %.3f > 0.08", m.WERMe)
	}
	if m.WERRemote > 0.12 {
		t.Errorf("WER remote %.3f > 0.12", m.WERRemote)
	}
	if m.Attribution < 0.75 {
		t.Errorf("attribution %.2f < 0.75", m.Attribution)
	}
	if m.SpeakersFound < 2 || m.SpeakersFound > 4 {
		t.Errorf("found %d remote speakers, want 3±1", m.SpeakersFound)
	}
	if m.DER > 0.25 {
		t.Errorf("DER %.3f > 0.25", m.DER)
	}
	if m.RTF > 0.6 {
		t.Errorf("RTF %.3f > 0.6 (is Metal used? devices %v)", m.RTF, st.Devices)
	}
	// The 8 s silence must not produce invented text.
	for _, s := range tr.Segments {
		if s.Start > 49*time.Second && s.End < 55*time.Second {
			t.Errorf("text during silence: %+v", s)
		}
	}
	// English speaker transcribed in English, not translated.
	all := strings.ToLower(bench.Format(tr))
	if !strings.Contains(all, "customers in london") {
		t.Error("English line missing or translated")
	}
	// Segments sorted, speakers named.
	for i := 1; i < len(tr.Segments); i++ {
		if tr.Segments[i].Start < tr.Segments[i-1].Start {
			t.Fatal("segments not sorted")
		}
	}
	if tr.Speakers[0].ID != meeting.Me || tr.Speakers[0].Name != "Me" || tr.Speakers[1].Name != "Speaker 1" {
		t.Errorf("speakers %+v", tr.Speakers)
	}
}

func TestSyntheticMeetingEcho(t *testing.T) {
	needModels(t)
	dir := t.TempDir()
	refs, err := bench.Build(dir, bench.Script(), &bench.Echo{Gain: 0.35, Delay: 60 * time.Millisecond})
	if err != nil {
		t.Skip("cannot build synthetic meeting:", err)
	}
	tr, st := run(t, dir, transcribe.Options{})
	m := bench.Score(tr, refs, st)
	t.Logf("%+v", m)
	if st.EchoDropped < 5 {
		t.Errorf("only %d echo segments dropped", st.EchoDropped)
	}
	if m.WERMe > 0.15 {
		t.Errorf("WER me with echo %.3f > 0.15", m.WERMe)
	}
	if m.Attribution < 0.75 {
		t.Errorf("attribution %.2f < 0.75", m.Attribution)
	}
}

func TestSilenceAndNoiseGiveNothing(t *testing.T) {
	needModels(t)
	dir := t.TempDir()
	r := rand.New(rand.NewPCG(1, 2))
	noise := make([]float32, 30*meeting.SampleRate)
	for i := range noise {
		noise[i] = float32(r.NormFloat64() * 0.003) // ~ -50 dBFS hiss
	}
	if err := transcribe.WriteWAV(filepath.Join(dir, meeting.MicFile), noise); err != nil {
		t.Fatal(err)
	}
	if err := transcribe.WriteWAV(filepath.Join(dir, meeting.SystemFile), make([]float32, 30*meeting.SampleRate)); err != nil {
		t.Fatal(err)
	}
	tr, _ := run(t, dir, transcribe.Options{})
	if len(tr.Segments) != 0 {
		t.Errorf("invented %d segments: %+v", len(tr.Segments), tr.Segments)
	}
}

func TestCancel(t *testing.T) {
	needModels(t)
	dir := t.TempDir()
	if _, err := bench.Build(dir, bench.Script(), nil); err != nil {
		t.Skip(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	// Cancel 2 s after speech detection starts: Whisper is mid-call then,
	// so this exercises the abort callback inside whisper.cpp.
	canceledAt := make(chan time.Time, 1)
	var once bool
	_, err := transcribe.Transcribe(ctx, dir, transcribe.Options{}, func(stage string, f float64) {
		if stage == "detecting speech" && !once {
			once = true
			time.AfterFunc(2*time.Second, func() { canceledAt <- time.Now(); cancel() })
		}
	})
	stopped := time.Now()
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("err = %v, want context.Canceled", err)
	}
	if d := stopped.Sub(<-canceledAt); d > 3*time.Second {
		t.Errorf("took %v to stop after cancel", d)
	} else {
		t.Logf("stopped %v after cancel", d)
	}
}
