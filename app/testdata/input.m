#import <Cocoa/Cocoa.h>

// Two documents in one disposable app. Only the background one has a field.
// A click must land inside it before the keyboard events can change its text.
// The area below the field must scroll down by exactly 100 points.
// The click opens a list in front, as search fields do. It is clicked last.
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
        NSScrollView *area = [[NSScrollView alloc] initWithFrame:NSMakeRect(0, 0, 340, 60)];
        area.documentView = [[NSView alloc] initWithFrame:NSMakeRect(0, 0, 340, 2000)];
        [area.documentView scrollPoint:NSMakePoint(0, 1000)];
        [target.contentView addSubview:area];
        [target makeKeyAndOrderFront:nil];
        [target makeFirstResponder:nil];
        NSWindow *other = [[NSWindow alloc] initWithContentRect:NSMakeRect(270, 330, 340, 200)
            styleMask:NSWindowStyleMaskTitled backing:NSBackingStoreBuffered defer:NO];
        other.title = @"Other document";
        [other makeKeyAndOrderFront:nil];
        NSWindow *list = [[NSWindow alloc] initWithContentRect:NSMakeRect(460, 420, 120, 70)
            styleMask:NSWindowStyleMaskBorderless backing:NSBackingStoreBuffered defer:NO];
        printf("%ld\n", target.windowNumber);
        fflush(stdout);
        NSDate *end = [NSDate dateWithTimeIntervalSinceNow:6];
        BOOL clicked = NO, picked = NO;
        while ([end timeIntervalSinceNow] > 0) {
            NSEvent *event = [NSApp nextEventMatchingMask:NSEventMaskAny untilDate:end
                inMode:NSDefaultRunLoopMode dequeue:YES];
            if (!event) break;
            if (event.type == NSEventTypeLeftMouseDown && event.window == list) {
                picked = YES;
            } else if (event.type == NSEventTypeLeftMouseDown) {
                [target addChildWindow:list ordered:NSWindowAbove];
                clicked = event.window == target && NSEqualPoints(event.locationInWindow, NSMakePoint(110, 100));
            }
            [NSApp sendEvent:event];
            if (clicked && picked && area.contentView.bounds.origin.y == 900 && [field.stringValue isEqualToString:@"Grüezi 👋!"]) return 0;
        }
        fprintf(stderr, "clicked=%d picked=%d scrolled to %.0f field=%s\n", clicked, picked, area.contentView.bounds.origin.y, field.stringValue.UTF8String);
        return 1;
    }
}
