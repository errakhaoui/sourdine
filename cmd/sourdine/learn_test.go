package main

import (
	"context"
	"strings"
	"testing"
	"time"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/test"

	"sourdine/internal/app"
)

func learnView(t *testing.T, src vocabSource, size fyne.Size) (*settingsView, *fakeCtrl, fyne.Window) {
	t.Helper()
	a := test.NewApp()
	t.Cleanup(a.Quit)
	a.Settings().SetTheme(sourdineTheme{})
	st := activeStatus()
	st.DictationEnabled, st.VocabLearn, st.DictationStyle = true, true, true
	f := &fakeCtrl{st: st}
	v := newSettingsView(f)
	v.axTrusted = func() bool { return true }
	v.vocab = src
	w := a.NewWindow("Sourdine")
	w.SetContent(v.content)
	w.SetPadded(false)
	w.Resize(size)
	v.showTab(tabDictation)
	v.update()
	return v, f, w
}

func TestVocabCard(t *testing.T) {
	withLang(t, "fr")
	m := &memLearn{}
	v, f, _ := learnView(t, m, fyne.NewSize(winDefaultW, winDefaultH))
	if !v.vocabEmpty.Visible() || v.chipsBox.Visible() {
		t.Fatal("empty state expected")
	}
	v.vocabEntry.SetText("  Kubernetes ")
	v.addVocab()
	if ws := m.Words(); len(ws) != 1 || ws[0].Word != "Kubernetes" {
		t.Fatalf("words = %v", ws)
	}
	if v.vocabEmpty.Visible() || !v.chipsBox.Visible() || len(v.chipsBox.Objects) != 1 {
		t.Fatal("chip expected")
	}
	if v.vocabEntry.Text != "" {
		t.Error("entry not cleared")
	}
	v.removeVocab("Kubernetes")
	if len(m.Words()) != 0 || !v.vocabEmpty.Visible() {
		t.Error("remove failed")
	}
	// Toggles reach the controller.
	v.learnTog.Toggle()
	v.styleTog.Toggle()
	if f.st.VocabLearn || f.st.DictationStyle {
		t.Errorf("toggles: %+v", f.st)
	}
	// External change (OnChange) shows up on refresh.
	m.Add("Pixelstore")
	v.refreshVocab()
	if len(v.chipsBox.Objects) != 1 {
		t.Error("refresh missed the word")
	}
}

func TestStatsLine(t *testing.T) {
	withLang(t, "fr")
	if got, want := statsLine(vocabStats{Dictations: 12, Words: 300}), "12 dictées · 300 mots · ~6 min gagnées"; got != want {
		t.Errorf("%q, want %q", got, want)
	}
	if got := statsLine(vocabStats{Dictations: 1, Words: 1}); !strings.HasPrefix(got, "1 dictée · 1 mot · ~0") {
		t.Errorf("%q", got)
	}
	if minutesSaved(0) != 0 || minutesSaved(1500) != 28 {
		t.Errorf("minutesSaved %d %d", minutesSaved(0), minutesSaved(1500))
	}
}

// recSrc records what the pipeline asks of the vocabulary.
type recSrc struct {
	memLearn
	prompt, bundle string
	recorded       []string
	learned        [][2]string
}

func (r *recSrc) Prompt(string) string         { return "Kubernetes" }
func (r *recSrc) Apply(s string) string        { return strings.ReplaceAll(s, "cube", "Kube") }
func (r *recSrc) Frontmost() string            { return "com.tinyspeck.slackmacgap" }
func (r *recSrc) Record(s string)              { r.recorded = append(r.recorded, s) }
func (r *recSrc) Format(s, b, _ string) string { r.bundle = b; return s + "|" + b }

type promptTr struct{ got string }

func (p *promptTr) Warm() {}
func (p *promptTr) Transcribe(context.Context, []float32) (string, error) {
	return "plain cube", nil
}
func (p *promptTr) TranscribePrompt(_ context.Context, _ []float32, prompt string) (string, error) {
	p.got = prompt
	return "a cube", nil
}

func TestLearnTranscriber(t *testing.T) {
	src := &recSrc{}
	tr := &promptTr{}
	on := true
	lt := &learnTranscriber{next: tr, src: src, flags: learnFlags{style: func() bool { return on }}}
	lt.Warm()
	got, err := lt.Transcribe(context.Background(), []float32{0})
	if err != nil || got != "a Kube|com.tinyspeck.slackmacgap" || tr.got != "Kubernetes" {
		t.Fatalf("got %q %v prompt %q", got, err, tr.got)
	}
	on = false
	if got, _ := lt.Transcribe(context.Background(), nil); got != "a Kube" {
		t.Errorf("style off: %q", got)
	}
}

type okIns struct{ n int }

func (o *okIns) Insert(string) error { o.n++; return nil }

func TestLearnInserterRecords(t *testing.T) {
	src := &recSrc{}
	ins := &learnInserter{next: &okIns{}, src: src, flags: learnFlags{learn: func() bool { return false }}}
	if err := ins.Insert("bonjour"); err != nil {
		t.Fatal(err)
	}
	if len(src.recorded) != 1 || src.recorded[0] != "bonjour" {
		t.Errorf("recorded %v", src.recorded)
	}
}

// TestLearnScreens renders the vocabulary card (empty and with words) to
// build/screens/learn-*.png.
func TestLearnScreens(t *testing.T) {
	for _, lang := range []string{"fr", "en"} {
		t.Run(lang, func(t *testing.T) {
			withLang(t, lang)
			for _, size := range []fyne.Size{fyne.NewSize(winDefaultW, winDefaultH), fyne.NewSize(winMinW, winMinH)} {
				tag := "default"
				if size.Width == winMinW {
					tag = "min"
				}
				v, _, w := learnView(t, &memLearn{}, size)
				capture(t, w, "learn-empty-"+tag+"-"+lang)
				_ = v

				m := &memLearn{words: []vocabWord{
					{"Kubernetes", false}, {"Pixelstore", true}, {"Sourdine", false}, {"Jamal", true},
					{"PostgreSQL", false}, {"Figma", true}, {"Camille Dupont-Martin", false}, {"OKR", false},
				}, stats: vocabStats{Dictations: 48, Words: 1520}}
				_, _, w = learnView(t, m, size)
				capture(t, w, "learn-words-"+tag+"-"+lang)
			}
		})
	}
	_ = app.Status{}
	_ = time.Second
}
