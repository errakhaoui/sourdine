package main

// meet_widgets.go: brand components used by the window tabs and the
// Meetings tab: tab items, secondary / ghost buttons, a progress bar,
// speaker chips, selectable list rows and a text field that cancels on
// Escape. Same tokens as widgets.go (BRAND.md §8).

import (
	"image/color"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/canvas"
	"fyne.io/fyne/v2/driver/desktop"
	"fyne.io/fyne/v2/widget"

	"sourdine/internal/brand"
)

// ---- tab item ----------------------------------------------------------------

// tabItem is one tab under the window header: Body Medium text,
// TextPrimary when active and TextSecondary otherwise, a 2 pt brass
// underline at the bottom edge of the active one (it sits on the tab
// bar's hairline), and an optional status dot after the text (recording).
type tabItem struct {
	widget.BaseWidget
	text    string
	active  bool
	hovered bool
	dot     color.Color // nil = no dot
	OnTap   func()
}

func newTabItem(text string, tap func()) *tabItem {
	t := &tabItem{text: text, OnTap: tap}
	t.ExtendBaseWidget(t)
	return t
}

func (t *tabItem) SetActive(on bool) {
	if t.active != on {
		t.active = on
		t.Refresh()
	}
}

func (t *tabItem) SetDot(c color.Color) {
	if t.dot != c {
		t.dot = c
		t.Refresh()
	}
}

func (t *tabItem) Tapped(*fyne.PointEvent) {
	if t.OnTap != nil {
		t.OnTap()
	}
}
func (t *tabItem) Cursor() desktop.Cursor         { return desktop.PointerCursor }
func (t *tabItem) MouseIn(*desktop.MouseEvent)    { t.hovered = true; t.Refresh() }
func (t *tabItem) MouseMoved(*desktop.MouseEvent) {}
func (t *tabItem) MouseOut()                      { t.hovered = false; t.Refresh() }

func (t *tabItem) CreateRenderer() fyne.WidgetRenderer {
	r := &tabRenderer{t: t, txt: newText(t.text, styleBodyMed, pal.TextSecondary),
		line: canvas.NewRectangle(pal.Accent), dot: canvas.NewCircle(pal.Danger)}
	r.line.CornerRadius = 1
	r.Refresh()
	return r
}

type tabRenderer struct {
	t    *tabItem
	txt  *canvas.Text
	line *canvas.Rectangle
	dot  *canvas.Circle
}

const tabH, tabDot = 36, 6

func (r *tabRenderer) MinSize() fyne.Size {
	w := measure(r.t.text, styleBodyMed).Width
	if r.t.dot != nil {
		w += 6 + tabDot
	}
	return fyne.NewSize(w, tabH)
}
func (r *tabRenderer) Layout(size fyne.Size) {
	w := measure(r.t.text, styleBodyMed).Width
	r.txt.Move(fyne.NewPos(0, 0))
	r.txt.Resize(fyne.NewSize(w, size.Height-4))
	r.dot.Move(fyne.NewPos(w+6, (size.Height-4-tabDot)/2))
	r.dot.Resize(fyne.NewSize(tabDot, tabDot))
	lw := w
	if r.t.dot != nil {
		lw += 6 + tabDot
	}
	r.line.Move(fyne.NewPos(0, size.Height-2))
	r.line.Resize(fyne.NewSize(lw, 2))
}
func (r *tabRenderer) Refresh() {
	r.txt.Text = r.t.text
	switch {
	case r.t.active:
		r.txt.Color = pal.TextPrimary
	case r.t.hovered:
		r.txt.Color = pal.TextPrimary
	default:
		r.txt.Color = pal.TextSecondary
	}
	r.line.Hidden = !r.t.active
	r.dot.Hidden = r.t.dot == nil
	if r.t.dot != nil {
		r.dot.FillColor = r.t.dot
	}
	r.Layout(r.t.Size())
	r.txt.Refresh()
	r.line.Refresh()
	r.dot.Refresh()
}
func (r *tabRenderer) Objects() []fyne.CanvasObject {
	return []fyne.CanvasObject{r.txt, r.line, r.dot}
}
func (r *tabRenderer) Destroy() {}

