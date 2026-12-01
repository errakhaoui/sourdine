package main

import (
	"fmt"
	"image/color"
	"os"
	"path/filepath"
	"strings"

	"golang.org/x/image/font/sfnt"
	"golang.org/x/image/math/fixed"

	"sourdine/internal/app/icon"
	"sourdine/internal/brand"
)

func hex(c color.NRGBA) string { return fmt.Sprintf("#%02X%02X%02X", c.R, c.G, c.B) }

// wordmarkPath returns SVG path data for text set in Inter SemiBold at
// size px (baseline at y=baseline, starting at x), with letter tracking
// in em, plus the advance width. Outlines come straight from the font.
func wordmarkPath(text string, x, baseline, size, tracking float64) (string, float64, error) {
	_, _, semi := brand.FontBytes()
	f, err := sfnt.Parse(semi)
	if err != nil {
		return "", 0, err
	}
	var buf sfnt.Buffer
	ppem := fixed.Int26_6(size * 64)
	var sb strings.Builder
	n := func(v fixed.Int26_6, off float64) string {
		return strings.TrimSuffix(strings.TrimRight(fmt.Sprintf("%.2f", float64(v)/64+off), "0"), ".")
	}
	pen := x
	for _, r := range text {
		gi, err := f.GlyphIndex(&buf, r)
		if err != nil {
			return "", 0, err
		}
		segs, err := f.LoadGlyph(&buf, gi, ppem, nil)
		if err != nil {
			return "", 0, err
		}
		for _, s := range segs {
			a := s.Args
			switch s.Op {
			case sfnt.SegmentOpMoveTo:
				fmt.Fprintf(&sb, "M%s %s", n(a[0].X, pen), n(a[0].Y, baseline))
			case sfnt.SegmentOpLineTo:
				fmt.Fprintf(&sb, "L%s %s", n(a[0].X, pen), n(a[0].Y, baseline))
			case sfnt.SegmentOpQuadTo:
				fmt.Fprintf(&sb, "Q%s %s %s %s", n(a[0].X, pen), n(a[0].Y, baseline), n(a[1].X, pen), n(a[1].Y, baseline))
			case sfnt.SegmentOpCubeTo:
				fmt.Fprintf(&sb, "C%s %s %s %s %s %s", n(a[0].X, pen), n(a[0].Y, baseline), n(a[1].X, pen), n(a[1].Y, baseline), n(a[2].X, pen), n(a[2].Y, baseline))
			}
		}
		sb.WriteString("Z")
		adv, err := f.GlyphAdvance(&buf, gi, ppem, 0)
		if err != nil {
			return "", 0, err
		}
		pen += float64(adv)/64 + tracking*size
	}
	return sb.String(), pen - x - tracking*size, nil
}

// writeAssets writes the SVG logo kit.
func writeAssets(dir string) error {
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	d := brand.Dark
	files := map[string]string{
		"symbol-brass.svg": string(icon.SymbolSVG(64, hex(d.Accent))),
		"symbol-mono.svg":  string(icon.SymbolSVG(64, "#000000")),
		"tray-on.svg":      string(icon.TraySVG(true)),
		"tray-off.svg":     string(icon.TraySVG(false)),
	}

	// Wordmark alone, in two colours.
	const wmSize, wmTrack = 64.0, -0.025
	p, w, err := wordmarkPath("sourdine", 0, 64*0.96, wmSize, wmTrack)
	if err != nil {
		return err
	}
	wmH := 64 * 1.22
	for name, col := range map[string]string{"wordmark-light.svg": hex(d.TextPrimary), "wordmark-dark.svg": hex(brand.Light.TextPrimary)} {
		files[name] = fmt.Sprintf(`<svg xmlns="http://www.w3.org/2000/svg" width="%.0f" height="%.0f" viewBox="0 0 %.2f %.2f"><path d="%s" fill="%s"/></svg>`,
			w+2, wmH, w+2, wmH, p, col)
	}

	// Horizontal lockup: symbol tile + wordmark, on the dark base.
	tile := 96.0
	lp, lw, err := wordmarkPath("sourdine", tile+28, 88, 60, wmTrack)
	if err != nil {
		return err
	}
	W, H := tile+28+lw+48, 144.0
	symbol := iconTileSVG(24, 24, tile)
	files["lockup-dark.svg"] = fmt.Sprintf(`<svg xmlns="http://www.w3.org/2000/svg" width="%.0f" height="%.0f" viewBox="0 0 %.0f %.0f"><rect width="%.0f" height="%.0f" rx="24" ry="24" fill="%s"/>%s<path transform="translate(24 0)" d="%s" fill="%s"/></svg>`,
		W+24, H, W+24, H, W+24, H, hex(d.Base), symbol, lp, hex(d.TextPrimary))
	files["lockup-light.svg"] = fmt.Sprintf(`<svg xmlns="http://www.w3.org/2000/svg" width="%.0f" height="%.0f" viewBox="0 0 %.0f %.0f"><rect width="%.0f" height="%.0f" rx="24" ry="24" fill="%s"/>%s<path transform="translate(24 0)" d="%s" fill="%s"/></svg>`,
		W+24, H, W+24, H, W+24, H, hex(brand.Light.Base), symbol, lp, hex(brand.Light.TextPrimary))

	files["app-icon.svg"] = fmt.Sprintf(`<svg xmlns="http://www.w3.org/2000/svg" width="1024" height="1024" viewBox="0 0 1024 1024"><defs><filter id="s" x="-20%%" y="-20%%" width="140%%" height="140%%"><feDropShadow dx="0" dy="12" stdDeviation="14" flood-opacity="0.38"/></filter></defs><g filter="url(#s)">%s</g></svg>`,
		iconTileSVG(100, 100, 824))

	for name, body := range files {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(body+"\n"), 0o644); err != nil {
			return err
		}
	}
	return nil
}

// iconTileSVG is the app-icon body (ink squircle + brass wave) at x,y.
func iconTileSVG(x, y, size float64) string {
	sym := string(icon.SymbolSVG(size, "url(#brass)"))
	// Keep only the <path .../> of the symbol.
	i, j := strings.Index(sym, "<path"), strings.LastIndex(sym, "/>")
	path := sym[i : j+2]
	return fmt.Sprintf(`<defs><linearGradient id="ink" x1="0" y1="0" x2="0" y2="1"><stop offset="0" stop-color="%s"/><stop offset="1" stop-color="%s"/></linearGradient><linearGradient id="brass" x1="0" y1="0" x2="0" y2="1"><stop offset="0.25" stop-color="%s"/><stop offset="0.8" stop-color="%s"/></linearGradient></defs><g transform="translate(%g %g)"><rect width="%g" height="%g" rx="%.1f" ry="%.1f" fill="url(#ink)"/><rect x="0.5" y="0.5" width="%g" height="%g" rx="%.1f" ry="%.1f" fill="none" stroke="#FFFFFF" stroke-opacity="0.10"/><g transform="translate(%g %g) scale(0.82 0.82)">%s</g></g>`,
		hex(brand.IconInkTop), hex(brand.IconInkBottom), hex(brand.IconBrassHi), hex(brand.IconBrassLo),
		x, y, size, size, size*0.2237, size*0.2237, size-1, size-1, size*0.2237, size*0.2237, size*0.09, size*0.1, path)
}
