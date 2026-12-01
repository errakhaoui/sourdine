package main

import (
	"errors"
	"math"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/test"

	"sourdine/internal/app"
	"sourdine/internal/meeting"
)

// ---- fakeCtrl: the meetings part (in memory) ----

type fakeMeetings struct {
	list []meeting.Meeting
	trs  map[string]*meeting.Transcript
}

func (f *fakeCtrl) mt() *fakeMeetings {
	if f.meet == nil {
		f.meet = &fakeMeetings{trs: map[string]*meeting.Transcript{}}
	}
	return f.meet
}

func (f *fakeCtrl) RecordNow()     { f.calls = append(f.calls, "record") }
func (f *fakeCtrl) StopRecording() { f.calls = append(f.calls, "stop") }
func (f *fakeCtrl) SetAutoTranscribe(on bool) {
	f.st.AutoTranscribe = on
	f.calls = append(f.calls, "auto")
}
func (f *fakeCtrl) Meetings() ([]meeting.Meeting, error) { return slices.Clone(f.mt().list), nil }
func (f *fakeCtrl) Meeting(id string) (meeting.Meeting, *meeting.Transcript, error) {
	for _, m := range f.mt().list {
		if m.ID == id {
			return m, f.mt().trs[id], nil
		}
	}
	return meeting.Meeting{}, nil, meeting.ErrNotFound
}
func (f *fakeCtrl) update(id string, fn func(*meeting.Meeting)) error {
	for i := range f.mt().list {
		if f.mt().list[i].ID == id {
			fn(&f.mt().list[i])
			return nil
		}
	}
	return meeting.ErrNotFound
}
func (f *fakeCtrl) RetryMeeting(id string) error {
	f.calls = append(f.calls, "retry:"+id)
	return f.update(id, func(m *meeting.Meeting) { m.State, m.Error = meeting.Transcribing, "" })
}
func (f *fakeCtrl) CancelTranscription(id string) { f.calls = append(f.calls, "cancel:"+id) }
func (f *fakeCtrl) DeleteMeeting(id string) error {
	f.calls = append(f.calls, "delete:"+id)
	f.mt().list = slices.DeleteFunc(f.mt().list, func(m meeting.Meeting) bool { return m.ID == id })
	return nil
}
func (f *fakeCtrl) SetMeetingTitle(id, title string) error {
	f.calls = append(f.calls, "title:"+title)
	return f.update(id, func(m *meeting.Meeting) { m.Title = title })
}
func (f *fakeCtrl) RenameSpeaker(id string, sid meeting.SpeakerID, name string) error {
	f.calls = append(f.calls, "rename:"+string(sid)+"="+name)
	t := f.mt().trs[id]
	if t == nil {
		return meeting.ErrNotFound
	}
	for i := range t.Speakers {
		if t.Speakers[i].ID == sid {
			t.Speakers[i].Name = name
			return nil
		}
	}
	return errors.New("no speaker")
}
func (f *fakeCtrl) CanPlay() bool { return f.player != nil }
func (f *fakeCtrl) OpenPlayer(id string) (app.Player, error) {
	f.calls = append(f.calls, "open:"+id)
	if f.player == nil {
		return nil, app.ErrNoPlayback
	}
	if f.player.openErr != nil {
		return nil, f.player.openErr
	}
	f.player.id = id
	return f.player, nil
}
func (f *fakeCtrl) MeetingMarkdown(id string, name func(meeting.Speaker) string) (string, error) {
	m, t, err := f.Meeting(id)
	if err != nil {
		return "", err
	}
	return meeting.MarkdownOf(m, t, name), nil
}

// ---- sample data ----

// meetNow is the fixed "now" of the screenshots: Tue 24 Nov 2026, 16:12.
var meetNow = time.Date(2026, 11, 24, 16, 12, 34, 0, time.Local)

func at(day, h, m int) time.Time { return time.Date(2026, 11, day, h, m, 0, 0, time.Local) }