// ---- secondary button --------------------------------------------------------

// button is the secondary button: Overlay fill, 1 px BorderStrong, Medium
// 13 text, radius 6, 32 pt high. An optional leading mark (a dot or a
// square, e.g. record / stop) takes the mark colour. danger draws the
// text and border in Danger (destructive confirmation).
type button struct {
	widget.BaseWidget
	text    string
	mark    string // "", "dot", "square"
	markCol color.Color
	danger  bool
	hovered bool
	pressed bool
	OnTap   func()
}

func newButton(text string, tap func()) *button {
	b := &button{text: text, OnTap: tap}
	b.ExtendBaseWidget(b)
	return b
}

// SetText changes the label.
func (b *button) SetText(s string) {
	if b.text != s {
		b.text = s
		b.Refresh()
	}
}

func (b *button) Tapped(*fyne.PointEvent) {
	if b.OnTap != nil {
		b.OnTap()
	}
}
func (b *button) Cursor() desktop.Cursor         { return desktop.PointerCursor }
func (b *button) MouseIn(*desktop.MouseEvent)    { b.hovered = true; b.Refresh() }
func (b *button) MouseMoved(*desktop.MouseEvent) {}
func (b *button) MouseOut()                      { b.hovered, b.pressed = false, false; b.Refresh() }
func (b *button) MouseDown(*desktop.MouseEvent)  { b.pressed = true; b.Refresh() }
func (b *button) MouseUp(*desktop.MouseEvent)    { b.pressed = false; b.Refresh() }

func (b *button) CreateRenderer() fyne.WidgetRenderer {
	bg := canvas.NewRectangle(pal.Overlay)
	bg.CornerRadius = brand.RadiusSmall
	bg.StrokeWidth = brand.BorderWidth
	wash := canvas.NewRectangle(color.Transparent)
	wash.CornerRadius = brand.RadiusSmall
	r := &buttonRenderer{b: b, bg: bg, wash: wash, t: newText(b.text, styleBodyMed, pal.TextPrimary),
		dot: canvas.NewCircle(pal.Danger), sq: canvas.NewRectangle(pal.Danger)}
	r.sq.CornerRadius = 2
	r.Refresh()
	return r
}

type buttonRenderer struct {
	b        *button
	bg, wash *canvas.Rectangle
	t        *canvas.Text
	dot      *canvas.Circle
	sq       *canvas.Rectangle
}

const markSize = 10

func (r *buttonRenderer) markW() float32 {
	if r.b.mark == "" {
		return 0
	}
	return markSize + brand.Space2
}
func (r *buttonRenderer) MinSize() fyne.Size {
	return fyne.NewSize(measure(r.b.text, styleBodyMed).Width+r.markW()+2*brand.Space3, brand.ControlHeight)
}
func (r *buttonRenderer) Layout(size fyne.Size) {
	r.bg.Resize(size)
	r.wash.Resize(size)
	tw := measure(r.b.text, styleBodyMed).Width
	x := (size.Width - tw - r.markW()) / 2
	for _, o := range []fyne.CanvasObject{r.dot, r.sq} {
		o.Move(fyne.NewPos(x, (size.Height-markSize)/2))
		o.Resize(fyne.NewSize(markSize, markSize))
	}
	r.t.Move(fyne.NewPos(x+r.markW(), 0))
	r.t.Resize(fyne.NewSize(tw, size.Height))
}
func (r *buttonRenderer) Refresh() {
	r.t.Text = r.b.text
	r.t.Color, r.bg.StrokeColor = pal.TextPrimary, pal.BorderStrong
	if r.b.danger {
		r.t.Color, r.bg.StrokeColor = pal.Danger, pal.Danger
	}
	switch {
	case r.b.pressed:
		r.wash.FillColor = pal.Press
	case r.b.hovered:
		r.wash.FillColor = pal.Hover
	default:
		r.wash.FillColor = color.Transparent
	}
	col := r.b.markCol
	if col == nil {
		col = pal.Danger
	}
	r.dot.FillColor, r.sq.FillColor = col, col
	r.dot.Hidden = r.b.mark != "dot"
	r.sq.Hidden = r.b.mark != "square"
	r.Layout(r.b.Size())
	for _, o := range r.Objects() {
		o.Refresh()
	}
}
func (r *buttonRenderer) Objects() []fyne.CanvasObject {
	return []fyne.CanvasObject{r.bg, r.wash, r.dot, r.sq, r.t}
}
func (r *buttonRenderer) Destroy() {}

