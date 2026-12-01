package main

// widgets.go: the small set of custom controls of the brand
// (docs/brand/BRAND.md §8): toggle, select, slider, meter, pill, links,
// icon buttons and wrapped text. Fyne's own Select and Slider cannot be
// styled closely enough (no border, foreground-coloured thumb), so these
// are drawn from canvas primitives with the brand tokens.

import (
	"fmt"
	"image"
	"image/color"
	"math"
	"strings"
	"time"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/canvas"
	"fyne.io/fyne/v2/container"
	"fyne.io/fyne/v2/driver/desktop"
	"fyne.io/fyne/v2/layout"
	"fyne.io/fyne/v2/widget"

	"sourdine/internal/brand"
)

// ---- text ------------------------------------------------------------------

// Type scale (BRAND.md §4): size and line height.
type textStyle struct {
	size, line float32
	font       fyne.Resource
}

var (
	styleHeadline = textStyle{brand.TextHeadline, 26, brand.FontSemiBold}
	styleTitle    = textStyle{brand.TextTitle, 20, brand.FontSemiBold}
	styleBody     = textStyle{brand.TextBody, 18, brand.FontRegular}
	styleBodyMed  = textStyle{brand.TextBody, 18, brand.FontMedium}
	styleFootnote = textStyle{brand.TextFootnote, 16, brand.FontRegular}
	styleLink     = textStyle{brand.TextFootnote, 16, brand.FontMedium}
	styleCaption  = textStyle{brand.TextCaption, 14, brand.FontMedium}
)

func newText(s string, st textStyle, c color.Color) *canvas.Text {
	t := canvas.NewText(s, c)
	t.TextSize = st.size
	t.FontSource = st.font
	return t
}

// tracked spreads an UPPERCASE caption with hair spaces (≈ +6 % tracking,
// which canvas.Text cannot do by itself).
func tracked(s string) string {
	rs := []rune(strings.ToUpper(s))
	var b strings.Builder
	for i, r := range rs {
		b.WriteRune(r)
		if i < len(rs)-1 && r != ' ' && rs[i+1] != ' ' {
			b.WriteRune(' ')
		}
	}
	return b.String()
}

// caption is a field label: Caption style, uppercase, TextMuted.
func caption(s string) *canvas.Text {
	return newText(tracked(s), styleCaption, pal.TextMuted)
}

func measure(s string, st textStyle) fyne.Size {
	if fyne.CurrentApp() == nil {
		return fyne.NewSize(float32(len(s))*st.size*0.55, st.size*1.2)
	}
	sz, _ := fyne.CurrentApp().Driver().RenderedTextSize(s, st.size, fyne.TextStyle{}, st.font)
	return sz
}

// ellipsize shortens s with "…" so that it fits in width.
func ellipsize(s string, st textStyle, width float32) string {
	if width <= 0 || measure(s, st).Width <= width {
		return s
	}
	rs := []rune(s)
	lo, hi := 0, len(rs)
	for lo < hi { // longest prefix that fits with the ellipsis
		mid := (lo + hi + 1) / 2
		if measure(strings.TrimRight(string(rs[:mid]), " ")+"…", st).Width <= width {
			lo = mid
		} else {
			hi = mid - 1
		}
	}
	return strings.TrimRight(string(rs[:lo]), " ") + "…"
}

// para is word-wrapped text with the brand line height. It wraps at a
// fixed width (the window has a fixed width, so every text block knows
// its width up front): the height is then known before the first layout
// and never changes behind a cached min size.
type para struct {
	widget.BaseWidget
	text  string
	st    textStyle
	color color.Color
	width float32
	align fyne.TextAlign
}

func newPara(text string, st textStyle, c color.Color, width float32) *para {
	p := &para{text: text, st: st, color: c, width: width}
	p.ExtendBaseWidget(p)
	return p
}

// SetText changes the text; it reports whether it changed.
func (p *para) SetText(s string) bool {
	if p.text == s {
		return false
	}
	p.text = s
	p.Refresh()
	return true
}

// SetColor changes the colour of the text.
func (p *para) SetColor(c color.Color) {
	if p.color == c {
		return
	}
	p.color = c
	p.Refresh()
}

// wrap splits text into lines that fit width (spaces break, U+00A0 does not).
func wrap(text string, st textStyle, width float32) []string {
	var lines []string
	for _, hard := range strings.Split(text, "\n") {
		words := strings.Split(hard, " ")
		cur := ""
		for _, w := range words {
			try := w
			if cur != "" {
				try = cur + " " + w
			}
			if cur != "" && measure(try, st).Width > width {
				lines = append(lines, cur)
				cur = w
			} else {
				cur = try
			}
		}
		lines = append(lines, cur)
	}
	return lines
}

func (p *para) CreateRenderer() fyne.WidgetRenderer {
	r := &paraRenderer{p: p}
	r.rebuild()
	return r
}

type paraRenderer struct {
	p     *para
	lines []*canvas.Text
	objs  []fyne.CanvasObject
	text  string
	width float32
}

func (r *paraRenderer) rebuild() {
	p := r.p
	ls := wrap(p.text, p.st, p.width)
	r.lines, r.objs = r.lines[:0], r.objs[:0]
	for _, l := range ls {
		t := newText(l, p.st, p.color)
		t.Alignment = p.align
		r.lines = append(r.lines, t)
		r.objs = append(r.objs, t)
	}
	r.text, r.width = p.text, p.width
}

func (r *paraRenderer) MinSize() fyne.Size {
	w := float32(0)
	if r.p.align == fyne.TextAlignCenter {
		w = r.p.width // centred text claims its wrap width
	}
	return fyne.NewSize(w, float32(len(r.lines))*r.p.st.line)
}

