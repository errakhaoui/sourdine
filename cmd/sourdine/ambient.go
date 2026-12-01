package main

// The halo: the background of the app window and the dock bar. Only soft
// radial light, no lines or particles. Nearly plain at silence (a barely
// visible breathing glow), it blooms smoothly with the voice (attack
// 80 ms, release 600 ms), see haloEnvelope. SOURDINE_BG=plain switches it
// off (plain Base background; tests and screenshots).
//
// The simulation (ambientModel) is pure Go and testable. The colour field
// is a tiny raster (1/8 of the pixels) that the GPU scales up. Frames run
// at 30 fps only while SetLevel is called (the settings window feeds it
// only when shown, the dock only when shown) and stop by themselves 400 ms
// later. "Reduce motion" keeps a still picture.

import (
	"image"
	"image/color"
	"math"
	"os"
	"testing"
	"time"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/canvas"
	"fyne.io/fyne/v2/widget"

	"sourdine/internal/app"
)

const (
	ambientFPS      = 30
	ambientIdleStop = 400 * time.Millisecond
)

// ambientOn reports whether the halo is drawn (always, unless
// SOURDINE_BG=plain).
func ambientOn() bool { return os.Getenv("SOURDINE_BG") != "plain" }

// cardFill is the card colour: a little translucent over the halo, so
// that it glows through like frosted glass.
func cardFill() color.Color {
	if !ambientOn() {
		return pal.Raised
	}
	c := pal.Raised
	c.A = 0xD0
	return c
}

// ambientLevel is the voice level 0..1 that drives the background.
func ambientLevel(s app.Status) float64 {
	// Speech on a laptop mic sits around -45..-20 dBFS (RMS of one 10 ms
	// frame): map that range to 0..1 so normal speech already lights the
	// halo. VAD only trims (between syllables it often drops to 0).
	const lo, hi = -55.0, -22.0
	out := min(max((float64(s.OutputDBFS)-lo)/(hi-lo), 0), 1)
	return out * (0.6 + 0.4*min(max(float64(s.VAD), 0), 1))
}

// ---- halo envelope -----------------------------------------------------------

// Halo envelope parameters: the voice level 0..1 (already smoothed with
// attack/release below) becomes a glow size and brightness.
const (
	haloAttack  = 0.035 // s, level rises
	haloRelease = 0.30  // s, level falls
	haloBase    = 0.035 // brightness at silence (barely there)
	haloGain    = 0.24  // extra brightness at full voice
	haloGrow    = 0.42  // extra radius (in window heights) at full voice
	haloSmall   = 0.26  // radius at silence
	haloCurve   = 0.50  // exaggeration: <1 lifts quiet speech
)

// haloEnvelope maps the smoothed voice level to the glow's radius and
// brightness (strength of the brass wash). Monotonic, exaggerated.
func haloEnvelope(l float64) (radius, bright float64) {
	e := math.Pow(min(max(l, 0), 1), haloCurve)
	return haloSmall + haloGrow*e, haloBase + haloGain*e*e*(3-2*e)
}

// ---- pure model ----------------------------------------------------------------

type ambientModel struct {
	dock   bool // the thin dock bar (different framing)
	t      float64
	aspect float64 // width / height
	level  float64 // smoothed voice 0..1
	target float64
	lag    [2]float64 // delayed levels: the side blooms trail the main one
}

func newAmbientModel(dock bool) *ambientModel {
	return &ambientModel{dock: dock, aspect: 1.5}
}

func (m *ambientModel) setLevel(l float64) { m.target = min(max(l, 0), 1) }

// smooth moves the level with VU ballistics.
func (m *ambientModel) smooth(dt float64) {
	follow := func(cur, target, up, down float64) float64 {
		tau := down
		if target > cur {
			tau = up
		}
		return target + (cur-target)*math.Exp(-dt/tau)
	}
	m.level = follow(m.level, m.target, haloAttack, haloRelease)
	for k := range m.lag {
		m.lag[k] = follow(m.lag[k], m.target, haloAttack+0.04*float64(k), haloRelease+0.12*float64(k))
	}
}

