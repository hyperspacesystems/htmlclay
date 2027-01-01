#import <CoreFoundation/CoreFoundation.h>
#import <CoreServices/CoreServices.h>
#import <Foundation/Foundation.h>
#include <dlfcn.h>
#include "HTMLFileAppLoaderCore.h"

typedef int32_t (*HFAEntry)(int32_t loaderVersion, const char *appJSONPath);

static void tellPerson(int32_t status) {
    NSString *name = [[NSBundle mainBundle] objectForInfoDictionaryKey:@"CFBundleName"] ?: @"This app";
    NSString *title, *message;
    switch (status) {
    case HFAHostMissing:
        title = [NSString stringWithFormat:@"%@ needs Hyperclay Desktop", name];
        message = [NSString stringWithFormat:@"Install Hyperclay Desktop in your Applications folder, then open %@ again.", name];
        break;
    case HFABundleRefused:
    case HFAAppJSONUnreadable:
        title = [NSString stringWithFormat:@"%@ was changed after Hyperclay Desktop installed it", name];
        message = @"Open Hyperclay Desktop and install this app again from its HTML file.";
        break;
    default:
        title = [NSString stringWithFormat:@"%@ can't open", name];
        message = @"Hyperclay Desktop is damaged or couldn't be verified. Install Hyperclay Desktop again from htmlclay.com.";
        break;
    }
    BOOL download = status != HFABundleRefused && status != HFAAppJSONUnreadable;
    CFOptionFlags answer = kCFUserNotificationCancelResponse;
    SInt32 shown = CFUserNotificationDisplayAlert(0, kCFUserNotificationStopAlertLevel, NULL, NULL, NULL,
                                   (__bridge CFStringRef)title, (__bridge CFStringRef)message,
                                   download ? CFSTR("Get Hyperclay Desktop") : NULL, download ? CFSTR("Not Now") : NULL, NULL, &answer);
    if (download && shown == 0 && (answer & 0x3) == kCFUserNotificationDefaultResponse) {
        LSOpenCFURLRef((__bridge CFURLRef)[NSURL URLWithString:@"https://htmlclay.com"], NULL);
    }
}

int main(void) {
    @autoreleasepool {
        NSBundle *bundle = [NSBundle mainBundle];
        const char *appJSON = [bundle pathForResource:@"app" ofType:@"json"].fileSystemRepresentation;
        char library[PATH_MAX];
        int32_t status = HFAFindLibrary(bundle.bundlePath.fileSystemRepresentation, appJSON, library, sizeof library);
        if (status == HFAReady) {
            void *handle = dlopen(library, RTLD_NOW | RTLD_LOCAL);
            HFAEntry entry = handle ? (HFAEntry)dlsym(handle, "HTMLFileAppMain") : NULL;
            if (entry) return entry(HFA_LOADER_VERSION, appJSON);
            status = handle ? HFAEntryMissing : HFALibraryUnopened;
        }
        tellPerson(status);
        return status;
    }
}
