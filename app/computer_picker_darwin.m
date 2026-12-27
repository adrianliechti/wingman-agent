//go:build darwin && cgo

#import <AppKit/AppKit.h>
#import <CoreImage/CoreImage.h>
#import <ScreenCaptureKit/ScreenCaptureKit.h>

void wmRunPickerLoop(void) {
    @autoreleasepool {
        [NSApplication sharedApplication];
        [NSApp setActivationPolicy:NSApplicationActivationPolicyAccessory];
        [NSApp run];
    }
}

void wmStopPickerLoop(void) {
    dispatch_async(dispatch_get_main_queue(), ^{
        [NSApp stop:nil];
        [NSApp postEvent:[NSEvent otherEventWithType:NSEventTypeApplicationDefined
            location:NSZeroPoint modifierFlags:0 timestamp:0 windowNumber:0
            context:nil subtype:0 data1:0 data2:0] atStart:NO];
    });
}

// The filter of the system picker carries its own grant. Everything else here
// needs Screen Recording access. Retain only the latest local frame.
@interface WMPickedCapture : NSObject <SCContentSharingPickerObserver, SCStreamOutput, SCStreamDelegate>
@property BOOL display;
@property uint32_t targetID;
@property pid_t pid;
@property (copy) NSString *title;
@property (strong) SCStream *stream;
@property (strong) CIImage *frame;
@property (copy) NSString *failure;
@property BOOL cancelled;
@property BOOL closed;
@property BOOL registered;
- (void)present;
- (void)startWithFilter:(SCContentFilter *)filter bounds:(CGRect)bounds;
- (void)close;
@end

// Accessed on the main queue. A picker without a stream has no request ID.
static WMPickedCapture *pendingSelection;
static NSUInteger captureCount;

@implementation WMPickedCapture
- (void)present {
    if (pendingSelection) {
        self.failure = @"Finish the other macOS sharing selection first.";
        return;
    }
    pendingSelection = self;
    captureCount++;
    self.registered = YES;
    SCContentSharingPicker *picker = SCContentSharingPicker.sharedPicker;
    SCContentSharingPickerConfiguration *config = [SCContentSharingPickerConfiguration new];
    config.allowedPickerModes = SCContentSharingPickerModeSingleWindow | SCContentSharingPickerModeSingleDisplay;
    config.excludedBundleIDs = @[@"com.adrianliechti.wingman-agent"];
    config.allowsChangingSelectedContent = NO;
    picker.defaultConfiguration = config;
    [picker addObserver:self];
    picker.active = YES;
    // One system picker offers both a single window and a single display.
    [picker present];
}

- (void)contentSharingPicker:(SCContentSharingPicker *)picker didCancelForStream:(SCStream *)stream {
    dispatch_async(dispatch_get_main_queue(), ^{
        if (!stream && pendingSelection == self) self.cancelled = YES;
    });
}

- (void)contentSharingPickerStartDidFailWithError:(NSError *)error {
    dispatch_async(dispatch_get_main_queue(), ^{
        if (pendingSelection == self) self.failure = error.localizedDescription;
    });
}

- (void)contentSharingPicker:(SCContentSharingPicker *)picker didUpdateWithFilter:(SCContentFilter *)filter forStream:(SCStream *)stream {
    dispatch_async(dispatch_get_main_queue(), ^{
        if (self.closed) return;
        if (stream) {
            if (stream == self.stream) self.failure = @"The shared target changed. Start a new share.";
            return;
        }
        if (pendingSelection != self || self.cancelled || self.failure) return;
        pendingSelection = nil;
        CGRect bounds;
        if (filter.style == SCShareableContentStyleDisplay && filter.includedDisplays.count == 1) {
            SCDisplay *display = filter.includedDisplays.firstObject;
            self.display = YES;
            self.targetID = display.displayID;
            bounds = CGDisplayBounds(self.targetID);
        } else if (filter.style == SCShareableContentStyleWindow && filter.includedWindows.count == 1) {
            SCWindow *window = filter.includedWindows.firstObject;
            self.targetID = window.windowID;
            self.pid = window.owningApplication.processID;
            self.title = window.title;
            bounds = CGRectIntegral(window.frame);
        } else {
            self.failure = @"Choose a single window or display.";
            return;
        }
        [self startWithFilter:filter bounds:bounds];
    });
}

