//go:build !darwin

package main

import "fyne.io/fyne/v2"

// Outside macOS the dock bar is a plain borderless window placed by the
// window manager (centred): no native placement, no activation policy.
func dockAttach(string, fyne.Size, float32)    {}
func dockDragMove()                            {}
func dockDragEnd()                             {}
func dockNonActivating() string                { return "" }
func platformInit()                            {}
func setAccessory()                            {}
func yieldFocus()                              {}
func showWithoutFocus(f func())                { f() }
func styleWindow(string)                       {}
func limitWindow(string, fyne.Size, fyne.Size) {}

func installReopenHandler(f func()) {}
func logStatusItems()               {}
