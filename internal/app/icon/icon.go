// Package icon draws Sourdine's icons in code, so no binary assets need
// to be committed.
//
// The symbol is "the quiet wave": a single Ricker wavelet (one tall crest
// between two shallow troughs) on a line that is flat everywhere else.
// Your voice rises; the room stays flat. See docs/brand/BRAND.md.
package icon

import (
	"bytes"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"math"
	"strings"

	"sourdine/internal/brand"
)

// Accent colours kept for older callers.
//
// Deprecated: use brand.Dark.Accent and the other brand tokens.
var (
	Violet = brand.Dark.Accent
	Teal   = brand.Dark.Success
)

type pt struct{ X, Y float64 }

// packet is a Gaussian-windowed cosine: a crest of 1 at u=0, then
// ripples that die out within a few periods (period lambda, width s).
func packet(u, lambda, s float64) float64 {
	return math.Cos(2*math.Pi*u/lambda) * math.Exp(-u*u/(2*s*s))
}

// shape sets the look of the wave: period and envelope width, in units
// of the half-width of the symbol.
type shape struct{ lambda, s float64 }

var (
	shapeIcon = shape{0.56, 0.25} // app icon, large sizes: 5 lobes
	shapeTray = shape{0.62, 0.25} // small sizes: crest + two troughs
	shapeTiny = shape{1.30, 0.20} // <= 24 px: a single soft crest
)

// wave returns the symbol as a polyline: x from cx-w/2 to cx+w/2, the
// crest-to-trough extent centred vertically on cy, crest height h above
// the baseline.
func wave(cx, cy, w, h float64, sh shape) []pt {
	const n = 240
	ys := make([]float64, n+1)
	lo := 0.0
	for i := range ys {
		ys[i] = packet(-1+2*float64(i)/n, sh.lambda, sh.s)
		lo = math.Min(lo, ys[i])
	}
	base := cy - h*(1-lo)/2 + h // baseline y (y grows down)
	pts := make([]pt, 0, n+1)
	for i, y := range ys {
		u := -1 + 2*float64(i)/n
		pts = append(pts, pt{cx + u*w/2, base - y*h})
	}
	return pts
}

// strokeMask rasterises a polyline with round caps/joins into a coverage
// map (analytic anti-aliasing from the distance to the nearest segment).
func strokeMask(wd, ht int, pts []pt, width float64) []float64 {
	m := make([]float64, wd*ht)
	r := width / 2
	for i := 0; i+1 < len(pts); i++ {
		a, b := pts[i], pts[i+1]
		x0 := int(math.Floor(math.Min(a.X, b.X) - r - 1))
		x1 := int(math.Ceil(math.Max(a.X, b.X) + r + 1))
		y0 := int(math.Floor(math.Min(a.Y, b.Y) - r - 1))
		y1 := int(math.Ceil(math.Max(a.Y, b.Y) + r + 1))
		for y := max(y0, 0); y < min(y1, ht); y++ {
			for x := max(x0, 0); x < min(x1, wd); x++ {
				d := segDist(float64(x)+0.5, float64(y)+0.5, a, b)
				if c := clamp(r-d+0.5, 0, 1); c > m[y*wd+x] {
					m[y*wd+x] = c
				}
			}
		}
	}
	return m
}

// distMap is the distance from each pixel centre to the polyline (capped).
func distMap(wd, ht int, pts []pt, capd float64) []float64 {
	m := make([]float64, wd*ht)
	for i := range m {
		m[i] = capd
	}
	for i := 0; i+1 < len(pts); i++ {
		a, b := pts[i], pts[i+1]
		x0 := int(math.Floor(math.Min(a.X, b.X) - capd))
		x1 := int(math.Ceil(math.Max(a.X, b.X) + capd))
		y0 := int(math.Floor(math.Min(a.Y, b.Y) - capd))
		y1 := int(math.Ceil(math.Max(a.Y, b.Y) + capd))
		for y := max(y0, 0); y < min(y1, ht); y++ {
			for x := max(x0, 0); x < min(x1, wd); x++ {
				if d := segDist(float64(x)+0.5, float64(y)+0.5, a, b); d < m[y*wd+x] {
					m[y*wd+x] = d
				}
			}
		}
	}
	return m
}

func segDist(px, py float64, a, b pt) float64 {
	dx, dy := b.X-a.X, b.Y-a.Y
	l2 := dx*dx + dy*dy
	t := 0.0
	if l2 > 0 {
		t = clamp(((px-a.X)*dx+(py-a.Y)*dy)/l2, 0, 1)
	}
	return math.Hypot(px-(a.X+t*dx), py-(a.Y+t*dy))
}

// --- menu bar (template) icon ---------------------------------------------

// Tray geometry in points, on an 18x18 canvas (macOS menu bar extra).
const (
	traySize   = 18.0
	trayStroke = 1.6
)

// slash is the bypass stroke (bottom-left to top-right), in points.
var slashA, slashB = pt{3.2, 15.2}, pt{14.8, 2.8}

