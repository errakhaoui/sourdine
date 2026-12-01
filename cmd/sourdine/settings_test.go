package main

import (
	"image/png"
	"os"
	"path/filepath"
	"runtime"
	"testing"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/test"

	"sourdine/internal/app"
)

type fakeCtrl struct {
	st     app.Status
	calls  []string
	meet   *fakeMeetings // meetings_test.go
	player *fakePlayer   // playback_test.go (nil: no playback)
}

func (f *fakeCtrl) Status() app.Status { return f.st }
func (f *fakeCtrl) SetNoiseCancellation(on bool) {
	f.st.NoiseCancellation = on
	f.calls = append(f.calls, "nc")
}
func (f *fakeCtrl) SetInput(s string)     { f.st.Input = s; f.calls = append(f.calls, "in:"+s) }
func (f *fakeCtrl) SetStrength(v float32) { f.st.Strength = v; f.calls = append(f.calls, "strength") }
func (f *fakeCtrl) SetDockAtTop(on bool) {
	f.st.DockAtTop = on
	f.calls = append(f.calls, "dock")
}
func (f *fakeCtrl) SetDictation(on bool) {
	f.st.DictationEnabled = on
	f.calls = append(f.calls, "dictation")
}
func (f *fakeCtrl) SetVoiceLevel(on bool) {
	f.st.VoiceLevel = on
	f.calls = append(f.calls, "voicelevel")
}
func (f *fakeCtrl) SetVocabLearn(on bool) {
	f.st.VocabLearn = on
	f.calls = append(f.calls, "vocablearn")
}
func (f *fakeCtrl) SetDictationStyle(on bool) {
	f.st.DictationStyle = on
	f.calls = append(f.calls, "dictstyle")
}
func (f *fakeCtrl) ResetDenoiseGuard() {
	f.st.DenoiseGuardTripped = false
	f.calls = append(f.calls, "guardreset")
}
func (f *fakeCtrl) Refresh()         { f.calls = append(f.calls, "refresh") }
func (f *fakeCtrl) InstallDriver()   { f.calls = append(f.calls, "install") }
func (f *fakeCtrl) UninstallDriver() { f.calls = append(f.calls, "uninstall") }

func activeStatus() app.Status {
	return app.Status{
		Running: true, NoiseCancellation: true, Strength: 0.85,
		Inputs:    []string{"MacBook Pro Microphone", "AirPods Pro", "Shure MV7"},
		Input:     "MacBook Pro Microphone",
		InputDBFS: -14, OutputDBFS: -22, VAD: 0.92, LatencyMs: 31,
		Driver: app.DriverReady, DriverInstalled: true, DriverVersion: "1.0.0", DriverBundled: "1.0.0", CanInstall: true,
	}
}

// withLang runs f with the UI language set to lang.
func withLang(t *testing.T, lang string) {
	t.Helper()
	old := uiLang
	uiLang = lang
	t.Cleanup(func() { uiLang = old })
}

// screensDir is build/screens at the repository root.
func screensDir(t *testing.T) string {
	t.Helper()
	_, file, _, _ := runtime.Caller(0)
	dir := filepath.Join(filepath.Dir(file), "..", "..", "build", "screens")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	return dir
}

// capture writes the window at 2x (Retina) to build/screens/<name>.png.
func capture(t *testing.T, w fyne.Window, name string) {
	t.Helper()
	if c, ok := w.Canvas().(interface{ SetScale(float32) }); ok {
		c.SetScale(2)
	}
	out, err := os.Create(filepath.Join(screensDir(t), name+".png"))
	if err != nil {
		t.Fatal(err)
	}
	defer out.Close()
	if err := png.Encode(out, w.Canvas().Capture()); err != nil {
		t.Fatal(err)
	}
}

