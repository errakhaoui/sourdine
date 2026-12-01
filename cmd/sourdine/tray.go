package main

import (
	"fmt"
	"strings"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/theme"

	"sourdine/internal/app"
	"sourdine/internal/app/icon"
)

// Tray icons: SVG wrapped in a ThemedResource, which Fyne hands to macOS
// as a "template" image (tinted automatically for light/dark menu bars).
var (
	trayIconOn  = theme.NewThemedResource(fyne.NewStaticResource("tray-on.svg", icon.TraySVG(true)))
	trayIconOff = theme.NewThemedResource(fyne.NewStaticResource("tray-off.svg", icon.TraySVG(false)))
	// While recording: a red wave and dot. A plain (non-template) resource,
	// so macOS keeps the colour.
	trayIconRec = fyne.NewStaticResource("tray-rec.svg", trayRecSVG())
)

// App icons: the logo in the window header and the dock bar (96 px) and
// the application icon (256 px).
var (
	appIcon96  = fyne.NewStaticResource("sourdine-96.png", icon.PNG(icon.App(96)))
	appIcon256 = fyne.NewStaticResource("sourdine-256.png", icon.PNG(icon.App(256)))
)

// trayRecRed is the colour of the recording tray icon.
const trayRecRed = "#E5484D"

func trayRecSVG() []byte {
	svg := strings.Replace(string(icon.TraySVG(true)), "#000000", trayRecRed, 1)
	dot := fmt.Sprintf(`<circle cx="15" cy="3.2" r="2.6" fill="%s"/></svg>`, trayRecRed)
	return []byte(strings.Replace(svg, "</svg>", dot, 1))
}

// quitApp stops the application (set by main). The Quit item calls it
// itself: Fyne copies each item's Action before adding its default one.
var quitApp = func() {}

func trayIcon(s app.Status) fyne.Resource {
	if s.Meeting.Recording {
		return trayIconRec
	}
	if s.NoiseCancellation && s.Running {
		return trayIconOn
	}
	return trayIconOff
}

// trayKey summarises what the tray menu shows, to rebuild it only on change.
func trayKey(s app.Status) string {
	return fmt.Sprint(s.NoiseCancellation, s.DockAtTop, s.DictationEnabled, s.Running, s.Starting, s.Error != "", s.SetupHint != "",
		s.Driver, s.DriverInstalled, s.CanInstall,
		s.Meeting.Enabled, s.Meeting.CanRecord, s.Meeting.InCall, s.Meeting.Recording,
		s.Input, strings.Join(s.Inputs, "\x00"))
}

// buildTrayMenu makes the menu bar menu for status s. openSettings shows
// the Noise tab, openMeetings the Meetings tab.
func buildTrayMenu(s app.Status, ctrl controller, openSettings, openMeetings func()) *fyne.Menu {
	var state string
	switch {
	case s.Error != "":
		state = T("menu.errHint")
	case s.NeedsDriver() || s.SetupHint != "":
		state = T("menu.setupHnt")
	case s.Running && s.NoiseCancellation:
		state = T("state.active")
	case s.Running:
		state = T("state.bypass")
	case s.Starting:
		state = T("state.starting")
	default:
		state = T("state.off")
	}
	header := fyne.NewMenuItem(T("menu.header", state), nil)
	header.Disabled = true

	ncLabel := T("menu.ncOff")
	if s.NoiseCancellation {
		ncLabel = T("menu.ncOn")
	}
	nc := fyne.NewMenuItem(ncLabel, func() { ctrl.SetNoiseCancellation(!ctrl.Status().NoiseCancellation) })
	nc.Checked = s.NoiseCancellation

	var mics []*fyne.MenuItem
	for _, name := range s.Inputs {
		item := fyne.NewMenuItem(name, func() { ctrl.SetInput(name) })
		item.Checked = name == s.Input
		mics = append(mics, item)
	}
	if len(mics) == 0 {
		none := fyne.NewMenuItem(T("menu.noMic"), nil)
		none.Disabled = true
		mics = append(mics, none)
	}
	mics = append(mics, fyne.NewMenuItemSeparator(), fyne.NewMenuItem(T("menu.rescan"), ctrl.Refresh))
	mic := fyne.NewMenuItem(T("menu.mic"), nil)
	mic.ChildMenu = fyne.NewMenu("", mics...)

	items := []*fyne.MenuItem{header, nc, fyne.NewMenuItemSeparator(), mic, fyne.NewMenuItemSeparator()}

	// Meetings: recording controls.
	if m := s.Meeting; m.Enabled {
		switch {
		case m.Recording:
			rec := fyne.NewMenuItem(T("menu.recording"), nil)
			rec.Disabled = true
			consent := fyne.NewMenuItem(T("meet.consent"), nil)
			consent.Disabled = true
			items = append(items, rec,
				fyne.NewMenuItem(T("menu.stopRec"), func() { ctrl.StopRecording() }),
				consent)
		case m.CanRecord && m.InCall:
			items = append(items, fyne.NewMenuItem(T("menu.recordCall"), func() { ctrl.RecordNow() }))
		case m.CanRecord:
			items = append(items, fyne.NewMenuItem(T("menu.recordNow"), func() { ctrl.RecordNow() }))
		}
		items = append(items, fyne.NewMenuItem(T("menu.meetings"), openMeetings), fyne.NewMenuItemSeparator())
	}

	dock := fyne.NewMenuItem(T("menu.dock"), func() { ctrl.SetDockAtTop(!ctrl.Status().DockAtTop) })
	dock.Checked = s.DockAtTop
	items = append(items, dock)
	if s.DictationEnabled {
		hint := fyne.NewMenuItem(T("menu.dictation"), nil)
		hint.Disabled = true
		items = append(items, hint)
	}
	items = append(items, fyne.NewMenuItem(T("menu.open"), openSettings), fyne.NewMenuItemSeparator())

	// The Sourdine microphone: install / update / uninstall (secondary).
	busy := s.Driver == app.DriverInstalling || s.Driver == app.DriverUninstalling || s.Driver == app.DriverStarting
	if s.CanInstall && !busy {
		switch {
		case s.Driver == app.DriverMissing || (s.Driver == app.DriverFailed && !s.DriverInstalled):
			items = append(items, fyne.NewMenuItem(T("menu.install"), ctrl.InstallDriver))
		case s.Driver == app.DriverOutdated:
			items = append(items, fyne.NewMenuItem(T("menu.update"), ctrl.InstallDriver),
				fyne.NewMenuItem(T("menu.uninstall"), ctrl.UninstallDriver))
		case s.DriverInstalled:
			items = append(items, fyne.NewMenuItem(T("menu.uninstall"), ctrl.UninstallDriver))
		}
		items = append(items, fyne.NewMenuItemSeparator())
	}

	quit := fyne.NewMenuItem(T("menu.quit"), func() { quitApp() })
	quit.IsQuit = true
	items = append(items, quit)
	return fyne.NewMenu("Sourdine", items...)
}
