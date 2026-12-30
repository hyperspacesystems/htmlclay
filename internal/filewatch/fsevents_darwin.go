//go:build darwin && cgo

package filewatch

/*
#cgo LDFLAGS: -framework CoreServices
#include <CoreServices/CoreServices.h>
#include <stdint.h>
#include <stdlib.h>

extern void filewatchReports(uintptr_t handle, size_t n, char **paths, FSEventStreamEventFlags *flags);

static void stream_report(ConstFSEventStreamRef stream, void *handle, size_t n, void *paths, const FSEventStreamEventFlags *flags, const FSEventStreamEventId *ids) {
	filewatchReports((uintptr_t)handle, n, (char **)paths, (FSEventStreamEventFlags *)flags);
}

static FSEventStreamRef stream_open(char **paths, int n, uintptr_t handle, dispatch_queue_t *queue) {
	CFMutableArrayRef list = CFArrayCreateMutable(NULL, n, &kCFTypeArrayCallBacks);
	for (int i = 0; i < n; i++) {
		CFStringRef path = CFStringCreateWithFileSystemRepresentation(NULL, paths[i]);
		if (!path) {
			CFRelease(list);
			return NULL;
		}
		CFArrayAppendValue(list, path);
		CFRelease(path);
	}
	FSEventStreamContext context = {0, (void *)handle, NULL, NULL, NULL};
	FSEventStreamRef stream = FSEventStreamCreate(NULL, stream_report, &context, list, kFSEventStreamEventIdSinceNow, 0.05,
		kFSEventStreamCreateFlagNoDefer | kFSEventStreamCreateFlagWatchRoot);
	CFRelease(list);
	if (!stream) return NULL;
	*queue = dispatch_queue_create("com.htmlclay.filewatch", DISPATCH_QUEUE_SERIAL);
	FSEventStreamSetDispatchQueue(stream, *queue);
	if (FSEventStreamStart(stream)) return stream;
	FSEventStreamInvalidate(stream);
	FSEventStreamRelease(stream);
	dispatch_release(*queue);
	return NULL;
}

static void stream_drained(void *unused) {}

// The queue is waited for, so no report arrives after this returns.
static void stream_close(FSEventStreamRef stream, dispatch_queue_t queue) {
	FSEventStreamStop(stream);
	FSEventStreamInvalidate(stream);
	dispatch_sync_f(queue, NULL, stream_drained);
	FSEventStreamRelease(stream);
	dispatch_release(queue);
}
*/
import "C"

import (
	"errors"
	"runtime/cgo"
	"unsafe"
)

const (
	flagRootMoved = uint32(C.kFSEventStreamEventFlagRootChanged)
	flagLost      = uint32(C.kFSEventStreamEventFlagUserDropped | C.kFSEventStreamEventFlagKernelDropped | C.kFSEventStreamEventFlagEventIdsWrapped)
)

// macReport is one call from fseventsd: folders something happened in, and what is special about each.
type macReport func(paths []string, flags []uint32)

// macSystem is what is asked of fseventsd. Every one of these is a message to it, so every one can hang.
type macSystem struct {
	// open starts a stream of reports about folders and everything below them. close ends it.
	open func(folders []string, report macReport) (close func(), err error)
	// number grows with every change anywhere on this Mac.
	number func() uint64
}

var fsevents = macSystem{open: openStream, number: func() uint64 { return uint64(C.FSEventsGetCurrentEventId()) }}

func openStream(folders []string, report macReport) (func(), error) {
	paths := make([]*C.char, len(folders))
	for i, folder := range folders {
		paths[i] = C.CString(folder)
		defer C.free(unsafe.Pointer(paths[i]))
	}
	handle := cgo.NewHandle(report)
	var queue C.dispatch_queue_t
	stream := C.stream_open(&paths[0], C.int(len(paths)), C.uintptr_t(handle), &queue)
	if stream == nil {
		handle.Delete()
		return nil, errors.New("macOS refused a stream of change reports")
	}
	return func() {
		C.stream_close(stream, queue)
		handle.Delete()
	}, nil
}

//export filewatchReports
func filewatchReports(handle C.uintptr_t, n C.size_t, paths **C.char, flags *C.FSEventStreamEventFlags) {
	names := make([]string, n)
	marks := make([]uint32, n)
	for i, path := range unsafe.Slice(paths, n) {
		names[i] = C.GoString(path)
		marks[i] = uint32(unsafe.Slice(flags, n)[i])
	}
	cgo.Handle(handle).Value().(macReport)(names, marks)
}
