//go:build !darwin

package main

import "errors"

// Dictation is macOS only: these stubs keep the other platforms building.
const (
	hotkeyRightOption = 61
	hkDown            = 1
	hkUp              = 2
	hkEsc             = 3
	hkOther           = 4
)

var hotkeyEvents = make(chan int)

func axTrusted() bool                                    { return false }
func axPrompt()                                          {}
func hotkeyStart(int) bool                               { return false }
func hotkeyStop()                                        {}
func hotkeyBusy(bool)                                    {}
func reduceMotion() bool                                 { return false }
func pillShowNative()                                    {}
func pillHideNative()                                    {}
func pillAlphaNative(float64)                            {}
func pillAttachNative(string, float64, float64, float64) {}

type pasteboard struct{}

func (pasteboard) Snapshot() any      { return nil }
func (pasteboard) SetText(string) int { return 0 }
func (pasteboard) ChangeCount() int   { return 0 }
func (pasteboard) Restore(any)        {}

type keyboard struct{}

func (keyboard) Paste() error { return errors.New("dictation: macOS only") }
func testKeyForV() int        { return 0 }
