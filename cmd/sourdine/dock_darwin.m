// dock_darwin.m: AppKit side of "Dock at top", and of Sourdine being an
// accessory (menu bar) app that never steals focus from a call.
//
// Fyne cannot place windows, so once the borderless Fyne window is shown we
// find its NSWindow by title and make it a docked bar:
//   - frame at the saved position (default: top centre of the primary screen, just below the menu bar)
//     (recomputed when screens change);
//   - status-bar level, on every Space and over full-screen apps, ignored by
//     window cycling, not hidden by Cmd+H or on deactivation;
//   - transparent window background + rounded, clipped content layer;
//   - non-activating, like an NSPanel: it is shown with
//     orderFrontRegardless and a click on it does not activate Sourdine,
//     so Zoom/Meet keep the focus (see makeNonActivating). Hover works
//     without key status thanks to an always-active tracking area.
//
// Every AppKit call runs on the main queue (dispatch_async). The window is
// looked up by window number / title each time, never cached as a pointer,
// so a window closed by Fyne cannot leave us with a dangling reference.

#import <Cocoa/Cocoa.h>
#import <QuartzCore/QuartzCore.h>
#import <objc/runtime.h>
#import <objc/message.h>
#include <stdlib.h>
#include "dock_darwin.h"

static NSString *gTitle;      // retained
static NSInteger gWinNum = -1;
static CGFloat gW, gH, gRadius;
static NSPoint gOrigin;       // saved bottom-left corner (screen coordinates)
static BOOL gHasOrigin;       // gOrigin is set (dragged or restored); else default
static BOOL gLoaded;          // gOrigin was read from NSUserDefaults
static BOOL gDragging;
static NSPoint gDragMouse0, gDragOrigin0;
static id gObserver;          // screen-change observer, retained

static const CGFloat kTopGap = 6;   // gap below the menu bar
static const CGFloat kSideGap = 8;  // min gap to the screen edges

static NSWindow *dockWindow(void) {
	if (gTitle == nil) return nil;
	if (gWinNum >= 0) {
		NSWindow *w = [NSApp windowWithWindowNumber:gWinNum];
		if (w != nil && [[w title] isEqualToString:gTitle]) return w;
	}
	for (NSWindow *w in [NSApp windows]) {
		if ([[w title] isEqualToString:gTitle]) {
			gWinNum = [w windowNumber];
			return w;
		}
	}
	return nil;
}

// The primary screen holds the menu bar (and the notch, if any).
static NSScreen *dockScreen(void) {
	NSArray<NSScreen *> *all = [NSScreen screens];
	return all.count > 0 ? all[0] : [NSScreen mainScreen];
}

// The position survives relaunches in NSUserDefaults, as a point string.
static NSString *const kOriginKey = @"SourdineDockOrigin";

static void loadOrigin(void) {
	if (gLoaded) return;
	gLoaded = YES;
	NSString *s = [[NSUserDefaults standardUserDefaults] stringForKey:kOriginKey];
	if (s == nil) return;
	NSPoint p = NSPointFromString(s);
	if (!isfinite(p.x) || !isfinite(p.y)) return;
	gOrigin = p;
	gHasOrigin = YES;
}

static void saveOrigin(void) {
	if (!gHasOrigin) return;
	[[NSUserDefaults standardUserDefaults] setObject:NSStringFromPoint(gOrigin) forKey:kOriginKey];
}

// clampOrigin keeps the bar inside the visible frame of sc.
static NSPoint clampOrigin(NSPoint o, NSScreen *sc) {
	NSRect vis = sc.visibleFrame;
	CGFloat minX = NSMinX(vis), maxX = NSMaxX(vis) - gW;
	CGFloat minY = NSMinY(vis), maxY = NSMaxY(vis) - gH;
	if (maxX < minX) maxX = minX;
	if (maxY < minY) maxY = minY;
	if (o.x < minX) o.x = minX;
	if (o.x > maxX) o.x = maxX;
	if (o.y < minY) o.y = minY;
	if (o.y > maxY) o.y = maxY;
	return o;
}

// The screen whose frame holds the point p, or nil.
static NSScreen *screenAt(NSPoint p) {
	for (NSScreen *s in [NSScreen screens]) {
		if (NSPointInRect(p, s.frame)) return s;
	}
	return nil;
}