func (r *paraRenderer) Layout(size fyne.Size) {
	// canvas.Text centres its glyphs in its height: give each line the
	// full line height so the leading is split above and below.
	for i, t := range r.lines {
		t.Move(fyne.NewPos(0, float32(i)*r.p.st.line))
		t.Resize(fyne.NewSize(size.Width, r.p.st.line))
	}
}

func (r *paraRenderer) Refresh() {
	if r.text != r.p.text || r.width != r.p.width {
		r.rebuild()
	}
	for _, t := range r.lines {
		t.Color = r.p.color
		t.Refresh()
	}
	r.Layout(r.p.Size())
}

func (r *paraRenderer) Objects() []fyne.CanvasObject { return r.objs }
func (r *paraRenderer) Destroy()                     {}

// label is one line of text that is cut with "…" when too long.
type label struct {
	widget.BaseWidget
	text  string
	st    textStyle
	color color.Color
	align fyne.TextAlign
}

func newLabel(text string, st textStyle, c color.Color) *label {
	l := &label{text: text, st: st, color: c}
	l.ExtendBaseWidget(l)
	return l
}

func (l *label) SetText(s string) {
	if l.text != s {
		l.text = s
		l.Refresh()
	}
}

func (l *label) SetColor(c color.Color) {
	if l.color != c {
		l.color = c
		l.Refresh()
	}
}

func (l *label) CreateRenderer() fyne.WidgetRenderer {
	t := newText(l.text, l.st, l.color)
	r := &labelRenderer{l: l, t: t}
	return r
}

type labelRenderer struct {
	l *label
	t *canvas.Text
}

func (r *labelRenderer) MinSize() fyne.Size { return fyne.NewSize(0, r.l.st.line) }
func (r *labelRenderer) Layout(size fyne.Size) {
	r.t.Text = ellipsize(r.l.text, r.l.st, size.Width)
	r.t.Alignment = r.l.align
	r.t.Resize(size)
}
func (r *labelRenderer) Refresh() {
	r.t.Color = r.l.color
	r.Layout(r.l.Size())
	r.t.Refresh()
}
func (r *labelRenderer) Objects() []fyne.CanvasObject { return []fyne.CanvasObject{r.t} }
func (r *labelRenderer) Destroy()                     {}

// ---- layout helpers ----------------------------------------------------------

// pad surrounds o with the given padding (top, bottom, left, right).
func pad(t, b, l, r float32, o fyne.CanvasObject) fyne.CanvasObject {
	return container.New(layout.NewCustomPaddedLayout(t, b, l, r), o)
}

// vstack stacks objects with a fixed gap.
func vstack(gap float32, objs ...fyne.CanvasObject) *fyne.Container {
	return container.New(layout.NewCustomPaddedVBoxLayout(gap), objs...)
}

// hstack lines objects up with a fixed gap.
func hstack(gap float32, objs ...fyne.CanvasObject) *fyne.Container {
	return container.New(layout.NewCustomPaddedHBoxLayout(gap), objs...)
}

// fixed gives o an exact size (centred vertically by the parent).
func fixed(w, h float32, o fyne.CanvasObject) fyne.CanvasObject {
	return container.New(layout.NewGridWrapLayout(fyne.NewSize(w, h)), o)
}

// vcenter centres o vertically and keeps its full width.
func vcenter(o fyne.CanvasObject) fyne.CanvasObject {
	return container.New(&vcenterLayout{}, o)
}

type vcenterLayout struct{}

func (vcenterLayout) MinSize(objs []fyne.CanvasObject) fyne.Size {
	var s fyne.Size
	for _, o := range objs {
		if o.Visible() {
			s = s.Max(o.MinSize())
		}
	}
	return s
}

func (vcenterLayout) Layout(objs []fyne.CanvasObject, size fyne.Size) {
	for _, o := range objs {
		h := o.MinSize().Height
		o.Move(fyne.NewPos(0, (size.Height-h)/2))
		o.Resize(fyne.NewSize(size.Width, h))
	}
}

// hgap is horizontal empty space.
func hgap(w float32) fyne.CanvasObject {
	r := canvas.NewRectangle(color.Transparent)
	r.SetMinSize(fyne.NewSize(w, 1))
	return r
}

// gap is vertical empty space.
func gap(h float32) fyne.CanvasObject {
	r := canvas.NewRectangle(color.Transparent)
	r.SetMinSize(fyne.NewSize(1, h))
	return r
}

// card is a Raised surface with a 1 px subtle border, radius 10 and 16 pt
// padding (elevation 1: no shadow).
func card(content fyne.CanvasObject) *fyne.Container {
	bg := canvas.NewRectangle(cardFill())
	bg.CornerRadius = brand.RadiusMedium
	bg.StrokeColor = pal.BorderSubtle
	bg.StrokeWidth = brand.BorderWidth
	return container.NewStack(bg, pad(brand.Space4, brand.Space4, brand.Space4, brand.Space4, content))
}

// ---- toggle ------------------------------------------------------------------

// toggleSwitch is the brand toggle: a 40×24 track (Accent on, Track off)
// with a 20 pt white knob. There is no text inside it.
type toggleSwitch struct {
	widget.BaseWidget
	on        bool
	hovered   bool
	pos       float32 // knob position 0 (off) .. 1 (on), animated
	anim      *fyne.Animation
	OnChanged func(bool)
}

func newToggleSwitch(changed func(bool)) *toggleSwitch {
	t := &toggleSwitch{OnChanged: changed}
	t.ExtendBaseWidget(t)
	return t
}

// SetOn changes the state without calling OnChanged (no animation).
func (t *toggleSwitch) SetOn(on bool) {
	if t.on == on {
		return
	}
	if t.anim != nil {
		t.anim.Stop()
		t.anim = nil
	}
	t.on = on
	t.pos = 0
	if on {
		t.pos = 1
	}
	t.Refresh()
}

func (t *toggleSwitch) On() bool { return t.on }

