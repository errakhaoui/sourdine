package main

import (
	"image/color"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/theme"

	"sourdine/internal/brand"
)

// pal is the palette used by the UI and by the custom widgets. Sourdine
// is always dark ("Ink & Brass", docs/brand/BRAND.md §3).
var pal = brand.Dark

// colorNameSecondary is an extra theme colour (TextSecondary) for themed
// icons that are quieter than the foreground.
const colorNameSecondary fyne.ThemeColorName = "sourdineSecondary"

// sourdineTheme maps the brand tokens onto Fyne (BRAND.md §11): Inter for
// text, the Ink & Brass colours, a 4-pt grid and 6/10 pt radii.
type sourdineTheme struct{}

var _ fyne.Theme = sourdineTheme{}

func (sourdineTheme) Color(n fyne.ThemeColorName, _ fyne.ThemeVariant) color.Color {
	switch n {
	case theme.ColorNameBackground:
		return pal.Base
	case theme.ColorNameOverlayBackground, theme.ColorNameMenuBackground:
		return pal.Overlay
	case theme.ColorNameInputBackground, theme.ColorNameButton, theme.ColorNameHeaderBackground:
		return pal.Overlay
	case theme.ColorNameDisabledButton:
		return pal.Raised
	case theme.ColorNameInputBorder:
		return pal.BorderStrong
	case theme.ColorNameSeparator, theme.ColorNameInnerWindowBorder, theme.ColorNameInnerWindowBorderInactive:
		return pal.BorderSubtle
	case theme.ColorNameForeground:
		return pal.TextPrimary
	case colorNameSecondary:
		return pal.TextSecondary
	case theme.ColorNamePlaceHolder, theme.ColorNameDisabled:
		return pal.TextMuted
	case theme.ColorNamePrimary, theme.ColorNameFocus, theme.ColorNameHyperlink:
		return pal.Accent
	case theme.ColorNameSelection:
		return pal.AccentSubtle
	case theme.ColorNameHover:
		return pal.Hover
	case theme.ColorNamePressed:
		return pal.Press
	case theme.ColorNameScrollBar:
		return pal.BorderStrong
	case theme.ColorNameScrollBarBackground:
		return color.Transparent
	case theme.ColorNameShadow:
		return color.NRGBA{A: 0x73} // 45 % black (elevation 2)
	case theme.ColorNameSuccess:
		return pal.Success
	case theme.ColorNameWarning:
		return pal.Warning
	case theme.ColorNameError:
		return pal.Danger
	case theme.ColorNameForegroundOnPrimary, theme.ColorNameForegroundOnSuccess,
		theme.ColorNameForegroundOnWarning, theme.ColorNameForegroundOnError:
		return pal.OnAccent
	}
	return theme.DefaultTheme().Color(n, theme.VariantDark)
}

// Font returns Inter (Bold renders as SemiBold); monospace and symbols
// fall back to Fyne's own fonts.
func (sourdineTheme) Font(s fyne.TextStyle) fyne.Resource {
	if r := brand.Font(s); r != nil {
		return r
	}
	return theme.DefaultTheme().Font(s)
}

func (sourdineTheme) Icon(n fyne.ThemeIconName) fyne.Resource { return theme.DefaultTheme().Icon(n) }

func (sourdineTheme) Size(n fyne.ThemeSizeName) float32 {
	switch n {
	case theme.SizeNameText:
		return brand.TextBody
	case theme.SizeNameCaptionText:
		return brand.TextCaption
	case theme.SizeNameSubHeadingText:
		return brand.TextTitle
	case theme.SizeNameHeadingText:
		return brand.TextHeadline
	case theme.SizeNamePadding:
		return brand.Space1
	case theme.SizeNameInnerPadding:
		return brand.Space2
	case theme.SizeNameLineSpacing:
		return brand.Space1
	case theme.SizeNameInlineIcon:
		return 16
	case theme.SizeNameInputBorder:
		return brand.BorderWidth
	case theme.SizeNameSeparatorThickness:
		return brand.BorderWidth
	case theme.SizeNameInputRadius, theme.SizeNameSelectionRadius:
		return brand.RadiusSmall
	case theme.SizeNameMenuRadius, theme.SizeNamePopupRadius:
		return brand.RadiusMedium
	case theme.SizeNameScrollBarRadius:
		return 3
	}
	return theme.DefaultTheme().Size(n)
}
