//go:build darwin && cgo

#import <AppKit/AppKit.h>
#import <ApplicationServices/ApplicationServices.h>
#import <dlfcn.h>

static bool wmIsWingman(pid_t pid, NSString *bundleID) {
    if ([bundleID isEqualToString:@"com.adrianliechti.wingman-agent"]) return true;
    NSRunningApplication *app = [NSRunningApplication runningApplicationWithProcessIdentifier:pid];
    return [app.executableURL isEqual:NSBundle.mainBundle.executableURL];
}

// Automation and Apple Events are not involved. On 27.3, the general
// AXIsProcessTrusted check may mean access to a different app entirely.
const char *wmControlPanel(void) {
    if (@available(macOS 27.3, *)) return "System & App Protection Override";
    if (@available(macOS 27.0, *)) return "Device Control & Data Access";
    return "Accessibility";
}

bool wmInputAllowed(pid_t pid, bool prompt) {
    @autoreleasepool {
        NSRunningApplication *app = [NSRunningApplication runningApplicationWithProcessIdentifier:pid];
        if (!app || wmIsWingman(pid, app.bundleIdentifier)) return false;
        NSMutableDictionary *options = [NSMutableDictionary dictionaryWithObject:@(prompt)
            forKey:(__bridge NSString *)kAXTrustedCheckOptionPrompt];
        if (@available(macOS 27.3, *)) {
            // Resolve the public key at runtime even when built with an older
            // SDK. Never substitute a general grant for a missing target key.
#ifdef __MAC_27_3
            CFStringRef key = kAXTrustedCheckOptionTargetBundleIdentifier;
#else
            CFStringRef const *symbol = dlsym(RTLD_DEFAULT, "kAXTrustedCheckOptionTargetBundleIdentifier");
            CFStringRef key = symbol ? *symbol : NULL;
#endif
            if (!key || !app.bundleIdentifier.length) return false;
            options[(__bridge NSString *)key] = app.bundleIdentifier;
            // The global post-event preflight can be false with Choose Apps.
            // All of our events go directly to this process via CGEventPostToPid.
            return AXIsProcessTrustedWithOptions((__bridge CFDictionaryRef)options);
        }
        if (!AXIsProcessTrustedWithOptions((__bridge CFDictionaryRef)options)) return false;
        return CGPreflightPostEventAccess() || (prompt && CGRequestPostEventAccess());
    }
}

// At display setup there is no recipient yet. On 27.3 even a single
// granted app suffices here. Recheck the exact app before each input.
bool wmDisplayControlAllowed(bool prompt) {
    @autoreleasepool {
        NSDictionary *options = @{(__bridge NSString *)kAXTrustedCheckOptionPrompt: @(prompt)};
        if (!AXIsProcessTrustedWithOptions((__bridge CFDictionaryRef)options)) return false;
        if (@available(macOS 27.3, *)) return true;
        return CGPreflightPostEventAccess() || (prompt && CGRequestPostEventAccess());
    }
}

static bool wmMatchesFrame(AXUIElementRef window, CGRect frame) {
    AXValueRef pos = NULL, size = NULL;
    CGRect bounds = CGRectZero;
    bool matches =
        AXUIElementCopyAttributeValue(window, kAXPositionAttribute, (CFTypeRef *)&pos) == kAXErrorSuccess &&
        AXUIElementCopyAttributeValue(window, kAXSizeAttribute, (CFTypeRef *)&size) == kAXErrorSuccess &&
        AXValueGetValue(pos, kAXValueTypeCGPoint, &bounds.origin) &&
        AXValueGetValue(size, kAXValueTypeCGSize, &bounds.size) &&
        CGRectEqualToRect(CGRectIntegral(bounds), frame);
    if (pos) CFRelease(pos);
    if (size) CFRelease(size);
    return matches;
}