// trayRuns returns the polylines of the tray icon at scale. Off
// (bypass) adds a slash and cuts the wave around it.
func trayRuns(on bool, scale float64) [][]pt {
	w := wave(traySize/2*scale, traySize/2*scale, 16*scale, 9.6*scale, shapeTray)
	if on {
		return [][]pt{w}
	}
	a := pt{slashA.X * scale, slashA.Y * scale}
	b := pt{slashB.X * scale, slashB.Y * scale}
	gap := trayStroke * scale * 1.25 // half stroke + clear gap
	var runs [][]pt
	var cur []pt
	keep := func() {
		// Drop crumbs shorter than ~2 strokes: they read as dots.
		l := 0.0
		for i := 1; i < len(cur); i++ {
			l += math.Hypot(cur[i].X-cur[i-1].X, cur[i].Y-cur[i-1].Y)
		}
		if l > 2*trayStroke*scale {
			runs = append(runs, cur)
		}
		cur = nil
	}
	for _, p := range w {
		if segDist(p.X, p.Y, a, b) < gap {
			keep()
			continue
		}
		cur = append(cur, p)
	}
	keep()
	return append(runs, []pt{a, b})
}

// TraySVG returns the 18 pt menu bar icon as an SVG (black on transparent).
// Wrapped in a fyne theme.ThemedResource it becomes a macOS "template"
// image: the system tints it for light/dark menu bars.
// on=false (bypass: noise goes through) adds a slash, like SF Symbols'
// ".slash" variants.
func TraySVG(on bool) []byte {
	return symbolSVG(trayRuns(on, 1), traySize, traySize, trayStroke, "#000000")
}

// TrayPNG renders the template icon at scale (1 = 18 px, 2 = 36 px).
func TrayPNG(on bool, scale int) *image.NRGBA {
	s := float64(scale)
	n := int(traySize * s)
	img := image.NewNRGBA(image.Rect(0, 0, n, n))
	for _, run := range trayRuns(on, s) {
		for i, c := range strokeMask(n, n, run, trayStroke*s) {
			if a := uint8(c*255 + 0.5); a > img.Pix[i*4+3] {
				img.Pix[i*4+3] = a
			}
		}
	}
	return img
}

// SymbolSVG is the bare symbol (no background) in the given CSS colour,
// on a size×size canvas, for docs/brand/assets.
func SymbolSVG(size float64, fill string) []byte {
	w := size * 0.86
	return symbolSVG([][]pt{wave(size/2, size/2, w, w*0.42, shapeIcon)}, size, size, size*0.07, fill)
}

func symbolSVG(runs [][]pt, w, h, stroke float64, col string) []byte {
	var b bytes.Buffer
	fmt.Fprintf(&b, `<svg xmlns="http://www.w3.org/2000/svg" width="%g" height="%g" viewBox="0 0 %g %g">`, w, h, w, h)
	var d strings.Builder
	for _, r := range runs {
		d.WriteString(PathData(r, len(r) == 2))
	}
	fmt.Fprintf(&b, `<path d="%s" fill="none" stroke="%s" stroke-width="%.2f" stroke-linecap="round" stroke-linejoin="round"/>`,
		d.String(), col, stroke)
	b.WriteString(`</svg>`)
	return b.Bytes()
}

// PathData turns a dense polyline into compact SVG path data: a
// Catmull-Rom spline through every 8th point, as cubic Béziers
// (straight=true draws straight segments through every point).
func PathData(pts []pt, straight bool) string {
	step := 8
	if straight {
		step = 1
	}
	var k []pt
	for i := 0; i < len(pts); i += step {
		k = append(k, pts[i])
	}
	if k[len(k)-1] != pts[len(pts)-1] {
		k = append(k, pts[len(pts)-1])
	}
	f := func(v float64) string { return strings.TrimSuffix(strings.TrimRight(fmt.Sprintf("%.2f", v), "0"), ".") }
	var s strings.Builder
	fmt.Fprintf(&s, "M%s %s", f(k[0].X), f(k[0].Y))
	for i := 0; i+1 < len(k); i++ {
		if straight {
			fmt.Fprintf(&s, "L%s %s", f(k[i+1].X), f(k[i+1].Y))
			continue
		}
		p0, p1, p2, p3 := k[max(i-1, 0)], k[i], k[i+1], k[min(i+2, len(k)-1)]
		c1 := pt{p1.X + (p2.X-p0.X)/6, p1.Y + (p2.Y-p0.Y)/6}
		c2 := pt{p2.X - (p3.X-p1.X)/6, p2.Y - (p3.Y-p1.Y)/6}
		fmt.Fprintf(&s, "C%s %s %s %s %s %s", f(c1.X), f(c1.Y), f(c2.X), f(c2.Y), f(p2.X), f(p2.Y))
	}
	return s.String()
}

// --- application icon -------------------------------------------------------

