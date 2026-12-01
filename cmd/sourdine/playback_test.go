package main

import (
	"errors"
	"slices"
	"testing"
	"time"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/test"

	"sourdine/internal/app"
	"sourdine/internal/meeting"
)

// fakePlayer is an app.Player that only keeps its state.
type fakePlayer struct {
	id      string
	pos     time.Duration
	dur     time.Duration
	playing bool
	speed   float64
	closed  int
	calls   []string
	openErr error
	playErr error
}

func (p *fakePlayer) Play() error {
	if p.playErr != nil {
		return p.playErr
	}
	p.playing = true
	p.calls = append(p.calls, "play")
	return nil
}
func (p *fakePlayer) Pause() { p.playing = false; p.calls = append(p.calls, "pause") }
func (p *fakePlayer) Seek(d time.Duration) {
	p.pos = d
	p.calls = append(p.calls, "seek:"+meeting.Clock(d))
}
func (p *fakePlayer) Position() time.Duration     { return p.pos }
func (p *fakePlayer) Duration() time.Duration     { return p.dur }
func (p *fakePlayer) Playing() bool               { return p.playing }
func (p *fakePlayer) SetSpeed(s float64)          { p.speed = s }
func (p *fakePlayer) OnEnd(func())                {}
func (p *fakePlayer) Close() error                { p.closed++; p.playing = false; return nil }
func (p *fakePlayer) last() string                { return p.calls[len(p.calls)-1] }
func (p *fakePlayer) has(c string) bool           { return slices.Contains(p.calls, c) }
func newFakePlayer(dur time.Duration) *fakePlayer { return &fakePlayer{dur: dur, speed: 1} }

// playView opens the Meetings tab on meeting id with a fake player.
func playView(t *testing.T, p *fakePlayer, id string) (*settingsView, *fakeCtrl, fyne.Window) {
	t.Helper()
	a := test.NewApp()
	t.Cleanup(a.Quit)
	a.Settings().SetTheme(sourdineTheme{})
	f := &fakeCtrl{st: meetStatus(nil), meet: allStates(), player: p}
	v := newSettingsView(f)
	v.meet.now = func() time.Time { return meetNow }
	w := a.NewWindow("Sourdine")
	w.SetContent(v.content)
	w.SetPadded(false)
	w.Resize(v.windowSize())
	v.showTab(tabMeetings)
	v.meet.selectMeeting(id)
	v.update()
	return v, f, w
}

func TestPlayerBar(t *testing.T) {
	p := newFakePlayer(66 * time.Second)
	v, f, _ := playView(t, p, "done")
	m := v.meet
	if m.playBtn == nil || m.playBtn.disabled || m.scrub == nil {
		t.Fatal("player bar missing")
	}
	if len(f.calls) != 0 {
		t.Fatalf("the player must open only on demand: %v", f.calls)
	}
	if m.durText.Text != "32:10" {
		t.Errorf("duration before opening: %q", m.durText.Text)
	}

	// Play: opens, plays; the bar follows the player.
	test.Tap(m.playBtn)
	if p.id != "done" || !p.playing || !m.playBtn.playing {
		t.Fatalf("play: %v %v", p.calls, f.calls)
	}
	p.pos = 25 * time.Second
	v.update()
	if m.posText.Text != "00:25" || m.durText.Text != "01:06" || m.scrub.Value != 25 {
		t.Errorf("bar %q %q %v", m.posText.Text, m.durText.Text, m.scrub.Value)
	}
	// 25 s is in the 4th turn (Me, 24 s… Speaker 2 at 19 s and 24 s are merged).
	turns := meeting.Turns(sampleTranscript().Segments)
	want := -1
	for i, tu := range turns {
		if tu.Start <= 25*time.Second {
			want = i
		}
	}
	if m.curTurn != want || m.turns[want].bg.FillColor != pal.AccentSubtle {
		t.Errorf("current turn %d, want %d", m.curTurn, want)
	}

	// Click a turn: seek there (and keep playing).
	test.Tap(m.turns[1].obj.(*fyne.Container).Objects[1].(*tapArea))
	if p.pos != turns[1].Start || !p.playing {
		t.Errorf("seek to turn: %v", p.calls)
	}
	v.update()
	if m.curTurn != 1 {
		t.Errorf("current turn after seek %d", m.curTurn)
	}

	// Pause, speed.
	test.Tap(m.playBtn)
	if p.playing || m.playBtn.playing {
		t.Error("pause")
	}
	test.Tap(m.speedBtn)
	if p.speed != 1.25 || m.speedBtn.text != speedLabel(1.25) {
		t.Errorf("speed %v %q", p.speed, m.speedBtn.text)
	}
	// Scrubber drag seeks.
	m.scrub.SetValue(40)
	if p.pos != 40*time.Second {
		t.Errorf("scrub: %v", p.pos)
	}

	// At the end, Play starts over.
	p.pos = p.dur
	test.Tap(m.playBtn)
	if !p.has("seek:00:00") {
		t.Errorf("replay from the end: %v", p.calls)
	}

	// Another meeting closes the player.
	m.selectMeeting("fail")
	if p.closed != 1 || m.player != nil {
		t.Errorf("player not closed: %d", p.closed)
	}
}

func TestPlayerDisabled(t *testing.T) {
	for _, lang := range []string{"en", "fr"} {
		t.Run(lang, func(t *testing.T) {
			withLang(t, lang)
			// Audio deleted (older than 30 days): disabled with the reason.
			v, f, w := playView(t, newFakePlayer(time.Minute), "old")
			m := v.meet
			if m.playBtn == nil || !m.playBtn.disabled || m.scrub != nil {
				t.Fatal("old meeting: disabled player expected")
			}
			test.Tap(m.playBtn)
			n := len(f.calls)
			m.seekTo(10 * time.Second)
			if len(f.calls) != n || slices.ContainsFunc(f.calls, func(c string) bool { return c == "open:old" }) {
				t.Errorf("disabled player opened: %v", f.calls)
			}
			capture(t, w, "v4-meetings-audio-gone-"+lang)

			// No playback in this build.
			v, _, _ = playView(t, nil, "done")
			if !v.meet.playBtn.disabled {
				t.Error("no player: disabled expected")
			}
		})
	}

	// Open fails: the error replaces the bar.
	p := newFakePlayer(time.Minute)
	p.openErr = errors.New("no output device")
	v, _, _ := playView(t, p, "done")
	test.Tap(v.meet.playBtn)
	if v.meet.playErr == "" || !v.meet.playBtn.disabled {
		t.Errorf("open error not shown: %q", v.meet.playErr)
	}
	_ = app.ErrNoPlayback
}

func TestTurnAt(t *testing.T) {
	rows := []*turnRow{{start: 2 * time.Second}, {start: 7 * time.Second}, {start: 19 * time.Second}}
	for _, c := range []struct {
		pos  time.Duration
		want int
	}{{0, -1}, {2 * time.Second, 0}, {6 * time.Second, 0}, {7 * time.Second, 1}, {time.Minute, 2}} {
		if got := turnAt(rows, c.pos); got != c.want {
			t.Errorf("turnAt(%v) = %d, want %d", c.pos, got, c.want)
		}
	}
}