// screenshot renders the settings window with the software renderer and
// writes build/screens/<name>.png for visual review.
func screenshot(t *testing.T, name string, st app.Status, howOpen bool) *settingsView {
	t.Helper()
	a := test.NewApp()
	t.Cleanup(a.Quit)
	a.Settings().SetTheme(sourdineTheme{})
	f := &fakeCtrl{st: st}
	v := newSettingsView(f)
	v.axTrusted = func() bool { return true }
	w := a.NewWindow("Sourdine")
	w.SetContent(v.content)
	w.SetPadded(false)
	w.Resize(v.windowSize())
	v.update()
	if howOpen {
		v.setHowOpen(true)
	}
	if min := v.noisePage.MinSize(); min.Width > winMinW-2*winPad {
		t.Errorf("%s: page min width %v does not fit the smallest window", name, min.Width)
	}
	if len(f.calls) != 0 {
		t.Errorf("%s: update() must not call back into the controller: %v", name, f.calls)
	}
	capture(t, w, name)
	return v
}

// setupStatus: first launch, the Sourdine microphone is not installed.
func setupStatus() app.Status {
	return app.Status{
		NoiseCancellation: true, Strength: 1,
		Inputs: []string{"MacBook Pro Microphone"}, Input: "MacBook Pro Microphone",
		InputDBFS: app.SilenceDBFS, OutputDBFS: app.SilenceDBFS,
		SetupHint: app.DriverHint, Driver: app.DriverMissing, DriverBundled: "1.0.0", CanInstall: true,
	}
}

func driverStatus(d app.DriverState, mod func(*app.Status)) app.Status {
	s := setupStatus()
	s.Driver = d
	if mod != nil {
		mod(&s)
	}
	return s
}

func errorStatus() app.Status {
	s := activeStatus()
	s.Running = false
	s.Error = "Audio stopped: device unplugged"
	s.MissingInput = "Shure MV7"
	s.Notice = `Microphone "Shure MV7" is not connected; using "MacBook Pro Microphone".`
	s.InputDBFS, s.OutputDBFS, s.VAD = app.SilenceDBFS, app.SilenceDBFS, 0
	return s
}

