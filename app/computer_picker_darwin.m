//go:build darwin && cgo

#import <AppKit/AppKit.h>
#import <CoreImage/CoreImage.h>
#import <ScreenCaptureKit/ScreenCaptureKit.h>

bool wmHasPicker(void) {
    // Only these versions report the exact selected window or display.
    if (@available(macOS 15.2, *)) return true;
    return false;
}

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

// A picker grant is carried by its filter. Rebuilding that filter from the
// window list or asking SCScreenshotManager for a still requires separate,
// system-wide Screen Recording access. Retain only the latest local frame.
API_AVAILABLE(macos(15.2))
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
- (void)close;
@end

// Accessed on the main queue. A picker without a stream has no request ID.
static WMPickedCapture *pendingSelection API_AVAILABLE(macos(15.2));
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
    config.allowedPickerModes = self.display ? SCContentSharingPickerModeSingleDisplay : SCContentSharingPickerModeSingleWindow;
    if (!self.display) config.excludedBundleIDs = @[@"com.adrianliechti.wingman-agent"];
    config.allowsChangingSelectedContent = NO;
    picker.defaultConfiguration = config;
    [picker addObserver:self];
    picker.active = YES;
    // Show the standard system picker with only the requested mode enabled.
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
        if (self.display && filter.style == SCShareableContentStyleDisplay && filter.includedDisplays.count == 1) {
            SCDisplay *display = filter.includedDisplays.firstObject;
            self.targetID = display.displayID;
            bounds = CGDisplayBounds(self.targetID);
        } else if (!self.display && filter.style == SCShareableContentStyleWindow && filter.includedWindows.count == 1) {
            SCWindow *window = filter.includedWindows.firstObject;
            self.targetID = window.windowID;
            self.pid = window.owningApplication.processID;
            self.title = window.title;
            bounds = CGRectIntegral(window.frame);
        } else {
            self.failure = @"Choose a single target of the requested kind.";
            return;
        }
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
                self.failure = [NSString stringWithFormat:@"macOS denied screen capture. If Wingman Agent is already enabled in Screen & System Audio Recording, remove the old entry, add this copy and reopen it.\n%@", NSBundle.mainBundle.bundlePath];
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

void *wmPick(bool display) {
    if (@available(macOS 15.2, *)) {
        WMPickedCapture *capture = [WMPickedCapture new];
        capture.display = display;
        dispatch_async(dispatch_get_main_queue(), ^{ [capture present]; });
        return (__bridge_retained void *)capture;
    }
    return NULL;
}

int wmPickStatus(void *handle, uint32_t *wid, pid_t *pid, char **failure) {
    @autoreleasepool {
        if (@available(macOS 15.2, *)) {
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
            return 1;
        }
        return -1;
    }
}

// The selected title can be available on the picker filter even when
// macOS redacts window names in CGWindowListCopyWindowInfo.
char *wmPickTitle(void *handle) {
    @autoreleasepool {
        if (@available(macOS 15.2, *)) {
            WMPickedCapture *capture = (__bridge WMPickedCapture *)handle;
            NSString *title = capture.title;
            if (title.length) return strdup(title.UTF8String);
        }
        return NULL;
    }
}

void *wmPickFrame(void *handle, size_t *length, char **failure) {
    @autoreleasepool {
        if (@available(macOS 15.2, *)) {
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
        return NULL;
    }
}

void wmPickClose(void *handle) {
    if (@available(macOS 15.2, *)) {
        WMPickedCapture *capture = (__bridge_transfer WMPickedCapture *)handle;
        dispatch_async(dispatch_get_main_queue(), ^{ [capture close]; });
    }
}
