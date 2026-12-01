//go:build darwin

package main

/*
#cgo CFLAGS: -fno-objc-arc
#cgo LDFLAGS: -framework Cocoa -framework QuartzCore
#include <stdlib.h>
#include "dock_darwin.h"
*/
import "C"

import (
	"log"
	"unsafe"

	"fyne.io/fyne/v2"
	"github.com/go-gl/glfw/v3.4/glfw"
)

// dockAttach turns the (already shown) window titled title into the docked
// bar: non-activating, placement, level, Spaces behaviour, rounded
// corners. Asynchronous: the work is queued on the AppKit main queue.
func dockAttach(title string, size fyne.Size, radius float32) {
	ct := C.CString(title)
	defer C.free(unsafe.Pointer(ct))
	C.sdDockAttach(ct, C.double(size.Width), C.double(size.Height), C.double(radius))
}

// dockDragMove moves the bar to follow the mouse, anywhere on screen.
func dockDragMove() { C.sdDockDragMove() }

// dockDragEnd ends a drag started by dockDragMove and saves the position.
func dockDragEnd() { C.sdDockDragEnd() }

// dockNonActivating reports how the bar was made non-activating, as read
// back from AppKit: "panel" (prevents activation + behaves as a
// non-activating panel), "prevents-activation", "failed" or "" (not
// attached yet).
func dockNonActivating() string {
	switch C.sdDockNonActivating() {
	case 1:
		return "panel"
	case 2:
		return "prevents-activation"
	case -1:
		return "failed"
	}
	return ""
}

// platformInit runs before the Fyne app is created: GLFW must not turn
// the process into a regular (Dock icon, menu bar) application.
func platformInit() {
	glfw.InitHint(glfw.CocoaMenubar, glfw.False)
}

// setAccessory makes the app an accessory (menu bar) app.
func setAccessory() { C.sdSetAccessory() }

// yieldFocus hands the focus back to the app the user was in.
func yieldFocus() { C.sdYieldFocus() }

// showWithoutFocus shows w without activating the app: GLFW's default
// is to call [NSApp activateIgnoringOtherApps:] on every show. The hint
// only applies to windows created inside f (the dock is created lazily
// on its first Show) and is restored afterwards. Fyne goroutine only.
func showWithoutFocus(f func()) {
	ok := func() (ok bool) {
		defer func() {
			if r := recover(); r != nil {
				log.Printf("focus: cannot set GLFW hint: %v", r)
			}
		}()
		glfw.WindowHint(glfw.FocusOnShow, glfw.False)
		return true
	}()
	f()
	if ok {
		func() {
			defer func() { recover() }()
			glfw.WindowHint(glfw.FocusOnShow, glfw.True)
		}()
	}
}

// styleWindow gives the window titled title a dark title bar that blends
// into the Base colour (asynchronous, after Show).
func styleWindow(title string) {
	ct := C.CString(title)
	defer C.free(unsafe.Pointer(ct))
	c := pal.Base
	C.sdStyleWindow(ct, C.double(c.R)/255, C.double(c.G)/255, C.double(c.B)/255)
}

// limitWindow keeps the window titled title between min and max content
// sizes (points), natively (asynchronous, after Show).
func limitWindow(title string, min, max fyne.Size) {
	ct := C.CString(title)
	defer C.free(unsafe.Pointer(ct))
	C.sdLimitWindow(ct, C.double(min.Width), C.double(min.Height), C.double(max.Width), C.double(max.Height))
}

// reopenFunc is called (on the AppKit main thread) when the user launches
// Sourdine again while it runs. Set it before installReopenHandler.
var reopenFunc func()

//export goSdReopen
func goSdReopen() {
	log.Printf("reopen: show settings window")
	if f := reopenFunc; f != nil {
		go fyne.Do(f)
	}
}

// installReopenHandler routes "open Sourdine again" to f.
func installReopenHandler(f func()) {
	reopenFunc = f
	C.sdInstallReopenHandler()
}

// logStatusItems writes where the menu bar item is to the system log.
func logStatusItems() { C.sdLogStatusItems() }
