// Package style turns raw whisper text into text suited to the app it is
// pasted into: spoken commands, filler removal and per-app conventions.
// Everything is deterministic, allocation-light and far below 1 ms.
package style

import "strings"

// Kind classifies the frontmost application.
type Kind int

const (
	Other Kind = iota
	Chat
	Mail
	Code
	Doc
)

// Context describes where the text is going.
type Context struct {
	BundleID string // frontmost app bundle id ("" unknown)
	Lang     string // "fr", "en", "fr-FR"... ("" unknown)
}

var kinds = map[string]Kind{
	// Chat
	"com.tinyspeck.slackmacgap":         Chat,
	"com.apple.mobilesms":               Chat,
	"com.apple.ichat":                   Chat,
	"net.whatsapp.whatsapp":             Chat,
	"desktop.whatsapp":                  Chat,
	"com.microsoft.teams":               Chat,
	"com.microsoft.teams2":              Chat,
	"com.hnc.discord":                   Chat,
	"ru.keepcoder.telegram":             Chat,
	"org.telegram.desktop":              Chat,
	"com.tdesktop.telegram":             Chat,
	"org.whispersystems.signal-desktop": Chat,
	"com.facebook.archon":               Chat,
	"im.riot.app":                       Chat,
	// Mail
	"com.apple.mail":             Mail,
	"com.microsoft.outlook":      Mail,
	"com.readdle.smartemail-mac": Mail,
	"com.readdle.sparkdesktop":   Mail,
	"com.superhuman.electron":    Mail,
	"com.superhuman.mail":        Mail,
	"org.mozilla.thunderbird":    Mail,
	// Code
	"com.microsoft.vscode":          Code,
	"com.microsoft.vscodeinsiders":  Code,
	"com.vscodium":                  Code,
	"com.todesktop.230313mzl4w4u92": Code, // Cursor
	"com.exafunction.windsurf":      Code,
	"com.apple.dt.xcode":            Code,
	"com.apple.terminal":            Code,
	"com.googlecode.iterm2":         Code,
	"dev.warp.warp-stable":          Code,
	"com.mitchellh.ghostty":         Code,
	"dev.zed.zed":                   Code,
	"dev.zed.zed-preview":           Code,
	"com.sublimetext.4":             Code,
	"com.github.wez.wezterm":        Code,
	"net.kovidgoyal.kitty":          Code,
	"io.alacritty":                  Code,
	// Doc
	"com.apple.notes":       Doc,
	"com.apple.iwork.pages": Doc,
	"com.apple.textedit":    Doc,
	"com.microsoft.word":    Doc,
	"notion.id":             Doc,
	"md.obsidian":           Doc,
	"net.shinyfrog.bear":    Doc,
}

// KindOf maps a bundle id to a Kind (case-insensitive; Other if unknown).
func KindOf(bundleID string) Kind {
	b := strings.ToLower(strings.TrimSpace(bundleID))
	if b == "" {
		return Other
	}
	if k, ok := kinds[b]; ok {
		return k
	}
	if strings.HasPrefix(b, "com.jetbrains.") {
		return Code
	}
	return Other
}
