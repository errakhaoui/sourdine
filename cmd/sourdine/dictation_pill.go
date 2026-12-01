package main

// dictation_pill.go: the recording pill shown while dictating. pillModel
// is the animation (pure maths, unit tested); pillView draws it with Fyne
// canvas objects. The native window around it is in dictation_ui.go.
//
//	listening     12 brass bars, symmetric, follow the live mic level, the
//	              voice ripples outwards from the centre; a soft glow pulses
//	transcribing  the bars collapse into dots, a brass shimmer sweeps them
//	success       a check draws in, then the pill fades out
//	error         red dots, a short shake, fade out
//
// With "Reduce motion" on: no ripple, no sweep, no shake, no morph, only
// level-following bars and cross-fades.

import (
	"image/color"
	"math"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/canvas"
	"fyne.io/fyne/v2/container"
)

// pillSize is the window size in points; pillRadius makes it a capsule.
var pillSize = fyne.NewSize(148, 44)

const (
	pillRadius = 22
	pillTitle  = "Sourdine Dictation"

	pillBars   = 12
	pillBarW   = 4.0
	pillBarGap = 4.0
	pillMaxH   = 24.0
	pillDotH   = 4.0 // bars at rest and in the transcribing state
)

type pillMode int

const (
	pillHidden pillMode = iota
	pillListening
	pillTranscribing
	pillSuccess
	pillError
	pillFading // fading out after cancel / nothing heard
)

// Timings, in seconds.
const (
	pillFadeIn      = 0.14
	pillFadeOut     = 0.25
	pillMorph       = 0.28 // bars -> dots
	pillCheckDraw   = 0.20
	pillSuccessHold = 0.30 // check stays this long before fading out
	pillErrorHold   = 0.34 // shake duration
	pillShimmerLoop = 1.25
)

// pillModel is the animation state. step(dt, level) advances it.
type pillModel struct {
	mode   pillMode
	reduce bool // macOS "Reduce motion"

	t      float64 // seconds since the mode started
	clock  float64 // seconds since the pill appeared (pulse phase)
	alpha  float64 // whole pill opacity 0..1
	morph  float64 // 0 bars .. 1 dots
	check  float64 // 0..1 check mark drawn
	cross  float64 // 0..1 error mark drawn
	shakeX float64 // horizontal offset in points
	red    float64 // 0..1 how far the colours moved to the error colour

	hist [8]float64 // recent levels, newest first (ripple delay)
	bars [pillBars]float64
	glow float64 // 0..1
}

func (m *pillModel) setMode(mode pillMode) {
	if m.mode == mode {
		return
	}
	prev := m.mode
	m.mode = mode
	m.t = 0
	switch mode {
	case pillListening:
		*m = pillModel{mode: mode, reduce: m.reduce}
	case pillError:
		if prev == pillListening {
			m.morph = 0
		}
	}
}

// done reports that the pill can be hidden.
func (m *pillModel) done() bool { return m.mode == pillHidden }

func ease(x float64) float64 { // easeOutCubic
	x = math.Min(1, math.Max(0, x))
	return 1 - math.Pow(1-x, 3)
}

func smooth(cur, target, rate, dt float64) float64 {
	return cur + (target-cur)*(1-math.Exp(-rate*dt))
}

// step advances the animation by dt seconds; level is the live mic level 0..1.
func (m *pillModel) step(dt, level float64) {
	m.t += dt
	m.clock += dt
	switch m.mode {
	case pillHidden:
		m.alpha = 0
		return
	case pillListening:
		m.alpha = math.Min(1, m.t/pillFadeIn)
		m.morph = smooth(m.morph, 0, 14, dt)
	case pillTranscribing:
		m.alpha = 1
		if m.reduce {
			m.morph = 1
		} else {
			m.morph = math.Min(1, m.morph+dt/pillMorph)
		}
	case pillSuccess:
		m.morph = 1
		m.check = ease(m.t / pillCheckDraw)
		if m.reduce {
			m.check = 1
		}
		m.alpha = fadeAfter(m.t, pillCheckDraw+pillSuccessHold)
	case pillError:
		m.morph = 1
		m.red = math.Min(1, m.t/0.12)
		m.cross = ease((m.t - 0.04) / 0.16)
		m.shakeX = 0
		if !m.reduce && m.t < pillErrorHold {
			m.shakeX = 7 * math.Exp(-m.t*7) * math.Sin(m.t*2*math.Pi*9)
		}
		m.alpha = fadeAfter(m.t, math.Max(pillErrorHold, 0.5))
	case pillFading:
		m.alpha = 1 - ease(m.t/pillFadeOut)
	}
	if m.mode != pillHidden && m.alpha <= 0 && m.t > 0 && m.mode != pillListening {
		m.mode = pillHidden
		return
	}

	// Level history for the outward ripple.
	copy(m.hist[1:], m.hist[:len(m.hist)-1])
	m.hist[0] = level
	if m.mode != pillListening {
		level = 0
	}
	m.stepBars(dt)

	// Glow: slow pulse, a bit stronger with the voice.
	target := 0.45 + 0.25*math.Sin(2*math.Pi*m.clock/1.8)
	if m.mode == pillListening {
		target += 0.3 * level
	} else {
		target *= 0.6
	}
	if m.reduce {
		target = 0.5
	}
	m.glow = smooth(m.glow, target, 6, dt)
}