func (m *ambientModel) step(dt float64) {
	if dt <= 0 {
		return
	}
	dt = min(dt, 0.1)
	m.t += dt
	m.smooth(dt)
}

// field is the soft background colour at (u, v) in 0..1 (no alpha).
func (m *ambientModel) field(u, v float64, base, raised color.NRGBA) (r, g, b float64) {
	top := mixf(base, raised, 0.55*(1-v))
	r, g, b = top[0], top[1], top[2]
	add := func(c color.NRGBA, cx, cy, rx, ry, k float64) { // ellipse, radii in 0..1 units
		dx, dy := (u-cx)/rx, (v-cy)/ry
		q := dx*dx + dy*dy
		f := k / ((1 + q) * (1 + q))
		r += float64(c.R) * f
		g += float64(c.G) * f
		b += float64(c.B) * f
	}
	m.haloField(add)
	return min(r, 255), min(g, 255), min(b, 255)
}

// haloField places the glows. Window: low, centred behind the cards.
// Dock: a wide horizontal glow behind the bar content. Breathing is a
// +-12 % slow swell (period ~9 s), frozen when t does not advance.
func (m *ambientModel) haloField(add func(c color.NRGBA, cx, cy, rx, ry, k float64)) {
	breath := 1 + 0.12*math.Sin(m.t*0.7)
	r0, b0 := haloEnvelope(m.level)
	r1, b1 := haloEnvelope(m.lag[0])
	r2, b2 := haloEnvelope(m.lag[1])
	if m.dock {
		// wide and flat: radii as fractions of the bar's width / height.
		add(pal.Accent, 0.5, 0.5, 0.10+0.45*(r0-haloSmall), 0.7, 1.5*b0*breath)
		add(pal.AccentHover, 0.36, 0.55, 0.06+0.4*(r1-haloSmall), 0.65, 0.8*b1)
		add(ambientCool, 0.66, 0.45, 0.07+0.45*(r2-haloSmall), 0.65, 0.4*b2)
		return
	}
	a := max(m.aspect, 0.5)
	ell := func(r float64) (float64, float64) { return 1.5 * r / a, r }
	rx, ry := ell(r0)
	add(pal.Accent, 0.5, 1.0, rx, ry, b0*breath)
	rx, ry = ell(0.75 * r1)
	add(pal.AccentHover, 0.28, 1.05, rx, ry, 0.55*b1)
	rx, ry = ell(0.8 * r2)
	add(ambientCool, 0.74, 0.98, rx, ry, 0.2*b2)
	rx, ry = ell(1.1 * r1)
	add(ambientInk, 0.5, 1.0, rx, ry, 0.5*b1)
}

func mixf(a, b color.NRGBA, t float64) [3]float64 {
	return [3]float64{
		float64(a.R) + (float64(b.R)-float64(a.R))*t,
		float64(a.G) + (float64(b.G)-float64(a.G))*t,
		float64(a.B) + (float64(b.B)-float64(a.B))*t,
	}
}

func smoothstep(e0, e1, x float64) float64 {
	t := min(max((x-e0)/(e1-e0), 0), 1)
	return t * t * (3 - 2*t)
}

// ---- widget --------------------------------------------------------------------

var (
	ambientInk  = color.NRGBA{0x2E, 0x3A, 0x55, 0xFF}
	ambientCool = color.NRGBA{0x9A, 0xA8, 0xC0, 0xFF}
)

// ambient is the animated background. Feed it with SetLevel.
type ambient struct {
	widget.BaseWidget
	m      *ambientModel
	raster *canvas.Raster
	img    *image.RGBA

	live      bool
	reduce    bool
	reduceAt  time.Time
	running   bool
	stop      chan struct{}
	lastFeed  time.Time
	lastFrame time.Time
	drawnLvl  float64
}

func newAmbient(dock bool) *ambient {
	a := &ambient{m: newAmbientModel(dock), live: !testing.Testing()}
	a.ExtendBaseWidget(a)
	return a
}

