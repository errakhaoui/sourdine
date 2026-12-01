package brand

import (
	"bytes"
	"image/color"
	"math"
	"strings"
	"testing"

	"fyne.io/fyne/v2"
)

func luminance(c color.NRGBA) float64 {
	f := func(v uint8) float64 {
		x := float64(v) / 255
		if x <= 0.03928 {
			return x / 12.92
		}
		return math.Pow((x+0.055)/1.055, 2.4)
	}
	return 0.2126*f(c.R) + 0.7152*f(c.G) + 0.0722*f(c.B)
}

// Contrast is the WCAG 2.x contrast ratio of two opaque colours.
func contrast(a, b color.NRGBA) float64 {
	la, lb := luminance(a), luminance(b)
	if la < lb {
		la, lb = lb, la
	}
	return (la + 0.05) / (lb + 0.05)
}

// flatten composites a translucent colour over an opaque one.
func flatten(c, bg color.NRGBA) color.NRGBA {
	a := float64(c.A) / 255
	m := func(x, y uint8) uint8 { return uint8(float64(x)*a + float64(y)*(1-a) + 0.5) }
	return color.NRGBA{m(c.R, bg.R), m(c.G, bg.G), m(c.B, bg.B), 255}
}

func TestTextContrastAA(t *testing.T) {
	for name, p := range map[string]Palette{"dark": Dark, "light": Light} {
		bgs := map[string]color.NRGBA{"base": p.Base, "raised": p.Raised, "overlay": p.Overlay}
		texts := map[string]color.NRGBA{
			"primary": p.TextPrimary, "secondary": p.TextSecondary, "muted": p.TextMuted,
			"accent": p.Accent, "success": p.Success, "warning": p.Warning, "danger": p.Danger,
		}
		for tn, tc := range texts {
			for bn, bc := range bgs {
				if r := contrast(tc, bc); r < 4.5 {
					t.Errorf("%s: %s on %s = %.2f:1, want >= 4.5", name, tn, bn, r)
				}
			}
		}
		// Status pills: coloured text on its own subtle tint over a card.
		for n, pair := range map[string][2]color.NRGBA{
			"accent": {p.Accent, p.AccentSubtle}, "success": {p.Success, p.SuccessSubtle},
			"warning": {p.Warning, p.WarningSubtle}, "danger": {p.Danger, p.DangerSubtle},
		} {
			if r := contrast(pair[0], flatten(pair[1], p.Raised)); r < 4.5 {
				t.Errorf("%s: %s pill = %.2f:1", name, n, r)
			}
		}
		if r := contrast(p.OnAccent, p.Accent); r < 4.5 {
			t.Errorf("%s: on-accent = %.2f:1", name, r)
		}
	}
}

func TestIdentityAndFonts(t *testing.T) {
	if Name != "Sourdine" || !strings.HasSuffix(BundleID, ".app") || BundleID != strings.ToLower(BundleID) {
		t.Fatalf("identity: %q %q", Name, BundleID)
	}
	for _, r := range []fyne.Resource{FontRegular, FontMedium, FontSemiBold, FontItalic} {
		// TrueType files start with 0x00010000.
		if !bytes.HasPrefix(r.Content(), []byte{0, 1, 0, 0}) || len(r.Content()) < 100_000 {
			t.Errorf("%s is not a TTF", r.Name())
		}
	}
	if Font(fyne.TextStyle{Bold: true}) != FontSemiBold || Font(fyne.TextStyle{}) != FontRegular ||
		Font(fyne.TextStyle{Monospace: true}) != nil {
		t.Error("Font mapping")
	}
}
