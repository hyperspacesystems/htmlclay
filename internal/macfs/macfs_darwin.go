//go:build darwin && cgo

// Package macfs is the few Foundation and Launch Services calls Hyperclay Desktop needs
// for installed apps: bookmarks that follow a moved file, finding an app by its
// bundle ID without Spotlight, and moving a file to the Trash.
package macfs

/*
#cgo CFLAGS: -x objective-c
#cgo LDFLAGS: -framework Foundation -framework CoreServices
#import <Foundation/Foundation.h>
#import <CoreServices/CoreServices.h>
#include <stdlib.h>
#include <string.h>

static void *macfs_bookmark(const char *path, int *len) {
	@autoreleasepool {
		NSURL *u = [NSURL fileURLWithPath:[NSString stringWithUTF8String:path]];
		NSData *d = [u bookmarkDataWithOptions:0 includingResourceValuesForKeys:nil relativeToURL:nil error:nil];
		if (!d) return NULL;
		*len = (int)d.length;
		void *out = malloc(d.length);
		memcpy(out, d.bytes, d.length);
		return out;
	}
}

static char *macfs_resolve(const void *bytes, int len, int *stale) {
	@autoreleasepool {
		NSData *d = [NSData dataWithBytes:bytes length:len];
		BOOL isStale = NO;
		NSURL *u = [NSURL URLByResolvingBookmarkData:d
			options:NSURLBookmarkResolutionWithoutUI | NSURLBookmarkResolutionWithoutMounting
			relativeToURL:nil bookmarkDataIsStale:&isStale error:nil];
		if (!u) return NULL;
		*stale = isStale ? 1 : 0;
		return strdup(u.path.fileSystemRepresentation);
	}
}

static char *macfs_apps(const char *bid) {
	@autoreleasepool {
		CFStringRef s = CFStringCreateWithCString(NULL, bid, kCFStringEncodingUTF8);
		if (!s) return NULL;
		CFArrayRef urls = LSCopyApplicationURLsForBundleIdentifier(s, NULL);
		CFRelease(s);
		if (!urls) return NULL;
		NSMutableArray *paths = [NSMutableArray array];
		for (NSURL *u in (__bridge NSArray *)urls) [paths addObject:u.path];
		CFRelease(urls);
		return strdup([[paths componentsJoinedByString:@"\n"] UTF8String]);
	}
}

static char *macfs_trash(const char *path) {
	@autoreleasepool {
		NSError *err = nil;
		NSURL *u = [NSURL fileURLWithPath:[NSString stringWithUTF8String:path]];
		if ([[NSFileManager defaultManager] trashItemAtURL:u resultingItemURL:nil error:&err]) return NULL;
		return strdup(err ? [[err localizedDescription] UTF8String] : "unknown error");
	}
}
*/
import "C"

import (
	"errors"
	"path/filepath"
	"strings"
	"unsafe"
)

// Bookmark returns bookmark data for path.
func Bookmark(path string) ([]byte, error) {
	cpath := C.CString(path)
	defer C.free(unsafe.Pointer(cpath))
	var n C.int
	p := C.macfs_bookmark(cpath, &n)
	if p == nil {
		return nil, errors.New("macfs: no bookmark for " + path)
	}
	defer C.free(p)
	return C.GoBytes(p, n), nil
}

// ResolveBookmark returns where the bookmarked file is now, with symlinks
// resolved, and whether the bookmark should be made again.
func ResolveBookmark(data []byte) (path string, stale bool, err error) {
	if len(data) == 0 {
		return "", false, errors.New("macfs: empty bookmark")
	}
	var s C.int
	p := C.macfs_resolve(unsafe.Pointer(&data[0]), C.int(len(data)), &s)
	if p == nil {
		return "", false, errors.New("macfs: the bookmarked file is gone")
	}
	defer C.free(unsafe.Pointer(p))
	path = C.GoString(p)
	if real, err := filepath.EvalSymlinks(path); err == nil {
		path = real
	}
	return path, s == 1, nil
}

// AppsForBundleID lists the app bundles Launch Services knows by id. It reads
// the Launch Services database, never Spotlight.
func AppsForBundleID(id string) []string {
	if id == "" {
		return nil
	}
	cid := C.CString(id)
	defer C.free(unsafe.Pointer(cid))
	p := C.macfs_apps(cid)
	if p == nil {
		return nil
	}
	defer C.free(unsafe.Pointer(p))
	joined := C.GoString(p)
	if joined == "" {
		return nil
	}
	return strings.Split(joined, "\n")
}

// Trash moves path to the account's Trash, as Finder does.
func Trash(path string) error {
	cpath := C.CString(path)
	defer C.free(unsafe.Pointer(cpath))
	if p := C.macfs_trash(cpath); p != nil {
		defer C.free(unsafe.Pointer(p))
		return errors.New("macfs: " + C.GoString(p))
	}
	return nil
}
