package main

import (
	"testing"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/test"

	"sourdine/internal/app"
)

// dockScreenshot renders the dock bar with the software renderer and writes
// build/screens/<name>.png for visual review.
func dockScreenshot(t *testing.T, name string, st app.Status) (*dockView, *fakeCtrl) {
	t.Helper()
	a := test.NewApp()
	t.Cleanup(a.Quit)
	a.Settings().SetTheme(sourdineTheme{})
	f := &fakeCtrl{st: st}
	v := newDockView(f, func() { f.calls = append(f.calls, "open") })
	w := a.NewWindow(dockTitle)
	w.SetContent(v.content)
	w.SetPadded(false)
	w.Resize(dockSize)
	v.apply(st)

	if min := v.content.MinSize(); min.Height > dockSize.Height || min.Width > dockSize.Width {
		t.Errorf("%s: dock min size %v does not fit %v", name, min, dockSize)
	}
	capture(t, w, name)
	return v, f
}

func TestDockScreens(t *testing.T) {
	for _, lang := range []string{"en", "fr"} {
		t.Run(lang, func(t *testing.T) {
			withLang(t, lang)
			dockScreenshot(t, "dock-active-"+lang, activeStatus())

			bypass := activeStatus()
			bypass.NoiseCancellation = false
			dockScreenshot(t, "dock-bypass-"+lang, bypass)

			dockScreenshot(t, "dock-setup-"+lang, setupStatus())

			failed := activeStatus()
			failed.Running = false
			failed.Error = "Audio stopped: device unplugged"
			failed.Input = "External USB Audio Interface Microphone (Rear Panel)"
			failed.OutputDBFS = app.SilenceDBFS
			dockScreenshot(t, "dock-error-"+lang, failed)
		})
	}
}

func TestDockInteractions(t *testing.T) {
	v, f := dockScreenshot(t, "dock-interact", activeStatus())
	if len(f.calls) != 0 {
		t.Fatalf("apply() must not call back into the controller: %v", f.calls)
	}
	test.Tap(v.nc)
	if f.st.NoiseCancellation {
		t.Error("dock toggle did not turn noise cancellation off")
	}
	if v.mic.text != "MacBook Pro Microphone" {
		t.Errorf("mic label %q", v.mic.text)
	}
	if v.state.Text != "31\u00a0ms" {
		t.Errorf("state %q", v.state.Text)
	}
}

func TestDockButtons(t *testing.T) {
	a := test.NewApp()
	defer a.Quit()
	st := activeStatus()
	st.DockAtTop = true
	f := &fakeCtrl{st: st}
	opened := false
	v := newDockView(f, func() { opened = true })
	w := a.NewWindow("")
	w.SetContent(v.content)
	w.Resize(dockSize)

	buttons := findIconButtons(v.content)
	if len(buttons) != 3 {
		t.Fatalf("want record + settings + undock buttons, got %d", len(buttons))
	}
	test.Tap(buttons[0])
	if len(f.calls) != 1 || f.calls[0] != "record" {
		t.Errorf("record button: calls %v", f.calls)
	}
	test.Tap(buttons[1])
	if !opened {
		t.Error("settings button did not open the window")
	}
	test.Tap(buttons[2])
	if f.st.DockAtTop {
		t.Error("undock button did not call SetDockAtTop(false)")
	}
}

// findIconButtons lists the icon buttons in tree order (left to right).
func findIconButtons(o fyne.CanvasObject) []*iconButton {
	if b, ok := o.(*iconButton); ok {
		return []*iconButton{b}
	}
	var out []*iconButton
	if c, ok := o.(*fyne.Container); ok {
		for _, child := range c.Objects {
			out = append(out, findIconButtons(child)...)
		}
	}
	return out
}

func TestDockState(t *testing.T) {
	s := activeStatus()
	withLang(t, "en")
	if c, txt := dockState(s); c != pal.Success || txt != "31\u00a0ms" {
		t.Errorf("running: %v %q", c, txt)
	}
	s.NoiseCancellation = false
	if c, txt := dockState(s); c != pal.TextMuted || txt != "Bypass" {
		t.Errorf("bypass: %v %q", c, txt)
	}
	s.SetupHint, s.Driver = app.DriverHint, app.DriverMissing
	if c, _ := dockState(s); c != pal.Warning {
		t.Error("setup must be a warning")
	}
	s.Error = "x" // the missing microphone explains the error: still setup
	if c, _ := dockState(s); c != pal.Warning {
		t.Error("missing driver must win over the error")
	}
	s.SetupHint, s.Driver = "", app.DriverReady
	if c, _ := dockState(s); c != pal.Danger {
		t.Error("error must be danger")
	}
	if c, txt := dockState(app.Status{}); c != pal.TextMuted || txt != "Off" {
		t.Errorf("stopped: %v %q", c, txt)
	}
	withLang(t, "fr")
	if _, txt := dockState(app.Status{Running: true}); txt != "Contourné" {
		t.Errorf("fr bypass: %q", txt)
	}
}

func TestSettingsDockSwitch(t *testing.T) {
	a := test.NewApp()
	defer a.Quit()
	f := &fakeCtrl{st: activeStatus()}
	v := newSettingsView(f)
	w := a.NewWindow("")
	w.SetContent(v.content)
	w.Resize(v.windowSize())
	if v.dock.On() {
		t.Fatal("dock switch should be off")
	}
	test.Tap(v.dock)
	if !f.st.DockAtTop {
		t.Fatal("switch did not call SetDockAtTop(true)")
	}
	f.st.DockAtTop = false
	v.update()
	if v.dock.On() {
		t.Error("update() did not reflect DockAtTop=false")
	}
}
