//go:build darwin

package main

/*
#include <stdlib.h>
#include "dictation_learn_darwin.h"
*/
import "C"

import (
	"os"
	"strings"
	"unsafe"
)

// Test support for the correction watcher. cgo is not allowed in _test.go
// files, so the thin wrappers live here. They only create windows inside
// this process when called from tests.

// learnTestWanted reports whether the in-process AX test mode (main thread
// running NSApp) was requested.
func learnTestWanted() bool {
	if os.Getenv("SOURDINE_TEST_LEARN") == "1" {
		return true
	}
	for i, a := range os.Args {
		if (strings.HasSuffix(a, "test.run") && i+1 < len(os.Args) && strings.Contains(os.Args[i+1], "Learn")) ||
			strings.HasPrefix(a, "-test.run=") && strings.Contains(a, "Learn") {
			return true
		}
	}
	return false
}

func learnTestRunLoop() { C.sdLearnTestRun() }

func learnTestNewWindow(secure bool) unsafe.Pointer {
	k := C.int(0)
	if secure {
		k = 1
	}
	return C.sdLearnTestNew(k)
}

func learnTestInsert(w unsafe.Pointer, s string) {
	cs := C.CString(s)
	defer C.free(unsafe.Pointer(cs))
	C.sdLearnTestInsert(w, cs)
}

func learnTestReplace(w unsafe.Pointer, loc, n int, s string) {
	cs := C.CString(s)
	defer C.free(unsafe.Pointer(cs))
	C.sdLearnTestReplace(w, C.long(loc), C.long(n), cs)
}

func learnTestClose(w unsafe.Pointer) { C.sdLearnTestClose(w) }