func sampleTranscript() *meeting.Transcript {
	s := func(sec int) time.Duration { return time.Duration(sec) * time.Second }
	return &meeting.Transcript{
		Language: "en", Model: "whisper large-v3-turbo q5_0",
		Speakers: []meeting.Speaker{
			{ID: meeting.Me, Name: "Me", IsMe: true},
			{ID: "s1", Name: "Speaker 1"},
			{ID: "s2", Name: "Speaker 2"},
		},
		Segments: []meeting.Segment{
			{Start: s(2), End: s(6), Speaker: meeting.Me, Text: "Morning everyone. Shall we start with the launch checklist?"},
			{Start: s(7), End: s(18), Speaker: "s1", Text: "Yes. The installer is signed, and the driver passed the review on Friday. We still need the French screenshots for the store page."},
			{Start: s(19), End: s(23), Speaker: "s2", Text: "I can take the screenshots today."},
			{Start: s(24), End: s(27), Speaker: "s2", Text: "Do we ship the light theme too?"},
			{Start: s(29), End: s(40), Speaker: meeting.Me, Text: "Not in this version. Dark only, light comes with the next update. Let's keep the scope small."},
			{Start: s(42), End: s(50), Speaker: "s1", Text: "Agreed. Then the last open point is the transcription model size: about six hundred megabytes."},
			{Start: s(51), End: s(58), Speaker: meeting.Me, Text: "Fine, it downloads once, on first use, with a progress bar."},
			{Start: s(61), End: s(66), Speaker: "s2", Text: "Perfect. I'll send the screenshots by tonight."},
		},
	}
}

// allStates: one meeting in every state (newest first, like the store).
func allStates() *fakeMeetings {
	f := &fakeMeetings{trs: map[string]*meeting.Transcript{}}
	f.list = []meeting.Meeting{
		{ID: "rec", Title: "Meeting 24 Nov, 16:00", StartedAt: at(24, 16, 0), State: meeting.Recording, AudioKept: true},
		{ID: "work", Title: "Design review", StartedAt: at(24, 14, 30), Duration: 47 * time.Minute, State: meeting.Transcribing, Progress: 0.42, AudioKept: true, App: "zoom.us"},
		{ID: "wait", Title: "1:1 with Camille", StartedAt: at(24, 11, 0), Duration: 28 * time.Minute, State: meeting.Transcribing, AudioKept: true},
		{ID: "done", Title: "Launch checklist", StartedAt: at(23, 9, 30), Duration: 32*time.Minute + 10*time.Second, State: meeting.Done, Progress: 1, AudioKept: true, App: "Google Chrome"},
		{ID: "fail", Title: "Weekly sync", StartedAt: at(18, 15, 0), Duration: 64 * time.Minute, State: meeting.Failed, Error: "whisper: out of memory", AudioKept: true},
		{ID: "old", Title: "Customer call: Acme", StartedAt: time.Date(2025, 12, 2, 10, 0, 0, 0, time.Local), Duration: 41 * time.Minute, State: meeting.Done, Progress: 1},
	}
	f.trs["done"] = sampleTranscript()
	f.trs["old"] = sampleTranscript()
	return f
}

func meetStatus(mod func(*app.MeetingStatus)) app.Status {
	s := activeStatus()
	s.AutoTranscribe = true
	s.Meeting = app.MeetingStatus{
		Enabled: true, CanRecord: true, Models: app.ModelsReady, Version: 1,
		Recording: true, RecordingID: "rec", RecordingSince: at(24, 16, 0), AutoStarted: true, InCall: true,
		Transcribing: "work", Stage: "transcribe", Progress: 0.42, Queued: 1,
	}
	if mod != nil {
		mod(&s.Meeting)
	}
	return s
}

