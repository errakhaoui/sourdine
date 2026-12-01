// Package brand holds the Sourdine identity as code: name, colour, type,
// spacing and radius tokens, plus the embedded Inter font files.
//
// The reference is docs/brand/BRAND.md. Change a value there and here
// together; brand_test.go checks the WCAG contrast of the text tokens.
package brand

import (
	_ "embed"
	"image/color"

	"fyne.io/fyne/v2"
)

// Identity.
const (
	Name      = "Sourdine"
	TaglineEN = "Only your voice gets through."
	TaglineFR = "Le bruit en sourdine. Votre voix passe."
	// Tagline is the default (English) tagline.
	Tagline = TaglineEN
	// BundleID is the suggested CFBundleIdentifier (reverse DNS of
	// sourdine.io, which was unregistered on 2026-11-24).
	BundleID = "io.sourdine.app"
	// VirtualDeviceName is the suggested name of the future own driver.
	VirtualDeviceName = "Sourdine Microphone"
)

func rgb(hex uint32) color.NRGBA {
	return color.NRGBA{uint8(hex >> 16), uint8(hex >> 8), uint8(hex), 0xFF}
}

func rgba(hex uint32, a uint8) color.NRGBA {
	c := rgb(hex)
	c.A = a
	return c
}

// Palette is one colour scheme (Dark or Light).
type Palette struct {
	// Background layers, back to front.
	Base    color.NRGBA // window background
	Raised  color.NRGBA // cards
	Overlay color.NRGBA // inputs, menus, popovers
	Hover   color.NRGBA // translucent wash over any layer on hover
	Press   color.NRGBA // translucent wash while pressed

	BorderSubtle color.NRGBA // card outlines, separators
	BorderStrong color.NRGBA // input outlines, focus-less controls
	Track        color.NRGBA // empty part of toggles, sliders, meters

	TextPrimary   color.NRGBA
	TextSecondary color.NRGBA
	TextMuted     color.NRGBA // captions; still >= 4.5:1 on every layer

	Accent        color.NRGBA // "Brass": on state, primary button, focus
	AccentHover   color.NRGBA
	AccentPressed color.NRGBA
	AccentSubtle  color.NRGBA // tinted background of accent pills/selection
	OnAccent      color.NRGBA // text/icons drawn on Accent

	Success, Warning, Danger                   color.NRGBA
	SuccessSubtle, WarningSubtle, DangerSubtle color.NRGBA

	// Meter gradient, left to right: quiet -> speech -> near clipping.
	MeterLow, MeterMid, MeterHigh color.NRGBA
}

// Dark is the default scheme ("Ink & Brass").
var Dark = Palette{
	Base:    rgb(0x0D0E11),
	Raised:  rgb(0x16181D),
	Overlay: rgb(0x1E2128),
	Hover:   rgba(0xFFFFFF, 0x0D),
	Press:   rgba(0xFFFFFF, 0x1A),

	BorderSubtle: rgb(0x23262E),
	BorderStrong: rgb(0x30343E),
	Track:        rgb(0x2C3039),

	TextPrimary:   rgb(0xEDEEF0),
	TextSecondary: rgb(0xA4A9B4),
	TextMuted:     rgb(0x868C96),

	Accent:        rgb(0xE2B35E),
	AccentHover:   rgb(0xECC57E),
	AccentPressed: rgb(0xC9984A),
	AccentSubtle:  rgba(0xE2B35E, 0x24),
	OnAccent:      rgb(0x15110A),

	Success:       rgb(0x4FC58F),
	Warning:       rgb(0xF2925A),
	Danger:        rgb(0xF27474),
	SuccessSubtle: rgba(0x4FC58F, 0x24),
	WarningSubtle: rgba(0xF2925A, 0x24),
	DangerSubtle:  rgba(0xF27474, 0x24),

	MeterLow:  rgb(0x5D6675),
	MeterMid:  rgb(0xE2B35E),
	MeterHigh: rgb(0xF27474),
}