static NSPoint defaultOrigin(void) {
	NSScreen *sc = dockScreen();
	NSRect full = sc.frame, vis = sc.visibleFrame;
	return clampOrigin(NSMakePoint(NSMidX(full) - gW / 2, NSMaxY(vis) - gH - kTopGap), sc);
}

// dockFrame is the saved position clamped to the screen it is on, or the
// default (top centre of the primary screen) when there is none or it is on
// no current screen (display unplugged). Never changes the saved position.
static NSRect dockFrame(void) {
	loadOrigin();
	NSPoint o = defaultOrigin();
	if (gHasOrigin) {
		NSScreen *sc = screenAt(NSMakePoint(gOrigin.x + gW / 2, gOrigin.y + gH / 2));
		if (sc != nil) o = clampOrigin(gOrigin, sc);
	}
	return NSMakeRect(round(o.x), round(o.y), gW, gH);
}

static void place(NSWindow *w) {
	[w setFrame:dockFrame() display:YES];
}

// --- non-activating dock window ---------------------------------------
//
// GLFW creates a plain NSWindow (class GLFWWindow). Two things make it
// behave like a non-activating NSPanel without replacing the window:
//  1. _setPreventsActivation:YES (NSWindow, private, guarded): the window
//     server no longer activates Sourdine when the window is clicked.
//  2. _isNonactivatingPanel answers YES for this window only, so AppKit's
//     own click handling does not activate the app either. The override is
//     added to the GLFWWindow class (not by switching the window's class:
//     that breaks key-value observing and crashed on quit) and only
//     answers YES for windows tagged with kDockTag.

static char kDockTag;
typedef BOOL (*boolGetter)(id, SEL);
static boolGetter gSuperIsNonactivating;

static BOOL dockIsNonactivating(id self, SEL _cmd) {
	if (objc_getAssociatedObject(self, &kDockTag) != nil) return YES;
	return gSuperIsNonactivating != NULL ? gSuperIsNonactivating(self, _cmd) : NO;
}

static void installNonactivatingOverride(Class cls) {
	static BOOL done = NO;
	if (done || cls == Nil) return;
	SEL sel = NSSelectorFromString(@"_isNonactivatingPanel");
	Method m = class_getInstanceMethod([NSWindow class], sel);
	if (m == NULL) return; // AppKit changed: skip (clicks may activate)
	gSuperIsNonactivating = (boolGetter)method_getImplementation(m);
	// Adds the override to cls only; fails harmlessly if cls already has one.
	class_addMethod(cls, sel, (IMP)dockIsNonactivating, method_getTypeEncoding(m));
	done = YES;
}

static BOOL isDockWindow(NSWindow *w) {
	return objc_getAssociatedObject(w, &kDockTag) != nil;
}

// gNonActivating reports what makeNonActivating achieved (for the log).
static int gNonActivating = 0; // 0 unknown, 1 both, 2 prevents-activation only, -1 failed

static void makeNonActivating(NSWindow *w) {
	objc_setAssociatedObject(w, &kDockTag, @YES, OBJC_ASSOCIATION_RETAIN_NONATOMIC);
	Class glfw = objc_getClass("GLFWWindow");
	if (glfw != Nil && [w isKindOfClass:glfw]) installNonactivatingOverride(glfw);
	SEL setPrevents = NSSelectorFromString(@"_setPreventsActivation:");
	if ([w respondsToSelector:setPrevents]) {
		((void (*)(id, SEL, BOOL))objc_msgSend)(w, setPrevents, YES);
	}
	// Read both flags back.
	SEL prevents = NSSelectorFromString(@"_preventsActivation");
	SEL nonact = NSSelectorFromString(@"_isNonactivatingPanel");
	BOOL p = [w respondsToSelector:prevents] && ((BOOL (*)(id, SEL))objc_msgSend)(w, prevents);
	BOOL n = [w respondsToSelector:nonact] && ((BOOL (*)(id, SEL))objc_msgSend)(w, nonact);
	gNonActivating = (p && n) ? 1 : (p ? 2 : -1);

	// Hover feedback even when the window is not key (GLFW's own tracking
	// area is only active in the key window).
	NSView *v = w.contentView;
	BOOL has = NO;
	for (NSTrackingArea *a in v.trackingAreas) {
		if (a.options & NSTrackingActiveAlways) { has = YES; break; }
	}
	if (!has) {
		NSTrackingArea *a = [[NSTrackingArea alloc]
			initWithRect:NSZeroRect
			     options:NSTrackingMouseEnteredAndExited | NSTrackingMouseMoved |
			             NSTrackingActiveAlways | NSTrackingInVisibleRect
			       owner:v
			    userInfo:nil];
		[v addTrackingArea:a];
		[a release];
	}
}