func TestScreens(t *testing.T) {
	for _, lang := range []string{"en", "fr"} {
		t.Run(lang, func(t *testing.T) {
			withLang(t, lang)
			v := screenshot(t, "settings-active-"+lang, activeStatus(), false)
			if !v.alert.Hidden {
				t.Error("active: no card expected")
			}
			if want := T("howto.body", quote("Sourdine")); v.meetHint.text != want {
				t.Errorf("meeting hint %q, want %q", v.meetHint.text, want)
			}

			bypass := activeStatus()
			bypass.NoiseCancellation = false
			bypass.VAD = 0
			bypass.OutputDBFS = bypass.InputDBFS
			screenshot(t, "settings-bypass-"+lang, bypass, false)

			// The Sourdine microphone: missing, installing, starting,
			// failed, cancelled, update available.
			v = screenshot(t, "settings-driver-missing-"+lang, setupStatus(), true)
			if v.alert.Hidden || v.alertKind != alertDriver || !v.alertBtnRow.Visible() || v.alertButton.disabled ||
				v.alertButton.text != T("drv.install") {
				t.Errorf("missing: card %v button %q disabled=%v", v.alertKind, v.alertButton.text, v.alertButton.disabled)
			}
			v = screenshot(t, "settings-driver-installing-"+lang, driverStatus(app.DriverInstalling, nil), false)
			if !v.alertButton.disabled || v.alertTitle.Text != T("drv.installTitle") {
				t.Errorf("installing: %q disabled=%v", v.alertTitle.Text, v.alertButton.disabled)
			}
			screenshot(t, "settings-driver-starting-"+lang, driverStatus(app.DriverStarting, func(s *app.Status) {
				s.DriverVersion = "1.0.0"
			}), false)
			v = screenshot(t, "settings-driver-error-"+lang, driverStatus(app.DriverFailed, func(s *app.Status) {
				s.DriverError = "install.sh: cannot copy the driver to /Library/Audio/Plug-Ins/HAL"
			}), false)
			if v.alertKind != alertDriverFailed || v.alertButton.text != T("error.action") || v.alertBody.text != "Install.sh: cannot copy the driver to /Library/Audio/Plug-Ins/HAL." {
				t.Errorf("error card: %v %q %q", v.alertKind, v.alertButton.text, v.alertBody.text)
			}
			v = screenshot(t, "settings-driver-timeout-"+lang, driverStatus(app.DriverFailed, func(s *app.Status) {
				s.DriverError = app.DriverTimeoutMsg
			}), false)
			if v.alertBody.text != T("drv.timeout") {
				t.Errorf("timeout body %q", v.alertBody.text)
			}
			v = screenshot(t, "settings-driver-cancelled-"+lang, driverStatus(app.DriverMissing, func(s *app.Status) {
				s.DriverCancelled = true
			}), false)
			if v.alertNote.Hidden || v.alertNote.text != T("drv.cancelled") {
				t.Error("cancelled note missing")
			}
			upd := activeStatus()
			upd.Driver, upd.DriverVersion = app.DriverOutdated, "0.9.0"
			v = screenshot(t, "settings-driver-update-"+lang, upd, false)
			if v.alertKind != alertUpdate || v.alertButton.text != T("drv.update") || len(v.alertBtnBox.Objects) != 2 {
				t.Errorf("update card: %v %q", v.alertKind, v.alertButton.text)
			}

			v = screenshot(t, "settings-error-"+lang, errorStatus(), false)
			if v.alert.Hidden || v.alertKind != alertError || v.alertBody.text != "Device unplugged." {
				t.Errorf("error card: %v %q", v.alertKind, v.alertBody.text)
			}
			if v.notice.Hidden {
				t.Error("missing-mic notice hidden")
			}

			if v.micNoteW.Visible() {
				t.Error("Bluetooth note shown for the Mac's mic")
			}
			bt := activeStatus()
			bt.Input, bt.InputBluetooth = "AirPods Pro", true
			v = screenshot(t, "settings-bluetooth-"+lang, bt, false)
			if !v.micNoteW.Visible() || v.micNote.text != T("devices.btNote") {
				t.Errorf("Bluetooth note: visible=%v %q", v.micNoteW.Visible(), v.micNote.text)
			}
			want := map[string]string{
				"en": "Bluetooth mic: phone quality. Your Mac’s mic sounds better — keep the headset for listening.",
				"fr": "Micro Bluetooth\u00a0: qualité téléphone. Le micro du Mac sonne mieux — gardez le casque pour écouter.",
			}[lang]
			if v.micNote.text != want {
				t.Errorf("Bluetooth note %q, want %q", v.micNote.text, want)
			}
			// Back to the Mac's mic: the note goes away.
			f := v.ctrl.(*fakeCtrl)
			f.st.Input, f.st.InputBluetooth = "MacBook Pro Microphone", false
			v.update()
			if v.micNoteW.Visible() {
				t.Error("Bluetooth note still shown after switching to the Mac's mic")
			}

			perm := activeStatus()
			perm.MicSilent = true
			perm.InputDBFS, perm.OutputDBFS, perm.VAD = app.SilenceDBFS, app.SilenceDBFS, 0
			screenshot(t, "settings-permission-"+lang, perm, false)

			gd := activeStatus()
			gd.DenoiseGuardTripped = true
			v = screenshot(t, "settings-guard-"+lang, gd, false)
			wantMsg := map[string]string{
				"en": "Noise cancellation paused: it was erasing your voice. Your mic is passing through.",
				"fr": "Réduction coupée automatiquement\u00a0: elle effaçait votre voix. Votre micro passe sans traitement.",
			}[lang]
			if v.alert.Hidden || v.alertKind != alertGuard || v.alertBody.text != wantMsg {
				t.Errorf("guard alert: %v %q", v.alertKind, v.alertBody.text)
			}
			if len(v.alertActions.Objects) != 1 {
				t.Fatalf("guard alert links: %d", len(v.alertActions.Objects))
			}
			test.Tap(v.alertActions.Objects[0].(*linkText))
			if f := v.ctrl.(*fakeCtrl); len(f.calls) == 0 || f.calls[len(f.calls)-1] != "guardreset" || v.alertKind == alertGuard {
				t.Errorf("Try again: calls %v kind %v", f.calls, v.alertKind)
			}
		})
	}
}

