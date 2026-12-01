package main

import (
	"image"
	"image/color"
	"image/draw"
	"math"
	"strconv"
	"strings"

	"golang.org/x/image/font"
	"golang.org/x/image/font/opentype"
	"golang.org/x/image/math/fixed"

	"sourdine/internal/app/icon"
	"sourdine/internal/brand"
)

// canvas wraps an image with a few drawing helpers for the brand board.
type canvas struct {
	img   *image.NRGBA
	fonts map[string]*opentype.Font
	faces map[string]font.Face
}

func newCanvas(w, h int, bg color.NRGBA) *canvas {
	c := &canvas{img: image.NewNRGBA(image.Rect(0, 0, w, h)), fonts: map[string]*opentype.Font{}, faces: map[string]font.Face{}}
	draw.Draw(c.img, c.img.Bounds(), image.NewUniform(bg), image.Point{}, draw.Src)
	reg, med, semi := brand.FontBytes()
	for name, b := range map[string][]byte{"regular": reg, "medium": med, "semibold": semi} {
		f, err := opentype.Parse(b)
		if err != nil {
			panic(err)
		}
		c.fonts[name] = f
	}
	return c
}

func (c *canvas) face(weight string, size float64) font.Face {
	key := weight + "/" + strconv.FormatFloat(size, 'f', 2, 64)
	if f, ok := c.faces[key]; ok {
		return f
	}
	f, err := opentype.NewFace(c.fonts[weight], &opentype.FaceOptions{Size: size, DPI: 72, Hinting: font.HintingNone})
	if err != nil {
		panic(err)
	}
	c.faces[key] = f
	return f
}

// text draws s with its baseline at (x,y) and returns the advance.
// tracking is in em (e.g. -0.02).
func (c *canvas) text(x, y float64, weight string, size float64, col color.NRGBA, s string, tracking float64) float64 {
	f := c.face(weight, size)
	d := font.Drawer{Dst: c.img, Src: image.NewUniform(col), Face: f}
	pen := x
	prev := rune(-1)
	for _, r := range s {
		if prev >= 0 {
			pen += float64(f.Kern(prev, r)) / 64
		}
		d.Dot = fixed.Point26_6{X: fixed.Int26_6(pen * 64), Y: fixed.Int26_6(y * 64)}
		d.DrawString(string(r))
		adv, _ := f.GlyphAdvance(r)
		pen += float64(adv)/64 + tracking*size
		prev = r
	}
	return pen - x
}

func (c *canvas) measure(weight string, size float64, s string, tracking float64) float64 {
	f := c.face(weight, size)
	w := 0.0
	for _, r := range s {
		adv, _ := f.GlyphAdvance(r)
		w += float64(adv)/64 + tracking*size
	}
	return w
}

// rect fills a rounded rectangle (anti-aliased), optionally with a 1px
// border, and a horizontal gradient when to != nil.
func (c *canvas) rect(x, y, w, h, r float64, fill color.NRGBA, to *color.NRGBA, border *color.NRGBA) {
	x0, y0 := int(math.Floor(x)), int(math.Floor(y))
	x1, y1 := int(math.Ceil(x+w)), int(math.Ceil(y+h))
	for py := y0; py < y1; py++ {
		for px := x0; px < x1; px++ {
			fx, fy := float64(px)+0.5, float64(py)+0.5
			d := sdRoundRect(fx, fy, x+w/2, y+h/2, w/2, h/2, r)
			cov := math.Max(0, math.Min(1, 0.5-d))
			if cov == 0 {
				continue
			}
			col := fill
			if to != nil {
				col = lerp(fill, *to, (fx-x)/w)
			}
			if border != nil && d > -1.5 {
				bc := math.Max(0, math.Min(1, d+1.5))
				col = lerp(col, *border, bc*float64(border.A)/255)
			}
			blend(c.img, px, py, col, cov*float64(col.A)/255)
		}
	}
}

func (c *canvas) circle(cx, cy, r float64, col color.NRGBA) {
	c.rect(cx-r, cy-r, 2*r, 2*r, r, col, nil, nil)
}

func (c *canvas) paste(img image.Image, x, y int) {
	draw.Draw(c.img, img.Bounds().Add(image.Pt(x, y)), img, img.Bounds().Min, draw.Over)
}