// AX trust is advisory. Exercise the same window lookup used by activation
// without raising a document, changing focus or sending any input.
static AXUIElementRef wmCopyWindow(AXUIElementRef app, CGRect frame) {
    CFArrayRef windows = NULL;
    if (AXUIElementCopyAttributeValue(app, kAXWindowsAttribute, (CFTypeRef *)&windows) != kAXErrorSuccess)
        return NULL;
    AXUIElementRef match = NULL;
    for (CFIndex i = 0; i < CFArrayGetCount(windows); i++) {
        AXUIElementRef window = CFArrayGetValueAtIndex(windows, i);
        if (!wmMatchesFrame(window, frame)) continue;
        if (match) {
            match = NULL;
            break;
        }
        match = window;
    }
    if (match) CFRetain(match);
    CFRelease(windows);
    return match;
}

// The suggestions under a text field are a window of their own, in front of
// the one that keeps the focus. AppKit gives them no standard subrole.
static bool wmIsPopup(pid_t pid, CGRect frame) {
    AXUIElementRef app = AXUIElementCreateApplication(pid), focused = NULL;
    AXUIElementSetMessagingTimeout(app, 0.5);
    AXUIElementRef window = wmCopyWindow(app, frame);
    CFTypeRef subrole = NULL;
    bool popup = window &&
        AXUIElementCopyAttributeValue(window, kAXSubroleAttribute, &subrole) == kAXErrorSuccess &&
        CFEqual(subrole, kAXUnknownSubrole) &&
        AXUIElementCopyAttributeValue(app, kAXFocusedWindowAttribute, (CFTypeRef *)&focused) == kAXErrorSuccess &&
        !CFEqual(focused, window);
    if (subrole) CFRelease(subrole);
    if (focused) CFRelease(focused);
    if (window) CFRelease(window);
    CFRelease(app);
    return popup;
}

// Keep Wingman's windows in hit testing when macOS includes them in a
// display stream. They must never be selectable or receive input.
char *wmTargets(void) {
    @autoreleasepool {
        NSArray *list = CFBridgingRelease(CGWindowListCopyWindowInfo(
            kCGWindowListOptionOnScreenOnly | kCGWindowListExcludeDesktopElements, kCGNullWindowID));
        NSMutableArray *items = [NSMutableArray array];
        for (NSDictionary *entry in list) {
            if ([entry[(__bridge id)kCGWindowLayer] intValue] != 0) continue;
            NSNumber *pid = entry[(__bridge id)kCGWindowOwnerPID];
            if (!pid) continue;
            NSRunningApplication *app = [NSRunningApplication runningApplicationWithProcessIdentifier:pid.intValue];
            BOOL own = wmIsWingman(pid.intValue, app.bundleIdentifier);
            CGRect frame;
            if (!CGRectMakeWithDictionaryRepresentation((__bridge CFDictionaryRef)entry[(__bridge id)kCGWindowBounds], &frame)) continue;
            frame = CGRectIntegral(frame);
            NSString *owner = entry[(__bridge id)kCGWindowOwnerName];
            NSString *title = entry[(__bridge id)kCGWindowName];
            NSString *label = title.length ? [NSString stringWithFormat:@"%@ — %@", owner, title] : owner;
            // Keep occluding windows in hit testing, but never offer them
            // as targets or direct an event through them to another app.
            BOOL blocked = own || !app || app.activationPolicy != NSApplicationActivationPolicyRegular ||
                frame.size.width < 100 || frame.size.height < 60 || !label.length;
            BOOL floating = app.active && !own && wmIsPopup(pid.intValue, frame);
            [items addObject:@{@"id":entry[(__bridge id)kCGWindowNumber], @"pid":pid, @"label":label ?: @"",
                @"app":app.localizedName ?: owner ?: @"",
                @"own":@(own), @"active":@((BOOL)(app.active && !floating)), @"floating":@(floating), @"blocked":@(blocked), @"bounds":@{
                    @"Min":@{@"X":@(CGRectGetMinX(frame)), @"Y":@(CGRectGetMinY(frame))},
                    @"Max":@{@"X":@(CGRectGetMaxX(frame)), @"Y":@(CGRectGetMaxY(frame))}
                }}];
        }
        CGDirectDisplayID displays[32];
        uint32_t n = 0;
        if (CGGetActiveDisplayList(32, displays, &n) == kCGErrorSuccess) {
            for (uint32_t i = 0; i < n; i++) {
                CGDirectDisplayID display = displays[i];
                CGRect bounds = CGDisplayBounds(display);
                NSString *label = [NSString stringWithFormat:@"Display %u%@ · %.0f × %.0f", i + 1,
                    CGDisplayIsMain(display) ? @" (main)" : @"", bounds.size.width, bounds.size.height];
                [items addObject:@{@"display":@YES, @"id":@(display), @"label":label}];
            }
        }
        NSData *data = [NSJSONSerialization dataWithJSONObject:items options:0 error:nil];
        return data ? strndup(data.bytes, data.length) : NULL;
    }
}