// Toggle flips the state with a 200 ms animation and calls OnChanged.
func (t *toggleSwitch) Toggle() {
	t.on = !t.on
	from, to := t.pos, float32(0)
	if t.on {
		to = 1
	}
	if t.anim != nil {
		t.anim.Stop()
	}
	if fyne.CurrentApp() != nil {
		t.anim = fyne.NewAnimation(brand.MotionNormal*time.Millisecond, func(f float32) {
			t.pos = from + (to-from)*f
			t.Refresh()
		})
		t.anim.Curve = fyne.AnimationEaseInOut
		t.anim.Start()
	}
	t.pos = to // the final state, also when animations do not run (tests)
	t.Refresh()
	if t.OnChanged != nil {
		t.OnChanged(t.on)
	}
}

func (t *toggleSwitch) Tapped(*fyne.PointEvent)        { t.Toggle() }
func (t *toggleSwitch) Cursor() desktop.Cursor         { return desktop.PointerCursor }
func (t *toggleSwitch) MouseIn(*desktop.MouseEvent)    { t.hovered = true; t.Refresh() }
func (t *toggleSwitch) MouseMoved(*desktop.MouseEvent) {}
func (t *toggleSwitch) MouseOut()                      { t.hovered = false; t.Refresh() }

func (t *toggleSwitch) CreateRenderer() fyne.WidgetRenderer {
	r := &toggleRenderer{t: t, track: canvas.NewRectangle(pal.Track), knob: canvas.NewCircle(color.White)}
	r.Refresh()
	return r
}

type toggleRenderer struct {
	t     *toggleSwitch
	track *canvas.Rectangle
	knob  *canvas.Circle
}

func (r *toggleRenderer) MinSize() fyne.Size {
	return fyne.NewSize(brand.ToggleWidth, brand.ToggleHeight)
}
func (r *toggleRenderer) Destroy() {}
func (r *toggleRenderer) Objects() []fyne.CanvasObject {
	return []fyne.CanvasObject{r.track, r.knob}
}

func (r *toggleRenderer) Layout(size fyne.Size) {
	ms := r.MinSize()
	pos := fyne.NewPos(size.Width-ms.Width, (size.Height-ms.Height)/2) // right aligned
	r.track.Move(pos)
	r.track.Resize(ms)
	r.track.CornerRadius = ms.Height / 2
	const inset = 2
	d := ms.Height - 2*inset
	x := pos.X + inset + (ms.Width-2*inset-d)*r.t.pos
	r.knob.Move(fyne.NewPos(x, pos.Y+inset))
	r.knob.Resize(fyne.NewSize(d, d))
}

func (r *toggleRenderer) Refresh() {
	switch {
	case r.t.on && r.t.hovered:
		r.track.FillColor = pal.AccentHover
	case r.t.on:
		r.track.FillColor = pal.Accent
	case r.t.hovered:
		r.track.FillColor = pal.BorderStrong
	default:
		r.track.FillColor = pal.Track
	}
	r.Layout(r.t.Size())
	r.track.Refresh()
	r.knob.Refresh()
}

// ---- meter -------------------------------------------------------------------

// levelMeter is a 6 pt bar. The fill is the meter gradient (slate → brass
// → red) clipped to the level, or a solid colour. It rises instantly and
// falls with a 300 ms decay (VU ballistics), so it looks calm.
type levelMeter struct {
	widget.BaseWidget
	value float32 // target 0..1
	shown float32 // displayed (with decay)
	last  time.Time
	solid color.Color // nil: gradient
	r     *canvas.Raster
}

func newLevelMeter(solid color.Color) *levelMeter {
	m := &levelMeter{solid: solid}
	m.ExtendBaseWidget(m)
	return m
}

// SetValue sets the level, 0..1.
func (m *levelMeter) SetValue(v float32) {
	v = min(max(v, 0), 1)
	now := time.Now()
	shown := v
	if v < m.shown && !m.last.IsZero() {
		dt := now.Sub(m.last).Seconds()
		shown = v + (m.shown-v)*float32(math.Exp(-dt/0.3))
		if shown-v < 0.002 {
			shown = v
		}
	}
	m.value, m.last = v, now
	if math.Abs(float64(shown-m.shown)) < 0.001 {
		return
	}
	m.shown = shown
	if m.r != nil {
		m.r.Refresh()
	}
}

func (m *levelMeter) CreateRenderer() fyne.WidgetRenderer {
	m.r = canvas.NewRaster(m.draw)
	return &meterRenderer{m: m}
}

func lerp(a, b color.NRGBA, t float64) color.NRGBA {
	f := func(x, y uint8) uint8 { return uint8(float64(x) + (float64(y)-float64(x))*t + 0.5) }
	return color.NRGBA{f(a.R, b.R), f(a.G, b.G), f(a.B, b.B), 0xFF}
}

// meterColor is the gradient at u (0..1): quiet slate, speech brass from
// ~-18 dBFS, red near clipping.
func meterColor(u float64) color.NRGBA {
	const mid = 0.7
	if u < mid {
		return lerp(pal.MeterLow, pal.MeterMid, u/mid)
	}
	return lerp(pal.MeterMid, pal.MeterHigh, (u-mid)/(1-mid))
}