// meetScreenshot renders the window on the Meetings tab with selected
// open (and prep applied), and writes build/screens/<name>.png.
func meetScreenshot(t *testing.T, name string, st app.Status, data *fakeMeetings, selected string, prep func(*meetingsView)) (*settingsView, *fakeCtrl, fyne.Window) {
	t.Helper()
	a := test.NewApp()
	t.Cleanup(a.Quit)
	a.Settings().SetTheme(sourdineTheme{})
	f := &fakeCtrl{st: st, meet: data}
	v := newSettingsView(f)
	v.meet.now = func() time.Time { return meetNow }
	v.meet.exportDir = func() string { return t.TempDir() }
	w := a.NewWindow("Sourdine")
	w.SetContent(v.content)
	w.SetPadded(false)
	w.Resize(v.windowSize())
	v.showTab(tabMeetings)
	if selected != "" {
		v.meet.selectMeeting(selected)
	}
	if prep != nil {
		prep(v.meet)
	}
	v.update()
	if min := v.meet.content.MinSize(); min.Width > winMinW-2*winPad || min.Height > winMinH-100 {
		t.Errorf("%s: content min size %v does not fit the smallest window", name, min)
	}
	capture(t, w, name)
	return v, f, w
}

func TestMeetingScreens(t *testing.T) {
	for _, lang := range []string{"en", "fr"} {
		t.Run(lang, func(t *testing.T) {
			withLang(t, lang)

			// Tabs on the Sourdine side.
			sv := screenshot(t, "settings-tabs-"+lang, meetStatus(nil), false)
			if !sv.tabs[tabNoise].active || sv.tabs[tabMeetings].dot == nil {
				t.Error("Noise tab active with a recording dot on Meetings expected")
			}

			// Empty: no meeting yet (models not downloaded yet).
			empty := activeStatus()
			empty.AutoTranscribe = true
			empty.Meeting = app.MeetingStatus{Enabled: true, CanRecord: true, Models: app.ModelsMissing}
			v, _, _ := meetScreenshot(t, "meetings-empty-"+lang, empty, &fakeMeetings{}, "", nil)
			if v.meet.detailMode() != modeEmpty || v.meet.listCaption.Visible() {
				t.Error("empty state expected")
			}
			off := empty
			off.AutoTranscribe = false
			off.Meeting.InCall = true
			v, _, _ = meetScreenshot(t, "meetings-empty-off-"+lang, off, &fakeMeetings{}, "", nil)
			if v.meet.recordBtn.text != T("meet.recordCall") {
				t.Errorf("in a call: button %q", v.meet.recordBtn.text)
			}

			// List with every state; the transcript of a 3-speaker meeting.
			v, _, _ = meetScreenshot(t, "meetings-transcript-"+lang, meetStatus(nil), allStates(), "done", nil)
			if v.meet.detailMode() != modeDone || len(v.meet.rows) != 6 {
				t.Errorf("mode %v rows %d", v.meet.detailMode(), len(v.meet.rows))
			}
			chips := map[string]string{
				"rec": T("chip.rec"), "work": T("nc.percent", 42.0), "wait": T("chip.waiting"),
				"done": T("chip.done"), "fail": T("chip.failed"),
			}
			for id, want := range chips {
				if got := v.meet.rows[id].chip.text; got != want {
					t.Errorf("chip %s = %q, want %q", id, got, want)
				}
			}
			if !v.meet.rows["fail"].retry.Visible() || v.meet.rows["done"].retry.Visible() {
				t.Error("retry link only on the failed meeting")
			}
			if !strings.HasSuffix(v.meet.rows["rec"].when.text, "12:34") {
				t.Errorf("recording row %q", v.meet.rows["rec"].when.text)
			}

			// Each state of the right side.
			meetScreenshot(t, "meetings-recording-"+lang, meetStatus(nil), allStates(), "rec", nil)
			meetScreenshot(t, "meetings-transcribing-"+lang, meetStatus(nil), allStates(), "work", nil)
			meetScreenshot(t, "meetings-failed-"+lang, meetStatus(nil), allStates(), "fail", nil)
			// Model download (first use): left card + right progress.
			dl := meetStatus(func(m *app.MeetingStatus) {
				m.Recording, m.RecordingID, m.InCall = false, "", false
				m.Models, m.ModelProgress = app.ModelsDownloading, 0.63
			})
			v, _, _ = meetScreenshot(t, "meetings-download-"+lang, dl, allStates(), "work", nil)
			if !v.meet.modelCard.Visible() || v.meet.liveBar == nil || v.meet.liveBar.value != 0.63 {
				t.Error("download card / progress missing")
			}
			// Rename a speaker, and confirm a deletion.
			meetScreenshot(t, "meetings-rename-"+lang, meetStatus(nil), allStates(), "done", func(m *meetingsView) {
				m.renaming = "s1"
				m.refreshDetail()
			})
			meetScreenshot(t, "meetings-delete-"+lang, meetStatus(nil), allStates(), "done", func(m *meetingsView) {
				m.confirmDel = true
				m.refreshDetail()
			})
			meetScreenshot(t, "meetings-title-"+lang, meetStatus(nil), allStates(), "done", func(m *meetingsView) {
				m.editingTitle = true
				m.refreshDetail()
			})

			// Dock bar while recording.
			d, _ := dockScreenshot(t, "dock-recording-"+lang, meetStatus(nil))
			if d.recBox.Visible() {
				// dockScreenshot uses the real clock; the text is "REC mm:ss".
				if !strings.HasPrefix(d.rec.Text, "REC ") {
					t.Errorf("dock rec %q", d.rec.Text)
				}
			} else {
				t.Error("dock: REC hidden while recording")
			}
			if d.record.Visible() {
				t.Error("dock: record button shown while recording")
			}
		})
	}
}

