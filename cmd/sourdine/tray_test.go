package main

import (
	"testing"

	"fyne.io/fyne/v2"

	"sourdine/internal/app"
)

func findItem(m *fyne.Menu, label string) *fyne.MenuItem {
	for _, it := range m.Items {
		if it.Label == label {
			return it
		}
		if it.ChildMenu != nil {
			if f := findItem(it.ChildMenu, label); f != nil {
				return f
			}
		}
	}
	return nil
}

func TestTrayMenu(t *testing.T) {
	withLang(t, "en")
	f := &fakeCtrl{st: activeStatus()}
	opened := false
	m := buildTrayMenu(f.st, f, func() { opened = true }, nil)

	if m.Items[0].Label != "Sourdine: Active" || !m.Items[0].Disabled {
		t.Errorf("header %q", m.Items[0].Label)
	}
	nc := findItem(m, "Noise cancellation: On")
	if nc == nil || !nc.Checked {
		t.Fatal("noise cancellation item missing or unchecked")
	}
	nc.Action()
	if f.st.NoiseCancellation {
		t.Error("toggle did not turn noise cancellation off")
	}
	mic := findItem(m, "Microphone")
	if mic == nil || mic.ChildMenu == nil {
		t.Fatal("microphone submenu missing")
	}
	if it := findItem(mic.ChildMenu, "MacBook Pro Microphone"); it == nil || !it.Checked {
		t.Error("current mic not checked")
	}
	findItem(mic.ChildMenu, "Shure MV7").Action()
	if f.st.Input != "Shure MV7" {
		t.Error("choosing a mic did not call SetInput")
	}
	dock := findItem(m, "Dock at top")
	if dock == nil || dock.Checked {
		t.Fatal("dock item missing or checked while off")
	}
	dock.Action()
	if !f.st.DockAtTop {
		t.Error("dock item did not call SetDockAtTop(true)")
	}
	if trayKey(f.st) == trayKey(activeStatus()) {
		t.Error("tray key must change with dock state")
	}
	if !findItem(buildTrayMenu(f.st, f, nil, nil), "Dock at top").Checked {
		t.Error("dock item not checked while docked")
	}
	findItem(m, "Open Sourdine…").Action()
	if !opened {
		t.Error("open not called")
	}
	if q := m.Items[len(m.Items)-1]; !q.IsQuit {
		t.Error("last item must be Quit")
	}
	un := findItem(m, "Uninstall the Sourdine microphone…")
	if un == nil {
		t.Fatal("uninstall item missing")
	}
	un.Action()
	if f.calls[len(f.calls)-1] != "uninstall" {
		t.Errorf("uninstall: %v", f.calls)
	}

	off := f.st
	off.NoiseCancellation = false
	m = buildTrayMenu(off, f, nil, nil)
	if findItem(m, "Noise cancellation: Off") == nil {
		t.Error("off label")
	}
	if trayIcon(off) != trayIconOff || trayIcon(activeStatus()) != trayIconOn {
		t.Error("tray icon state")
	}
	if trayKey(off) == trayKey(activeStatus()) {
		t.Error("tray key must change with state")
	}
}

func TestTrayMenuDriver(t *testing.T) {
	withLang(t, "en")
	f := &fakeCtrl{st: setupStatus()}
	m := buildTrayMenu(f.st, f, nil, nil)
	if m.Items[0].Label != "Sourdine: Setup · open for details" {
		t.Errorf("header %q", m.Items[0].Label)
	}
	in := findItem(m, "Install the Sourdine microphone…")
	if in == nil || findItem(m, "Uninstall the Sourdine microphone…") != nil {
		t.Fatal("missing driver: install item only")
	}
	in.Action()
	if f.calls[0] != "install" {
		t.Errorf("install: %v", f.calls)
	}
	busy := setupStatus()
	busy.Driver = app.DriverInstalling
	if m := buildTrayMenu(busy, f, nil, nil); findItem(m, "Install the Sourdine microphone…") != nil {
		t.Error("no install item while installing")
	}
	upd := activeStatus()
	upd.Driver = app.DriverOutdated
	m = buildTrayMenu(upd, f, nil, nil)
	if findItem(m, "Update the Sourdine microphone…") == nil || findItem(m, "Uninstall the Sourdine microphone…") == nil {
		t.Error("outdated: update + uninstall items")
	}
	noInst := activeStatus()
	noInst.CanInstall = false
	if m := buildTrayMenu(noInst, f, nil, nil); findItem(m, "Uninstall the Sourdine microphone…") != nil {
		t.Error("no uninstall item without the bundled scripts")
	}
	if trayKey(setupStatus()) == trayKey(busy) {
		t.Error("tray key must change with the driver state")
	}
}

func TestTrayMenuFrench(t *testing.T) {
	withLang(t, "fr")
	f := &fakeCtrl{st: activeStatus()}
	m := buildTrayMenu(f.st, f, nil, nil)
	if m.Items[0].Label != "Sourdine\u00a0: Actif" {
		t.Errorf("header %q", m.Items[0].Label)
	}
	for _, l := range []string{"Réduction du bruit\u00a0: activée", "Micro", "Barre en haut de l’écran", "Ouvrir Sourdine…", "Quitter Sourdine", "Désinstaller le micro Sourdine…"} {
		if findItem(m, l) == nil {
			t.Errorf("missing %q", l)
		}
	}
}

// Fyne copies each tray item's Action before filling in its default quit
// action: Quit must carry its own Action or clicking it does nothing.
func TestTrayQuitHasAction(t *testing.T) {
	withLang(t, "fr")
	f := &fakeCtrl{st: activeStatus()}
	m := buildTrayMenu(f.st, f, func() {}, nil)
	last := m.Items[len(m.Items)-1]
	if !last.IsQuit || last.Action == nil {
		t.Fatalf("last item %q: IsQuit=%v Action nil=%v", last.Label, last.IsQuit, last.Action == nil)
	}
	called := false
	old := quitApp
	quitApp = func() { called = true }
	defer func() { quitApp = old }()
	last.Action()
	if !called {
		t.Fatal("Quit item did not call quitApp")
	}
}
