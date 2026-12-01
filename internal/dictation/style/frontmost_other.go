//go:build !darwin

package style

// FrontmostBundleID is only implemented on macOS.
func FrontmostBundleID() string { return "" }