// draw renders the meter in pixels: a capsule rail and a capsule fill,
// anti-aliased from the distance to the capsule's centre line.
func (m *levelMeter) draw(w, h int) image.Image {
	img := image.NewNRGBA(image.Rect(0, 0, w, h))
	if w <= 0 || h <= 0 {
		return img
	}
	scale := float64(h) / float64(m.Size().Height)
	if m.Size().Height <= 0 {
		scale = 1
	}
	bh := float64(brand.MeterHeight) * scale // bar height in pixels
	r := bh / 2
	cy := float64(h) / 2
	fillW := float64(m.shown) * float64(w)
	if fillW > 0 && fillW < bh {
		fillW = bh // keep the round cap visible
	}
	cov := func(px, py, x0, x1 float64) float64 {
		cx := min(max(px, x0+r), x1-r)
		d := math.Hypot(px-cx, py-cy)
		return min(max(r-d+0.5, 0), 1)
	}
	track := pal.Track
	for y := 0; y < h; y++ {
		py := float64(y) + 0.5
		if math.Abs(py-cy) > r+1 {
			continue
		}
		for x := 0; x < w; x++ {
			px := float64(x) + 0.5
			a := cov(px, py, 0, float64(w))
			if a == 0 {
				continue
			}
			c := track
			if fillW > 0 {
				if f := cov(px, py, 0, fillW); f > 0 {
					var fc color.NRGBA
					if m.solid != nil {
						fc = color.NRGBAModel.Convert(m.solid).(color.NRGBA)
					} else {
						fc = meterColor(px / float64(w))
					}
					c = lerp(track, fc, f)
				}
			}
			c.A = uint8(a*255 + 0.5)
			img.SetNRGBA(x, y, c)
		}
	}
	return img
}

type meterRenderer struct{ m *levelMeter }

func (r *meterRenderer) MinSize() fyne.Size { return fyne.NewSize(40, brand.MeterHeight+2) }
func (r *meterRenderer) Destroy()           {}
func (r *meterRenderer) Objects() []fyne.CanvasObject {
	return []fyne.CanvasObject{r.m.r}
}
func (r *meterRenderer) Layout(size fyne.Size) {
	h := brand.MeterHeight + 2
	r.m.r.Move(fyne.NewPos(0, (size.Height-h)/2))
	r.m.r.Resize(fyne.NewSize(size.Width, h))
}
func (r *meterRenderer) Refresh() { r.Layout(r.m.Size()); r.m.r.Refresh() }

// dbToMeter maps dBFS (-60..0) to a meter position 0..1.
func dbToMeter(db float32) float32 {
	const floor = -60
	if db <= floor {
		return 0
	}
	if db >= 0 {
		return 1
	}
	return (db - floor) / -floor
}

// ---- links and buttons ---------------------------------------------------

// linkText is a text button: Accent, Medium 12, underlined on hover.
type linkText struct {
	widget.BaseWidget
	text    string
	hovered bool
	OnTap   func()
}

func newLinkText(label string, tap func()) *linkText {
	l := &linkText{text: label, OnTap: tap}
	l.ExtendBaseWidget(l)
	return l
}

func (l *linkText) Tapped(*fyne.PointEvent) {
	if l.OnTap != nil {
		l.OnTap()
	}
}

func (l *linkText) Cursor() desktop.Cursor         { return desktop.PointerCursor }
func (l *linkText) MouseIn(*desktop.MouseEvent)    { l.hovered = true; l.Refresh() }
func (l *linkText) MouseMoved(*desktop.MouseEvent) {}
func (l *linkText) MouseOut()                      { l.hovered = false; l.Refresh() }

func (l *linkText) CreateRenderer() fyne.WidgetRenderer {
	r := &linkRenderer{l: l, t: newText(l.text, styleLink, pal.Accent), u: canvas.NewRectangle(pal.AccentHover)}
	r.Refresh()
	return r
}

type linkRenderer struct {
	l *linkText
	t *canvas.Text
	u *canvas.Rectangle
}

func (r *linkRenderer) MinSize() fyne.Size {
	return fyne.NewSize(measure(r.l.text, styleLink).Width, styleLink.line)
}
func (r *linkRenderer) Layout(size fyne.Size) {
	r.t.Resize(size)
	w := measure(r.l.text, styleLink).Width
	r.u.Move(fyne.NewPos(0, size.Height/2+styleLink.size/2+1))
	r.u.Resize(fyne.NewSize(w, 1))
}
func (r *linkRenderer) Refresh() {
	r.t.Text = r.l.text
	r.t.Color = pal.Accent
	if r.l.hovered {
		r.t.Color = pal.AccentHover
	}
	r.u.Hidden = !r.l.hovered
	r.Layout(r.l.Size())
	r.t.Refresh()
	r.u.Refresh()
}
func (r *linkRenderer) Objects() []fyne.CanvasObject { return []fyne.CanvasObject{r.t, r.u} }
func (r *linkRenderer) Destroy()                     {}

// iconButton is a 24 pt square button with a 16 pt outline icon in
// TextSecondary that turns TextPrimary on a hover wash.
type iconButton struct {
	widget.BaseWidget
	normal, hover fyne.Resource
	hovered       bool
	pressed       bool
	OnTap         func()
}

func newIconButton(name string, tap func()) *iconButton {
	b := &iconButton{
		normal: iconRes(name, pal.TextSecondary),
		hover:  iconRes(name, pal.TextPrimary),
		OnTap:  tap,
	}
	b.ExtendBaseWidget(b)
	return b
}

func (b *iconButton) Tapped(*fyne.PointEvent) {
	if b.OnTap != nil {
		b.OnTap()
	}
}

func (b *iconButton) Cursor() desktop.Cursor         { return desktop.PointerCursor }
func (b *iconButton) MouseIn(*desktop.MouseEvent)    { b.hovered = true; b.Refresh() }
func (b *iconButton) MouseMoved(*desktop.MouseEvent) {}
func (b *iconButton) MouseOut()                      { b.hovered, b.pressed = false, false; b.Refresh() }
func (b *iconButton) MouseDown(*desktop.MouseEvent)  { b.pressed = true; b.Refresh() }
func (b *iconButton) MouseUp(*desktop.MouseEvent)    { b.pressed = false; b.Refresh() }
func (b *iconButton) CreateRenderer() fyne.WidgetRenderer {
	bg := canvas.NewRectangle(color.Transparent)
	bg.CornerRadius = brand.RadiusSmall
	img := canvas.NewImageFromResource(b.normal)
	img.FillMode = canvas.ImageFillContain
	r := &iconButtonRenderer{b: b, bg: bg, img: img}
	r.Refresh()
	return r
}