// Match the owner as well as the window number. Input is restricted to the
// front window of the chosen process. Refuse a different window or a sheet.
// Suggestions in front of it are fine.
bool wmFrame(CGWindowID wid, pid_t pid, bool front, CGRect *rect) {
    @autoreleasepool {
        NSArray *list = CFBridgingRelease(CGWindowListCopyWindowInfo(
            kCGWindowListOptionOnScreenOnly | kCGWindowListExcludeDesktopElements, kCGNullWindowID));
        for (NSDictionary *entry in list) {
            if ([entry[(__bridge id)kCGWindowOwnerPID] intValue] != pid ||
                [entry[(__bridge id)kCGWindowLayer] intValue] != 0) continue;
            if ([entry[(__bridge id)kCGWindowNumber] unsignedIntValue] == wid) {
                if (!CGRectMakeWithDictionaryRepresentation((__bridge CFDictionaryRef)entry[(__bridge id)kCGWindowBounds], rect)) return false;
                *rect = CGRectIntegral(*rect);
                return true;
            }
            CGRect other;
            if (front && (!CGRectMakeWithDictionaryRepresentation((__bridge CFDictionaryRef)entry[(__bridge id)kCGWindowBounds], &other) ||
                          !wmIsPopup(pid, CGRectIntegral(other)))) return false;
        }
        return false;
    }
}

// A picker can select a second document in an app. Raise it only when
// unambiguous. The caller verifies the actual front CGWindowID and focused
// AX window after activation and before sending input.
void wmActivate(pid_t pid, CGRect frame, bool raise) {
    @autoreleasepool {
        AXUIElementRef app = AXUIElementCreateApplication(pid);
        AXUIElementSetMessagingTimeout(app, 0.5);
        if (raise) {
            AXUIElementRef match = wmCopyWindow(app, frame);
            if (!match) {
                CFRelease(app);
                return;
            }
            AXUIElementPerformAction(match, kAXRaiseAction);
            AXUIElementSetAttributeValue(match, kAXMainAttribute, kCFBooleanTrue);
            CFRelease(match);
        }
        AXUIElementSetAttributeValue(app, kAXFrontmostAttribute, kCFBooleanTrue);
        CFRelease(app);
    }
}

bool wmFocused(pid_t pid, CGRect frame) {
    @autoreleasepool {
        AXUIElementRef app = AXUIElementCreateApplication(pid);
        AXUIElementSetMessagingTimeout(app, 0.5);
        CFBooleanRef front = NULL;
        AXUIElementRef window = NULL;
        bool matches =
            AXUIElementCopyAttributeValue(app, kAXFrontmostAttribute, (CFTypeRef *)&front) == kAXErrorSuccess &&
            front == kCFBooleanTrue &&
            AXUIElementCopyAttributeValue(app, kAXFocusedWindowAttribute, (CFTypeRef *)&window) == kAXErrorSuccess &&
            (wmMatchesFrame(window, frame) || wmIsPopup(pid, frame));
        if (window) CFRelease(window);
        if (front) CFRelease(front);
        CFRelease(app);
        return matches;
    }
}