// Light is the optional light scheme ("Paper & Brass").
var Light = Palette{
	Base:    rgb(0xF5F5F3),
	Raised:  rgb(0xFFFFFF),
	Overlay: rgb(0xFFFFFF),
	Hover:   rgba(0x000000, 0x0A),
	Press:   rgba(0x000000, 0x14),

	BorderSubtle: rgb(0xE4E4E0),
	BorderStrong: rgb(0xD2D2CD),
	Track:        rgb(0xE2E2DE),

	TextPrimary:   rgb(0x16171B),
	TextSecondary: rgb(0x50555F),
	TextMuted:     rgb(0x676C76),

	Accent:        rgb(0x8F6318),
	AccentHover:   rgb(0x7E5713),
	AccentPressed: rgb(0x6B4A10),
	AccentSubtle:  rgba(0x8F6318, 0x14),
	OnAccent:      rgb(0xFFFFFF),

	Success:       rgb(0x1A774C),
	Warning:       rgb(0xA85413),
	Danger:        rgb(0xC23B3B),
	SuccessSubtle: rgba(0x1A774C, 0x14),
	WarningSubtle: rgba(0xA85413, 0x14),
	DangerSubtle:  rgba(0xC23B3B, 0x14),

	MeterLow:  rgb(0xA7ADB7),
	MeterMid:  rgb(0xC8913A),
	MeterHigh: rgb(0xC23B3B),
}

// Icon colours (app icon only, not UI).
var (
	IconInkTop    = rgb(0x2A2D35)
	IconInkBottom = rgb(0x0B0C0F)
	IconBrassHi   = rgb(0xF6D79A)
	IconBrassLo   = rgb(0xC48E3E)
)

// Type scale, in Fyne units (points). Inter throughout.
const (
	TextCaption  float32 = 11 // uppercase labels, meter legends (Medium, +6% tracking)
	TextFootnote float32 = 12 // secondary lines under a title
	TextBody     float32 = 13 // default UI text, selects, menu items
	TextTitle    float32 = 15 // card titles (SemiBold)
	TextHeadline float32 = 20 // window title / app name (SemiBold)
	TextDisplay  float32 = 28 // onboarding / marketing only
)

// Spacing scale (4-pt grid).
const (
	Space1 float32 = 4
	Space2 float32 = 8
	Space3 float32 = 12
	Space4 float32 = 16
	Space5 float32 = 20
	Space6 float32 = 24
	Space8 float32 = 32
)

// Corner radii.
const (
	RadiusSmall  float32 = 6  // inputs, selects, buttons, slider thumb track
	RadiusMedium float32 = 10 // cards
	RadiusLarge  float32 = 14 // popovers, onboarding sheets
	// Pills, toggles and meters use height/2.
)

// Control sizes.
const (
	ControlHeight float32 = 32 // select, button
	ToggleWidth   float32 = 40
	ToggleHeight  float32 = 24
	MeterHeight   float32 = 6
	WindowWidth   float32 = 380
	BorderWidth   float32 = 1
)

// Motion durations in milliseconds.
const (
	MotionFast   = 120 // hover, press
	MotionNormal = 200 // toggle knob, pill colour
	MotionSlow   = 320 // window content, onboarding
	MeterHz      = 15  // meter refresh rate
)

//go:embed fonts/Inter-Regular.ttf
var interRegular []byte

//go:embed fonts/Inter-Medium.ttf
var interMedium []byte

//go:embed fonts/Inter-SemiBold.ttf
var interSemiBold []byte

//go:embed fonts/Inter-Italic.ttf
var interItalic []byte

// Inter 4.1 (SIL OFL 1.1, see fonts/OFL.txt) as Fyne resources.
var (
	FontRegular  fyne.Resource = fyne.NewStaticResource("Inter-Regular.ttf", interRegular)
	FontMedium   fyne.Resource = fyne.NewStaticResource("Inter-Medium.ttf", interMedium)
	FontSemiBold fyne.Resource = fyne.NewStaticResource("Inter-SemiBold.ttf", interSemiBold)
	FontItalic   fyne.Resource = fyne.NewStaticResource("Inter-Italic.ttf", interItalic)
)

// Font maps a Fyne text style to the brand font: Bold renders as Inter
// SemiBold (the brand never uses 700). Monospace and Symbol return nil so
// a theme can fall back to Fyne's defaults.
func Font(s fyne.TextStyle) fyne.Resource {
	switch {
	case s.Monospace, s.Symbol:
		return nil
	case s.Bold:
		return FontSemiBold
	case s.Italic:
		return FontItalic
	}
	return FontRegular
}

// FontBytes exposes the raw TTF data (for image rendering outside Fyne).
func FontBytes() (regular, medium, semibold []byte) {
	return interRegular, interMedium, interSemiBold
}
