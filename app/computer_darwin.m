//go:build darwin && cgo

#import <AppKit/AppKit.h>
#import <ApplicationServices/ApplicationServices.h>
#import <ScreenCaptureKit/ScreenCaptureKit.h>
#import <dlfcn.h>

bool wmHasPicker(void);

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

static bool wmCursorPosition(CGPoint *point) {
    CGEventRef event = CGEventCreate(NULL);
    if (!event) return false;
    *point = CGEventGetLocation(event);
    CFRelease(event);
    return true;
}

static bool wmNearCursor(CGPoint a, CGPoint b) {
    // Quartz may round a fractional position to the display's pixel grid.
    return fabs(a.x - b.x) < 1 && fabs(a.y - b.y) < 1;
}

// A cursor warp posts no events and cannot establish app-specific trust.
// Only exercise it with global posting access. Choose Apps grants can
// legitimately allow our process-directed events without that permission.
bool wmTestPointer(void) {
    if (!CGPreflightPostEventAccess()) {
        if (@available(macOS 27.3, *)) return true;
        return false;
    }
    @synchronized(NSProcessInfo.processInfo) {
        CGPoint start, current;
        CGDirectDisplayID display;
        uint32_t count = 0;
        if (!wmCursorPosition(&start) ||
            CGGetDisplaysWithPoint(start, 1, &display, &count) != kCGErrorSuccess || !count) return false;
        if (CGEventSourceButtonState(kCGEventSourceStateCombinedSessionState, kCGMouseButtonLeft) ||
            CGEventSourceButtonState(kCGEventSourceStateCombinedSessionState, kCGMouseButtonRight) ||
            CGEventSourceButtonState(kCGEventSourceStateCombinedSessionState, kCGMouseButtonCenter)) return false;
        CGPoint next = start;
        next.x += start.x < CGRectGetMidX(CGDisplayBounds(display)) ? 2 : -2;
        if (CGWarpMouseCursorPosition(next) != kCGErrorSuccess) return false;
        bool read = wmCursorPosition(&current);
        bool moved = read && wmNearCursor(current, next);
        // If the user moved the pointer, don't pull it back.
        if (read && !moved && !wmNearCursor(current, start)) return false;
        if (CGWarpMouseCursorPosition(start) != kCGErrorSuccess) return false;
        return moved && wmCursorPosition(&current) && wmNearCursor(current, start);
    }
}

// On newer systems an AX request can just add the requester to the list
// behind the + button. Only open Settings on an explicit user request.
void wmOpenControlSettings(void) {
    @autoreleasepool {
        NSURL *url = [NSURL URLWithString:@"x-apple.systempreferences:com.apple.preference.security?Privacy_Accessibility"];
        [NSWorkspace.sharedWorkspace openURL:url];
    }
}

