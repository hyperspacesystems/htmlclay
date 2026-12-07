//go:build windows

package filewatch

import (
	"errors"
	"path/filepath"
	"strings"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

const windowsReopenDelay = 500 * time.Millisecond

const winNotifyFilter = windows.FILE_NOTIFY_CHANGE_FILE_NAME |
	windows.FILE_NOTIFY_CHANGE_SIZE |
	windows.FILE_NOTIFY_CHANGE_LAST_WRITE |
	windows.FILE_NOTIFY_CHANGE_ATTRIBUTES |
	windows.FILE_NOTIFY_CHANGE_CREATION

type winStamp struct {
	vol       uint32
	idxHigh   uint32
	idxLow    uint32
	size      int64
	mtimeNano int64
}

type platformState struct {
	dirHandle windows.Handle
	ioEvent   windows.Handle
	wakeEvent windows.Handle
	ov        windows.Overlapped
	buf       []byte
	armed     bool

	path           string
	dir            string
	stamp          winStamp
	haveStamp      bool
	absent         bool
	renamedOld     bool
	movedDest      string
	notifyOverflow bool
}

func (w *Watcher) initPlatform(path string) error {
	ioEv, err := windows.CreateEvent(nil, 1, 0, nil)
	if err != nil {
		return err
	}
	wakeEv, err := windows.CreateEvent(nil, 1, 0, nil)
	if err != nil {
		_ = windows.CloseHandle(ioEv)
		return err
	}
	w.plat = platformState{
		dirHandle: windows.InvalidHandle,
		ioEvent:   ioEv,
		wakeEvent: wakeEv,
		buf:       make([]byte, 32<<10),
	}
	w.armTargetWindows(path)
	return nil
}

func (w *Watcher) wakePlatform() {
	w.wakeMu.Lock()
	if w.plat.wakeEvent != 0 && w.plat.wakeEvent != windows.InvalidHandle {
		_ = windows.SetEvent(w.plat.wakeEvent)
	}
	w.wakeMu.Unlock()
}

func (w *Watcher) runPlatform() {
	defer w.closeAllWindows()

	var settling bool
	var burstStart time.Time
	var deadline time.Time

	for {
		if w.stopping() {
			return
		}
		if next, ok := w.takeRetarget(); ok {
			w.armTargetWindows(next)
			settling = false
		}
		if w.plat.dirHandle != windows.InvalidHandle && !w.plat.armed {
			w.startReadWindows()
		}
		if w.plat.dirHandle == windows.InvalidHandle && !settling {
			now := time.Now()
			settling = true
			burstStart = now
			deadline = now.Add(windowsReopenDelay)
		}

		timeoutMs := uint32(windows.INFINITE)
		if settling {
			wait := time.Until(deadline)
			if wait <= 0 {
				settling = false
				if hold := w.inspectWindows(burstStart); hold > 0 {
					settling = true
					deadline = time.Now().Add(hold)
					continue
				}
				continue
			}
			ms := wait.Milliseconds()
			if ms < 1 {
				ms = 1
			}
			timeoutMs = uint32(ms)
		}

		var handles []windows.Handle
		if w.plat.armed {
			handles = []windows.Handle{w.plat.wakeEvent, w.plat.ioEvent}
		} else {
			handles = []windows.Handle{w.plat.wakeEvent}
		}
		status, err := windows.WaitForMultipleObjects(handles, false, timeoutMs)
		if w.stopping() {
			return
		}
		if status == windows.WAIT_OBJECT_0 {
			_ = windows.ResetEvent(w.plat.wakeEvent)
			if next, ok := w.takeRetarget(); ok {
				w.armTargetWindows(next)
				settling = false
			}
			continue
		}
		if status == uint32(windows.WAIT_TIMEOUT) {
			if settling {
				settling = false
				if hold := w.inspectWindows(burstStart); hold > 0 {
					settling = true
					deadline = time.Now().Add(hold)
				}
			}
			continue
		}
		if err != nil || !w.plat.armed || status != windows.WAIT_OBJECT_0+1 {
			continue
		}

		var n uint32
		gerr := windows.GetOverlappedResult(w.plat.dirHandle, &w.plat.ov, &n, false)
		w.plat.armed = false
		_ = windows.ResetEvent(w.plat.ioEvent)
		if gerr != nil {
			plan := planWindowsOverlappedError(errors.Is(gerr, windows.ERROR_NOTIFY_ENUM_DIR))
			if plan.markOverflow {
				w.plat.notifyOverflow = true
			}
			if plan.closeDir {
				w.closeDirWindows()
			}
			if !plan.armSettleTimer {
				continue
			}
		} else {
			if n > 0 {
				w.parseWindowsNotify(w.plat.buf[:n])
			}
			w.startReadWindows()
		}

		now := time.Now()
		if !settling {
			settling = true
			burstStart = now
			deadline = now.Add(settleDelay)
		} else if next := now.Add(settleDelay); next.Before(burstStart.Add(maxBurstDelay)) {
			deadline = next
		} else {
			deadline = burstStart.Add(maxBurstDelay)
		}
	}
}

func (w *Watcher) parseWindowsNotify(raw []byte) {
	base := filepath.Base(w.plat.path)
	at := uint32(0)
	nameOff := uint32(unsafe.Offsetof(windows.FileNotifyInformation{}.FileName))
	for at+nameOff <= uint32(len(raw)) {
		info := (*windows.FileNotifyInformation)(unsafe.Pointer(&raw[at]))
		nameBytes := int(info.FileNameLength)
		nameStart := int(at + nameOff)
		if nameStart+nameBytes > len(raw) {
			break
		}
		u16 := unsafe.Slice((*uint16)(unsafe.Pointer(&raw[nameStart])), nameBytes/2)
		name := windows.UTF16ToString(u16)
		switch info.Action {
		case windows.FILE_ACTION_RENAMED_OLD_NAME:
			w.plat.renamedOld = strings.EqualFold(name, base)
		case windows.FILE_ACTION_RENAMED_NEW_NAME:
			if w.plat.renamedOld && name != "" {
				w.plat.movedDest = filepath.Join(w.plat.dir, name)
			}
			w.plat.renamedOld = false
		default:
			w.plat.renamedOld = false
		}
		if info.NextEntryOffset == 0 {
			break
		}
		at += info.NextEntryOffset
	}
}

func (w *Watcher) armTargetWindows(path string) {
	w.closeDirWindows()
	w.plat.path = path
	w.plat.dir = filepath.Dir(path)
	w.plat.renamedOld = false
	w.plat.movedDest = ""
	w.openDirWindows(w.plat.dir)

	if st, ok := statWindows(path); ok && !inTrashPath(path) {
		w.plat.stamp = st
		w.plat.haveStamp = true
		w.plat.absent = false
		return
	}
	w.plat.stamp = winStamp{}
	w.plat.haveStamp = false
	w.plat.absent = true
}

func (w *Watcher) inspectWindows(burstStart time.Time) time.Duration {
	overflow := w.plat.notifyOverflow
	defer func() {
		w.plat.renamedOld = false
		w.plat.movedDest = ""
		w.plat.notifyOverflow = false
	}()

	if w.plat.dirHandle == windows.InvalidHandle {
		w.openDirWindows(w.plat.dir)
	}

	if cur, ok := statWindows(w.plat.path); ok && !inTrashPath(w.plat.path) {
		if cur.size == 0 && w.plat.haveStamp && w.plat.stamp.size > 0 {
			if rem := emptySettleDelay - time.Since(burstStart); rem > 0 {
				return rem
			}
		}
		if overflow || !w.plat.haveStamp || w.plat.absent || cur != w.plat.stamp {
			w.plat.stamp = cur
			w.plat.haveStamp = true
			w.plat.absent = false
			w.enqueue(Event{Kind: Changed, Path: w.plat.path})
		}
		if w.plat.dirHandle == windows.InvalidHandle {
			return windowsReopenDelay
		}
		return 0
	}

	if dest := w.plat.movedDest; dest != "" && !inTrashPath(dest) {
		dest = canonicalWatchPath(dest)
		if dstSt, ok := statWindows(dest); ok {
			old := w.plat.path
			w.plat.path = dest
			w.setCurrentPath(dest)
			w.plat.stamp = dstSt
			w.plat.haveStamp = true
			w.plat.absent = false
			if newDir := filepath.Dir(dest); !strings.EqualFold(newDir, w.plat.dir) {
				w.plat.dir = newDir
				w.closeDirWindows()
				w.openDirWindows(newDir)
			}
			w.enqueue(Event{Kind: Moved, Path: dest, OldPath: old})
			return 0
		}
	}

	w.plat.haveStamp = false
	if !w.plat.absent {
		w.plat.absent = true
		w.enqueue(Event{Kind: Missing, Path: w.plat.path})
	}
	if w.plat.dirHandle == windows.InvalidHandle {
		return windowsReopenDelay
	}
	return 0
}

func (w *Watcher) openDirWindows(dir string) {
	p, err := windows.UTF16PtrFromString(dir)
	if err != nil {
		return
	}
	h, err := windows.CreateFile(
		p,
		windows.FILE_LIST_DIRECTORY,
		windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE|windows.FILE_SHARE_DELETE,
		nil,
		windows.OPEN_EXISTING,
		windows.FILE_FLAG_BACKUP_SEMANTICS|windows.FILE_FLAG_OVERLAPPED,
		0,
	)
	if err != nil {
		return
	}
	w.plat.dirHandle = h
	w.startReadWindows()
}

func (w *Watcher) startReadWindows() {
	if w.plat.dirHandle == windows.InvalidHandle || w.plat.armed {
		return
	}
	_ = windows.ResetEvent(w.plat.ioEvent)
	w.plat.ov = windows.Overlapped{HEvent: w.plat.ioEvent}
	err := windows.ReadDirectoryChanges(
		w.plat.dirHandle,
		&w.plat.buf[0],
		uint32(len(w.plat.buf)),
		false,
		winNotifyFilter,
		nil,
		&w.plat.ov,
		0,
	)
	if err != nil && err != windows.ERROR_IO_PENDING {
		w.closeDirWindows()
		return
	}
	w.plat.armed = true
}

func (w *Watcher) closeDirWindows() {
	if w.plat.dirHandle == windows.InvalidHandle || w.plat.dirHandle == 0 {
		return
	}
	if w.plat.armed {
		_ = windows.CancelIoEx(w.plat.dirHandle, &w.plat.ov)
		var n uint32
		_ = windows.GetOverlappedResult(w.plat.dirHandle, &w.plat.ov, &n, true)
		w.plat.armed = false
	}
	_ = windows.CloseHandle(w.plat.dirHandle)
	w.plat.dirHandle = windows.InvalidHandle
}

func (w *Watcher) closeAllWindows() {
	w.closeDirWindows()
	if w.plat.ioEvent != 0 && w.plat.ioEvent != windows.InvalidHandle {
		_ = windows.CloseHandle(w.plat.ioEvent)
		w.plat.ioEvent = windows.InvalidHandle
	}
	w.wakeMu.Lock()
	if w.plat.wakeEvent != 0 && w.plat.wakeEvent != windows.InvalidHandle {
		_ = windows.CloseHandle(w.plat.wakeEvent)
		w.plat.wakeEvent = windows.InvalidHandle
	}
	w.wakeMu.Unlock()
}

func statWindows(path string) (winStamp, bool) {
	p, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return winStamp{}, false
	}
	h, err := windows.CreateFile(
		p,
		windows.FILE_READ_ATTRIBUTES,
		windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE|windows.FILE_SHARE_DELETE,
		nil,
		windows.OPEN_EXISTING,
		windows.FILE_ATTRIBUTE_NORMAL,
		0,
	)
	if err != nil {
		return winStamp{}, false
	}
	defer windows.CloseHandle(h)

	var info windows.ByHandleFileInformation
	if err := windows.GetFileInformationByHandle(h, &info); err != nil {
		return winStamp{}, false
	}
	if info.FileAttributes&windows.FILE_ATTRIBUTE_DIRECTORY != 0 {
		return winStamp{}, false
	}
	size := int64(info.FileSizeHigh)<<32 | int64(info.FileSizeLow)
	return winStamp{
		vol:       info.VolumeSerialNumber,
		idxHigh:   info.FileIndexHigh,
		idxLow:    info.FileIndexLow,
		size:      size,
		mtimeNano: info.LastWriteTime.Nanoseconds(),
	}, true
}
