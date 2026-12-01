// dictation_darwin.m: the macOS parts of push-to-talk dictation.
//
//   - hotkey: a CGEventTap on its own thread watches the modifier key
//     (Right Option, keycode 61) going down and up. It also sees Esc and
//     other keys while the hotkey is held, to cancel. Needs Accessibility.
//   - pasteboard: snapshot / set (marked transient so clipboard managers
//     skip it) / restore of the whole general pasteboard.
//   - paste: a synthesized Cmd+V posted at the HID tap; the frontmost app
//     keeps the focus because Sourdine never activates.

#import <Cocoa/Cocoa.h>
#import <ApplicationServices/ApplicationServices.h>
#import <Carbon/Carbon.h>
#include <pthread.h>
#include <stdatomic.h>
#include "dictation_darwin.h"

extern void goSdHotkey(int kind); // 1 down, 2 up, 3 Esc, 4 other key

// ---- Accessibility ---------------------------------------------------------

int sdAXTrusted(void) { return AXIsProcessTrusted() ? 1 : 0; }

// sdAXPrompt shows the system "wants to control this computer" dialog (once
// per code signature) and lists the app in the Accessibility pane.
void sdAXPrompt(void) {
	NSDictionary *opts = @{(__bridge NSString *)kAXTrustedCheckOptionPrompt: @YES};
	AXIsProcessTrustedWithOptions((__bridge CFDictionaryRef)opts);
}

// ---- Hotkey ----------------------------------------------------------------

static CFMachPortRef gTap;
static CFRunLoopRef gLoop;
static pthread_t gThread;
static int gKey = 61;                // kVK_RightOption
static CGEventFlags gKeyMask = 0x40; // NX_DEVICERALTKEYMASK
static atomic_int gHeld;             // the hotkey is down
static atomic_int gBusy;             // a dictation is running (Esc cancels it)
static atomic_int gRunning;

void sdHotkeyBusy(int busy) { atomic_store(&gBusy, busy); }

static CGEventRef tapCB(CGEventTapProxy proxy, CGEventType type, CGEventRef ev, void *ref) {
	switch (type) {
	case kCGEventTapDisabledByTimeout:
	case kCGEventTapDisabledByUserInput:
		if (gTap) CGEventTapEnable(gTap, true);
		if (atomic_exchange(&gHeld, 0)) goSdHotkey(2); // we may have missed the release
		return ev;
	case kCGEventFlagsChanged: {
		int code = (int)CGEventGetIntegerValueField(ev, kCGKeyboardEventKeycode);
		if (code != gKey) return ev;
		BOOL down = (CGEventGetFlags(ev) & gKeyMask) != 0;
		if (down && !atomic_exchange(&gHeld, 1)) goSdHotkey(1);
		else if (!down && atomic_exchange(&gHeld, 0)) goSdHotkey(2);
		return ev;
	}
	case kCGEventKeyDown: {
		int code = (int)CGEventGetIntegerValueField(ev, kCGKeyboardEventKeycode);
		int held = atomic_load(&gHeld), busy = atomic_load(&gBusy);
		if (code == 53 && (held || busy)) { // Esc: cancel, and the app does not see it
			goSdHotkey(3);
			return NULL;
		}
		if (held) goSdHotkey(4); // Option+key is a shortcut (accents...), not dictation
		return ev;
	}
	default:
		return ev;
	}
}

static void *tapThread(void *arg) {
	@autoreleasepool {
		gLoop = CFRunLoopGetCurrent();
		CFRunLoopSourceRef src = CFMachPortCreateRunLoopSource(kCFAllocatorDefault, gTap, 0);
		CFRunLoopAddSource(gLoop, src, kCFRunLoopCommonModes);
		CGEventTapEnable(gTap, true);
		atomic_store(&gRunning, 1);
		CFRunLoopRun();
		CFRunLoopRemoveSource(gLoop, src, kCFRunLoopCommonModes);
		CFRelease(src);
		atomic_store(&gRunning, 0);
	}
	return NULL;
}

// sdHotkeyStart installs the tap; 0 when Accessibility is not granted.
int sdHotkeyStart(int keycode) {
	if (atomic_load(&gRunning)) return 1;
	if (!AXIsProcessTrusted()) return 0;
	gKey = keycode;
	gKeyMask = 0x40; // right Option; other keys: add their device masks here
	CGEventMask mask = CGEventMaskBit(kCGEventFlagsChanged) | CGEventMaskBit(kCGEventKeyDown);
	gTap = CGEventTapCreate(kCGSessionEventTap, kCGHeadInsertEventTap, kCGEventTapOptionDefault,
	                        mask, tapCB, NULL);
	if (gTap == NULL) return 0;
	atomic_store(&gHeld, 0);
	if (pthread_create(&gThread, NULL, tapThread, NULL) != 0) {
		CFRelease(gTap);
		gTap = NULL;
		return 0;
	}
	return 1;
}

void sdHotkeyStop(void) {
	if (!atomic_load(&gRunning) && gTap == NULL) return;
	if (gTap) CGEventTapEnable(gTap, false);
	if (gLoop) CFRunLoopStop(gLoop);
	pthread_join(gThread, NULL);
	if (gTap) { CFMachPortInvalidate(gTap); CFRelease(gTap); gTap = NULL; }
	gLoop = NULL;
	atomic_store(&gHeld, 0);
}