static void style(NSWindow *w) {
	makeNonActivating(w);
	w.level = NSStatusWindowLevel;
	w.collectionBehavior = NSWindowCollectionBehaviorCanJoinAllSpaces |
	                       NSWindowCollectionBehaviorStationary |
	                       NSWindowCollectionBehaviorFullScreenAuxiliary |
	                       NSWindowCollectionBehaviorIgnoresCycle;
	w.hidesOnDeactivate = NO;
	w.canHide = NO;
	w.movable = NO; // we move it ourselves (free drag, see sdDockDragMove)
	w.opaque = NO;
	w.backgroundColor = [NSColor clearColor];
	w.hasShadow = YES;
	NSView *v = w.contentView;
	v.wantsLayer = YES;
	v.layer.cornerRadius = gRadius;
	v.layer.masksToBounds = YES;
	if (@available(macOS 10.15, *)) {
		v.layer.cornerCurve = kCACornerCurveContinuous;
	}
	[w invalidateShadow];
}

static void observeScreens(void) {
	if (gObserver != nil) return;
	gObserver = [[[NSNotificationCenter defaultCenter]
		addObserverForName:NSApplicationDidChangeScreenParametersNotification
		            object:nil
		             queue:[NSOperationQueue mainQueue]
		        usingBlock:^(NSNotification *n) {
			NSWindow *w = dockWindow();
			if (w != nil) place(w);
		}] retain];
}

// attach styles and places the window; Fyne may still be creating it, so
// retry for up to ~2 s.
static void attach(int triesLeft) {
	NSWindow *w = dockWindow();
	if (w == nil) {
		if (triesLeft > 0) {
			dispatch_after(dispatch_time(DISPATCH_TIME_NOW, 100 * NSEC_PER_MSEC),
			               dispatch_get_main_queue(), ^{ attach(triesLeft - 1); });
		}
		return;
	}
	style(w);
	place(w);
	[w orderFrontRegardless]; // visible without activating the app
	observeScreens();
}

void sdDockAttach(const char *title, double width, double height, double radius) {
	NSString *t = [[NSString alloc] initWithUTF8String:title];
	dispatch_async(dispatch_get_main_queue(), ^{
		if (gTitle != nil && ![gTitle isEqualToString:t]) gWinNum = -1;
		[gTitle release];
		gTitle = t; // ownership moves to gTitle
		gW = width;
		gH = height;
		gRadius = radius;
		attach(20);
	});
}

// sdDockDragMove moves the bar by the mouse displacement since the drag
// started (no jump), clamped to the screen under the mouse.
void sdDockDragMove(void) {
	dispatch_async(dispatch_get_main_queue(), ^{
		NSWindow *w = dockWindow();
		if (w == nil) return;
		NSPoint mouse = [NSEvent mouseLocation]; // screen coordinates
		if (!gDragging) {
			gDragging = YES;
			gDragMouse0 = mouse;
			gDragOrigin0 = w.frame.origin;
		}
		NSPoint o = NSMakePoint(gDragOrigin0.x + (mouse.x - gDragMouse0.x),
		                        gDragOrigin0.y + (mouse.y - gDragMouse0.y));
		NSScreen *sc = screenAt(mouse);
		if (sc == nil) sc = w.screen != nil ? w.screen : dockScreen();
		o = clampOrigin(o, sc);
		gOrigin = NSMakePoint(round(o.x), round(o.y));
		gHasOrigin = YES;
		[w setFrame:NSMakeRect(gOrigin.x, gOrigin.y, gW, gH) display:YES];
	});
}

// sdDockDragEnd ends the drag and remembers the position.
void sdDockDragEnd(void) {
	dispatch_async(dispatch_get_main_queue(), ^{
		if (gDragging) saveOrigin();
		gDragging = NO;
	});
}

int sdDockNonActivating(void) { return gNonActivating; }

// sdSetAccessory makes Sourdine an accessory app: no Dock icon, no menu
// bar of its own, and never activated just because a window appears.
void sdSetAccessory(void) {
	dispatch_async(dispatch_get_main_queue(), ^{
		[NSApp setActivationPolicy:NSApplicationActivationPolicyAccessory];
	});
}