func TestSettingsInteractions(t *testing.T) {
	a := test.NewApp()
	defer a.Quit()
	a.Settings().SetTheme(sourdineTheme{})
	f := &fakeCtrl{st: activeStatus()}
	v := newSettingsView(f)
	w := a.NewWindow("")
	w.SetContent(v.content)
	w.Resize(v.windowSize())

	if len(f.calls) != 0 {
		t.Fatalf("update() must not call back into the controller: %v", f.calls)
	}
	test.Tap(v.nc)
	if f.st.NoiseCancellation || f.calls[0] != "nc" {
		t.Fatalf("toggle: %v %+v", f.calls, f.st)
	}
	if !v.strength.Disabled() {
		t.Error("strength slider should be disabled when noise cancellation is off")
	}
	v.mic.SetSelected("Shure MV7")
	if f.st.Input != "Shure MV7" {
		t.Fatalf("mic select: %v", f.calls)
	}
	v.strength.Enable()
	v.strength.SetValue(40)
	if f.st.Strength != 0.4 {
		t.Fatalf("strength %v", f.st.Strength)
	}
	if v.strVal.Text != T("nc.percent", 40.0) {
		t.Errorf("strength label %q", v.strVal.Text)
	}

	// Opening "How to use" makes the page taller; closing restores it.
	v.setHowOpen(true)
	if !v.howBox.Visible() || v.howBody.text == "" {
		t.Error("how to use: not opened")
	}
	v.setHowOpen(false)
	if v.howBox.Visible() {
		t.Error("how to use: still open")
	}

}

func TestAlertActions(t *testing.T) {
	a := test.NewApp()
	defer a.Quit()
	f := &fakeCtrl{st: setupStatus()}
	v := newSettingsView(f)
	w := a.NewWindow("")
	w.SetContent(v.content)
	test.Tap(v.alertButton)
	if len(f.calls) != 1 || f.calls[0] != "install" {
		t.Fatalf("Install button: %v", f.calls)
	}

	// Busy: the button is disabled and does nothing.
	f.st.Driver = app.DriverInstalling
	v.update()
	test.Tap(v.alertButton)
	if len(f.calls) != 1 {
		t.Errorf("busy button acted: %v", f.calls)
	}

	// No installer in this copy of the app: no button, Check again instead.
	f.st = setupStatus()
	f.st.CanInstall = false
	v.update()
	if v.alertBtnRow.Visible() || v.alertNote.text != T("drv.noInstaller") || len(v.alertActions.Objects) != 1 {
		t.Fatalf("no installer: button shown=%v note %q", v.alertBtnRow.Visible(), v.alertNote.text)
	}
	test.Tap(v.alertActions.Objects[0].(*linkText))
	if f.calls[len(f.calls)-1] != "refresh" {
		t.Errorf("Check again: %v", f.calls)
	}

	// Update: "Later" hides the card for this session.
	f.st = activeStatus()
	f.st.Driver, f.st.DriverVersion = app.DriverOutdated, "0.9.0"
	v.update()
	if v.alertKind != alertUpdate {
		t.Fatalf("update card missing: %v", v.alertKind)
	}
	test.Tap(v.alertBtnBox.Objects[1].(*fyne.Container).Objects[0].(*fyne.Container).Objects[0].(*linkText))
	if !v.alert.Hidden {
		t.Error("Later did not hide the update card")
	}

	// Back to normal: the card goes away.
	f.st = activeStatus()
	v.update()
	if !v.alert.Hidden {
		t.Error("alert card still shown")
	}
}

func TestErrorDetail(t *testing.T) {
	for in, want := range map[string]string{
		"Audio stopped: device unplugged":     "Device unplugged.",
		"No usable audio device.":             "No usable audio device.",
		"Cannot start audio: Invalid device.": "Invalid device.",
	} {
		if got := errorDetail(in); got != want {
			t.Errorf("errorDetail(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestDbToMeter(t *testing.T) {
	for _, c := range []struct{ db, want float32 }{{-100, 0}, {-60, 0}, {-30, 0.5}, {0, 1}, {3, 1}} {
		if got := dbToMeter(c.db); got != c.want {
			t.Errorf("dbToMeter(%v)=%v want %v", c.db, got, c.want)
		}
	}
}

func TestMeterBallistics(t *testing.T) {
	m := newLevelMeter(nil)
	m.SetValue(0.8)
	if m.shown != 0.8 {
		t.Fatalf("meters must rise instantly: %v", m.shown)
	}
	m.SetValue(0.1)
	if m.shown <= 0.1 || m.shown > 0.8 {
		t.Errorf("meters must fall slowly: %v", m.shown)
	}
}

var _ fyne.Theme = sourdineTheme{}
