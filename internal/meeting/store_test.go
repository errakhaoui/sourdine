package meeting

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

var t0 = time.Date(2026, 11, 24, 15, 30, 0, 0, time.Local)

func newTestStore(t *testing.T) *Store {
	t.Helper()
	return NewStore(filepath.Join(t.TempDir(), "meetings"))
}

func sample() *Transcript {
	return &Transcript{
		Language: "fr", Model: "test",
		Speakers: []Speaker{{ID: Me, Name: "Me", IsMe: true}, {ID: "s1", Name: "Speaker 1"}, {ID: "s2", Name: ""}},
		Segments: []Segment{
			{Start: 3 * time.Second, End: 5 * time.Second, Speaker: Me, Text: " Hello everyone."},
			{Start: 6 * time.Second, End: 8 * time.Second, Speaker: Me, Text: "Shall we start?"},
			{Start: 9 * time.Second, End: 12 * time.Second, Speaker: "s1", Text: "Yes."},
			{Start: 62 * time.Second, End: 70 * time.Second, Speaker: "s2", Text: "One point from me."},
			{Start: 71 * time.Second, End: 72 * time.Second, Speaker: "s1", Text: "  "},
		},
	}
}

func TestCreateListLoad(t *testing.T) {
	s := newTestStore(t)
	a, err := s.Create(t0, "First")
	if err != nil {
		t.Fatal(err)
	}
	if a.ID != "20261124-153000" || a.State != Recording || !a.AudioKept {
		t.Fatalf("created %+v", a)
	}
	b, err := s.Create(t0, "Same second")
	if err != nil {
		t.Fatal(err)
	}
	if b.ID != "20261124-153000-2" {
		t.Errorf("second id %q", b.ID)
	}
	if id := s.NewID(t0); id != "20261124-153000-3" {
		t.Errorf("NewID %q", id)
	}
	c, _ := s.Create(t0.Add(time.Hour), "Later")
	old, _ := s.Create(t0.Add(-24*time.Hour), "Yesterday")
	// A broken directory and a stray file are skipped.
	os.MkdirAll(filepath.Join(s.Root, "junk"), 0o755)
	os.WriteFile(filepath.Join(s.Root, "junk", MetaFile), []byte("{"), 0o644)
	os.WriteFile(filepath.Join(s.Root, "notes.txt"), []byte("x"), 0o644)

	ms, err := s.List()
	if err != nil {
		t.Fatal(err)
	}
	var ids []string
	for _, m := range ms {
		ids = append(ids, m.ID)
	}
	want := []string{c.ID, b.ID, a.ID, old.ID}
	if strings.Join(ids, ",") != strings.Join(want, ",") {
		t.Errorf("List order %v, want %v", ids, want)
	}
	got, err := s.Load(a.ID)
	if err != nil || got.Title != "First" || !got.StartedAt.Equal(t0) {
		t.Errorf("Load %+v %v", got, err)
	}
	if _, err := s.Load("nope"); !errors.Is(err, ErrNotFound) {
		t.Errorf("missing meeting: %v", err)
	}
	if _, err := s.Load("../x"); err == nil {
		t.Error("path traversal accepted")
	}
	if _, err := s.LoadTranscript(a.ID); !errors.Is(err, ErrNotFound) {
		t.Errorf("no transcript yet: %v", err)
	}
}

func TestListEmpty(t *testing.T) {
	s := newTestStore(t)
	ms, err := s.List()
	if err != nil || len(ms) != 0 {
		t.Errorf("empty store: %v %v", ms, err)
	}
}

