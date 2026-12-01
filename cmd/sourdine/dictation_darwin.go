//go:build darwin

package main

/*
#cgo LDFLAGS: -framework Cocoa -framework ApplicationServices -framework Carbon
#include <stdlib.h>
#include "dictation_darwin.h"
*/
import "C"

import (
	"errors"
	"unsafe"
)

// Right Option, the default push-to-talk key (kVK_RightOption).
const hotkeyRightOption = 61

// Hotkey events from the event tap thread.
const (
	hkDown   = 1
	hkUp     = 2
	hkEsc    = 3
	hkOther  = 4
	hkBuffer = 16
)

var hotkeyEvents = make(chan int, hkBuffer)

//export goSdHotkey
func goSdHotkey(kind C.int) {
	// Called on the tap thread: never block it.
	select {
	case hotkeyEvents <- int(kind):
	default:
	}
}

// axTrusted reports whether Sourdine may watch keys and post events
// (System Settings › Privacy & Security › Accessibility).
func axTrusted() bool { return C.sdAXTrusted() == 1 }

// axPrompt shows the system Accessibility prompt.
func axPrompt() { C.sdAXPrompt() }

// hotkeyStart installs the key watcher; false without Accessibility.
func hotkeyStart(keycode int) bool { return C.sdHotkeyStart(C.int(keycode)) == 1 }
func hotkeyStop()                  { C.sdHotkeyStop() }

// hotkeyBusy tells the tap a dictation is running (Esc then cancels it).
func hotkeyBusy(b bool) {
	v := 0
	if b {
		v = 1
	}
	C.sdHotkeyBusy(C.int(v))
}

// reduceMotion reads System Settings › Accessibility › Reduce motion.
func reduceMotion() bool { return C.sdReduceMotion() == 1 }

// pasteboard is the system clipboard (dictation.Pasteboard).
type pasteboard struct{}

func (pasteboard) Snapshot() any { return C.sdPBSnapshot() }
func (pasteboard) SetText(s string) int {
	cs := C.CString(s)
	defer C.free(unsafe.Pointer(cs))
	return int(C.sdPBSetText(cs))
}
func (pasteboard) ChangeCount() int { return int(C.sdPBChangeCount()) }
func (pasteboard) Restore(snap any) {
	if p, ok := snap.(unsafe.Pointer); ok && p != nil {
		C.sdPBRestore(p)
		C.sdPBFree(p)
	}
}

// keyboard posts Cmd+V (dictation.Keys).
type keyboard struct{}

func (keyboard) Paste() error {
	switch C.sdPaste() {
	case 0:
		return nil
	case -1:
		return errNoAccessibility
	}
	return errors.New("cannot create the paste keystroke")
}

var errNoAccessibility = errors.New("Accessibility permission missing")

func pillAttachNative(title string, w, h, r float64) {
	ct := C.CString(title)
	defer C.free(unsafe.Pointer(ct))
	C.sdPillAttach(ct, C.double(w), C.double(h), C.double(r))
}
func pillShowNative()           { C.sdPillShow() }
func pillHideNative()           { C.sdPillHide() }
func pillAlphaNative(a float64) { C.sdPillAlpha(C.double(a)) }

// testKeyForV looks up the V key from the calling goroutine (tests).
func testKeyForV() int { return int(C.sdKeyForV()) }