func TestMeetingInteractions(t *testing.T) {
	withLang(t, "en")
	v, f, _ := meetScreenshot(t, "meetings-interact", meetStatus(nil), allStates(), "done", nil)
	m := v.meet
	f.calls = nil

	// Speaker chip -> rename row -> Enter saves.
	if m.tr == nil || speakerName(m.tr, "s1") != "Speaker 1" {
		t.Fatal("transcript not loaded")
	}
	m.renaming = "s1"
	m.refreshDetail()
	e := findEntry(m.detail)
	if e == nil {
		t.Fatal("rename entry missing")
	}
	e.SetText("Alice")
	e.OnSubmitted(e.Text)
	if !slices.Contains(f.calls, "rename:s1=Alice") || m.renaming != "" {
		t.Errorf("rename: %v", f.calls)
	}
	if speakerName(m.tr, "s1") != "Alice" {
		t.Errorf("name after rename %q", speakerName(m.tr, "s1"))
	}

	// Title edit; Escape cancels.
	m.editingTitle = true
	m.refreshDetail()
	e = findEntry(m.detail)
	e.SetText("Launch go/no-go")
	e.OnSubmitted(e.Text)
	if m.cur.Title != "Launch go/no-go" {
		t.Errorf("title %q", m.cur.Title)
	}
	m.editingTitle = true
	m.refreshDetail()
	e = findEntry(m.detail)
	e.TypedKey(&fyne.KeyEvent{Name: fyne.KeyEscape})
	if m.editingTitle {
		t.Error("Escape did not cancel")
	}

	// Copy all: localised Markdown on the clipboard.
	var clip string
	m.copyText = func(s string) { clip = s }
	m.copyAll()
	if !strings.HasPrefix(clip, "# Launch go/no-go\n") || !strings.Contains(clip, "**Alice** [00:07]") || !strings.Contains(clip, "**Me** [00:02]") {
		t.Errorf("clipboard:\n%s", clip)
	}
	if m.note != T("meet.copied") {
		t.Errorf("note %q", m.note)
	}

	// Export: a file in the export dir, never overwritten.
	dir := t.TempDir()
	m.exportDir = func() string { return dir }
	m.export()
	m.export()
	files, _ := filepath.Glob(filepath.Join(dir, "*.md"))
	if len(files) != 2 {
		t.Fatalf("exports %v", files)
	}
	data, _ := os.ReadFile(filepath.Join(dir, "Launch go-no-go.md"))
	if !strings.Contains(string(data), "**Alice**") {
		t.Errorf("export content %q", data)
	}
	if m.noteFile == "" {
		t.Error("no Show in Finder target")
	}

	// Retry from the list; delete with confirmation.
	test.Tap(m.rows["fail"].retry)
	if !slices.Contains(f.calls, "retry:fail") {
		t.Errorf("retry: %v", f.calls)
	}
	m.confirmDel = true
	m.refreshDetail()
	del := findDangerButton(m.detail)
	if del == nil {
		t.Fatal("delete button missing")
	}
	test.Tap(del)
	if !slices.Contains(f.calls, "delete:done") || m.find("done") >= 0 {
		t.Errorf("delete: %v", f.calls)
	}
	if m.selected == "" || m.selected == "done" {
		t.Errorf("selection after delete %q", m.selected)
	}

	// Record / stop / auto switch.
	f.st = meetStatus(func(s *app.MeetingStatus) { s.Recording, s.RecordingID = false, "" })
	v.update()
	test.Tap(m.recordBtn)
	test.Tap(m.auto)
	if !slices.Contains(f.calls, "record") || !slices.Contains(f.calls, "auto") || f.st.AutoTranscribe {
		t.Errorf("record/auto: %v", f.calls)
	}

	// Switching back to the Noise tab.
	v.showTab(tabNoise)
	if !v.tabs[tabNoise].active || v.tabs[tabMeetings].active {
		t.Error("tabs")
	}
}

