//go:build !darwin

package main

// preferredLanguage: outside macOS, $LANG decides (see detectLang).
func preferredLanguage() string { return "" }