// ---- ghost button ----------------------------------------------------------

// ghostButton is a quiet toolbar action: a 16 pt icon and a Footnote
// Medium label in TextSecondary (or the given colour), no fill until
// hovered. 28 pt high.
type ghostButton struct {
	widget.BaseWidget
	icon    string
	text    string
	col     color.NRGBA
	hovered bool
	pressed bool
	OnTap   func()
}

func newGhostButton(icon, text string, col color.NRGBA, tap func()) *ghostButton {
	g := &ghostButton{icon: icon, text: text, col: col, OnTap: tap}
	g.ExtendBaseWidget(g)
	return g
}

func (g *ghostButton) Tapped(*fyne.PointEvent) {
	if g.OnTap != nil {
		g.OnTap()
	}
}
func (g *ghostButton) Cursor() desktop.Cursor         { return desktop.PointerCursor }
func (g *ghostButton) MouseIn(*desktop.MouseEvent)    { g.hovered = true; g.Refresh() }
func (g *ghostButton) MouseMoved(*desktop.MouseEvent) {}
func (g *ghostButton) MouseOut()                      { g.hovered, g.pressed = false, false; g.Refresh() }
func (g *ghostButton) MouseDown(*desktop.MouseEvent)  { g.pressed = true; g.Refresh() }
func (g *ghostButton) MouseUp(*desktop.MouseEvent)    { g.pressed = false; g.Refresh() }

func (g *ghostButton) CreateRenderer() fyne.WidgetRenderer {
	bg := canvas.NewRectangle(color.Transparent)
	bg.CornerRadius = brand.RadiusSmall
	img := canvas.NewImageFromResource(iconRes(g.icon, g.col))
	img.FillMode = canvas.ImageFillContain
	r := &ghostRenderer{g: g, bg: bg, img: img, t: newText(g.text, styleLink, g.col)}
	r.Refresh()
	return r
}

type ghostRenderer struct {
	g   *ghostButton
	bg  *canvas.Rectangle
	img *canvas.Image
	t   *canvas.Text
}

const ghostH, ghostIcon = 28, 16

func (r *ghostRenderer) MinSize() fyne.Size {
	w := float32(brand.Space2 + ghostIcon + 6 + brand.Space2)
	if r.g.text != "" {
		w += measure(r.g.text, styleLink).Width
	} else {
		w = ghostH
	}
	return fyne.NewSize(w, ghostH)
}
func (r *ghostRenderer) Layout(size fyne.Size) {
	r.bg.Resize(size)
	x := float32(brand.Space2)
	if r.g.text == "" {
		x = (size.Width - ghostIcon) / 2
	}
	r.img.Move(fyne.NewPos(x, (size.Height-ghostIcon)/2))
	r.img.Resize(fyne.NewSize(ghostIcon, ghostIcon))
	r.t.Move(fyne.NewPos(x+ghostIcon+6, 0))
	r.t.Resize(fyne.NewSize(size.Width-x-ghostIcon-6, size.Height))
}
func (r *ghostRenderer) Refresh() {
	switch {
	case r.g.pressed:
		r.bg.FillColor = pal.Press
	case r.g.hovered:
		r.bg.FillColor = pal.Hover
	default:
		r.bg.FillColor = color.Transparent
	}
	r.t.Text = r.g.text
	r.t.Color = r.g.col
	r.Layout(r.g.Size())
	r.bg.Refresh()
	r.img.Refresh()
	r.t.Refresh()
}
func (r *ghostRenderer) Objects() []fyne.CanvasObject { return []fyne.CanvasObject{r.bg, r.img, r.t} }
func (r *ghostRenderer) Destroy()                     {}