- (void)startWithFilter:(SCContentFilter *)filter bounds:(CGRect)bounds {
    if (!self.targetID || (!self.display && self.pid <= 0) || CGRectIsEmpty(bounds)) {
        self.failure = @"The selected target is no longer available.";
        return;
    }
    SCStreamConfiguration *config = [SCStreamConfiguration new];
    config.showsCursor = NO;
    config.capturesAudio = NO;
    config.ignoreShadowsSingleWindow = YES;
    config.includeChildWindows = self.display;
    config.captureResolution = SCCaptureResolutionNominal;
    config.width = bounds.size.width;
    config.height = bounds.size.height;
    config.minimumFrameInterval = CMTimeMake(1, 12);
    config.queueDepth = 3;
    // Start with the exact picker filter. Setting a per-stream picker
    // configuration here sends an update before the stream has started.
    self.stream = [[SCStream alloc] initWithFilter:filter configuration:config delegate:self];
    NSError *error = nil;
    dispatch_queue_t queue = dispatch_queue_create("wingman.computer.frames", DISPATCH_QUEUE_SERIAL);
    if (![self.stream addStreamOutput:self type:SCStreamOutputTypeScreen sampleHandlerQueue:queue error:&error]) {
        self.failure = error.localizedDescription ?: @"Could not start screen capture.";
        return;
    }
    [self.stream startCaptureWithCompletionHandler:^(NSError *error) {
        if (error.code == SCStreamErrorUserDeclined) {
            self.failure = @"macOS denied screen capture.";
        } else if (error) {
            self.failure = error.localizedDescription;
        }
    }];
    __weak WMPickedCapture *weakCapture = self;
    dispatch_after(dispatch_time(DISPATCH_TIME_NOW, 12 * NSEC_PER_SEC), dispatch_get_main_queue(), ^{
        WMPickedCapture *capture = weakCapture;
        if (capture && !capture.closed && !capture.frame && !capture.failure)
            capture.failure = @"macOS did not provide an image. Make the selected content visible and try again.";
    });
}

- (void)stream:(SCStream *)stream didOutputSampleBuffer:(CMSampleBufferRef)sample ofType:(SCStreamOutputType)type {
    @autoreleasepool {
        if (self.closed || type != SCStreamOutputTypeScreen || !CMSampleBufferIsValid(sample)) return;
        NSArray *items = (__bridge NSArray *)CMSampleBufferGetSampleAttachmentsArray(sample, false);
        NSNumber *status = items.firstObject[SCStreamFrameInfoStatus];
        if (status.integerValue == SCFrameStatusIdle) return;
        CVImageBufferRef image = CMSampleBufferGetImageBuffer(sample);
        if (image && status.integerValue == SCFrameStatusComplete) {
            self.frame = [CIImage imageWithCVImageBuffer:image];
        } else if (status.integerValue == SCFrameStatusBlank || status.integerValue == SCFrameStatusSuspended) {
            self.frame = nil;
        }
    }
}

- (void)stream:(SCStream *)stream didStopWithError:(NSError *)error {
    self.failure = error.localizedDescription ?: @"macOS stopped sharing.";
}

- (void)streamDidBecomeInactive:(SCStream *)stream {
    self.failure = @"The shared window closed.";
}