// sdYieldFocus gives the focus back to the previous app (after the
// settings window is closed), unless another Sourdine window is key.
void sdYieldFocus(void) {
	dispatch_async(dispatch_get_main_queue(), ^{
		if (![NSApp isActive]) return;
		for (NSWindow *w in [NSApp windows]) {
			if (w.isVisible && w.isKeyWindow && !isDockWindow(w)) return;
		}
		[NSApp deactivate];
	});
}

// sdStyleWindow gives the settings window (found by title) a dark,
// transparent title bar that blends into the content: the traffic lights
// sit on the Base colour (r,g,b), as in Linear or Raycast. Idempotent.
void sdStyleWindow(const char *title, double r, double g, double b) {
	NSString *t = [[NSString alloc] initWithUTF8String:title];
	dispatch_async(dispatch_get_main_queue(), ^{
		for (NSWindow *w in [NSApp windows]) {
			if (![[w title] isEqualToString:t] || isDockWindow(w)) continue;
			w.appearance = [NSAppearance appearanceNamed:NSAppearanceNameDarkAqua];
			w.titlebarAppearsTransparent = YES;
			w.titleVisibility = NSWindowTitleHidden;
			w.backgroundColor = [NSColor colorWithSRGBRed:r green:g blue:b alpha:1];
		}
		[t release];
	});
}

// sdLimitWindow keeps the main window (found by title) between a minimum
// and a maximum content size. GLFW resets contentMaxSize whenever Fyne
// re-applies its own min size, so the limits are set again at the start
// of every live resize and after every resize. Programmatic sizes past
// the maximum are clamped on the Go side (settingsView.clamp).
// Idempotent: observers are installed once per window.
static NSSize gWinMin, gWinMax;
static NSMutableSet *gLimited; // window numbers with observers

static void applyLimits(NSWindow *w) {
	w.contentMinSize = gWinMin;
	w.contentMaxSize = gWinMax;
}

void sdLimitWindow(const char *title, double minW, double minH, double maxW, double maxH) {
	NSString *t = [[NSString alloc] initWithUTF8String:title];
	dispatch_async(dispatch_get_main_queue(), ^{
		gWinMin = NSMakeSize(minW, minH);
		gWinMax = NSMakeSize(maxW, maxH);
		if (!gLimited) gLimited = [[NSMutableSet alloc] init];
		for (NSWindow *w in [NSApp windows]) {
			if (![[w title] isEqualToString:t] || isDockWindow(w)) continue;
			applyLimits(w);
			NSNumber *key = @([w windowNumber]);
			if ([gLimited containsObject:key]) continue;
			[gLimited addObject:key];
			NSNotificationCenter *nc = [NSNotificationCenter defaultCenter];
			[nc addObserverForName:NSWindowWillStartLiveResizeNotification object:w queue:nil
				usingBlock:^(NSNotification *n) { applyLimits((NSWindow *)n.object); }];
			[nc addObserverForName:NSWindowDidResizeNotification object:w queue:nil
				usingBlock:^(NSNotification *n) { applyLimits((NSWindow *)n.object); }];
		}
		[t release];
	});
}

// ---- Reopen + status item diagnostics -------------------------------------

#import <objc/runtime.h>

extern void goSdReopen(void);

static BOOL sdReopen(id self, SEL _cmd, NSApplication *app, BOOL hasVisible) {
	goSdReopen();
	return NO;
}

// sdInstallReopenHandler makes a second launch of Sourdine (double-click in
// Finder, Spotlight, Launchpad) open the settings window. macOS does not
// start a second copy: it sends "reopen" to the running app's delegate.
void sdInstallReopenHandler(void) {
	dispatch_async(dispatch_get_main_queue(), ^{
		id del = [NSApp delegate];
		if (del == nil) { NSLog(@"sourdine: no app delegate, reopen not handled"); return; }
		Class cls = [del class];
		SEL sel = @selector(applicationShouldHandleReopen:hasVisibleWindows:);
		const char *types = "c@:@c";
		if (!class_addMethod(cls, sel, (IMP)sdReopen, types)) {
			class_replaceMethod(cls, sel, (IMP)sdReopen, types);
		}
	});
}