func sdRoundRect(x, y, cx, cy, hw, hh, r float64) float64 {
	qx := math.Abs(x-cx) - (hw - r)
	qy := math.Abs(y-cy) - (hh - r)
	return math.Hypot(math.Max(qx, 0), math.Max(qy, 0)) + math.Min(math.Max(qx, qy), 0) - r
}

func lerp(a, b color.NRGBA, t float64) color.NRGBA {
	t = math.Max(0, math.Min(1, t))
	l := func(x, y uint8) uint8 { return uint8(float64(x) + (float64(y)-float64(x))*t + 0.5) }
	return color.NRGBA{l(a.R, b.R), l(a.G, b.G), l(a.B, b.B), l(a.A, b.A)}
}

func blend(img *image.NRGBA, x, y int, c color.NRGBA, a float64) {
	if !(image.Point{x, y}.In(img.Bounds())) {
		return
	}
	i := img.PixOffset(x, y)
	p := img.Pix[i : i+4]
	for k, v := range []uint8{c.R, c.G, c.B} {
		p[k] = uint8(float64(p[k])*(1-a) + float64(v)*a + 0.5)
	}
	p[3] = 255
}

// board renders the one-page brand board.
func board() image.Image {
	d := brand.Dark
	const W, H = 1600, 1040
	c := newCanvas(W, H, d.Base)
	const L = 64.0

	caption := func(x, y float64, s string) {
		c.text(x, y, "medium", 12, d.TextMuted, strings.ToUpper(s), 0.08)
	}

	// --- Hero: icon + wordmark + taglines.
	c.paste(icon.App(288), int(L)-20, 40)
	c.text(L+300, 196, "semibold", 112, d.TextPrimary, "sourdine", -0.035)
	c.text(L+306, 252, "regular", 26, d.TextSecondary, brand.TaglineEN, -0.01)
	c.text(L+306, 290, "regular", 20, d.TextMuted, brand.TaglineFR, -0.005)

	// --- Component sample (right): the main settings card.
	cx, cy, cw := 1080.0, 56.0, 456.0
	c.rect(cx, cy, cw, 268, float64(brand.RadiusMedium)*1.5, d.Raised, nil, &d.BorderSubtle)
	ix, iy := cx+24, cy+28
	c.paste(icon.App(40), int(ix)-3, int(iy)-4)
	c.text(ix+48, iy+25, "semibold", 20, d.TextPrimary, "Sourdine", -0.02)
	pw := c.measure("semibold", 12, "ACTIVE", 0.06) + 34
	c.rect(cx+cw-24-pw, iy+6, pw, 24, 12, d.SuccessSubtle, nil, nil)
	c.circle(cx+cw-24-pw+13, iy+18, 3.5, d.Success)
	c.text(cx+cw-24-pw+23, iy+22.5, "semibold", 12, d.Success, "ACTIVE", 0.06)
	// separator
	c.rect(cx+24, cy+84, cw-48, 1, 0, d.BorderSubtle, nil, nil)
	c.text(ix, cy+120, "semibold", 15, d.TextPrimary, "Noise cancellation", -0.01)
	c.text(ix, cy+142, "regular", 12, d.TextSecondary, "Your voice only. Fans, keys and street are removed.", 0)
	// toggle (on)
	tx, ty := cx+cw-24-40*1.25, cy+108.0
	c.rect(tx, ty, 50, 30, 15, d.Accent, nil, nil)
	c.circle(tx+50-15, ty+15, 11, color.NRGBA{0xFF, 0xFF, 0xFF, 0xFF})
	// select
	caption(ix, cy+184, "Microphone")
	c.rect(ix, cy+194, cw-48, 34, float64(brand.RadiusSmall), d.Overlay, nil, &d.BorderStrong)
	c.text(ix+12, cy+216, "regular", 13, d.TextPrimary, "MacBook Pro Microphone", 0)
	c.text(cx+cw-24-22, cy+216, "medium", 12, d.TextMuted, "⌄", 0)
	// meter
	c.rect(ix, cy+244, cw-48, 6, 3, d.Track, nil, nil)
	mid := d.MeterMid
	c.rect(ix, cy+244, (cw-48)*0.62, 6, 3, d.MeterLow, &mid, nil)

	// --- Palette.
	py := 380.0
	caption(L, py, "Colour · dark (default)")
	sw := []struct {
		name string
		c    color.NRGBA
	}{
		{"Base", d.Base}, {"Raised", d.Raised}, {"Overlay", d.Overlay}, {"Border", d.BorderStrong},
		{"Text", d.TextPrimary}, {"Secondary", d.TextSecondary}, {"Muted", d.TextMuted},
		{"Brass", d.Accent}, {"Brass hover", d.AccentHover}, {"Success", d.Success}, {"Warning", d.Warning}, {"Danger", d.Danger},
	}
	x := L
	for _, s := range sw {
		edge := d.BorderSubtle
		c.rect(x, py+16, 104, 72, 10, s.c, nil, &edge)
		c.text(x, py+110, "medium", 13, d.TextPrimary, s.name, 0)
		c.text(x, py+128, "regular", 12, d.TextMuted, hex(s.c), 0.02)
		x += 122
	}
	// Meter gradient + light palette strip.
	caption(L, py+170, "Meter")
	lo, hi := d.MeterMid, d.MeterHigh
	c.rect(L, py+184, 410, 10, 5, d.MeterLow, &lo, nil)
	c.rect(L+400, py+184, 110, 10, 0, d.MeterMid, &hi, nil)
	c.circle(L+510, py+189, 5, d.MeterHigh)
	caption(L+600, py+170, "Light variant")
	lx := L + 600
	lp := brand.Light
	for _, col := range []color.NRGBA{lp.Base, lp.Raised, lp.BorderStrong, lp.TextPrimary, lp.TextSecondary, lp.Accent, lp.Success, lp.Warning, lp.Danger} {
		edge := d.BorderSubtle
		c.rect(lx, py+180, 52, 20, 5, col, nil, &edge)
		lx += 62
	}

	// --- Typography.
	ty0 := 640.0
	caption(L, ty0, "Type · Inter (SIL OFL 1.1)")
	c.text(L, ty0+56, "semibold", 44, d.TextPrimary, "Only your voice.", -0.03)
	c.text(L, ty0+100, "semibold", 20, d.TextPrimary, "Headline 20 · SemiBold", -0.015)
	c.text(L, ty0+132, "semibold", 15, d.TextPrimary, "Title 15 · SemiBold", -0.01)
	c.text(L, ty0+160, "regular", 13, d.TextPrimary, "Body 13 · Regular — Le bruit reste dehors, votre voix passe.", 0)
	c.text(L, ty0+184, "regular", 12, d.TextSecondary, "Footnote 12 · Regular — 31 ms added latency", 0)
	c.text(L, ty0+208, "medium", 11, d.TextMuted, "CAPTION 11 · MEDIUM · +6%", 0.06)
	c.text(L, ty0+262, "regular", 13, d.TextSecondary, "Aa Bb Cc 0123456789 — à é è ç ô « » ’ …", 0)
	c.text(L, ty0+300, "medium", 13, d.TextMuted, "Spacing 4 · 8 · 12 · 16 · 24 · 32     Radius 6 · 10 · 14 · pill", 0)

	// --- Icons.
	ix0 := 900.0
	caption(ix0, ty0, "App icon · 128 / 64 / 32 / 16")
	x = ix0 - 10
	for _, s := range []int{128, 64, 32, 16} {
		c.paste(icon.App(s), int(x), int(ty0+18)+(160-s)/2)
		x += float64(s) + 28
	}
	caption(ix0, ty0+216, "Menu bar · template · on / bypass")
	for i, dark := range []bool{false, true} {
		bar := menuBar(dark)
		c.paste(bar, int(ix0)+i*244, int(ty0+232))
	}
	edge := d.BorderSubtle
	c.rect(ix0-0.5, ty0+231.5, 221, 49, 6, color.NRGBA{}, nil, &edge)
	c.rect(ix0+243.5, ty0+231.5, 221, 49, 6, color.NRGBA{}, nil, &edge)

	// Footer.
	c.text(L, H-36, "regular", 12, d.TextMuted, "Sourdine brand board · generated by packaging/icongen · docs/brand/BRAND.md", 0)
	return c.img
}