// ---- progress bar ----------------------------------------------------------

// progressBar is a 6 pt rounded track with a brass fill (BRAND.md meter
// geometry).
type progressBar struct {
	widget.BaseWidget
	value float64
}

func newProgressBar() *progressBar {
	p := &progressBar{}
	p.ExtendBaseWidget(p)
	return p
}

func (p *progressBar) SetValue(v float64) {
	v = min(max(v, 0), 1)
	if p.value != v {
		p.value = v
		p.Refresh()
	}
}

func (p *progressBar) CreateRenderer() fyne.WidgetRenderer {
	tr := canvas.NewRectangle(pal.Track)
	tr.CornerRadius = brand.MeterHeight / 2
	f := canvas.NewRectangle(pal.Accent)
	f.CornerRadius = brand.MeterHeight / 2
	r := &progressRenderer{p: p, track: tr, fill: f}
	return r
}

type progressRenderer struct {
	p           *progressBar
	track, fill *canvas.Rectangle
}

func (r *progressRenderer) MinSize() fyne.Size { return fyne.NewSize(40, brand.MeterHeight) }
func (r *progressRenderer) Layout(size fyne.Size) {
	y := (size.Height - brand.MeterHeight) / 2
	r.track.Move(fyne.NewPos(0, y))
	r.track.Resize(fyne.NewSize(size.Width, brand.MeterHeight))
	w := float32(r.p.value) * size.Width
	if w > 0 && w < brand.MeterHeight {
		w = brand.MeterHeight
	}
	r.fill.Move(fyne.NewPos(0, y))
	r.fill.Resize(fyne.NewSize(w, brand.MeterHeight))
	r.fill.Hidden = w == 0
}
func (r *progressRenderer) Refresh() {
	r.Layout(r.p.Size())
	r.track.Refresh()
	r.fill.Refresh()
}
func (r *progressRenderer) Objects() []fyne.CanvasObject {
	return []fyne.CanvasObject{r.track, r.fill}
}
func (r *progressRenderer) Destroy() {}

// ---- speaker chip ----------------------------------------------------------

// chip is a speaker: a 24 pt pill on Overlay with a colour dot and the
// name; clicking it renames the speaker. selected draws a brass border.
type chip struct {
	widget.BaseWidget
	text     string
	col      color.NRGBA
	selected bool
	hovered  bool
	OnTap    func()
}

func newChip(text string, col color.NRGBA, tap func()) *chip {
	c := &chip{text: text, col: col, OnTap: tap}
	c.ExtendBaseWidget(c)
	return c
}

func (c *chip) Tapped(*fyne.PointEvent) {
	if c.OnTap != nil {
		c.OnTap()
	}
}
func (c *chip) Cursor() desktop.Cursor         { return desktop.PointerCursor }
func (c *chip) MouseIn(*desktop.MouseEvent)    { c.hovered = true; c.Refresh() }
func (c *chip) MouseMoved(*desktop.MouseEvent) {}
func (c *chip) MouseOut()                      { c.hovered = false; c.Refresh() }

func (c *chip) CreateRenderer() fyne.WidgetRenderer {
	bg := canvas.NewRectangle(pal.Overlay)
	bg.CornerRadius = chipH / 2
	bg.StrokeWidth = brand.BorderWidth
	r := &chipRenderer{c: c, bg: bg, dot: canvas.NewCircle(c.col), t: newText(c.text, styleLink, pal.TextPrimary)}
	r.Refresh()
	return r
}

type chipRenderer struct {
	c   *chip
	bg  *canvas.Rectangle
	dot *canvas.Circle
	t   *canvas.Text
}

const chipH, chipDot = 24, 8