func fadeAfter(t, hold float64) float64 {
	if t < hold {
		return 1
	}
	return 1 - ease((t-hold)/pillFadeOut)
}

// stepBars moves each bar towards its target height (0..1 of pillMaxH).
func (m *pillModel) stepBars(dt float64) {
	for i := range m.bars {
		d := int(math.Abs(float64(i)-float64(pillBars-1)/2) - 0.5) // distance from the centre: 0..5
		target := 0.0
		if m.mode == pillListening {
			l := m.hist[0]
			if !m.reduce {
				l = m.hist[min(d, len(m.hist)-1)] // ripples outwards
			}
			env := 0.36 + 0.64*math.Cos(float64(d)/5.5*math.Pi/2) // taller in the middle
			// Compress: speech sits around 0.3..0.8, make it fill the pill.
			v := math.Pow(math.Min(1, l*1.25), 0.8) * env
			if !m.reduce && l > 0.04 {
				v *= 1 + 0.10*math.Sin(m.clock*9+float64(d)*1.7)
			}
			target = v
		}
		rate := 10.0
		if target > m.bars[i] {
			rate = 26 // fast attack, slower release: smooth but alive
		}
		m.bars[i] = smooth(m.bars[i], target, rate, dt)
	}
}

// barHeight is the drawn height in points (bars morph to dots).
func (m *pillModel) barHeight(i int) float64 {
	h := pillDotH + (pillMaxH-pillDotH)*math.Min(1, m.bars[i])
	return h + (pillDotH-h)*m.morph
}

// shimmer is the brightness 0..1 of bar i while transcribing: a soft
// highlight sweeping from left to right.
func (m *pillModel) shimmer(i int) float64 {
	if m.mode != pillTranscribing || m.reduce {
		return 0
	}
	pos := math.Mod(m.t/pillShimmerLoop, 1)*1.6 - 0.3 // -0.3 .. 1.3 across the row
	x := float64(i) / float64(pillBars-1)
	d := (x - pos) / 0.16
	return math.Exp(-d * d)
}

// ---- view -------------------------------------------------------------------

type pillView struct {
	content *fyne.Container
	bg      *canvas.Rectangle
	glow    *canvas.RadialGradient
	bars    [pillBars]*canvas.Rectangle
	lines   [2]*canvas.Line // check / cross strokes
	caps    [3]*canvas.Circle
	m       pillModel
}

func newPillView() *pillView {
	v := &pillView{}
	v.bg = canvas.NewRectangle(pal.Base)
	v.bg.CornerRadius = pillRadius
	v.bg.StrokeWidth = 1
	v.glow = canvas.NewRadialGradient(color.Transparent, color.Transparent)
	objs := []fyne.CanvasObject{v.bg, v.glow}
	for i := range v.bars {
		r := canvas.NewRectangle(pal.Accent)
		r.CornerRadius = pillBarW / 2
		v.bars[i] = r
		objs = append(objs, r)
	}
	for i := range v.lines {
		l := canvas.NewLine(color.Transparent)
		l.StrokeWidth = 2.6
		v.lines[i] = l
		objs = append(objs, l)
	}
	for i := range v.caps {
		c := canvas.NewCircle(color.Transparent)
		v.caps[i] = c
		objs = append(objs, c)
	}
	v.content = container.NewWithoutLayout(objs...)
	v.content.Resize(pillSize)
	v.draw()
	return v
}

func alphaOf(c color.NRGBA, a float64) color.NRGBA {
	c.A = uint8(math.Round(float64(c.A) * math.Min(1, math.Max(0, a))))
	return c
}

func mix(a, b color.NRGBA, t float64) color.NRGBA {
	t = math.Min(1, math.Max(0, t))
	f := func(x, y uint8) uint8 { return uint8(math.Round(float64(x) + (float64(y)-float64(x))*t)) }
	return color.NRGBA{f(a.R, b.R), f(a.G, b.G), f(a.B, b.B), f(a.A, b.A)}
}