// App draws the application icon at size×size pixels, on the macOS
// Big Sur grid: an 824/1024 rounded-square body with continuous-looking
// corners, a dark ink gradient, a soft drop shadow, and the brass wave.
// Small sizes get a thicker, wider stroke so the crest stays readable.
func App(size int) *image.NRGBA {
	img := image.NewNRGBA(image.Rect(0, 0, size, size))
	s := float64(size)
	body := s * 824 / 1024
	cx, cy := s/2, s/2
	half := body / 2
	radius := body * 0.2237 // Apple's 185/824

	// Symbol geometry, tuned for legibility at small sizes.
	small := clamp((64-s)/48, 0, 1) // 0 at >=64 px, 1 at <=16 px
	sh := shapeIcon
	switch {
	case s <= 24:
		sh = shapeTiny
	case s < 48:
		sh = shapeTray
	}
	waveW := body * (0.74 + 0.10*small)
	waveH := body * (0.27 + 0.11*small)
	stroke := math.Max(body*(0.042+0.06*small), 1.5)
	pts := wave(cx, cy, waveW, waveH, sh)
	cov := strokeMask(size, size, pts, stroke)
	glowR := body * 0.09
	dist := distMap(size, size, pts, glowR*3)

	// Shadow (Apple template: ~y+12, blur ~28 at 1024).
	shOff, shBlur := s*12/1024, math.Max(s*28/1024, 0.8)
	top := cy - half

	for py := 0; py < size; py++ {
		for px := 0; px < size; px++ {
			x, y := float64(px)+0.5, float64(py)+0.5
			i := py*size + px
			var out color.NRGBA
			ds := roundRect(x, y-shOff, cx, cy, half, half, radius)
			if a := (1 - smoothstep(-shBlur, shBlur, ds)) * (0.38 - 0.2*small); a > 0 {
				out = color.NRGBA{0, 0, 0, uint8(a*255 + 0.5)}
			}
			d := roundRect(x, y, cx, cy, half, half, radius)
			bodyCov := clamp(0.5-d, 0, 1)
			if bodyCov == 0 {
				img.SetNRGBA(px, py, out)
				continue
			}
			t := clamp((y-top)/body, 0, 1)
			bg := mix(brand.IconInkTop, brand.IconInkBottom, t)
			// Brass glow under the crest.
			if g := math.Exp(-dist[i]/glowR) * 0.16 * (1 - small); g > 0.002 {
				bg = mix(bg, brand.IconBrassLo, g)
			}
			// Rim light: a thin bright edge, strongest at the top.
			if rim := clamp(1-(-d)/math.Max(s*3/1024, 0.6), 0, 1); rim > 0 && s >= 32 {
				bg = mix(bg, color.NRGBA{255, 255, 255, 255}, rim*(0.16*(1-t)+0.03))
			}
			// The wave: vertical brass gradient, ends fade into silence.
			if c := cov[i]; c > 0 {
				u := math.Abs(x-cx) / (waveW / 2)
				fade := 1 - 0.55*smoothstep(0.45, 1.0, u)*(1-small*0.6)
				col := mix(brand.IconBrassHi, brand.IconBrassLo, clamp((y-(cy-waveH*0.75))/(waveH*1.2), 0, 1))
				bg = mix(bg, col, c*fade)
			}
			bg.A = 255
			out = over(bg, bodyCov, out)
			img.SetNRGBA(px, py, out)
		}
	}
	return img
}

// PNG encodes img.
func PNG(img image.Image) []byte {
	var b bytes.Buffer
	_ = png.Encode(&b, img)
	return b.Bytes()
}

// roundRect is the signed distance from (x,y) to a rounded rectangle
// centred on (cx,cy) with half sizes hw,hh and corner radius r.
func roundRect(x, y, cx, cy, hw, hh, r float64) float64 {
	qx := math.Abs(x-cx) - (hw - r)
	qy := math.Abs(y-cy) - (hh - r)
	outside := math.Hypot(math.Max(qx, 0), math.Max(qy, 0))
	inside := math.Min(math.Max(qx, qy), 0)
	return outside + inside - r
}

func clamp(v, lo, hi float64) float64 { return math.Max(lo, math.Min(hi, v)) }

func smoothstep(a, b, x float64) float64 {
	t := clamp((x-a)/(b-a), 0, 1)
	return t * t * (3 - 2*t)
}

func mix(a, b color.NRGBA, t float64) color.NRGBA {
	l := func(x, y uint8) uint8 { return uint8(float64(x) + (float64(y)-float64(x))*t + 0.5) }
	return color.NRGBA{l(a.R, b.R), l(a.G, b.G), l(a.B, b.B), l(a.A, b.A)}
}

// over composites src (opaque, with coverage a) over dst.
func over(src color.NRGBA, a float64, dst color.NRGBA) color.NRGBA {
	da := float64(dst.A) / 255
	oa := a + da*(1-a)
	if oa == 0 {
		return color.NRGBA{}
	}
	ch := func(s, d uint8) uint8 {
		return uint8((float64(s)*a+float64(d)*da*(1-a))/oa + 0.5)
	}
	return color.NRGBA{ch(src.R, dst.R), ch(src.G, dst.G), ch(src.B, dst.B), uint8(oa*255 + 0.5)}
}
