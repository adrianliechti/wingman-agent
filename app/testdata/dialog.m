#import <Cocoa/Cocoa.h>

// "find <pid> <role> <name>" prints the center of an element in another copy's dialog,
// so the test can aim like someone who reads a screenshot. An app cannot look
// into its own dialogs. The other modes show a dialog and check its result.
static NSSavePanel *panel;
static bool menu;

static CFTypeRef copy(AXUIElementRef element, CFStringRef name) {
    CFTypeRef value = NULL;
    AXUIElementCopyAttributeValue(element, name, &value);
    return value;
}

// The files are in the last of many columns, so search backwards.
static CGPoint find(pid_t pid, NSString *role, NSString *name) {
    NSMutableArray *stack = [NSMutableArray arrayWithObject:CFBridgingRelease(AXUIElementCreateApplication(pid))];
    while (stack.count) {
        id item = stack.lastObject;
        [stack removeLastObject];
        AXUIElementRef element = (__bridge AXUIElementRef)item;
        if ([CFBridgingRelease(copy(element, kAXRoleAttribute)) isEqual:role] &&
            ([CFBridgingRelease(copy(element, kAXTitleAttribute)) isEqual:name] ||
             [CFBridgingRelease(copy(element, kAXFilenameAttribute)) isEqual:name])) {
            CGRect bounds = CGRectZero;
            id pos = CFBridgingRelease(copy(element, kAXPositionAttribute)), size = CFBridgingRelease(copy(element, kAXSizeAttribute));
            if (pos) AXValueGetValue((__bridge AXValueRef)pos, kAXValueTypeCGPoint, &bounds.origin);
            if (size) AXValueGetValue((__bridge AXValueRef)size, kAXValueTypeCGSize, &bounds.size);
            if (!CGRectIsEmpty(bounds)) return CGPointMake(CGRectGetMidX(bounds), CGRectGetMidY(bounds));
        }
        NSArray *children = CFBridgingRelease(copy(element, kAXChildrenAttribute));
        if (children) [stack addObjectsFromArray:children];
    }
    return CGPointMake(-1, -1);
}

@interface Menu : NSObject
@end
@implementation Menu
- (void)fire:(id)sender { menu = true; }
@end

int main(int argc, char **argv) {
    @autoreleasepool {
        if (strcmp(argv[1], "find") == 0) {
            CGPoint p = find(atoi(argv[2]), @(argv[3]), @(argv[4]));
            printf("%.0f %.0f\n", p.x, p.y);
            return 0;
        }
        BOOL save = strcmp(argv[1], "save") == 0;
        NSURL *folder = [NSURL fileURLWithPath:@(argv[2])];
        NSString *want = @(argv[3]);
        [NSApplication sharedApplication];
        [NSApp setActivationPolicy:NSApplicationActivationPolicyRegular];
        Menu *target = [Menu new];
        NSMenu *bar = [[NSMenu alloc] initWithTitle:@""];
        for (NSString *title in @[@"App", @"File"]) {
            NSMenuItem *top = [[NSMenuItem alloc] initWithTitle:title action:nil keyEquivalent:@""];
            top.submenu = [[NSMenu alloc] initWithTitle:title];
            [bar addItem:top];
        }
        [bar.itemArray[1].submenu addItemWithTitle:@"New" action:@selector(fire:) keyEquivalent:@"n"].target = target;
        NSApp.mainMenu = bar;
        [NSApp finishLaunching];
        NSWindow *window = [[NSWindow alloc] initWithContentRect:NSMakeRect(200, 200, 900, 560)
            styleMask:NSWindowStyleMaskTitled backing:NSBackingStoreBuffered defer:NO];
        [window makeKeyAndOrderFront:nil];
        NSSavePanel *(^create)(void) = ^NSSavePanel *{
            NSSavePanel *p = save ? [NSSavePanel savePanel] : [NSOpenPanel openPanel];
            p.directoryURL = folder;
            return p;
        };
        void (^after)(double, dispatch_block_t) = ^(double seconds, dispatch_block_t block) {
            dispatch_after(dispatch_time(DISPATCH_TIME_NOW, seconds * NSEC_PER_SEC), dispatch_get_main_queue(), block);
        };
        // The first dialog leaves a hidden window with the frame of the second.
        panel = create();
        [panel beginWithCompletionHandler:^(NSModalResponse response) {}];
        after(1, ^{ [panel cancel:nil]; });
        after(1.5, ^{
            panel = create();
            void (^done)(NSModalResponse) = ^(NSModalResponse response) {
                BOOL ok = response == NSModalResponseOK && [panel.URL.lastPathComponent.precomposedStringWithCanonicalMapping isEqualToString:want] && menu;
                if (!ok) fprintf(stderr, "response=%ld name=%s menu=%d\n", (long)response, panel.URL.lastPathComponent.UTF8String ?: "-", menu);
                exit(!ok);
            };
            if (save) [panel beginSheetModalForWindow:window completionHandler:done];
            else [panel beginWithCompletionHandler:done];
        });
        after(2.6, ^{ printf("%ld\n", panel.windowNumber); fflush(stdout); });
        after(12, ^{ fprintf(stderr, "dialog still open, menu=%d\n", menu); exit(1); });
        [NSApp run];
    }
}
