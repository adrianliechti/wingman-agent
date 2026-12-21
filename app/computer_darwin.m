//go:build darwin && cgo

#import <AppKit/AppKit.h>
#import <ApplicationServices/ApplicationServices.h>
#import <ScreenCaptureKit/ScreenCaptureKit.h>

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
#ifdef __MAC_27_3
        if (@available(macOS 27.3, *)) {
            if (!app.bundleIdentifier.length) return false;
            options[(__bridge NSString *)kAXTrustedCheckOptionTargetBundleIdentifier] = app.bundleIdentifier;
        }
#endif
        if (!AXIsProcessTrustedWithOptions((__bridge CFDictionaryRef)options)) return false;
        return CGPreflightPostEventAccess() || (prompt && CGRequestPostEventAccess());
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
            // Match wmFrame's input rule. A background window of a multi-
            // window app cannot safely receive process-directed keystrokes.
            NSMutableSet *seen = [NSMutableSet set];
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
                    [seen containsObject:pid] || frame.size.width < 100 || frame.size.height < 60 || !label.length;
                [seen addObject:pid];
                [items addObject:@{@"id":entry[(__bridge id)kCGWindowNumber], @"pid":pid, @"label":label ?: @"",
                    @"app":app.localizedName ?: owner ?: @"",
                    @"own":@(own), @"blocked":@(blocked), @"bounds":@{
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

// AX is used only for bringing the chosen app forward and checking the
// focused window. The event destination is always the selected PID.
bool wmFocus(pid_t pid, CGRect frame, bool activate) {
    @autoreleasepool {
        AXUIElementRef app = AXUIElementCreateApplication(pid);
        AXUIElementSetMessagingTimeout(app, 0.5);
        if (activate) AXUIElementSetAttributeValue(app, kAXFrontmostAttribute, kCFBooleanTrue);
        CFBooleanRef front = NULL;
        AXUIElementRef window = NULL;
        AXValueRef pos = NULL, size = NULL;
        CGRect focused = CGRectZero;
        bool matches =
            AXUIElementCopyAttributeValue(app, kAXFrontmostAttribute, (CFTypeRef *)&front) == kAXErrorSuccess &&
            front == kCFBooleanTrue &&
            AXUIElementCopyAttributeValue(app, kAXFocusedWindowAttribute, (CFTypeRef *)&window) == kAXErrorSuccess &&
            AXUIElementCopyAttributeValue(window, kAXPositionAttribute, (CFTypeRef *)&pos) == kAXErrorSuccess &&
            AXUIElementCopyAttributeValue(window, kAXSizeAttribute, (CFTypeRef *)&size) == kAXErrorSuccess &&
            AXValueGetValue(pos, kAXValueTypeCGPoint, &focused.origin) &&
            AXValueGetValue(size, kAXValueTypeCGSize, &focused.size) &&
            CGRectEqualToRect(CGRectIntegral(focused), CGRectIntegral(frame));
        if (pos) CFRelease(pos);
        if (size) CFRelease(size);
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