func findEntry(o fyne.CanvasObject) *editEntry {
	switch x := o.(type) {
	case *editEntry:
		return x
	case *fyne.Container:
		for _, c := range x.Objects {
			if e := findEntry(c); e != nil {
				return e
			}
		}
	}
	return nil
}

func findDangerButton(o fyne.CanvasObject) *button {
	switch x := o.(type) {
	case *button:
		if x.danger {
			return x
		}
	case *fyne.Container:
		for _, c := range x.Objects {
			if b := findDangerButton(c); b != nil {
				return b
			}
		}
	}
	return nil
}

func TestTrayRecording(t *testing.T) {
	withLang(t, "en")
	f := &fakeCtrl{st: meetStatus(nil)}
	m := buildTrayMenu(f.st, f, nil, func() { f.calls = append(f.calls, "meetings") })
	stop := findItem(m, "Stop recording")
	if stop == nil || findItem(m, T("meet.consent")) == nil {
		t.Fatal("stop / consent items missing")
	}
	stop.Action()
	findItem(m, "Meetings…").Action()
	if !slices.Equal(f.calls, []string{"stop", "meetings"}) {
		t.Errorf("calls %v", f.calls)
	}
	if trayIcon(f.st) != trayIconRec {
		t.Error("tray icon not red while recording")
	}
	if !strings.Contains(string(trayIconRec.Content()), trayRecRed) {
		t.Error("recording icon is not red")
	}

	s := meetStatus(func(s *app.MeetingStatus) { s.Recording = false })
	if findItem(buildTrayMenu(s, f, nil, nil), "Record this call") == nil {
		t.Error("in a call: Record this call expected")
	}
	s.Meeting.InCall = false
	if findItem(buildTrayMenu(s, f, nil, nil), "Record now") == nil {
		t.Error("Record now expected")
	}
	if trayKey(s) == trayKey(meetStatus(nil)) {
		t.Error("tray key ignores recording")
	}
	s.Meeting = app.MeetingStatus{}
	if m := buildTrayMenu(s, f, nil, nil); findItem(m, "Record now") != nil || findItem(m, "Meetings…") != nil {
		t.Error("meeting items without meetings")
	}
}