type iconButtonRenderer struct {
	b   *iconButton
	bg  *canvas.Rectangle
	img *canvas.Image
}

func (r *iconButtonRenderer) MinSize() fyne.Size { return fyne.NewSize(24, 24) }
func (r *iconButtonRenderer) Destroy()           {}
func (r *iconButtonRenderer) Objects() []fyne.CanvasObject {
	return []fyne.CanvasObject{r.bg, r.img}
}

func (r *iconButtonRenderer) Layout(size fyne.Size) {
	s := r.MinSize()
	p := fyne.NewPos((size.Width-s.Width)/2, (size.Height-s.Height)/2)
	r.bg.Move(p)
	r.bg.Resize(s)
	const icon = 16
	r.img.Move(fyne.NewPos((size.Width-icon)/2, (size.Height-icon)/2))
	r.img.Resize(fyne.NewSize(icon, icon))
}

func (r *iconButtonRenderer) Refresh() {
	switch {
	case r.b.pressed:
		r.bg.FillColor = pal.Press
	case r.b.hovered:
		r.bg.FillColor = pal.Hover
	default:
		r.bg.FillColor = color.Transparent
	}
	if r.b.hovered {
		r.img.Resource = r.b.hover
	} else {
		r.img.Resource = r.b.normal
	}
	r.Layout(r.b.Size())
	r.bg.Refresh()
	r.img.Refresh()
}

// tapArea is an invisible, clickable surface (e.g. a whole card row).
type tapArea struct {
	widget.BaseWidget
	OnTap func()
}

func newTapArea(tap func()) *tapArea {
	t := &tapArea{OnTap: tap}
	t.ExtendBaseWidget(t)
	return t
}

func (t *tapArea) Tapped(*fyne.PointEvent) {
	if t.OnTap != nil {
		t.OnTap()
	}
}
func (t *tapArea) Cursor() desktop.Cursor { return desktop.PointerCursor }
func (t *tapArea) CreateRenderer() fyne.WidgetRenderer {
	return widget.NewSimpleRenderer(canvas.NewRectangle(color.Transparent))
}

// ---- status pill -----------------------------------------------------------

// pill is the status badge: 22 pt high, a 6 pt dot and an uppercase word
// in the status colour on its 14 % tint.
type pill struct {
	widget.BaseWidget
	text     string
	fg, tint color.Color
}

func newPill() *pill {
	p := &pill{fg: pal.TextSecondary, tint: pal.Track}
	p.ExtendBaseWidget(p)
	return p
}

func (p *pill) Set(text string, fg, tint color.Color) {
	if p.text == text && p.fg == fg && p.tint == tint {
		return
	}
	p.text, p.fg, p.tint = text, fg, tint
	p.Refresh()
}

func (p *pill) CreateRenderer() fyne.WidgetRenderer {
	r := &pillRenderer{p: p, bg: canvas.NewRectangle(p.tint), dot: canvas.NewCircle(p.fg), t: newText("", styleCaption, p.fg)}
	r.Refresh()
	return r
}

type pillRenderer struct {
	p   *pill
	bg  *canvas.Rectangle
	dot *canvas.Circle
	t   *canvas.Text
}

const pillH, pillPad, pillDot = 22, 10, 6

func (r *pillRenderer) MinSize() fyne.Size {
	w := measure(r.t.Text, styleCaption).Width
	return fyne.NewSize(pillPad+pillDot+6+w+pillPad, pillH)
}
func (r *pillRenderer) Layout(size fyne.Size) {
	ms := r.MinSize()
	y := (size.Height - pillH) / 2
	x := size.Width - ms.Width // right aligned
	r.bg.Move(fyne.NewPos(x, y))
	r.bg.Resize(fyne.NewSize(ms.Width, pillH))
	r.bg.CornerRadius = pillH / 2
	r.dot.Move(fyne.NewPos(x+pillPad, y+(pillH-pillDot)/2))
	r.dot.Resize(fyne.NewSize(pillDot, pillDot))
	r.t.Move(fyne.NewPos(x+pillPad+pillDot+6, y))
	r.t.Resize(fyne.NewSize(ms.Width-pillPad-pillDot-6, pillH))
}
func (r *pillRenderer) Refresh() {
	r.t.Text = tracked(r.p.text)
	r.t.Color = r.p.fg
	r.dot.FillColor = r.p.fg
	r.bg.FillColor = r.p.tint
	r.Layout(r.p.Size())
	r.bg.Refresh()
	r.dot.Refresh()
	r.t.Refresh()
}
func (r *pillRenderer) Objects() []fyne.CanvasObject { return []fyne.CanvasObject{r.bg, r.dot, r.t} }
func (r *pillRenderer) Destroy()                     {}

// ---- select ------------------------------------------------------------------

// dropdown is the brand select: 32 pt high, Overlay fill, 1 px
// BorderStrong, radius 6, Body text cut with "…", chevron in TextMuted.
// It opens a Fyne pop-up menu (styled by the theme) under itself.
type dropdown struct {
	widget.DisableableWidget
	Options     []string
	Selected    string
	PlaceHolder string
	OnChanged   func(string)

	hovered, pressed bool
}

func newDropdown(placeholder string, changed func(string)) *dropdown {
	d := &dropdown{PlaceHolder: placeholder, OnChanged: changed}
	d.ExtendBaseWidget(d)
	return d
}

// SetOptions replaces the list (the selection is kept as is).
func (d *dropdown) SetOptions(o []string) {
	d.Options = o
	d.Refresh()
}

// SetSelected selects s and calls OnChanged when it changed.
func (d *dropdown) SetSelected(s string) {
	if d.Selected == s {
		return
	}
	d.Selected = s
	d.Refresh()
	if d.OnChanged != nil {
		d.OnChanged(s)
	}
}