// SetLevel feeds the voice level (Fyne goroutine) and keeps it animating.
func (a *ambient) SetLevel(l float64) {
	now := time.Now()
	a.m.setLevel(l)
	prev := a.lastFeed
	a.lastFeed = now
	if !a.live {
		return
	}
	if now.Sub(a.reduceAt) > 2*time.Second {
		a.reduceAt = now
		a.reduce = reduceMotion()
	}
	if a.reduce {
		a.stopTicker()
		dt := 1.0 / 15
		if !prev.IsZero() {
			dt = min(now.Sub(prev).Seconds(), 0.2)
		}
		a.m.smooth(dt)
		if math.Abs(a.m.level-a.drawnLvl) > 0.02 {
			a.drawnLvl = a.m.level
			a.Refresh()
		}
		return
	}
	if !a.running {
		a.startTicker()
	}
}

func (a *ambient) startTicker() {
	a.running = true
	a.lastFrame = time.Now()
	stop := make(chan struct{})
	a.stop = stop
	go func() {
		t := time.NewTicker(time.Second / ambientFPS)
		defer t.Stop()
		for {
			select {
			case <-stop:
				return
			case <-t.C:
				fyne.Do(a.frame)
			}
		}
	}()
}

func (a *ambient) stopTicker() {
	if a.running {
		a.running = false
		close(a.stop)
	}
}

func (a *ambient) frame() {
	if !a.running {
		return
	}
	now := time.Now()
	if now.Sub(a.lastFeed) > ambientIdleStop {
		a.stopTicker()
		return
	}
	a.m.step(now.Sub(a.lastFrame).Seconds())
	a.lastFrame = now
	a.Refresh()
}

// Advance steps the animation by hand (tests and screenshots).
func (a *ambient) Advance(dt float64) {
	for ; dt > 0; dt -= 1.0 / ambientFPS {
		a.m.step(min(dt, 1.0/ambientFPS))
	}
	a.Refresh()
}

func (a *ambient) CreateRenderer() fyne.WidgetRenderer {
	a.raster = canvas.NewRaster(a.draw)
	return &ambientRenderer{a: a, objs: []fyne.CanvasObject{a.raster}}
}

type ambientRenderer struct {
	a    *ambient
	objs []fyne.CanvasObject
}

func (r *ambientRenderer) Objects() []fyne.CanvasObject { return r.objs }
func (r *ambientRenderer) Destroy()                     { r.a.stopTicker() }
func (r *ambientRenderer) MinSize() fyne.Size           { return fyne.NewSize(0, 0) }

func (r *ambientRenderer) Refresh() {
	r.Layout(r.a.Size())
	r.a.raster.Refresh()
}

func (r *ambientRenderer) Layout(size fyne.Size) {
	if size.Width <= 0 || size.Height <= 0 {
		return
	}
	r.a.m.aspect = float64(size.Width / size.Height)
	r.a.raster.Resize(size)
}

// draw renders the colour field at 1/8 of the pixels; the GPU scales it
// up smoothly (smoother, banding-free dark gradients).
func (a *ambient) draw(w, h int) image.Image {
	const div = 8
	fw, fh := max(w/div, 8), max(h/div, 6)
	if a.img == nil || a.img.Rect.Dx() != fw || a.img.Rect.Dy() != fh {
		a.img = image.NewRGBA(image.Rect(0, 0, fw, fh))
	}
	for y := 0; y < fh; y++ {
		v := (float64(y) + 0.5) / float64(fh)
		for x := 0; x < fw; x++ {
			u := (float64(x) + 0.5) / float64(fw)
			r, g, b := a.m.field(u, v, pal.Base, pal.Raised)
			o := a.img.PixOffset(x, y)
			a.img.Pix[o+0] = uint8(r + 0.5)
			a.img.Pix[o+1] = uint8(g + 0.5)
			a.img.Pix[o+2] = uint8(b + 0.5)
			a.img.Pix[o+3] = 0xFF
		}
	}
	return a.img
}