// draw applies the model to the canvas objects.
func (v *pillView) draw() {
	m := &v.m
	w, h := float64(pillSize.Width), float64(pillSize.Height)
	dx := float32(m.shakeX)

	// Colours: brass, moving to the danger red in the error state.
	accent := mix(pal.Accent, pal.Danger, m.red)

	// Background + pulsing glow ring.
	v.bg.Move(fyne.NewPos(0, 0))
	v.bg.Resize(pillSize)
	v.bg.StrokeColor = alphaOf(accent, 0.22+0.38*m.glow)
	v.glow.StartColor = alphaOf(accent, 0.05+0.17*m.glow)
	v.glow.EndColor = color.NRGBA{}
	v.glow.Move(fyne.NewPos(float32(w*0.12), float32(-h*0.55)))
	v.glow.Resize(fyne.NewSize(float32(w*0.76), float32(h*2.1)))

	// Bars / dots.
	total := pillBars*pillBarW + (pillBars-1)*pillBarGap
	x0 := (w - total) / 2
	barsA := 1.0
	if m.mode == pillSuccess || m.mode == pillError {
		barsA = 1 - ease(m.t/0.12)
		if m.mode == pillError {
			barsA = 1 - m.cross
		}
	}
	for i, r := range v.bars {
		bh := m.barHeight(i)
		r.Move(fyne.NewPos(float32(x0+float64(i)*(pillBarW+pillBarGap))+dx, float32((h-bh)/2)))
		r.Resize(fyne.NewSize(pillBarW, float32(bh)))
		hot := math.Min(1, m.bars[i]*1.1) // louder = brighter brass
		col := mix(pal.AccentPressed, pal.AccentHover, hot)
		col = mix(col, pal.Accent, 0.35)
		sh := m.shimmer(i)
		if m.mode == pillTranscribing {
			dim := mix(pal.Accent, pal.Base, 0.62)
			col = mix(dim, pal.AccentHover, sh)
		}
		col = mix(col, pal.Danger, m.red)
		r.FillColor = alphaOf(col, barsA)
		r.CornerRadius = float32(math.Min(pillBarW/2, bh/2))
	}

	// Check mark / cross, centred.
	for _, l := range v.lines {
		l.StrokeColor = color.Transparent
	}
	for _, c := range v.caps {
		c.FillColor = color.Transparent
	}
	switch {
	case m.mode == pillSuccess && m.check > 0:
		v.drawPath(m.check, pal.Success, dx,
			[]pt{{-8, 0.5}, {-2.5, 6}, {8.5, -6}})
	case m.mode == pillError && m.cross > 0:
		v.drawCross(m.cross, pal.Danger, dx)
	}
}

type pt struct{ x, y float64 }

// drawPath strokes the polyline p (offsets from the pill centre) up to
// fraction f of its length, with round ends.
func (v *pillView) drawPath(f float64, c color.NRGBA, dx float32, p []pt) {
	cx, cy := float64(pillSize.Width)/2+float64(dx), float64(pillSize.Height)/2
	seg := func(a, b pt) float64 { return math.Hypot(b.x-a.x, b.y-a.y) }
	l0, l1 := seg(p[0], p[1]), seg(p[1], p[2])
	want := f * (l0 + l1)
	end := p[1]
	if want <= l0 {
		k := want / l0
		end = pt{p[0].x + (p[1].x-p[0].x)*k, p[0].y + (p[1].y-p[0].y)*k}
		v.setLine(0, p[0], end, c, cx, cy)
		v.setLine(1, end, end, color.NRGBA{}, cx, cy)
	} else {
		k := (want - l0) / l1
		end = pt{p[1].x + (p[2].x-p[1].x)*k, p[1].y + (p[2].y-p[1].y)*k}
		v.setLine(0, p[0], p[1], c, cx, cy)
		v.setLine(1, p[1], end, c, cx, cy)
	}
	v.setCap(0, p[0], c, cx, cy)
	v.setCap(1, p[1], c, cx, cy)
	v.setCap(2, end, c, cx, cy)
}

func (v *pillView) drawCross(f float64, c color.NRGBA, dx float32) {
	cx, cy := float64(pillSize.Width)/2+float64(dx), float64(pillSize.Height)/2
	r := 6.0 * f
	v.setLine(0, pt{-r, -r}, pt{r, r}, c, cx, cy)
	v.setLine(1, pt{-r, r}, pt{r, -r}, c, cx, cy)
	v.setCap(0, pt{-r, -r}, c, cx, cy)
	v.setCap(1, pt{r, r}, c, cx, cy)
	v.setCap(2, pt{-r, r}, c, cx, cy)
}

func (v *pillView) setLine(i int, a, b pt, c color.NRGBA, cx, cy float64) {
	l := v.lines[i]
	l.Position1 = fyne.NewPos(float32(cx+a.x), float32(cy+a.y))
	l.Position2 = fyne.NewPos(float32(cx+b.x), float32(cy+b.y))
	l.StrokeColor = c
}

func (v *pillView) setCap(i int, p pt, c color.NRGBA, cx, cy float64) {
	r := float32(v.lines[0].StrokeWidth / 2)
	o := v.caps[i]
	o.FillColor = c
	o.Move(fyne.NewPos(float32(cx+p.x)-r, float32(cy+p.y)-r))
	o.Resize(fyne.NewSize(2*r, 2*r))
}

// refresh redraws the content (call after step, on the Fyne goroutine).
func (v *pillView) refresh() {
	v.draw()
	v.content.Refresh()
}