// Keep Wingman's windows in hit testing when macOS includes them in a
// display stream. They must never be selectable or receive input.
char *wmTargets(void) {
    @autoreleasepool {
        if (@available(macOS 14.0, *)) {
            NSArray *list = CFBridgingRelease(CGWindowListCopyWindowInfo(
                kCGWindowListOptionOnScreenOnly | kCGWindowListExcludeDesktopElements, kCGNullWindowID));
            NSMutableArray *items = [NSMutableArray array];
            for (NSDictionary *entry in list) {
                if ([entry[(__bridge id)kCGWindowLayer] intValue] != 0) continue;
                NSNumber *pid = entry[(__bridge id)kCGWindowOwnerPID];
                if (!pid) continue;
                NSRunningApplication *app = [NSRunningApplication runningApplicationWithProcessIdentifier:pid.intValue];
                BOOL own = wmIsWingman(pid.intValue, app.bundleIdentifier);
                if (own && !wmHasPicker()) continue;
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
                [items addObject:@{@"id":entry[(__bridge id)kCGWindowNumber], @"pid":pid, @"label":label ?: @"",
                    @"app":app.localizedName ?: owner ?: @"",
                    @"own":@(own), @"active":@(app.active), @"blocked":@(blocked), @"bounds":@{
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
        return NULL;
    }
}

// Match the owner as well as the window number. Input is restricted to the
// front window of the chosen process. Refuse a different window or a sheet.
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
            if (front) return false;
        }
        return false;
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

bool wmCanReadWindow(CGWindowID wid, pid_t pid, CGRect frame) {
    AXUIElementRef app = AXUIElementCreateApplication(pid);
    AXUIElementSetMessagingTimeout(app, 0.5);
    // As with activation, a front document needs no search. Two documents
    // can have identical bounds, in which case only the front one is safe.
    CGRect front;
    AXUIElementRef window = NULL;
    if (wmFrame(wid, pid, true, &front) &&
        AXUIElementCopyAttributeValue(app, kAXFocusedWindowAttribute, (CFTypeRef *)&window) == kAXErrorSuccess) {
        bool matches = wmMatchesFrame(window, frame);
        CFRelease(window);
        CFRelease(app);
        return matches;
    }
    window = wmCopyWindow(app, frame);
    CFRelease(app);
    if (!window) return false;
    CFRelease(window);
    return true;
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
            wmMatchesFrame(window, frame);
        if (window) CFRelease(window);
        if (front) CFRelease(front);
        CFRelease(app);
        return matches;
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

// A window filter never expands to a display. A display filter excludes
// every Wingman process, including the separate GUI and background host.
void *wmScreenshot(uint32_t wid, pid_t pid, bool display, size_t *length, char **failure) {
    @autoreleasepool {
        if (@available(macOS 14.0, *)) {
            dispatch_semaphore_t done = dispatch_semaphore_create(0);
            __block NSData *png;
            __block NSError *failureReason;
            // ScreenCaptureKit performs the actual authorization check. The
            // CoreGraphics preflight shown in the picker is only a hint.
            [SCShareableContent getShareableContentExcludingDesktopWindows:YES onScreenWindowsOnly:YES
                completionHandler:^(SCShareableContent *content, NSError *error) {
                if (error || !content) {
                    failureReason = error;
                    dispatch_semaphore_signal(done);
                    return;
                }
                SCContentFilter *filter = nil;
                CGRect frame = CGRectZero;
                if (display) {
                    NSMutableArray *excluded = [NSMutableArray array];
                    for (SCRunningApplication *app in content.applications) {
                        if (wmIsWingman(app.processID, app.bundleIdentifier)) [excluded addObject:app];
                    }
                    for (SCDisplay *screen in content.displays) {
                        if (screen.displayID != wid) continue;
                        frame = CGDisplayBounds(wid);
                        filter = [[SCContentFilter alloc] initWithDisplay:screen excludingApplications:excluded exceptingWindows:@[]];
                        break;
                    }
                } else {
                    for (SCWindow *window in content.windows) {
                        if (window.windowID != wid || window.owningApplication.processID != pid) continue;
                        frame = window.frame;
                        filter = [[SCContentFilter alloc] initWithDesktopIndependentWindow:window];
                        break;
                    }
                }
                if (!filter || CGRectIsEmpty(frame)) {
                    dispatch_semaphore_signal(done);
                    return;
                }
                SCStreamConfiguration *config = [SCStreamConfiguration new];
                config.showsCursor = NO;
                config.ignoreShadowsSingleWindow = YES;
                config.captureResolution = SCCaptureResolutionNominal;
                config.width = frame.size.width;
                config.height = frame.size.height;
                if (@available(macOS 14.2, *)) config.includeChildWindows = NO;
                [SCScreenshotManager captureImageWithFilter:filter configuration:config
                    completionHandler:^(CGImageRef image, NSError *captureError) {
                    failureReason = captureError;
                    if (image) {
                        NSBitmapImageRep *bitmap = [[NSBitmapImageRep alloc] initWithCGImage:image];
                        png = [bitmap representationUsingType:NSBitmapImageFileTypePNG properties:@{}];
                    }
                    dispatch_semaphore_signal(done);
                }];
            }];
            if (dispatch_semaphore_wait(done, dispatch_time(DISPATCH_TIME_NOW, 15 * NSEC_PER_SEC))) {
                *failure = strdup("Screen capture timed out. Finish any macOS permission prompt and try again.");
                return NULL;
            }
            if (!png.length) {
                NSString *message;
                if (failureReason.code == SCStreamErrorUserDeclined) {
                    message = [NSString stringWithFormat:@"macOS denied screen capture. In System Settings → Privacy & Security → Screen & System Audio Recording, enable this copy of Wingman Agent and reopen it. If you rebuilt it, add the current app again with + and ⌘⇧G.\n%@", NSBundle.mainBundle.bundlePath];
                } else if (failureReason) {
                    message = [NSString stringWithFormat:@"Screen capture failed (%@ %ld). %@", failureReason.domain, (long)failureReason.code, failureReason.localizedDescription];
                } else {
                    message = @"The selected window or display is unavailable. Refresh the picker and select it again.";
                }
                *failure = strdup(message.UTF8String);
                return NULL;
            }
            void *bytes = malloc(png.length);
            if (bytes) {
                *length = png.length;
                memcpy(bytes, png.bytes, *length);
            }
            return bytes;
        }
        return NULL;
    }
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
