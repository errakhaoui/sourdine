package main

// dock.go: the "Dock at top" bar, a compact always-on-top pill shown at
// the top centre of the screen. This file only holds the Fyne content and
// is platform independent (it renders in tests). The window itself is
// managed in dock_window.go; the macOS placement lives in dock_darwin.*.

import (
	"fmt"
	"image/color"
	"time"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/canvas"
	"fyne.io/fyne/v2/container"
	"fyne.io/fyne/v2/driver/desktop"
	"fyne.io/fyne/v2/widget"

	"sourdine/internal/app"
	"sourdine/internal/brand"
	"sourdine/internal/meeting"
)

// dockSize is the size of the docked bar, in points.
var dockSize = fyne.NewSize(448, 44)

// dockRadius is the corner radius of the bar (a pill: half the height).
const dockRadius = 22

// dockTitle is the (invisible) title of the dock window. The macOS code
// finds the NSWindow by this title, so keep it unique.
const dockTitle = "Sourdine Dock"

// dockView is the content of the dock window. apply() copies a Status into
// the widgets; it must run on the Fyne goroutine.
type dockView struct {
	ctrl    controller
	content fyne.CanvasObject

	nc    *toggleSwitch
	mic   *label
	dot   *canvas.Circle
	state *canvas.Text

	// Recording: "● REC 12:34" and Stop replace the microphone name.
	micBox *fyne.Container
	recBox fyne.CanvasObject
	rec    *canvas.Text
	record *iconButton // starts a recording; hidden while one runs
	now    func() time.Time

	updating bool // true while apply() sets widgets: ignore their callbacks

	ambient *ambient // animated background (halo), nil when SOURDINE_BG=plain
}

// newDockView builds the bar. openSettings shows the full settings window.
//
//	[logo] [toggle]  MacBook Pro Microphone   ● 31 ms  [◉] [⚙] [×]
//
// There is no level meter: the halo behind the bar shows the voice.
func newDockView(ctrl controller, openSettings func()) *dockView {
	d := &dockView{ctrl: ctrl, now: time.Now}

	logo := canvas.NewImageFromResource(appIcon96)
	logo.FillMode = canvas.ImageFillContain

	d.nc = newToggleSwitch(func(on bool) {
		if !d.updating {
			d.ctrl.SetNoiseCancellation(on)
		}
	})
	d.mic = newLabel("", styleFootnote, pal.TextSecondary)
	d.dot = canvas.NewCircle(pal.TextMuted)
	d.state = newText("", styleFootnote, pal.TextSecondary)

	d.record = newIconButton("record", func() { d.ctrl.RecordNow() })
	settings := newIconButton("settings", openSettings)
	undock := newIconButton("close", func() { d.ctrl.SetDockAtTop(false) })

	left := hstack(brand.Space2, vcenter(fixed(24, 24, logo)), vcenter(d.nc))
	right := hstack(0,
		vcenter(fixed(6, 6, d.dot)),
		hgap(6),
		vcenter(d.state),
		hgap(brand.Space3),
		vcenter(d.record),
		vcenter(settings),
		vcenter(undock),
	)
	recDot := canvas.NewCircle(pal.Danger)
	d.rec = newText("", styleLink, pal.Danger)
	stop := newGhostButton("stop", T("meet.stop"), pal.Danger, func() { d.ctrl.StopRecording() })
	d.recBox = hstack(6, vcenter(fixed(8, 8, recDot)), vcenter(d.rec), hgap(2), vcenter(stop))
	d.recBox.Hide()
	d.micBox = container.NewStack(vcenter(d.mic), d.recBox)
	row := container.NewBorder(nil, nil, left, right, pad(0, 0, brand.Space2, brand.Space2, d.micBox))

	var back fyne.CanvasObject = newDockBackground()
	if ambientOn() {
		d.ambient = newAmbient(true)
		back = container.NewStack(d.ambient, back)
	}
	d.content = container.NewStack(
		back,
		pad(0, 0, 10, brand.Space2, row),
	)
	d.apply(ctrl.Status())
	return d
}

// apply copies the controller status into the widgets (Fyne goroutine).
func (d *dockView) apply(s app.Status) {
	d.updating = true
	defer func() { d.updating = false }()
	if d.ambient != nil {
		d.ambient.SetLevel(ambientLevel(s))
	}

	d.nc.SetOn(s.NoiseCancellation)
	mic := s.Input
	if mic == "" {
		mic = T("devices.noMic")
	}
	d.mic.SetText(mic)
	if s.Meeting.Recording {
		d.rec.Text = T("meet.rec", meeting.Clock(d.now().Sub(s.Meeting.RecordingSince)))
		d.rec.Refresh()
		d.mic.Hide()
		d.record.Hide()
		d.recBox.Show()
	} else {
		d.recBox.Hide()
		d.mic.Show()
		d.record.Show()
	}

	col, text := dockState(s)
	if d.dot.FillColor != col {
		d.dot.FillColor = col
		d.dot.Refresh()
	}
	if d.state.Text != text || d.state.Color != dockTextColor(col) {
		d.state.Text, d.state.Color = text, dockTextColor(col)
		d.state.Refresh()
	}
}

// dockTextColor: the state word is quiet when all is well, and takes the
// status colour for problems.
func dockTextColor(dot color.Color) color.Color {
	if dot == pal.Danger || dot == pal.Warning {
		return dot
	}
	return pal.TextSecondary
}

// dockState gives the colour of the status dot and its short text:
// success with the latency when active, muted for bypass, warning for
// setup, danger for errors.
func dockState(s app.Status) (color.Color, string) {
	switch {
	case s.NeedsDriver():
		return pal.Warning, T("state.setup")
	case s.Error != "":
		return pal.Danger, T("state.error")
	case s.SetupHint != "":
		return pal.Warning, T("state.setup")
	case s.Running && s.NoiseCancellation:
		return pal.Success, fmt.Sprintf("%.0f\u00a0ms", s.LatencyMs)
	case s.Running:
		return pal.TextMuted, T("state.bypass")
	case s.Starting:
		return pal.TextMuted, "…"
	}
	return pal.TextMuted, T("state.off")
}

// ---- small widgets used only by the dock ----

// dockBackground is the rounded pill behind the bar. It is also the drag
// handle: dragging an empty part of the bar slides it along the top edge.
type dockBackground struct {
	widget.BaseWidget
}

func newDockBackground() *dockBackground {
	b := &dockBackground{}
	b.ExtendBaseWidget(b)
	return b
}

func (b *dockBackground) CreateRenderer() fyne.WidgetRenderer {
	r := canvas.NewRectangle(pal.Base)
	if ambientOn() {
		r.FillColor = color.Transparent // the ambient background shows through
	}
	r.CornerRadius = dockRadius
	r.StrokeColor = pal.BorderStrong
	r.StrokeWidth = brand.BorderWidth
	return widget.NewSimpleRenderer(r)
}

func (b *dockBackground) Dragged(*fyne.DragEvent) { dockDragMove() }
func (b *dockBackground) DragEnd()                { dockDragEnd() }
func (b *dockBackground) Cursor() desktop.Cursor  { return desktop.DefaultCursor }