// An app owns the window of its Open and Save dialogs, but a system process
// draws them and is the only one to handle their input, through a hidden window
// with the same frame. Closed dialogs leave theirs behind, so use the newest.
// Returns 0 for any other window and -1 when the process is unclear.
int wmFileDialog(pid_t pid, CGRect frame, CGWindowID *wid, pid_t *service) {
    @autoreleasepool {
        AXUIElementRef app = AXUIElementCreateApplication(pid);
        AXUIElementSetMessagingTimeout(app, 0.5);
        AXUIElementRef window = NULL;
        CFTypeRef name = NULL;
        bool dialog =
            AXUIElementCopyAttributeValue(app, kAXFocusedWindowAttribute, (CFTypeRef *)&window) == kAXErrorSuccess &&
            (wmMatchesFrame(window, frame) || wmIsPopup(pid, frame)) &&
            AXUIElementCopyAttributeValue(window, kAXIdentifierAttribute, &name) == kAXErrorSuccess &&
            ([(__bridge id)name isEqual:@"open-panel"] || [(__bridge id)name isEqual:@"save-panel"]);
        if (name) CFRelease(name);
        if (window) CFRelease(window);
        CFRelease(app);
        if (!dialog) return 0;
        *wid = 0;
        *service = 0;
        NSArray *list = CFBridgingRelease(CGWindowListCopyWindowInfo(kCGWindowListOptionAll, kCGNullWindowID));
        for (NSDictionary *entry in list) {
            CGRect bounds;
            if (!CGRectMakeWithDictionaryRepresentation((__bridge CFDictionaryRef)entry[(__bridge id)kCGWindowBounds], &bounds) ||
                !CGRectEqualToRect(CGRectIntegral(bounds), frame)) continue;
            pid_t owner = [entry[(__bridge id)kCGWindowOwnerPID] intValue];
            if (![[NSRunningApplication runningApplicationWithProcessIdentifier:owner].bundleIdentifier
                    isEqualToString:@"com.apple.appkit.xpc.openAndSavePanelService"]) continue;
            if (*service && *service != owner) return -1;
            *service = owner;
            *wid = MAX(*wid, [entry[(__bridge id)kCGWindowNumber] unsignedIntValue]);
        }
        return *service ? 1 : -1;
    }
}

// AppKit routes process-directed mouse events through their window number.
// A bare CGEvent has none and arrives at the app with a nil NSEvent.window.
CGEventRef wmMouse(CGWindowID wid, CGEventType type, CGPoint local, CGMouseButton button, int count) {
    @autoreleasepool {
        // In the sending process the foreign window has no NSWindow object.
        // AppKit converts to Quartz using the main display's flipped Y axis.
        // Preserve the resulting window-relative point through delivery.
        local.y = CGDisplayBounds(CGMainDisplayID()).size.height - local.y;
        NSEvent *event = [NSEvent mouseEventWithType:(NSEventType)type location:local
            modifierFlags:0 timestamp:NSProcessInfo.processInfo.systemUptime windowNumber:wid
            context:nil eventNumber:0 clickCount:count pressure:1.0];
        CGEventRef mouse = event.CGEvent ? CGEventCreateCopy(event.CGEvent) : NULL;
        if (mouse) {
            CGEventSetIntegerValueField(mouse, kCGMouseEventButtonNumber, button);
        }
        return mouse;
    }
}