// ClearSelected shows the placeholder (no callback).
func (d *dropdown) ClearSelected() {
	d.Selected = ""
	d.Refresh()
}

func (d *dropdown) Tapped(*fyne.PointEvent) {
	if d.Disabled() || len(d.Options) == 0 {
		return
	}
	c := fyne.CurrentApp().Driver().CanvasForObject(d)
	if c == nil {
		return
	}
	items := make([]*fyne.MenuItem, 0, len(d.Options))
	for _, o := range d.Options {
		it := fyne.NewMenuItem(o, func() { d.SetSelected(o) })
		it.Checked = o == d.Selected
		items = append(items, it)
	}
	pop := widget.NewPopUpMenu(fyne.NewMenu("", items...), c)
	pop.ShowAtRelativePosition(fyne.NewPos(0, d.Size().Height+brand.Space1), d)
	pop.Resize(fyne.NewSize(max(d.Size().Width, pop.MinSize().Width), pop.MinSize().Height))
}

func (d *dropdown) Cursor() desktop.Cursor { return desktop.PointerCursor }
func (d *dropdown) MouseIn(*desktop.MouseEvent) {
	d.hovered = true
	d.Refresh()
}
func (d *dropdown) MouseMoved(*desktop.MouseEvent) {}
func (d *dropdown) MouseOut()                      { d.hovered, d.pressed = false, false; d.Refresh() }
func (d *dropdown) MouseDown(*desktop.MouseEvent)  { d.pressed = true; d.Refresh() }
func (d *dropdown) MouseUp(*desktop.MouseEvent)    { d.pressed = false; d.Refresh() }

func (d *dropdown) CreateRenderer() fyne.WidgetRenderer {
	bg := canvas.NewRectangle(pal.Overlay)
	bg.CornerRadius = brand.RadiusSmall
	bg.StrokeColor = pal.BorderStrong
	bg.StrokeWidth = brand.BorderWidth
	wash := canvas.NewRectangle(color.Transparent)
	wash.CornerRadius = brand.RadiusSmall
	chev := canvas.NewImageFromResource(iconRes("chevron-down", pal.TextMuted))
	chev.FillMode = canvas.ImageFillContain
	r := &dropdownRenderer{d: d, bg: bg, wash: wash, t: newText("", styleBody, pal.TextPrimary), chev: chev}
	r.Refresh()
	return r
}

type dropdownRenderer struct {
	d        *dropdown
	bg, wash *canvas.Rectangle
	t        *canvas.Text
	chev     *canvas.Image
}

func (r *dropdownRenderer) MinSize() fyne.Size { return fyne.NewSize(120, brand.ControlHeight) }
func (r *dropdownRenderer) Destroy()           {}
func (r *dropdownRenderer) Objects() []fyne.CanvasObject {
	return []fyne.CanvasObject{r.bg, r.wash, r.t, r.chev}
}

const ddPadL, ddChev = 12, 16

func (r *dropdownRenderer) Layout(size fyne.Size) {
	r.bg.Resize(size)
	r.wash.Resize(size)
	r.chev.Move(fyne.NewPos(size.Width-ddPadL+4-ddChev, (size.Height-ddChev)/2))
	r.chev.Resize(fyne.NewSize(ddChev, ddChev))
	tw := size.Width - ddPadL - ddChev - ddPadL
	r.t.Text = ellipsize(r.text(), styleBody, tw)
	r.t.Move(fyne.NewPos(ddPadL, 0))
	r.t.Resize(fyne.NewSize(tw, size.Height))
}

func (r *dropdownRenderer) text() string {
	if r.d.Selected != "" {
		return r.d.Selected
	}
	return r.d.PlaceHolder
}

func (r *dropdownRenderer) Refresh() {
	switch {
	case r.d.Selected == "" || r.d.Disabled():
		r.t.Color = pal.TextMuted
	default:
		r.t.Color = pal.TextPrimary
	}
	switch {
	case r.d.Disabled():
		r.wash.FillColor = color.Transparent
	case r.d.pressed:
		r.wash.FillColor = pal.Press
	case r.d.hovered:
		r.wash.FillColor = pal.Hover
	default:
		r.wash.FillColor = color.Transparent
	}
	r.Layout(r.d.Size())
	r.bg.Refresh()
	r.wash.Refresh()
	r.t.Refresh()
	r.chev.Refresh()
}

// ---- slider ------------------------------------------------------------------

// slider is the brand slider: a 4 pt Track rail with the filled part in
// Accent and a 16 pt white thumb with a 1 px BorderStrong edge.
type slider struct {
	widget.DisableableWidget
	Min, Max, Step, Value float64
	OnChanged             func(float64)
	hovered, dragging     bool
}

func newSlider(lo, hi, step float64) *slider {
	s := &slider{Min: lo, Max: hi, Step: step, Value: lo}
	s.ExtendBaseWidget(s)
	return s
}

// SetValue moves the thumb and calls OnChanged when the value changed.
func (s *slider) SetValue(v float64) {
	v = min(max(v, s.Min), s.Max)
	if s.Step > 0 {
		v = math.Round(v/s.Step) * s.Step
	}
	if v == s.Value {
		return
	}
	s.Value = v
	s.Refresh()
	if s.OnChanged != nil {
		s.OnChanged(v)
	}
}

const sliderThumb = 16

func (s *slider) valueAt(x float32) float64 {
	w := s.Size().Width - sliderThumb
	if w <= 0 {
		return s.Min
	}
	f := float64((x - sliderThumb/2) / w)
	return s.Min + min(max(f, 0), 1)*(s.Max-s.Min)
}

