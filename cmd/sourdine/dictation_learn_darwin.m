#import <Cocoa/Cocoa.h>
#import <ApplicationServices/ApplicationServices.h>
#include <stdlib.h>
#include <string.h>
#include "dictation_learn_darwin.h"

static AXUIElementRef learnFocused(int pid) {
	AXUIElementRef root = pid > 0 ? AXUIElementCreateApplication((pid_t)pid)
	                              : AXUIElementCreateSystemWide();
	if (!root) return NULL;
	AXUIElementSetMessagingTimeout(root, 0.5f);
	CFTypeRef f = NULL;
	AXError e = AXUIElementCopyAttributeValue(root, kAXFocusedUIElementAttribute, &f);
	CFRelease(root);
	if (e != kAXErrorSuccess || !f) return NULL;
	if (CFGetTypeID(f) != AXUIElementGetTypeID()) { CFRelease(f); return NULL; }
	return (AXUIElementRef)f;
}

static int learnIsSecure(AXUIElementRef el) {
	int secure = 0;
	CFTypeRef v = NULL;
	if (AXUIElementCopyAttributeValue(el, kAXRoleAttribute, &v) == kAXErrorSuccess && v) {
		if (CFGetTypeID(v) == CFStringGetTypeID() &&
		    CFStringCompare((CFStringRef)v, CFSTR("AXSecureTextField"), 0) == kCFCompareEqualTo) secure = 1;
		CFRelease(v);
	}
	v = NULL;
	if (!secure && AXUIElementCopyAttributeValue(el, kAXSubroleAttribute, &v) == kAXErrorSuccess && v) {
		if (CFGetTypeID(v) == CFStringGetTypeID() &&
		    CFStringCompare((CFStringRef)v, CFSTR("AXSecureTextField"), 0) == kCFCompareEqualTo) secure = 1;
		CFRelease(v);
	}
	return secure;
}

void *sdLearnFocus(int pid, int *secure) {
	AXUIElementRef el = learnFocused(pid);
	if (!el) return NULL;
	if (secure) *secure = learnIsSecure(el);
	return (void *)el;
}

char *sdLearnValue(void *p, long *caret) {
	AXUIElementRef el = (AXUIElementRef)p;
	if (caret) *caret = -1;
	if (!el || learnIsSecure(el)) return NULL; // never read secure fields
	CFTypeRef v = NULL;
	if (AXUIElementCopyAttributeValue(el, kAXValueAttribute, &v) != kAXErrorSuccess || !v) return NULL;
	if (CFGetTypeID(v) != CFStringGetTypeID()) { CFRelease(v); return NULL; }
	char *out = NULL;
	@autoreleasepool {
	NSString *s = (__bridge NSString *)v;
	out = strdup([s UTF8String] ?: "");
	if (caret) {
		CFTypeRef r = NULL;
		if (AXUIElementCopyAttributeValue(el, kAXSelectedTextRangeAttribute, &r) == kAXErrorSuccess && r) {
			CFRange rng;
			if (CFGetTypeID(r) == AXValueGetTypeID() &&
			    AXValueGetValue((AXValueRef)r, (AXValueType)kAXValueCFRangeType, &rng) &&
			    rng.location >= 0 && (NSUInteger)(rng.location + rng.length) <= s.length) {
				NSUInteger end = (NSUInteger)(rng.location + rng.length);
				*caret = (long)([[s substringToIndex:end] lengthOfBytesUsingEncoding:NSUTF32StringEncoding] / 4);
			}
			CFRelease(r);
		}
	}
	}
	CFRelease(v);
	return out;
}

int sdLearnSame(void *p, int pid) {
	AXUIElementRef cur = learnFocused(pid);
	if (!cur) return 0;
	int same = CFEqual(cur, (AXUIElementRef)p) ? 1 : 0;
	CFRelease(cur);
	return same;
}

void sdLearnRelease(void *p) { if (p) CFRelease((CFTypeRef)p); }

// ---- test support: an in-process window with a text view (programmatic
// edits only, no keystrokes). Used by dictation_learn_darwin_test.go. ----

void sdLearnTestRun(void) {
	@autoreleasepool {
		[NSApplication sharedApplication];
		[NSApp setActivationPolicy:NSApplicationActivationPolicyAccessory];
		[NSApp run];
	}
}

// kind 0: NSTextView, 1: NSSecureTextField. Returns the retained window.
void *sdLearnTestNew(int kind) {
	__block NSWindow *w = nil;
	dispatch_sync(dispatch_get_main_queue(), ^{
		NSRect fr = NSMakeRect(200, 200, 420, 160);
		w = [[NSWindow alloc] initWithContentRect:fr
		                                styleMask:NSWindowStyleMaskTitled
		                                  backing:NSBackingStoreBuffered
		                                    defer:NO];
		[w setReleasedWhenClosed:NO];
		NSView *v;
		if (kind == 1) {
			v = [[NSSecureTextField alloc] initWithFrame:NSMakeRect(10, 60, 400, 30)];
		} else {
			v = [[NSTextView alloc] initWithFrame:NSMakeRect(0, 0, 420, 160)];
		}
		[w setContentView:v];
		[w makeKeyAndOrderFront:nil];
		[NSApp activateIgnoringOtherApps:YES];
		[w makeFirstResponder:v];
	});
	return (void *)w;
}

// Insert like a paste would (at the selection), via the text input protocol.
void sdLearnTestInsert(void *win, const char *s) {
	NSString *str = [NSString stringWithUTF8String:s];
	dispatch_sync(dispatch_get_main_queue(), ^{
		NSWindow *w = (NSWindow *)win;
		id r = [w firstResponder];
		if ([r respondsToSelector:@selector(insertText:replacementRange:)]) {
			[(NSTextView *)r insertText:str replacementRange:NSMakeRange(NSNotFound, 0)];
		} else if ([r isKindOfClass:[NSText class]]) {
			[(NSText *)r insertText:str];
		}
	});
}

// Replace a range of the text view's content programmatically.
void sdLearnTestReplace(void *win, long loc, long len, const char *s) {
	NSString *str = [NSString stringWithUTF8String:s];
	dispatch_sync(dispatch_get_main_queue(), ^{
		NSTextView *tv = (NSTextView *)[(NSWindow *)win contentView];
		[[tv textStorage] replaceCharactersInRange:NSMakeRange((NSUInteger)loc, (NSUInteger)len) withString:str];
	});
}

void sdLearnTestClose(void *win) {
	dispatch_sync(dispatch_get_main_queue(), ^{
		[(NSWindow *)win orderOut:nil];
		[(NSWindow *)win close];
		[(NSWindow *)win release];
	});
}
