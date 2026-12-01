package main

import (
	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/driver/desktop"

	"sourdine/internal/app"
)

// dockWindow owns the borderless window that hosts the dock bar. sync()
// shows or hides it to follow Status.DockAtTop, so the tray item, the
// settings switch and the bar's own close button only have to call
// controller.SetDockAtTop. All methods run on the Fyne goroutine.
type dockWindow struct {
	a            fyne.App
	ctrl         controller
	openSettings func()
	win          fyne.Window
	view         *dockView
	shown        bool
}

func newDockWindow(a fyne.App, ctrl controller, openSettings func()) *dockWindow {
	return &dockWindow{a: a, ctrl: ctrl, openSettings: openSettings}
}

// create builds the window lazily: nothing is created while the dock is off.
func (d *dockWindow) create() {
	if drv, ok := d.a.Driver().(desktop.Driver); ok {
		d.win = drv.CreateSplashWindow() // borderless
	} else {
		d.win = d.a.NewWindow("")
	}
	d.win.SetTitle(dockTitle)
	d.view = newDockView(d.ctrl, d.openSettings)
	d.win.SetContent(d.view.content)
	d.win.SetPadded(false)
	d.win.Resize(dockSize)
	d.win.SetFixedSize(true)
	// Cmd+W on the bar undocks instead of destroying the window.
	d.win.SetCloseIntercept(func() { d.ctrl.SetDockAtTop(false) })
}

// sync shows, hides and refreshes the bar for status s.
func (d *dockWindow) sync(s app.Status) {
	switch {
	case s.DockAtTop && !d.shown:
		if d.win == nil {
			d.create()
		}
		d.view.apply(s)
		showWithoutFocus(d.win.Show)                // never activate the app: Zoom keeps the focus
		dockAttach(dockTitle, dockSize, dockRadius) // native placement, after Show
		d.shown = true
	case !s.DockAtTop && d.shown:
		d.win.Hide()
		d.shown = false
	case d.shown:
		d.view.apply(s)
	}
}
