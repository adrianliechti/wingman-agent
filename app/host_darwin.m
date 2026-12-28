//go:build darwin && cgo

#import <AppKit/AppKit.h>

// The host and the windows share a bundle. After the last window exits,
// macOS can promote the host to the foreground on a Dock or Finder reopen.
@interface WMHostDelegate : NSObject <NSApplicationDelegate>
@property(atomic) BOOL launching;
@end

@implementation WMHostDelegate
- (BOOL)applicationShouldHandleReopen:(NSApplication *)app hasVisibleWindows:(BOOL)visible {
    [app setActivationPolicy:NSApplicationActivationPolicyAccessory];
    NSBundle *bundle = NSBundle.mainBundle;
    if (self.launching || !bundle.bundleIdentifier.length) return NO;

    // A second click can reach the host even after a window has opened.
    NSRunningApplication *host = NSRunningApplication.currentApplication;
    NSArray *instances = [NSRunningApplication runningApplicationsWithBundleIdentifier:bundle.bundleIdentifier];
    for (NSRunningApplication *other in instances) {
        if ([other isEqual:host] || other.activationPolicy != NSApplicationActivationPolicyRegular ||
            ![other.bundleURL isEqual:host.bundleURL]) continue;
        [app yieldActivationToApplication:other];
        if (![other activateFromApplication:host options:0]) continue;

        // Activation alone leaves minimized windows in the Dock. Forward the
        // reopen to this specific process so AppKit can restore its window.
        NSAppleEventDescriptor *target = [NSAppleEventDescriptor descriptorWithProcessIdentifier:other.processIdentifier];
        NSAppleEventDescriptor *reopen = [NSAppleEventDescriptor appleEventWithEventClass:kCoreEventClass
            eventID:kAEReopenApplication targetDescriptor:target returnID:kAutoGenerateReturnID transactionID:kAnyTransactionID];
        [reopen sendEventWithOptions:NSAppleEventSendNoReply | NSAppleEventSendNeverInteract timeout:0 error:nil];
        return NO;
    }

    // A normal open would route the same event back to this host.
    NSWorkspaceOpenConfiguration *config = NSWorkspaceOpenConfiguration.configuration;
    config.createsNewApplicationInstance = YES;
    self.launching = YES;
    [NSWorkspace.sharedWorkspace openApplicationAtURL:bundle.bundleURL configuration:config
        completionHandler:^(NSRunningApplication *windowApp, NSError *error) {
            if (!windowApp) NSLog(@"Could not reopen Wingman: %@", error);
            self.launching = NO;
        }];
    return NO;
}
@end

void wmRunHostLoop(void) {
    @autoreleasepool {
        [NSApplication sharedApplication];
        [NSApp setActivationPolicy:NSApplicationActivationPolicyAccessory];
        // NSApplication holds its delegate weakly.
        NS_VALID_UNTIL_END_OF_SCOPE WMHostDelegate *delegate = [WMHostDelegate new];
        NSApp.delegate = delegate;
        [NSApp run];
        NSApp.delegate = nil;
    }
}

void wmStopHostLoop(void) {
    dispatch_async(dispatch_get_main_queue(), ^{
        [NSApp stop:nil];
        [NSApp postEvent:[NSEvent otherEventWithType:NSEventTypeApplicationDefined
            location:NSZeroPoint modifierFlags:0 timestamp:0 windowNumber:0
            context:nil subtype:0 data1:0 data2:0] atStart:NO];
    });
}
