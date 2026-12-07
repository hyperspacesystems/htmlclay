#import <CoreServices/CoreServices.h>
#import <Foundation/Foundation.h>
#import <Security/Security.h>
#include <unistd.h>
#include "HTMLFileAppLoaderCore.h"

static OSStatus checkCode(const char *path, NSString *requirement) {
    SecStaticCodeRef code = NULL;
    SecRequirementRef req = NULL;
    OSStatus st = SecStaticCodeCreateWithPath((__bridge CFURLRef)[NSURL fileURLWithPath:@(path)], kSecCSDefaultFlags, &code);
    if (st == errSecSuccess && requirement) st = SecRequirementCreateWithString((__bridge CFStringRef)requirement, kSecCSDefaultFlags, &req);
    if (st == errSecSuccess) st = SecStaticCodeCheckValidity(code, kSecCSCheckAllArchitectures | kSecCSStrictValidate, req);
    if (code) CFRelease(code);
    if (req) CFRelease(req);
    return st;
}

static int copyOut(NSString *value, char *out, size_t size) {
    return value.length > 0 && [value getCString:out maxLength:size encoding:NSUTF8StringEncoding];
}

int32_t HFACheckBundle(const char *bundlePath) {
    if (!bundlePath) return HFABundleRefused;
    return checkCode(bundlePath, nil) == errSecSuccess ? HFAReady : HFABundleRefused;
}

int HFATeamIDValid(const char *teamID) {
    if (!teamID || strlen(teamID) != 10) return 0;
    for (const char *c = teamID; *c; c++) {
        if (!((*c >= 'A' && *c <= 'Z') || (*c >= '0' && *c <= '9'))) return 0;
    }
    return 1;
}

int32_t HFAReadAppJSON(const char *path, char *hostID, size_t hostIDSize, char *teamID, size_t teamIDSize) {
    NSData *data = path ? [NSData dataWithContentsOfFile:@(path)] : nil;
    id app = data ? [NSJSONSerialization JSONObjectWithData:data options:0 error:nil] : nil;
    if (![app isKindOfClass:[NSDictionary class]]) return HFAAppJSONUnreadable;
    id host = app[@"hostBundleId"], team = app[@"teamId"];
    if (![host isKindOfClass:[NSString class]] || ![team isKindOfClass:[NSString class]]) return HFAAppJSONUnreadable;
    if (!copyOut(host, hostID, hostIDSize) || !copyOut(team, teamID, teamIDSize)) return HFAAppJSONUnreadable;
    return HFATeamIDValid(teamID) ? HFAReady : HFAAppJSONUnreadable;
}

static int inTrash(const char *path) {
    return strstr(path, "/.Trash/") != NULL || strstr(path, "/.Trashes/") != NULL;
}

long HFAOrderHosts(const char *const *paths, long count, const char *home, long *order) {
    size_t homeLength = home ? strlen(home) : 0;
    long n = 0;
    for (int rank = 0; rank < 3; rank++) {
        for (long i = 0; i < count; i++) {
            if (inTrash(paths[i])) continue;
            int inHome = homeLength > 0 && strncmp(paths[i], home, homeLength) == 0 && strncmp(paths[i] + homeLength, "/Applications/", 14) == 0;
            int r = strncmp(paths[i], "/Applications/", 14) == 0 ? 0 : inHome ? 1 : 2;
            if (r == rank) order[n++] = i;
        }
    }
    return n;
}

static NSArray<NSString *> *hostsFor(const char *hostID) {
    NSArray<NSURL *> *urls = CFBridgingRelease(LSCopyApplicationURLsForBundleIdentifier((__bridge CFStringRef)@(hostID), NULL));
    NSMutableArray<NSString *> *found = [NSMutableArray array];
    for (NSURL *url in urls) {
        if (url.isFileURL && url.path) [found addObject:url.path];
    }
    long count = (long)found.count;
    const char *paths[count > 0 ? count : 1];
    long order[count > 0 ? count : 1];
    for (long i = 0; i < count; i++) paths[i] = found[i].fileSystemRepresentation;
    long n = HFAOrderHosts(paths, count, NSHomeDirectory().fileSystemRepresentation, order);
    NSMutableArray<NSString *> *hosts = [NSMutableArray array];
    for (long i = 0; i < n; i++) [hosts addObject:found[order[i]]];
    return hosts;
}

int32_t HFAFindHost(const char *hostID, char *hostPath, size_t hostPathSize) {
    NSString *first = hostsFor(hostID).firstObject;
    return first && copyOut(first, hostPath, hostPathSize) ? HFAReady : HFAHostMissing;
}

int32_t HFAFirstLibrary(const char *const *hostPaths, long count, char *libraryPath, size_t libraryPathSize) {
    for (long i = 0; i < count; i++) {
        if (hostPaths[i] && copyOut([@(hostPaths[i]) stringByAppendingPathComponent:@HFA_LIBRARY_IN_HOST], libraryPath, libraryPathSize)
            && HFACheckLibrary(libraryPath, HFA_TEAM_ID) == HFAReady) return HFAReady;
    }
    return HFALibraryRefused;
}

int32_t HFACheckLibrary(const char *libraryPath, const char *teamID) {
    if (!libraryPath || !HFATeamIDValid(teamID)) return HFALibraryRefused;
    NSString *requirement = [NSString stringWithFormat:@"anchor apple generic and identifier \"%s\" and certificate leaf[subject.OU] = \"%s\"", HFA_LIBRARY_IDENTIFIER, teamID];
    return checkCode(libraryPath, requirement) == errSecSuccess ? HFAReady : HFALibraryRefused;
}

int32_t HFAFindLibrary(const char *bundlePath, const char *appJSONPath, char *libraryPath, size_t libraryPathSize) {
    int32_t status = HFACheckBundle(bundlePath);
    if (status != HFAReady) return status;
    char hostID[256], teamID[16];
    status = HFAReadAppJSON(appJSONPath, hostID, sizeof hostID, teamID, sizeof teamID);
    if (status != HFAReady) return status;
    NSArray<NSString *> *hosts = hostsFor(hostID);
    if (hosts.count == 0) return HFAHostMissing;
    const char *paths[hosts.count];
    for (NSUInteger i = 0; i < hosts.count; i++) paths[i] = hosts[i].fileSystemRepresentation;
    return HFAFirstLibrary(paths, (long)hosts.count, libraryPath, libraryPathSize);
}
