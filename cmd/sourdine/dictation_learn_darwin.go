//go:build darwin

package main

/*
#cgo LDFLAGS: -framework Cocoa -framework ApplicationServices
#include <stdlib.h>
#include "dictation_learn_darwin.h"
*/
import "C"

import "unsafe"

// axLearnSource reads the focused text field through Accessibility
// (read-only). pid > 0 restricts focus lookups to one app (tests).
type axLearnSource struct {
	pid int
	el  unsafe.Pointer
}

func newLearnSource() learnSource { return &axLearnSource{} }

func (s *axLearnSource) Snapshot() (string, int, bool) {
	if s.el == nil {
		var secure C.int
		el := C.sdLearnFocus(C.int(s.pid), &secure)
		if el == nil {
			return "", -1, false
		}
		if secure != 0 {
			C.sdLearnRelease(el)
			return "", -1, false
		}
		s.el = el
	}
	v, caret, ok := s.read()
	return v, caret, ok
}

func (s *axLearnSource) read() (string, int, bool) {
	if s.el == nil {
		return "", -1, false
	}
	var caret C.long
	cs := C.sdLearnValue(s.el, &caret)
	if cs == nil {
		return "", -1, false
	}
	defer C.free(unsafe.Pointer(cs))
	return C.GoString(cs), int(caret), true
}

func (s *axLearnSource) Read() (string, bool, bool) {
	v, _, ok := s.read()
	if !ok {
		return "", false, false
	}
	return v, true, C.sdLearnSame(s.el, C.int(s.pid)) != 0
}

func (s *axLearnSource) Close() {
	if s.el != nil {
		C.sdLearnRelease(s.el)
		s.el = nil
	}
}
