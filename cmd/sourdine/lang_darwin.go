//go:build darwin

package main

/*
#cgo LDFLAGS: -framework CoreFoundation
#include <CoreFoundation/CoreFoundation.h>

// sdPreferredLanguage writes the first macOS preferred language ("fr-FR")
// into buf; returns 0 when there is none.
static int sdPreferredLanguage(char *buf, int len) {
	int ok = 0;
	CFArrayRef langs = CFLocaleCopyPreferredLanguages();
	if (langs == NULL) return 0;
	if (CFArrayGetCount(langs) > 0) {
		CFStringRef l = (CFStringRef)CFArrayGetValueAtIndex(langs, 0);
		ok = CFStringGetCString(l, buf, len, kCFStringEncodingUTF8) ? 1 : 0;
	}
	CFRelease(langs);
	return ok;
}
*/
import "C"

import "unsafe"

// preferredLanguage is the first language of System Settings › General ›
// Language & Region (e.g. "fr-FR"), or "".
func preferredLanguage() string {
	var buf [64]C.char
	if C.sdPreferredLanguage(&buf[0], C.int(len(buf))) == 0 {
		return ""
	}
	return C.GoString((*C.char)(unsafe.Pointer(&buf[0])))
}
