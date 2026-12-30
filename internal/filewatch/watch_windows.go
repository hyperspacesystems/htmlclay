//go:build windows

package filewatch

import (
	"math"
	"os"
	"path/filepath"
	"strings"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

// fileRetry is how often a page is looked at when nothing reports changes in its folder.
const fileRetry = 500 * time.Millisecond

type winStamp struct {
	file      fileID
	size      int64
	mtimeNano int64
}

// fileID is Windows' FILE_ID_INFO, the number of a file on its disk.
type fileID struct {
	disk   uint64
	number [2]uint64
}

// known is false for a disk that numbers no files, which says 0 or all ones for each of them.
func (id fileID) known() bool {
	return id.number != [2]uint64{} && id.number[0] != math.MaxUint64
}

// platformState holds no handle of its own: one in the page's folder would keep every folder above it from being renamed.
type platformState struct {
	wake chan struct{}
	// tree reports changes in the page's folder, nil when nothing does.
	tree *Tree
	path string
	// stamp is zero while the page is not there.
	stamp winStamp
}

func (w *Watcher) initPlatform(path string) error {
	w.plat.wake = make(chan struct{}, 1)
	w.follow(path)
	return nil
}

func (w *Watcher) wakePlatform() { poke(w.plat.wake) }

func (w *Watcher) runPlatform() {
	defer w.unfollow()
	burst, look := time.Time{}, time.NewTimer(fileRetry)
	defer look.Stop()
	for {
		var reports <-chan struct{}
		if w.plat.tree != nil {
			reports = w.plat.tree.Wake()
		}
		select {
		case <-w.stopCh:
			return
		case <-w.plat.wake:
			if next, ok := w.takeRetarget(); ok {
				w.follow(next)
				burst = time.Time{}
				look.Reset(fileRetry)
			}
		case <-reports:
			w.plat.tree.Take()
			if burst.IsZero() {
				burst = time.Now()
			}
			look.Reset(max(min(settleDelay, time.Until(burst.Add(maxBurstDelay))), 0))
		case <-look.C:
			if burst.IsZero() {
				burst = time.Now()
			}
			if hold := w.inspect(burst); hold > 0 {
				look.Reset(hold)
				continue
			}
			burst = time.Time{}
			if w.plat.tree == nil || !w.plat.tree.Live() {
				look.Reset(fileRetry)
			}
		}
	}
}

func (w *Watcher) follow(path string) {
	w.unfollow()
	w.plat.path = path
	w.listen()
	w.plat.stamp = stampOf(path)
}

func (w *Watcher) unfollow() {
	if w.plat.tree != nil {
		w.plat.tree.Close()
		w.plat.tree = nil
	}
}

// listen asks for reports about the page's folder, but not about the folders in it.
func (w *Watcher) listen() {
	w.plat.tree, _ = WatchTree(filepath.Dir(w.plat.path), TreeOptions{
		Skip: func(rel string) bool { return strings.Contains(rel, "/") },
		Logf: func(string, ...any) {},
	})
}

// inspect looks at the page and tells what happened to it. It answers how long to wait for a page that is being written.
func (w *Watcher) inspect(burst time.Time) time.Duration {
	was, path := w.plat.stamp, w.plat.path
	is := stampOf(path)
	if is.size == 0 && was.size > 0 && is != (winStamp{}) {
		if rest := emptySettleDelay - time.Since(burst); rest > 0 {
			return rest
		}
	}
	if is == was {
		return 0
	}
	w.plat.stamp = is
	if is != (winStamp{}) {
		if w.plat.tree == nil && was == (winStamp{}) {
			w.listen()
		}
		w.enqueue(Event{Kind: Changed, Path: path})
		return 0
	}
	if name, now := w.renamedTo(path, was); name != "" {
		w.plat.path, w.plat.stamp = name, now
		w.setCurrentPath(name)
		w.enqueue(Event{Kind: Moved, Path: name, OldPath: path})
		return 0
	}
	w.enqueue(Event{Kind: Missing, Path: path})
	return 0
}

// renamedTo finds the page under another name in its folder. A file with two names is not followed, because either could be
// meant.
func (w *Watcher) renamedTo(path string, was winStamp) (renamed string, now winStamp) {
	if !was.file.known() {
		return "", winStamp{}
	}
	dir := filepath.Dir(path)
	entries, _ := os.ReadDir(dir)
	for _, entry := range entries {
		select {
		case <-w.stopCh:
			return "", winStamp{}
		default:
		}
		if entry.Type()&(os.ModeDir|os.ModeSymlink) != 0 {
			continue
		}
		name := filepath.Join(dir, entry.Name())
		if is := stampOf(name); is.file == was.file {
			if renamed != "" {
				return "", winStamp{}
			}
			renamed, now = name, is
		}
	}
	return renamed, now
}

// stampOf is what a page looks like now, zero when it is not there or in the Recycle Bin.
func stampOf(path string) winStamp {
	name, err := windows.UTF16PtrFromString(path)
	if err != nil || inTrashPath(path) {
		return winStamp{}
	}
	const everybody = windows.FILE_SHARE_READ | windows.FILE_SHARE_WRITE | windows.FILE_SHARE_DELETE
	page, err := windows.CreateFile(name, windows.FILE_READ_ATTRIBUTES, everybody, nil, windows.OPEN_EXISTING, 0, 0)
	if err != nil {
		return winStamp{}
	}
	defer windows.CloseHandle(page)
	var info windows.ByHandleFileInformation
	if err := windows.GetFileInformationByHandle(page, &info); err != nil || info.FileAttributes&windows.FILE_ATTRIBUTE_DIRECTORY != 0 {
		return winStamp{}
	}
	var id fileID
	if windows.GetFileInformationByHandleEx(page, windows.FileIdInfo, (*byte)(unsafe.Pointer(&id)), uint32(unsafe.Sizeof(id))) != nil {
		id = fileID{disk: uint64(info.VolumeSerialNumber), number: [2]uint64{uint64(info.FileIndexHigh)<<32 | uint64(info.FileIndexLow)}}
	}
	return winStamp{
		file:      id,
		size:      int64(info.FileSizeHigh)<<32 | int64(info.FileSizeLow),
		mtimeNano: info.LastWriteTime.Nanoseconds(),
	}
}
