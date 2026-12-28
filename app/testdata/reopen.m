#import <Cocoa/Cocoa.h>

void wmRunHostLoop(void);
void wmStopHostLoop(void);

// As in main.go, a normal launch enters the window process.
int main(int argc, const char **argv) {
    @autoreleasepool {
        NSURL *bundle = NSBundle.mainBundle.bundleURL;
        NSURL *marker = [bundle.URLByDeletingLastPathComponent URLByAppendingPathComponent:@"opened"];
        if (argc < 2 || strcmp(argv[1], "--background-host") != 0)
            return [NSData.data writeToURL:marker atomically:YES] ? 0 : 1;

        // Open the same bundle once its background host is running.
        dispatch_async(dispatch_get_main_queue(), ^{
            [NSWorkspace.sharedWorkspace openApplicationAtURL:bundle
                configuration:NSWorkspaceOpenConfiguration.configuration completionHandler:nil];
        });
        [NSTimer scheduledTimerWithTimeInterval:0.05 repeats:YES block:^(NSTimer *timer) {
            if (![marker checkResourceIsReachableAndReturnError:nil]) return;
            [timer invalidate];
            wmStopHostLoop();
        }];
        wmRunHostLoop();
        return [marker checkResourceIsReachableAndReturnError:nil] ? 0 : 1;
    }
}