func (r *chipRenderer) MinSize() fyne.Size {
	return fyne.NewSize(10+chipDot+6+measure(r.c.text, styleLink).Width+12, chipH)
}
func (r *chipRenderer) Layout(size fyne.Size) {
	r.bg.Resize(size)
	r.dot.Move(fyne.NewPos(10, (size.Height-chipDot)/2))
	r.dot.Resize(fyne.NewSize(chipDot, chipDot))
	r.t.Move(fyne.NewPos(10+chipDot+6, 0))
	r.t.Resize(fyne.NewSize(size.Width-10-chipDot-6, size.Height))
}
func (r *chipRenderer) Refresh() {
	r.t.Text = r.c.text
	r.dot.FillColor = r.c.col
	switch {
	case r.c.selected:
		r.bg.StrokeColor = pal.Accent
	case r.c.hovered:
		r.bg.StrokeColor = pal.TextMuted
	default:
		r.bg.StrokeColor = pal.BorderStrong
	}
	r.Layout(r.c.Size())
	r.bg.Refresh()
	r.dot.Refresh()
	r.t.Refresh()
}
func (r *chipRenderer) Objects() []fyne.CanvasObject { return []fyne.CanvasObject{r.bg, r.dot, r.t} }
func (r *chipRenderer) Destroy()                     {}

// ---- selectable row background -----------------------------------------------

// rowBG is the clickable background of a list row: transparent, a hover
// wash, or Overlay with a 3 pt brass bar on the left when selected.
type rowBG struct {
	widget.BaseWidget
	selected bool
	hovered  bool
	OnTap    func()
}

func newRowBG(tap func()) *rowBG {
	r := &rowBG{OnTap: tap}
	r.ExtendBaseWidget(r)
	return r
}

func (b *rowBG) SetSelected(on bool) {
	if b.selected != on {
		b.selected = on
		b.Refresh()
	}
}
func (b *rowBG) Tapped(*fyne.PointEvent) {
	if b.OnTap != nil {
		b.OnTap()
	}
}
func (b *rowBG) Cursor() desktop.Cursor         { return desktop.PointerCursor }
func (b *rowBG) MouseIn(*desktop.MouseEvent)    { b.hovered = true; b.Refresh() }
func (b *rowBG) MouseMoved(*desktop.MouseEvent) {}
func (b *rowBG) MouseOut()                      { b.hovered = false; b.Refresh() }

func (b *rowBG) CreateRenderer() fyne.WidgetRenderer {
	bg := canvas.NewRectangle(color.Transparent)
	bg.CornerRadius = brand.RadiusSmall
	bar := canvas.NewRectangle(pal.Accent)
	bar.CornerRadius = 1.5
	r := &rowRenderer{b: b, bg: bg, bar: bar}
	r.Refresh()
	return r
}

type rowRenderer struct {
	b       *rowBG
	bg, bar *canvas.Rectangle
}

func (r *rowRenderer) MinSize() fyne.Size { return fyne.NewSize(0, 0) }
func (r *rowRenderer) Layout(size fyne.Size) {
	r.bg.Resize(size)
	r.bar.Move(fyne.NewPos(0, brand.Space2))
	r.bar.Resize(fyne.NewSize(3, size.Height-2*brand.Space2))
}
func (r *rowRenderer) Refresh() {
	switch {
	case r.b.selected:
		r.bg.FillColor = pal.Overlay
	case r.b.hovered:
		r.bg.FillColor = pal.Hover
	default:
		r.bg.FillColor = color.Transparent
	}
	r.bar.Hidden = !r.b.selected
	r.Layout(r.b.Size())
	r.bg.Refresh()
	r.bar.Refresh()
}
func (r *rowRenderer) Objects() []fyne.CanvasObject { return []fyne.CanvasObject{r.bg, r.bar} }
func (r *rowRenderer) Destroy()                     {}

// ---- text field ------------------------------------------------------------

// editEntry is a one-line Fyne entry (themed: Overlay, BorderStrong,
// radius 6) that also reports Escape.
type editEntry struct {
	widget.Entry
	OnCancel func()
}

func newEditEntry() *editEntry {
	e := &editEntry{}
	e.ExtendBaseWidget(e)
	return e
}

func (e *editEntry) TypedKey(k *fyne.KeyEvent) {
	if k.Name == fyne.KeyEscape && e.OnCancel != nil {
		e.OnCancel()
		return
	}
	e.Entry.TypedKey(k)
}