// sdLogStatusItems logs the menu bar item windows of this app, to tell a
// missing item from one hidden (behind the notch or a full menu bar).
void sdLogStatusItems(void) {
	dispatch_async(dispatch_get_main_queue(), ^{
		int n = 0;
		for (NSWindow *w in [NSApp windows]) {
			NSString *cls = NSStringFromClass([w class]);
			if ([cls rangeOfString:@"StatusBar"].location == NSNotFound) continue;
			n++;
			NSRect f = w.frame;
			NSLog(@"sourdine: menu bar item %@ x=%.0f y=%.0f w=%.0f visible=%d onActiveSpace=%d occluded=%d",
				cls, f.origin.x, f.origin.y, f.size.width, w.isVisible, w.isOnActiveSpace,
				!(w.occlusionState & NSWindowOcclusionStateVisible));
		}
		NSLog(@"sourdine: %d menu bar item window(s)", n);
	});
}

// ---- Dictation pill ---------------------------------------------------------
//
// The recording pill is a second borderless Fyne window, made non-activating
// with the same technique as the dock bar (makeNonActivating) and click-
// through. It sits at the bottom centre of the screen the mouse is on.
// Shown and hidden with orderFront/orderOut: the Fyne window itself stays
// "shown", because showing it again would activate the app.

#include "dictation_darwin.h"

static NSString *gPillTitle;
static CGFloat gPillW, gPillH, gPillRadius;

static NSWindow *pillWindow(void) {
	if (gPillTitle == nil) return nil;
	for (NSWindow *w in [NSApp windows]) {
		if ([[w title] isEqualToString:gPillTitle]) return w;
	}
	return nil;
}

static void pillPlace(NSWindow *w) {
	NSPoint m = [NSEvent mouseLocation];
	NSScreen *sc = nil;
	for (NSScreen *s in [NSScreen screens]) {
		if (NSPointInRect(m, s.frame)) { sc = s; break; }
	}
	if (sc == nil) sc = [NSScreen mainScreen];
	NSRect vis = sc.visibleFrame;
	CGFloat x = NSMidX(vis) - gPillW / 2, y = NSMinY(vis) + 28;
	[w setFrame:NSMakeRect(round(x), round(y), gPillW, gPillH) display:YES];
}

static void pillAttach(int triesLeft) {
	NSWindow *w = pillWindow();
	if (w == nil) {
		if (triesLeft > 0) {
			dispatch_after(dispatch_time(DISPATCH_TIME_NOW, 50 * NSEC_PER_MSEC),
			               dispatch_get_main_queue(), ^{ pillAttach(triesLeft - 1); });
		}
		return;
	}
	makeNonActivating(w);
	w.level = NSPopUpMenuWindowLevel;
	w.collectionBehavior = NSWindowCollectionBehaviorCanJoinAllSpaces |
	                       NSWindowCollectionBehaviorStationary |
	                       NSWindowCollectionBehaviorFullScreenAuxiliary |
	                       NSWindowCollectionBehaviorIgnoresCycle;
	w.hidesOnDeactivate = NO;
	w.canHide = NO;
	w.movable = NO;
	w.ignoresMouseEvents = YES;
	w.opaque = NO;
	w.backgroundColor = [NSColor clearColor];
	w.hasShadow = YES;
	NSView *v = w.contentView;
	v.wantsLayer = YES;
	v.layer.cornerRadius = gPillRadius;
	v.layer.masksToBounds = YES;
	if (@available(macOS 10.15, *)) v.layer.cornerCurve = kCACornerCurveContinuous;
	[w invalidateShadow];
	pillPlace(w);
	w.alphaValue = 0; // the animation fades it in
	[w orderFrontRegardless];
}

void sdPillAttach(const char *title, double width, double height, double radius) {
	NSString *t = [[NSString alloc] initWithUTF8String:title];
	dispatch_async(dispatch_get_main_queue(), ^{
		[gPillTitle release];
		gPillTitle = t;
		gPillW = width;
		gPillH = height;
		gPillRadius = radius;
		pillAttach(40);
	});
}

void sdPillShow(void) {
	dispatch_async(dispatch_get_main_queue(), ^{
		NSWindow *w = pillWindow();
		if (w == nil) return;
		pillPlace(w);
		[w orderFrontRegardless];
	});
}

void sdPillHide(void) {
	dispatch_async(dispatch_get_main_queue(), ^{
		NSWindow *w = pillWindow();
		if (w != nil) [w orderOut:nil];
	});
}

void sdPillAlpha(double a) {
	dispatch_async(dispatch_get_main_queue(), ^{
		NSWindow *w = pillWindow();
		if (w != nil) w.alphaValue = a;
	});
}
