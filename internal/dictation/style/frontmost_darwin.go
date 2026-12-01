//go:build darwin

package style

/*
#cgo CFLAGS: -x objective-c -fobjc-arc
#cgo LDFLAGS: -framework AppKit
#import <AppKit/AppKit.h>
#include <stdlib.h>

static char *sdFrontmostBundleID(void) {
	@autoreleasepool {
		NSRunningApplication *a = [[NSWorkspace sharedWorkspace] frontmostApplication];
		NSString *b = a.bundleIdentifier;
		if (b == nil) return NULL;
		return strdup([b UTF8String]);
	}
}
*/
import "C"

import "unsafe"

// FrontmostBundleID returns the bundle id of the frontmost application.
func FrontmostBundleID() string {
	p := C.sdFrontmostBundleID()
	if p == nil {
		return ""
	}
	defer C.free(unsafe.Pointer(p))
	return C.GoString(p)
}
