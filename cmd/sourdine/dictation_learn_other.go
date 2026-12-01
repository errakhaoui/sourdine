//go:build !darwin

package main

// newLearnSource: no Accessibility on other platforms, watchCorrection is a no-op.
func newLearnSource() learnSource { return nil }