func (s *slider) Tapped(e *fyne.PointEvent) {
	if !s.Disabled() {
		s.SetValue(s.valueAt(e.Position.X))
	}
}
func (s *slider) Dragged(e *fyne.DragEvent) {
	if !s.Disabled() {
		s.dragging = true
		s.SetValue(s.valueAt(e.Position.X))
	}
}
func (s *slider) DragEnd()                       { s.dragging = false; s.Refresh() }
func (s *slider) Cursor() desktop.Cursor         { return desktop.PointerCursor }
func (s *slider) MouseIn(*desktop.MouseEvent)    { s.hovered = true; s.Refresh() }
func (s *slider) MouseMoved(*desktop.MouseEvent) {}
func (s *slider) MouseOut()                      { s.hovered = false; s.Refresh() }

func (s *slider) CreateRenderer() fyne.WidgetRenderer {
	thumb := canvas.NewCircle(color.White)
	thumb.StrokeColor = pal.BorderStrong
	thumb.StrokeWidth = 1
	r := &sliderRenderer{s: s, rail: canvas.NewRectangle(pal.Track), fill: canvas.NewRectangle(pal.Accent),
		halo: canvas.NewCircle(color.Transparent), thumb: thumb}
	r.Refresh()
	return r
}

type sliderRenderer struct {
	s           *slider
	rail, fill  *canvas.Rectangle
	halo, thumb *canvas.Circle
}

func (r *sliderRenderer) MinSize() fyne.Size { return fyne.NewSize(80, 24) }
func (r *sliderRenderer) Destroy()           {}
func (r *sliderRenderer) Objects() []fyne.CanvasObject {
	return []fyne.CanvasObject{r.rail, r.fill, r.halo, r.thumb}
}

func (r *sliderRenderer) Layout(size fyne.Size) {
	const rail = 4
	cy := size.Height / 2
	x0, x1 := float32(sliderThumb/2), size.Width-sliderThumb/2
	f := float32(0)
	if r.s.Max > r.s.Min {
		f = float32((r.s.Value - r.s.Min) / (r.s.Max - r.s.Min))
	}
	tx := x0 + (x1-x0)*f
	r.rail.Move(fyne.NewPos(x0-rail/2, cy-rail/2))
	r.rail.Resize(fyne.NewSize(x1-x0+rail, rail))
	r.rail.CornerRadius = rail / 2
	r.fill.Move(fyne.NewPos(x0-rail/2, cy-rail/2))
	r.fill.Resize(fyne.NewSize(tx-x0+rail, rail))
	r.fill.CornerRadius = rail / 2
	const halo = 24
	r.halo.Move(fyne.NewPos(tx-halo/2, cy-halo/2))
	r.halo.Resize(fyne.NewSize(halo, halo))
	r.thumb.Move(fyne.NewPos(tx-sliderThumb/2, cy-sliderThumb/2))
	r.thumb.Resize(fyne.NewSize(sliderThumb, sliderThumb))
}

func (r *sliderRenderer) Refresh() {
	r.fill.FillColor = pal.Accent
	r.thumb.FillColor = color.White
	if r.s.Disabled() {
		r.fill.FillColor = pal.BorderStrong
		r.thumb.FillColor = pal.TextMuted
	}
	r.halo.FillColor = color.Transparent
	if !r.s.Disabled() && (r.s.hovered || r.s.dragging) {
		r.halo.FillColor = pal.Hover
	}
	r.Layout(r.s.Size())
	r.rail.Refresh()
	r.fill.Refresh()
	r.halo.Refresh()
	r.thumb.Refresh()
}

// ---- icons -----------------------------------------------------------------

// Outline icons (24-unit grid, 2-unit round stroke → 1.33 pt at 16 pt),
// in the style of the rest of the UI. Drawn with the colour baked in so
// they need no theme tinting.
var iconPaths = map[string]string{
	"chevron-down":  `<path d="M6 9l6 6 6-6"/>`,
	"chevron-right": `<path d="M9 6l6 6-6 6"/>`,
	"refresh":       `<path d="M21 12a9 9 0 1 1-9-9c2.52 0 4.93 1 6.74 2.74L21 8"/><path d="M21 3v5h-5"/>`,
	"settings": `<path d="M4 6h9M17 6h3M4 12h3M11 12h9M4 18h11M19 18h1"/>` +
		`<circle cx="15" cy="6" r="2"/><circle cx="9" cy="12" r="2"/><circle cx="17" cy="18" r="2"/>`,
	"close": `<path d="M6 6l12 12M18 6L6 18"/>`,
	// Meetings.
	"stop":     `<rect x="6" y="6" width="12" height="12" rx="2"/>`,
	"record":   `<circle cx="12" cy="12" r="8"/><circle cx="12" cy="12" r="4.5" fill="{r}" stroke="none"/>`,
	"copy":     `<rect x="9" y="9" width="11" height="11" rx="2"/><path d="M5 15V5a2 2 0 0 1 2-2h8"/>`,
	"download": `<path d="M12 4v11M7 10l5 5 5-5M5 20h14"/>`,
	"trash":    `<path d="M4 7h16M10 11v6M14 11v6M6 7l1 12a2 2 0 0 0 2 2h6a2 2 0 0 0 2-2l1-12M9 7V4h6v3"/>`,
	"pencil":   `<path d="M4 20h4L19 9l-4-4L4 16v4z"/><path d="M13.5 6.5l4 4"/>`,
	"check":    `<path d="M5 12l5 5 9-10"/>`,
	// Playback ({c} is the icon colour, for filled shapes).
	"play":    `<path d="M8 5.5v13l10.5-6.5z" fill="{c}"/>`,
	"pause":   `<rect x="6.5" y="5" width="3.5" height="14" rx="1" fill="{c}"/><rect x="14" y="5" width="3.5" height="14" rx="1" fill="{c}"/>`,
	"display": `<rect x="3" y="4" width="18" height="12" rx="2"/><path d="M3 8h18M8 20h8M12 16v4"/>`,
	"mic":     `<rect x="9" y="3" width="6" height="11" rx="3"/><path d="M5.5 11a6.5 6.5 0 0 0 13 0M12 17.5V21"/>`,
}