// Only mouse events can be created for a window. Turn one into a scroll event,
// since AppKit drops those that arrive without a window.
CGEventRef wmScroll(CGWindowID wid, CGPoint local, int32_t dx, int32_t dy) {
    CGEventRef event = wmMouse(wid, kCGEventMouseMoved, local, kCGMouseButtonLeft, 0);
    CGEventRef wheel = CGEventCreateScrollWheelEvent2(NULL, kCGScrollEventUnitPixel, 2, -dy, -dx, 0);
    if (event && wheel) {
        CGEventSetType(event, kCGEventScrollWheel);
        const CGEventField deltas[] = {
            kCGScrollWheelEventDeltaAxis1, kCGScrollWheelEventDeltaAxis2,
            kCGScrollWheelEventPointDeltaAxis1, kCGScrollWheelEventPointDeltaAxis2,
            kCGScrollWheelEventIsContinuous,
        };
        for (size_t i = 0; i < sizeof deltas / sizeof *deltas; i++)
            CGEventSetIntegerValueField(event, deltas[i], CGEventGetIntegerValueField(wheel, deltas[i]));
        CGEventSetDoubleValueField(event, kCGScrollWheelEventFixedPtDeltaAxis1, CGEventGetDoubleValueField(wheel, kCGScrollWheelEventFixedPtDeltaAxis1));
        CGEventSetDoubleValueField(event, kCGScrollWheelEventFixedPtDeltaAxis2, CGEventGetDoubleValueField(wheel, kCGScrollWheelEventFixedPtDeltaAxis2));
        // The window number, which has no public name. Changing the type clears it.
        CGEventSetIntegerValueField(event, (CGEventField)51, wid);
    }
    if (wheel) CFRelease(wheel);
    return event;
}

// Resolve only installed GUI bundles, using the on-disk and localized names.
// Never pass model text to openURL or to a command interpreter.
char *wmApplicationPath(const char *name) {
    @autoreleasepool {
        NSString *query = [NSString stringWithUTF8String:name];
        NSString *found = nil;
        NSFileManager *files = NSFileManager.defaultManager;
        for (NSString *root in @[@"/Applications", @"/System/Applications", @"/System/Applications/Utilities"]) {
            for (NSString *entry in [files contentsOfDirectoryAtPath:root error:nil]) {
                if (![entry.pathExtension isEqualToString:@"app"]) continue;
                NSString *path = [root stringByAppendingPathComponent:entry];
                NSBundle *bundle = [NSBundle bundleWithPath:path];
                if (!bundle.bundleIdentifier.length || !bundle.executableURL ||
                    [bundle.bundleIdentifier isEqualToString:@"com.adrianliechti.wingman-agent"] ||
                    [[bundle objectForInfoDictionaryKey:@"LSBackgroundOnly"] boolValue] ||
                    [[bundle objectForInfoDictionaryKey:@"LSUIElement"] boolValue]) continue;
                for (NSString *label in @[entry.stringByDeletingPathExtension,
                        [bundle objectForInfoDictionaryKey:@"CFBundleName"] ?: @"",
                        [bundle objectForInfoDictionaryKey:@"CFBundleDisplayName"] ?: @""]) {
                    if (![label isKindOfClass:NSString.class] || [query caseInsensitiveCompare:label] != NSOrderedSame) continue;
                    if (found && ![found isEqualToString:path]) return NULL;
                    found = path;
                    break;
                }
            }
        }
        return found ? strdup(found.fileSystemRepresentation) : NULL;
    }
}

char *wmOpenApplication(const char *path) {
    @autoreleasepool {
        NSURL *url = [NSURL fileURLWithFileSystemRepresentation:path isDirectory:YES relativeToURL:nil];
        dispatch_semaphore_t done = dispatch_semaphore_create(0);
        __block NSString *failure;
        [NSWorkspace.sharedWorkspace openApplicationAtURL:url configuration:NSWorkspaceOpenConfiguration.configuration
            completionHandler:^(NSRunningApplication *app, NSError *error) {
                if (!app) failure = error.localizedDescription ?: @"macOS could not open the selected app.";
                dispatch_semaphore_signal(done);
            }];
        if (dispatch_semaphore_wait(done, dispatch_time(DISPATCH_TIME_NOW, 8 * NSEC_PER_SEC))) {
            return strdup("macOS has not finished opening the app. Check the display before trying again.");
        }
        return failure ? strdup(failure.UTF8String) : NULL;
    }
}