// ---- Paste -----------------------------------------------------------------

// keyForV finds the key code that types "v" in the current layout (9 on
// QWERTY/AZERTY; elsewhere on Dvorak, Colemak...), so Cmd+V is right.
static CGKeyCode keyForV(void) {
	CGKeyCode found = 9;
	TISInputSourceRef src = TISCopyCurrentASCIICapableKeyboardLayoutInputSource();
	if (src == NULL) return found;
	CFDataRef data = (CFDataRef)TISGetInputSourceProperty(src, kTISPropertyUnicodeKeyLayoutData);
	if (data != NULL) {
		const UCKeyboardLayout *layout = (const UCKeyboardLayout *)CFDataGetBytePtr(data);
		for (CGKeyCode k = 0; k < 128; k++) {
			UInt32 dead = 0;
			UniChar ch[4];
			UniCharCount n = 0;
			if (UCKeyTranslate(layout, k, kUCKeyActionDown, 0, LMGetKbdType(),
			                   kUCKeyTranslateNoDeadKeysBit, &dead, 4, &n, ch) == noErr &&
			    n == 1 && ch[0] == 'v') {
				found = k;
				break;
			}
		}
	}
	CFRelease(src);
	return found;
}

// sdPaste presses Cmd+V. -1: no Accessibility, -2: events could not be made.
static int pasteOnMain(void);

// sdPaste runs on the main thread: keyboard-layout (TIS) lookups and event
// posting are main-thread APIs in a running NSApplication.
int sdPaste(void) {
	if ([NSThread isMainThread]) return pasteOnMain();
	__block int rc = 0;
	dispatch_sync(dispatch_get_main_queue(), ^{ rc = pasteOnMain(); });
	return rc;
}

static int pasteOnMain(void) {
	if (!AXIsProcessTrusted()) return -1;
	CGEventSourceRef src = CGEventSourceCreate(kCGEventSourceStatePrivate);
	CGKeyCode v = keyForV();
	CGEventRef down = CGEventCreateKeyboardEvent(src, v, true);
	CGEventRef up = CGEventCreateKeyboardEvent(src, v, false);
	int rc = 0;
	if (down == NULL || up == NULL) {
		rc = -2;
	} else {
		// Command only: whatever modifier the user still holds is not part of it.
		CGEventSetFlags(down, kCGEventFlagMaskCommand);
		CGEventSetFlags(up, kCGEventFlagMaskCommand);
		CGEventPost(kCGHIDEventTap, down);
		CGEventPost(kCGHIDEventTap, up);
	}
	if (down) CFRelease(down);
	if (up) CFRelease(up);
	if (src) CFRelease(src);
	return rc;
}

// ---- Pasteboard ------------------------------------------------------------

// sdPBSnapshot copies every item of the general pasteboard, every type:
// an array of {type: data} dictionaries. Returned retained.
void *sdPBSnapshot(void) {
	@autoreleasepool {
		NSMutableArray *items = [[NSMutableArray alloc] init];
		for (NSPasteboardItem *it in [[NSPasteboard generalPasteboard] pasteboardItems]) {
			NSMutableDictionary *d = [NSMutableDictionary dictionary];
			for (NSPasteboardType t in [it types]) {
				NSData *data = [it dataForType:t];
				if (data != nil) d[t] = data;
			}
			if (d.count > 0) [items addObject:d];
		}
		return items;
	}
}

// sdPBSetText replaces the pasteboard with text, flagged transient so
// clipboard managers do not record it. Returns the new change count.
int sdPBSetText(const char *text) {
	@autoreleasepool {
		NSPasteboard *pb = [NSPasteboard generalPasteboard];
		NSString *s = [NSString stringWithUTF8String:text];
		NSPasteboardItem *it = [[[NSPasteboardItem alloc] init] autorelease];
		[it setString:s forType:NSPasteboardTypeString];
		[it setData:[NSData data] forType:@"org.nspasteboard.TransientType"];
		[it setData:[NSData data] forType:@"org.nspasteboard.AutoGeneratedType"];
		[pb clearContents];
		[pb writeObjects:@[it]];
		return (int)[pb changeCount];
	}
}

int sdPBChangeCount(void) { return (int)[[NSPasteboard generalPasteboard] changeCount]; }

void sdPBRestore(void *snap) {
	@autoreleasepool {
		NSArray *items = (NSArray *)snap;
		NSPasteboard *pb = [NSPasteboard generalPasteboard];
		[pb clearContents];
		NSMutableArray *out = [NSMutableArray array];
		for (NSDictionary *d in items) {
			NSPasteboardItem *it = [[[NSPasteboardItem alloc] init] autorelease];
			for (NSPasteboardType t in d) [it setData:d[t] forType:t];
			[out addObject:it];
		}
		if (out.count > 0) [pb writeObjects:out];
	}
}

void sdPBFree(void *snap) { [(NSArray *)snap release]; }

// ---- Reduce motion ----------------------------------------------------------

int sdReduceMotion(void) {
	return [[NSWorkspace sharedWorkspace] accessibilityDisplayShouldReduceMotion] ? 1 : 0;
}

int sdKeyForV(void) { return (int)keyForV(); }