- (void)close {
    self.closed = YES;
    if (self.registered) {
        self.registered = NO;
        if (pendingSelection == self) pendingSelection = nil;
        SCContentSharingPicker *picker = SCContentSharingPicker.sharedPicker;
        [picker removeObserver:self];
        if (--captureCount == 0) picker.active = NO;
    }
    [self.stream stopCaptureWithCompletionHandler:nil];
    [self.stream removeStreamOutput:self type:SCStreamOutputTypeScreen error:NULL];
    self.stream = nil;
    self.frame = nil;
}
@end

void *wmPick(void) {
    WMPickedCapture *capture = [WMPickedCapture new];
    dispatch_async(dispatch_get_main_queue(), ^{ [capture present]; });
    return (__bridge_retained void *)capture;
}

// Not for the main queue, which has to stay free.
static SCShareableContent *wmContent(void) {
    __block SCShareableContent *content;
    dispatch_semaphore_t done = dispatch_semaphore_create(0);
    [SCShareableContent getShareableContentExcludingDesktopWindows:YES onScreenWindowsOnly:YES
        completionHandler:^(SCShareableContent *found, NSError *error) {
            content = found;
            dispatch_semaphore_signal(done);
        }];
    if (dispatch_semaphore_wait(done, dispatch_time(DISPATCH_TIME_NOW, 5 * NSEC_PER_SEC))) return nil;
    return content;
}

void *wmShare(uint32_t target, pid_t pid, bool display) {
    @autoreleasepool {
        WMPickedCapture *capture = [WMPickedCapture new];
        SCShareableContent *content = wmContent();
        SCContentFilter *filter = nil;
        CGRect bounds = CGRectZero;
        for (SCDisplay *item in display ? content.displays : @[]) {
            if (item.displayID != target) continue;
            filter = [[SCContentFilter alloc] initWithDisplay:item excludingWindows:@[]];
            bounds = CGDisplayBounds(target);
        }
        for (SCWindow *item in display ? @[] : content.windows) {
            if (item.windowID != target || item.owningApplication.processID != pid) continue;
            filter = [[SCContentFilter alloc] initWithDesktopIndependentWindow:item];
            bounds = CGRectIntegral(item.frame);
            capture.title = item.title;
        }
        capture.display = display;
        capture.targetID = target;
        capture.pid = pid;
        dispatch_async(dispatch_get_main_queue(), ^{
            if (filter) [capture startWithFilter:filter bounds:bounds];
            else capture.failure = @"The selected target is no longer available.";
        });
        return (__bridge_retained void *)capture;
    }
}

// CGPreflightScreenCaptureAccess can keep an old answer in a running process.
// Titles of other apps' windows need the same access.
static bool wmScreenAllowed(bool prompt) {
    if (CGPreflightScreenCaptureAccess() || (prompt && CGRequestScreenCaptureAccess())) return true;
    NSArray *list = CFBridgingRelease(CGWindowListCopyWindowInfo(
        kCGWindowListOptionOnScreenOnly | kCGWindowListExcludeDesktopElements, kCGNullWindowID));
    for (NSDictionary *entry in list) {
        if ([entry[(__bridge id)kCGWindowLayer] intValue] == 0 && [entry[(__bridge id)kCGWindowName] length] &&
            [entry[(__bridge id)kCGWindowOwnerPID] intValue] != getpid()) return true;
    }
    return false;
}