func hexColor(c color.NRGBA) string { return fmt.Sprintf("#%02X%02X%02X", c.R, c.G, c.B) }

func iconRes(name string, c color.NRGBA) fyne.Resource {
	svg := fmt.Sprintf(`<svg xmlns="http://www.w3.org/2000/svg" width="24" height="24" viewBox="0 0 24 24" `+
		`fill="none" stroke="%s" stroke-width="2" stroke-linecap="round" stroke-linejoin="round">%s</svg>`,
		hexColor(c), strings.NewReplacer("{c}", hexColor(c), "{r}", hexColor(pal.Danger)).Replace(iconPaths[name]))
	return fyne.NewStaticResource(fmt.Sprintf("%s-%s.svg", name, hexColor(c)[1:]), []byte(svg))
}

// ---- primary button --------------------------------------------------------

// primaryButton is the brand's single primary action (BRAND.md §8): Accent
// fill, OnAccent text in Medium 13, radius 6, 32 pt high, as wide as its
// container. Disabled: Track fill and TextMuted text (busy states).
type primaryButton struct {
	widget.BaseWidget
	text     string
	disabled bool
	hovered  bool
	pressed  bool
	OnTap    func()
}

func newPrimaryButton(label string, tap func()) *primaryButton {
	b := &primaryButton{text: label, OnTap: tap}
	b.ExtendBaseWidget(b)
	return b
}

// Set changes the label and the enabled state.
func (b *primaryButton) Set(label string, enabled bool) {
	if b.text == label && b.disabled == !enabled {
		return
	}
	b.text, b.disabled = label, !enabled
	b.Refresh()
}

func (b *primaryButton) Tapped(*fyne.PointEvent) {
	if !b.disabled && b.OnTap != nil {
		b.OnTap()
	}
}

func (b *primaryButton) Cursor() desktop.Cursor {
	if b.disabled {
		return desktop.DefaultCursor
	}
	return desktop.PointerCursor
}
func (b *primaryButton) MouseIn(*desktop.MouseEvent)    { b.hovered = true; b.Refresh() }
func (b *primaryButton) MouseMoved(*desktop.MouseEvent) {}
func (b *primaryButton) MouseOut()                      { b.hovered, b.pressed = false, false; b.Refresh() }
func (b *primaryButton) MouseDown(*desktop.MouseEvent)  { b.pressed = true; b.Refresh() }
func (b *primaryButton) MouseUp(*desktop.MouseEvent)    { b.pressed = false; b.Refresh() }

func (b *primaryButton) CreateRenderer() fyne.WidgetRenderer {
	bg := canvas.NewRectangle(pal.Accent)
	bg.CornerRadius = brand.RadiusSmall
	t := newText(b.text, styleBodyMed, pal.OnAccent)
	t.Alignment = fyne.TextAlignCenter
	r := &primaryButtonRenderer{b: b, bg: bg, t: t}
	r.Refresh()
	return r
}

type primaryButtonRenderer struct {
	b  *primaryButton
	bg *canvas.Rectangle
	t  *canvas.Text
}

func (r *primaryButtonRenderer) MinSize() fyne.Size {
	return fyne.NewSize(measure(r.b.text, styleBodyMed).Width+2*brand.Space4, brand.ControlHeight)
}
func (r *primaryButtonRenderer) Destroy() {}
func (r *primaryButtonRenderer) Objects() []fyne.CanvasObject {
	return []fyne.CanvasObject{r.bg, r.t}
}
func (r *primaryButtonRenderer) Layout(size fyne.Size) {
	r.bg.Resize(size)
	r.t.Resize(size)
}
func (r *primaryButtonRenderer) Refresh() {
	r.t.Text = r.b.text
	switch {
	case r.b.disabled:
		r.bg.FillColor, r.t.Color = pal.Track, pal.TextMuted
	case r.b.pressed:
		r.bg.FillColor, r.t.Color = pal.AccentPressed, pal.OnAccent
	case r.b.hovered:
		r.bg.FillColor, r.t.Color = pal.AccentHover, pal.OnAccent
	default:
		r.bg.FillColor, r.t.Color = pal.Accent, pal.OnAccent
	}
	r.Layout(r.b.Size())
	r.bg.Refresh()
	r.t.Refresh()
}

// keyCap draws the hotkey as a small keyboard key: a rounded outline with
// the text s (brass) inside.
func keyCap(s string) fyne.CanvasObject {
	bg := canvas.NewRectangle(pal.Overlay)
	bg.CornerRadius = brand.RadiusSmall
	bg.StrokeColor = pal.BorderStrong
	bg.StrokeWidth = brand.BorderWidth
	t := newText(s, styleBodyMed, pal.Accent)
	return container.NewStack(bg, pad(brand.Space1, brand.Space1, brand.Space3, brand.Space3, t))
}

// ---- chips -------------------------------------------------------------------

// newWordChip is a word of the vocabulary: Overlay pill, the word, a small
// accent dot when it was learned from a correction, and a remove button.
func newWordChip(word string, learned bool, remove func()) fyne.CanvasObject {
	bg := canvas.NewRectangle(pal.Overlay)
	bg.CornerRadius = 14
	bg.StrokeColor = pal.BorderStrong
	bg.StrokeWidth = brand.BorderWidth
	parts := []fyne.CanvasObject{}
	if learned {
		dot := canvas.NewCircle(pal.Accent)
		parts = append(parts, vcenter(fixed(6, 6, dot)))
	}
	shown := ellipsize(word, styleBody, 220)
	parts = append(parts, vcenter(fixed(measure(shown, styleBody).Width+1, styleBody.line, newLabel(shown, styleBody, pal.TextPrimary))), vcenter(newIconButton("close", remove)))
	return container.NewStack(bg, pad(2, 2, brand.Space3, 2, hstack(brand.Space2, parts...)))
}