func TestSaveAtomicAndUpdate(t *testing.T) {
	s := newTestStore(t)
	m, _ := s.Create(t0, "x")
	var wg sync.WaitGroup
	for i := 0; i < 20; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			s.Update(m.ID, func(m *Meeting) { m.Progress += 0.01 })
		}()
	}
	wg.Wait()
	got, _ := s.Load(m.ID)
	if got.Progress < 0.199 || got.Progress > 0.201 {
		t.Errorf("concurrent updates lost: %v", got.Progress)
	}
	// No temp files left behind.
	ents, _ := os.ReadDir(s.Dir(m.ID))
	for _, e := range ents {
		if strings.HasPrefix(e.Name(), ".") {
			t.Errorf("temp file left: %s", e.Name())
		}
	}
	// Saving a deleted meeting does not bring it back.
	s.Delete(m.ID)
	if err := s.Save(m); !errors.Is(err, ErrNotFound) {
		t.Errorf("save after delete: %v", err)
	}
	if _, err := os.Stat(s.Dir(m.ID)); err == nil {
		t.Error("deleted meeting resurrected")
	}
}

func TestTitleSpeakersDelete(t *testing.T) {
	s := newTestStore(t)
	m, _ := s.Create(t0, "x")
	other, _ := s.Create(t0.Add(time.Minute), "y")
	if err := s.SaveTranscript(m.ID, sample()); err != nil {
		t.Fatal(err)
	}
	s.SaveTranscript(other.ID, sample())

	if err := s.SetTitle(m.ID, "  Weekly sync "); err != nil {
		t.Fatal(err)
	}
	if err := s.SetTitle(m.ID, "  "); err == nil {
		t.Error("blank title accepted")
	}
	got, _ := s.Load(m.ID)
	if got.Title != "Weekly sync" {
		t.Errorf("title %q", got.Title)
	}

	if err := s.RenameSpeaker(m.ID, "s1", " Alice "); err != nil {
		t.Fatal(err)
	}
	if err := s.RenameSpeaker(m.ID, "s9", "Bob"); err == nil {
		t.Error("unknown speaker accepted")
	}
	if err := s.RenameSpeaker(m.ID, "s1", ""); err == nil {
		t.Error("blank name accepted")
	}
	tr, _ := s.LoadTranscript(m.ID)
	if tr.SpeakerName("s1") != "Alice" {
		t.Errorf("rename: %q", tr.SpeakerName("s1"))
	}
	// Per meeting: the other meeting keeps "Speaker 1".
	tr2, _ := s.LoadTranscript(other.ID)
	if tr2.SpeakerName("s1") != "Speaker 1" {
		t.Errorf("rename leaked to another meeting: %q", tr2.SpeakerName("s1"))
	}
	if tr.SpeakerName("s2") != "Speaker 2" || tr.SpeakerName(Me) != "Me" {
		t.Errorf("default names %q %q", tr.SpeakerName("s2"), tr.SpeakerName(Me))
	}

	if err := s.Delete(m.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(s.Dir(m.ID)); err == nil {
		t.Error("directory still there")
	}
	if err := s.Delete(m.ID); !errors.Is(err, ErrNotFound) {
		t.Errorf("second delete: %v", err)
	}
	if err := s.Delete(".."); err == nil {
		t.Error("deleting .. accepted")
	}
}

func TestMarkdown(t *testing.T) {
	m := Meeting{ID: "20261124-153000", Title: "Weekly sync", StartedAt: t0, Duration: 42*time.Minute + 10*time.Second, App: "zoom.us"}
	tr := sample()
	tr.Speakers[1].Name = "Alice"
	md := MarkdownOf(m, tr, nil)
	want := "# Weekly sync\n\n2026-11-24 15:30 · 42:10 · zoom.us\n\n" +
		"**Me** [00:03] Hello everyone. Shall we start?\n\n" +
		"**Alice** [00:09] Yes.\n\n" +
		"**Speaker 2** [01:02] One point from me.\n\n"
	if md != want {
		t.Errorf("markdown:\n%s\nwant:\n%s", md, want)
	}
	md = MarkdownOf(m, tr, func(sp Speaker) string {
		if sp.IsMe {
			return "Moi"
		}
		return strings.ToUpper(tr.SpeakerName(sp.ID))
	})
	if !strings.Contains(md, "**Moi** [00:03]") || !strings.Contains(md, "**ALICE** [00:09]") {
		t.Errorf("custom names:\n%s", md)
	}

	s := newTestStore(t)
	c, _ := s.Create(t0, "Weekly sync")
	s.SaveTranscript(c.ID, tr)
	if out, err := s.ExportMarkdown(c.ID, nil); err != nil || !strings.HasPrefix(out, "# Weekly sync\n") {
		t.Errorf("ExportMarkdown %q %v", out, err)
	}
}

func TestClockAndTurns(t *testing.T) {
	for d, want := range map[time.Duration]string{
		0: "00:00", 59 * time.Second: "00:59", 754 * time.Second: "12:34",
		time.Hour + 2*time.Minute + 3*time.Second: "1:02:03", -time.Second: "00:00",
	} {
		if got := Clock(d); got != want {
			t.Errorf("Clock(%v) = %q, want %q", d, got, want)
		}
	}
	// Unsorted input is sorted first.
	tu := Turns([]Segment{
		{Start: 5 * time.Second, End: 6 * time.Second, Speaker: "s1", Text: "b"},
		{Start: 1 * time.Second, End: 2 * time.Second, Speaker: "s1", Text: "a"},
		{Start: 3 * time.Second, End: 4 * time.Second, Speaker: Me, Text: "x"},
	})
	if len(tu) != 3 || tu[0].Text != "a" || tu[1].Speaker != Me {
		t.Errorf("turns %+v", tu)
	}
}

func writeWAV(t *testing.T, path string, seconds float64) {
	t.Helper()
	if err := os.WriteFile(path, make([]byte, 44+int(seconds*SampleRate*2)), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestPruneAudio(t *testing.T) {
	s := newTestStore(t)
	now := t0.Add(40 * 24 * time.Hour)
	mk := func(start time.Time, st State) Meeting {
		m, _ := s.Create(start, "x")
		m.State = st
		s.Save(m)
		writeWAV(t, filepath.Join(s.Dir(m.ID), MicFile), 1)
		writeWAV(t, filepath.Join(s.Dir(m.ID), SystemFile), 2)
		s.SaveTranscript(m.ID, sample())
		return m
	}
	oldDone := mk(t0, Done)                                 // 40 days: pruned
	oldFailed := mk(t0.Add(time.Minute), Failed)            // 40 days: pruned
	oldBusy := mk(t0.Add(2*time.Minute), Transcribing)      // in use: kept
	recent := mk(now.Add(-29*24*time.Hour), Done)           // 29 days: kept
	edge := mk(now.Add(-30*24*time.Hour-time.Second), Done) // just over: pruned

	if sec := s.AudioSeconds(recent.ID); sec < 1.99 || sec > 2.01 {
		t.Errorf("AudioSeconds %v", sec)
	}
	pruned, err := s.Prune(now, DefaultKeepAudio)
	if err != nil {
		t.Fatal(err)
	}
	if len(pruned) != 3 {
		t.Errorf("pruned %v", pruned)
	}
	for _, id := range []string{oldDone.ID, oldFailed.ID, edge.ID} {
		m, _ := s.Load(id)
		if m.AudioKept {
			t.Errorf("%s: AudioKept still true", id)
		}
		if _, err := os.Stat(filepath.Join(s.Dir(id), MicFile)); err == nil {
			t.Errorf("%s: mic.wav kept", id)
		}
		if _, err := s.LoadTranscript(id); err != nil {
			t.Errorf("%s: transcript deleted: %v", id, err)
		}
	}
	for _, id := range []string{oldBusy.ID, recent.ID} {
		if m, _ := s.Load(id); !m.AudioKept {
			t.Errorf("%s: audio removed", id)
		}
	}
	// Idempotent.
	if again, _ := s.Prune(now, DefaultKeepAudio); len(again) != 0 {
		t.Errorf("second prune %v", again)
	}
}

func TestDefaultRoot(t *testing.T) {
	t.Setenv(RootEnv, "/tmp/x")
	if r, _ := DefaultRoot(); r != "/tmp/x" {
		t.Errorf("env ignored: %q", r)
	}
	t.Setenv(RootEnv, "")
	r, err := DefaultRoot()
	if err != nil || !strings.HasSuffix(r, filepath.Join("Sourdine", "meetings")) {
		t.Errorf("default root %q %v", r, err)
	}
}
