package main

import (
	"testing"
	"time"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/test"

	"sourdine/internal/app"
)

// TestV4Screens renders every tab of the landscape window, in English and
// French, at the default and at the minimum size, to
// build/screens/v4-<tab>-<size>-<lang>.png for visual review.
func TestV4Screens(t *testing.T) {
	sizes := []struct {
		name string
		sz   fyne.Size
	}{
		{"default", fyne.NewSize(winDefaultW, winDefaultH)},
		{"min", fyne.NewSize(winMinW, winMinH)},
		{"max", fyne.NewSize(winMaxW, winMaxH)},
	}
	inCall := func() app.Status {
		s := meetStatus(func(m *app.MeetingStatus) { m.Transcribing = ""; m.Queued = 0 })
		return s
	}
	for _, lang := range []string{"en", "fr"} {
		t.Run(lang, func(t *testing.T) {
			withLang(t, lang)
			for _, size := range sizes {
				render := func(tab int, name string, st app.Status, prep func(*settingsView)) *settingsView {
					a := test.NewApp()
					defer a.Quit()
					a.Settings().SetTheme(sourdineTheme{})
					p := newFakePlayer(66 * time.Second)
					f := &fakeCtrl{st: st, meet: allStates(), player: p}
					v := newSettingsView(f)
					v.axTrusted = func() bool { return true }
					v.meet.now = func() time.Time { return meetNow }
					w := a.NewWindow("Sourdine")
					w.SetContent(v.content)
					w.SetPadded(false)
					w.Resize(size.sz)
					v.showTab(tab)
					if prep != nil {
						prep(v)
					}
					v.update()
					if got := w.Canvas().Size(); got != size.sz {
						t.Errorf("%s: canvas %v, want %v", name, got, size.sz)
					}
					capture(t, w, "v4-"+name+"-"+size.name+"-"+lang)
					return v
				}
				render(tabNoise, "noise", inCall(), nil)
				dictOn := inCall()
				dictOn.DictationEnabled = true
				render(tabDictation, "dictation", dictOn, func(v *settingsView) {
					base := time.Date(2026, 11, 25, 9, 41, 0, 0, time.Local)
					hist := []dictEntry{
						{base, map[string]string{"en": "Thanks Camille, the new build is on the shared drive. Can you check the French strings before Friday?", "fr": "Merci Camille, la nouvelle version est sur le drive partagé. Tu peux relire les textes français avant vendredi ?"}[lang]},
						{base.Add(7 * time.Minute), map[string]string{"en": "Let's meet at 3 pm to review the launch checklist.", "fr": "On se retrouve à 15 h pour revoir la checklist de lancement."}[lang]},
					}
					v.history = func() []dictEntry { return hist }
				})
				render(tabMeetings, "meetings", meetStatus(func(m *app.MeetingStatus) {
					m.Recording, m.RecordingID, m.InCall = false, "", false
				}), func(v *settingsView) {
					v.meet.selectMeeting("done")
					v.meet.togglePlay()
					v.meet.player.(*fakePlayer).pos = 31 * time.Second
				})
			}
			// States worth a look at the default size.
			def := sizes[0]
			_ = def
			a := test.NewApp()
			defer a.Quit()
			screenshot(t, "v4-noise-setup-"+lang, setupStatus(), false)
		})
	}
}
