package main

import (
	"net/url"
	"testing"

	"fyne.io/fyne/v2/test"

	"sourdine/internal/app"
)

func dictationStatus(on bool) app.Status {
	s := activeStatus()
	s.DictationEnabled = on
	return s
}

func TestDictationCard(t *testing.T) {
	for _, lang := range []string{"en", "fr"} {
		t.Run(lang, func(t *testing.T) {
			withLang(t, lang)
			cases := []struct {
				name    string
				on, ax  bool
				ok, ask bool
			}{
				{"on", true, true, true, false},
				{"needs-ax", true, false, false, true},
				{"off", false, true, false, false},
			}
			for _, c := range cases {
				a := test.NewApp()
				a.Settings().SetTheme(sourdineTheme{})
				f := &fakeCtrl{st: dictationStatus(c.on)}
				v := newSettingsView(f)
				granted := 0
				v.axTrusted = func() bool { return c.ax }
				v.grantAX = func() { granted++ }
				w := a.NewWindow("Sourdine")
				w.SetContent(v.content)
				w.SetPadded(false)
				w.Resize(v.windowSize())
				v.showTab(tabDictation)
				if v.dict.On() != c.on {
					t.Errorf("%s: toggle %v", c.name, v.dict.On())
				}
				if v.axOK.Visible() != c.ok || v.axAsk.Visible() != c.ask {
					t.Errorf("%s: ok=%v ask=%v", c.name, v.axOK.Visible(), v.axAsk.Visible())
				}
				capture(t, w, "settings-dictation-"+c.name+"-"+lang)
				if c.ask {
					test.Tap(v.axBtn)
					if granted != 1 {
						t.Errorf("%s: the button must ask for Accessibility", c.name)
					}
				}
				v.dict.Toggle()
				if len(f.calls) == 0 || f.calls[len(f.calls)-1] != "dictation" || f.st.DictationEnabled == c.on {
					t.Errorf("%s: toggle did not reach the controller: %v", c.name, f.calls)
				}
				a.Quit()
			}
		})
	}
}

func TestAccessibilityURL(t *testing.T) {
	u, err := url.Parse(accessibilityURL)
	if err != nil || u.Scheme != "x-apple.systempreferences" || u.RawQuery != "Privacy_Accessibility" {
		t.Errorf("bad URL %q", accessibilityURL)
	}
}

func TestTrayShowsDictationHint(t *testing.T) {
	for _, lang := range []string{"en", "fr"} {
		withLang(t, lang)
		has := func(on bool) bool {
			m := buildTrayMenu(dictationStatus(on), &fakeCtrl{st: dictationStatus(on)}, func() {}, func() {})
			for _, it := range m.Items {
				if it.Label == T("menu.dictation") {
					return it.Disabled
				}
			}
			return false
		}
		if !has(true) {
			t.Errorf("%s: no dictation hint in the tray menu", lang)
		}
		if has(false) {
			t.Errorf("%s: hint shown while dictation is off", lang)
		}
		if trayKey(dictationStatus(true)) == trayKey(dictationStatus(false)) {
			t.Error("tray must rebuild when dictation is toggled")
		}
	}
}