// Small JPEGs of everything on screen, by ID. NULL without screen access.
char *wmPreviews(bool prompt) {
    @autoreleasepool {
        SCShareableContent *content = wmScreenAllowed(prompt) ? wmContent() : nil;
        if (!content) return NULL;
        NSMutableDictionary *displays = [NSMutableDictionary dictionary], *windows = [NSMutableDictionary dictionary];
        dispatch_group_t group = dispatch_group_create();
        void (^capture)(SCContentFilter *, CGSize, NSMutableDictionary *, uint32_t) =
            ^(SCContentFilter *filter, CGSize size, NSMutableDictionary *images, uint32_t target) {
                CGFloat scale = MIN(1, MIN(480 / size.width, 300 / size.height));
                SCStreamConfiguration *config = [SCStreamConfiguration new];
                config.width = MAX(1, size.width * scale);
                config.height = MAX(1, size.height * scale);
                config.showsCursor = NO;
                config.ignoreShadowsSingleWindow = YES;
                dispatch_group_enter(group);
                [SCScreenshotManager captureImageWithFilter:filter configuration:config
                    completionHandler:^(CGImageRef image, NSError *error) {
                        NSData *jpeg = image ? [[[NSBitmapImageRep alloc] initWithCGImage:image]
                            representationUsingType:NSBitmapImageFileTypeJPEG
                            properties:@{NSImageCompressionFactor: @0.8}] : nil;
                        @synchronized (group) {
                            images[@(target).stringValue] = [jpeg base64EncodedStringWithOptions:0];
                        }
                        dispatch_group_leave(group);
                    }];
            };
        for (SCDisplay *item in content.displays)
            capture([[SCContentFilter alloc] initWithDisplay:item excludingWindows:@[]], item.frame.size, displays, item.displayID);
        for (SCWindow *item in content.windows) {
            if (item.windowLayer != 0 || item.frame.size.width < 100 || item.frame.size.height < 60) continue;
            capture([[SCContentFilter alloc] initWithDesktopIndependentWindow:item], item.frame.size, windows, item.windowID);
        }
        dispatch_group_wait(group, dispatch_time(DISPATCH_TIME_NOW, 3 * NSEC_PER_SEC));
        @synchronized (group) {
            NSData *data = [NSJSONSerialization dataWithJSONObject:@{@"displays": displays, @"windows": windows} options:0 error:nil];
            return data ? strndup(data.bytes, data.length) : NULL;
        }
    }
}

int wmPickStatus(void *handle, uint32_t *wid, pid_t *pid, bool *display, char **failure) {
    @autoreleasepool {
        WMPickedCapture *capture = (__bridge WMPickedCapture *)handle;
        if (capture.cancelled) return -2;
        NSString *reason = capture.failure;
        if (reason) {
            if (failure) *failure = strdup(reason.UTF8String);
            return -1;
        }
        if (!capture.frame) return 0;
        if (wid) *wid = capture.targetID;
        if (pid) *pid = capture.pid;
        if (display) *display = capture.display;
        return 1;
    }
}

// The selected title can be available on the picker filter even when
// macOS redacts window names in CGWindowListCopyWindowInfo.
char *wmPickTitle(void *handle) {
    @autoreleasepool {
        WMPickedCapture *capture = (__bridge WMPickedCapture *)handle;
        NSString *title = capture.title;
        if (title.length) return strdup(title.UTF8String);
        return NULL;
    }
}

void *wmPickFrame(void *handle, size_t *length, char **failure) {
    @autoreleasepool {
        WMPickedCapture *capture = (__bridge WMPickedCapture *)handle;
        CIImage *frame = capture.frame;
        if (capture.failure || !frame) {
            *failure = strdup("The selected content is not currently visible.");
            return NULL;
        }
        static CIContext *context;
        static dispatch_once_t once;
        dispatch_once(&once, ^{ context = [CIContext contextWithOptions:nil]; });
        CGColorSpaceRef color = CGColorSpaceCreateWithName(kCGColorSpaceSRGB);
        NSData *png = [context PNGRepresentationOfImage:frame format:kCIFormatRGBA8 colorSpace:color options:@{}];
        CGColorSpaceRelease(color);
        if (!png.length || capture.failure) return NULL;
        void *bytes = malloc(png.length);
        if (bytes) {
            *length = png.length;
            memcpy(bytes, png.bytes, *length);
        }
        return bytes;
    }
}

void wmPickClose(void *handle) {
    WMPickedCapture *capture = (__bridge_transfer WMPickedCapture *)handle;
    dispatch_async(dispatch_get_main_queue(), ^{ [capture close]; });
}
