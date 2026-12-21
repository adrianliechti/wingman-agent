#import <Cocoa/Cocoa.h>

// Two documents in one disposable app. Only the background one has a field.
// A click must land inside it before the keyboard events can change its text.
int main(void) {
    @autoreleasepool {
        [NSApplication sharedApplication];
        [NSApp setActivationPolicy:NSApplicationActivationPolicyRegular];
        [NSApp finishLaunching];
        NSWindow *target = [[NSWindow alloc] initWithContentRect:NSMakeRect(240, 300, 340, 200)
            styleMask:NSWindowStyleMaskTitled backing:NSBackingStoreBuffered defer:NO];
        target.title = @"Input target";
        NSTextField *field = [[NSTextField alloc] initWithFrame:NSMakeRect(90, 80, 160, 40)];
        [target.contentView addSubview:field];
        [target makeKeyAndOrderFront:nil];
        [target makeFirstResponder:nil];
        NSWindow *other = [[NSWindow alloc] initWithContentRect:NSMakeRect(270, 330, 340, 200)
            styleMask:NSWindowStyleMaskTitled backing:NSBackingStoreBuffered defer:NO];
        other.title = @"Other document";
        [other makeKeyAndOrderFront:nil];
        printf("%ld\n", target.windowNumber);
        fflush(stdout);
        NSDate *end = [NSDate dateWithTimeIntervalSinceNow:6];
        BOOL clicked = NO;
        while ([end timeIntervalSinceNow] > 0) {
            NSEvent *event = [NSApp nextEventMatchingMask:NSEventMaskAny untilDate:end
                inMode:NSDefaultRunLoopMode dequeue:YES];
            if (!event) break;
            if (event.type == NSEventTypeLeftMouseDown) {
                clicked = event.window == target && NSEqualPoints(event.locationInWindow, NSMakePoint(110, 100));
            }
            [NSApp sendEvent:event];
            if (clicked && [field.stringValue isEqualToString:@"Grüezi 👋!"]) return 0;
        }
        fprintf(stderr, "clicked=%d field=%s\n", clicked, field.stringValue.UTF8String);
        return 1;
    }
}