func TestMeetingFormat(t *testing.T) {
	withLang(t, "en")
	if got := whenText(at(24, 9, 5), meetNow); got != "Today, 09:05" {
		t.Errorf("today %q", got)
	}
	if got := whenText(at(23, 9, 5), meetNow); got != "Yesterday, 09:05" {
		t.Errorf("yesterday %q", got)
	}
	if got := whenText(at(18, 15, 0), meetNow); got != "Wed 18 Nov, 15:00" {
		t.Errorf("week %q", got)
	}
	if got := whenText(time.Date(2025, 12, 2, 10, 0, 0, 0, time.Local), meetNow); got != "Tue 2 Dec 2025, 10:00" {
		t.Errorf("last year %q", got)
	}
	if got := defaultTitle(at(24, 15, 30)); got != "Meeting 24 Nov, 15:30" {
		t.Errorf("title %q", got)
	}
	for d, want := range map[time.Duration]string{20 * time.Second: "< 1 min", 42 * time.Minute: "42 min", 65 * time.Minute: "1 h 05"} {
		if got := durationText(d); got != want {
			t.Errorf("duration %v: %q", d, got)
		}
	}
	tr := sampleTranscript()
	if speakerName(tr, meeting.Me) != "Me" || speakerName(tr, "s2") != "Speaker 2" || speakerName(nil, "s7") != "Speaker 7" {
		t.Error("default names")
	}
	if exportName(meeting.Meeting{ID: "x", Title: " a/b: c? "}) != "a-b- c-.md" || exportName(meeting.Meeting{ID: "x"}) != "x.md" {
		t.Errorf("export name %q", exportName(meeting.Meeting{ID: "x", Title: " a/b: c? "}))
	}
	if failText(meeting.Meeting{Error: app.CancelledMsg}) != T("meet.cancelled") ||
		failText(meeting.Meeting{Error: "whisper: out of memory"}) != "Whisper: out of memory." {
		t.Error("fail text")
	}

	withLang(t, "fr")
	if got := whenText(at(24, 9, 5), meetNow); got != "Aujourd’hui, 09:05" {
		t.Errorf("fr today %q", got)
	}
	if got := defaultTitle(at(24, 15, 30)); got != "Réunion du 24 nov., 15:30" {
		t.Errorf("fr title %q", got)
	}
	tr.Speakers[2].Name = "Speaker 2"
	if speakerName(tr, meeting.Me) != "Moi" || speakerName(tr, "s2") != "Intervenant 2" {
		t.Error("fr default names")
	}
	tr.Speakers[1].Name = "Alice"
	if speakerName(tr, "s1") != "Alice" {
		t.Error("custom name lost")
	}
	if durationText(65*time.Minute) != "1 h 05" {
		t.Errorf("fr duration %q", durationText(65*time.Minute))
	}
}

// TestSpeakerContrast: every speaker colour reads on the card (>= 4.5:1).
func TestSpeakerContrast(t *testing.T) {
	lum := func(c [3]uint8) float64 {
		f := func(v uint8) float64 {
			x := float64(v) / 255
			if x <= 0.03928 {
				return x / 12.92
			}
			return math.Pow((x+0.055)/1.055, 2.4)
		}
		return 0.2126*f(c[0]) + 0.7152*f(c[1]) + 0.0722*f(c[2])
	}
	bg := lum([3]uint8{pal.Raised.R, pal.Raised.G, pal.Raised.B})
	for i, c := range speakerPalette {
		l := lum([3]uint8{c.R, c.G, c.B})
		if r := (l + 0.05) / (bg + 0.05); r < 4.5 {
			t.Errorf("speaker colour %d: contrast %.2f", i, r)
		}
	}
	if speakerColor(meeting.Me) != pal.Accent || speakerColor("s1") == speakerColor("s2") {
		t.Error("speaker colours")
	}
}
