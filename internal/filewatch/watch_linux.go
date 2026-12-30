//go:build linux

package filewatch

import (
	"bytes"
	"iter"
	"os"
	"path/filepath"
	"time"
	"unsafe"

	"golang.org/x/sys/unix"
)

const (
	linuxDirMask  = unix.IN_CLOSE_WRITE | unix.IN_MODIFY | unix.IN_ATTRIB | unix.IN_MOVED_FROM | unix.IN_MOVED_TO | unix.IN_CREATE | unix.IN_DELETE | unix.IN_MOVE_SELF | unix.IN_DELETE_SELF
	linuxFileMask = unix.IN_CLOSE_WRITE | unix.IN_MODIFY | unix.IN_ATTRIB | unix.IN_MOVE_SELF | unix.IN_DELETE_SELF
)

type linuxStamp struct {
	dev       uint64
	ino       uint64
	size      int64
	mtimeNano int64
}

func stampFromLinux(st unix.Stat_t) linuxStamp {
	return linuxStamp{
		dev:       uint64(st.Dev),
		ino:       uint64(st.Ino),
		size:      int64(st.Size),
		mtimeNano: st.Mtim.Nano(),
	}
}

type platformState struct {
	fd          int
	wakeR       int
	wakeW       int
	dirWD       int32
	fileWD      int32
	path        string
	dir         string
	stamp       linuxStamp
	haveStamp   bool
	absent      bool
	movedCookie uint32
	movedDest   string
}

func (w *Watcher) initPlatform(path string) error {
	fd, err := unix.InotifyInit1(unix.IN_CLOEXEC | unix.IN_NONBLOCK)
	if err != nil {
		return err
	}
	var pipe [2]int
	if err := unix.Pipe2(pipe[:], unix.O_CLOEXEC|unix.O_NONBLOCK); err != nil {
		_ = unix.Close(fd)
		return err
	}
	w.plat = platformState{
		fd:     fd,
		wakeR:  pipe[0],
		wakeW:  pipe[1],
		dirWD:  -1,
		fileWD: -1,
	}
	w.armTargetLinux(path)
	return nil
}

func (w *Watcher) wakePlatform() {
	w.wakeMu.Lock()
	if w.plat.wakeW >= 0 {
		_, _ = unix.Write(w.plat.wakeW, []byte{1})
	}
	w.wakeMu.Unlock()
}

func (w *Watcher) runPlatform() {
	defer w.closeAllLinux()

	buf := make([]byte, 32<<10)
	wakeBuf := make([]byte, 64)
	var settling bool
	var burstStart time.Time
	var deadline time.Time

	for {
		if w.stopping() {
			return
		}
		if next, ok := w.takeRetarget(); ok {
			w.armTargetLinux(next)
			settling = false
		}

		timeoutMs := -1
		if settling {
			wait := time.Until(deadline)
			if wait <= 0 {
				settling = false
				if hold := w.inspectLinux(burstStart); hold > 0 {
					settling = true
					deadline = time.Now().Add(hold)
					continue
				}
				continue
			}
			timeoutMs = max(int(wait.Milliseconds()), 1)
		}

		pfds := []unix.PollFd{
			{Fd: int32(w.plat.fd), Events: unix.POLLIN},
			{Fd: int32(w.plat.wakeR), Events: unix.POLLIN},
		}
		n, err := unix.Poll(pfds, timeoutMs)
		if w.stopping() {
			return
		}
		if err != nil {
			if err == unix.EINTR {
				continue
			}
			return
		}
		if pfds[1].Revents&unix.POLLIN != 0 {
			for {
				if _, rerr := unix.Read(w.plat.wakeR, wakeBuf); rerr != nil {
					break
				}
			}
		}
		if next, ok := w.takeRetarget(); ok {
			w.armTargetLinux(next)
			settling = false
			continue
		}
		if n == 0 {
			if settling {
				settling = false
				if hold := w.inspectLinux(burstStart); hold > 0 {
					settling = true
					deadline = time.Now().Add(hold)
				}
			}
			continue
		}
		if pfds[0].Revents&unix.POLLIN == 0 {
			continue
		}

		sawEvent := false
		for {
			nr, rerr := unix.Read(w.plat.fd, buf)
			if nr > 0 {
				sawEvent = true
				w.parseInotify(buf[:nr])
			}
			if rerr != nil || nr == 0 {
				break
			}
		}
		if !sawEvent {
			continue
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

// inotifyEvents is every event that one read of inotify returned, each with the name it is about.
func inotifyEvents(raw []byte) iter.Seq2[*unix.InotifyEvent, string] {
	return func(yield func(*unix.InotifyEvent, string) bool) {
		for at := 0; at+unix.SizeofInotifyEvent <= len(raw); {
			ev := (*unix.InotifyEvent)(unsafe.Pointer(&raw[at]))
			start := at + unix.SizeofInotifyEvent
			at = min(start+int(ev.Len), len(raw))
			if !yield(ev, string(bytes.TrimRight(raw[start:at], "\x00"))) {
				return
			}
		}
	}
}

func (w *Watcher) parseInotify(raw []byte) {
	base := filepath.Base(w.plat.path)
	for ev, name := range inotifyEvents(raw) {
		if ev.Wd == w.plat.dirWD {
			if ev.Mask&unix.IN_MOVED_FROM != 0 && name == base && ev.Cookie != 0 {
				w.plat.movedCookie = ev.Cookie
				w.plat.movedDest = ""
			} else if ev.Mask&unix.IN_MOVED_TO != 0 && ev.Cookie != 0 && ev.Cookie == w.plat.movedCookie && name != "" {
				w.plat.movedDest = filepath.Join(w.plat.dir, name)
			}
			if ev.Mask&unix.IN_IGNORED != 0 {
				w.plat.dirWD = -1
			}
		} else if ev.Wd == w.plat.fileWD && ev.Mask&unix.IN_IGNORED != 0 {
			w.plat.fileWD = -1
		}
	}
}

func (w *Watcher) armTargetLinux(path string) {
	w.rmFileWatchLinux()
	w.rmDirWatchLinux()
	w.plat.path = path
	w.plat.dir = filepath.Dir(path)
	w.plat.movedCookie = 0
	w.plat.movedDest = ""
	w.addDirWatchLinux(w.plat.dir)

	var st unix.Stat_t
	if err := unix.Stat(path, &st); err == nil && (st.Mode&unix.S_IFMT) == unix.S_IFREG && !inTrashPath(path) {
		w.addFileWatchLinux(path)
		w.plat.stamp = stampFromLinux(st)
		w.plat.haveStamp = true
		w.plat.absent = false
		return
	}
	w.plat.stamp = linuxStamp{}
	w.plat.haveStamp = false
	w.plat.absent = true
}

func (w *Watcher) inspectLinux(burstStart time.Time) time.Duration {
	defer func() {
		w.plat.movedCookie = 0
		w.plat.movedDest = ""
	}()

	var st unix.Stat_t
	err := unix.Stat(w.plat.path, &st)
	if err == nil && (st.Mode&unix.S_IFMT) == unix.S_IFREG && !inTrashPath(w.plat.path) {
		if st.Size == 0 && w.plat.haveStamp && w.plat.stamp.size > 0 {
			if rem := emptySettleDelay - time.Since(burstStart); rem > 0 {
				return rem
			}
		}
		cur := stampFromLinux(st)
		if w.plat.dirWD < 0 {
			w.addDirWatchLinux(w.plat.dir)
		}
		if w.plat.fileWD < 0 || !w.plat.haveStamp || cur.dev != w.plat.stamp.dev || cur.ino != w.plat.stamp.ino {
			w.addFileWatchLinux(w.plat.path)
		}
		if !w.plat.haveStamp || w.plat.absent || cur != w.plat.stamp {
			w.plat.stamp = cur
			w.plat.haveStamp = true
			w.plat.absent = false
			w.enqueue(Event{Kind: Changed, Path: w.plat.path})
		}
		return 0
	}

	if dest := w.findMovedLinux(); dest != "" {
		dest = canonicalWatchPath(dest)
		var dstSt unix.Stat_t
		if !inTrashPath(dest) && unix.Stat(dest, &dstSt) == nil && (dstSt.Mode&unix.S_IFMT) == unix.S_IFREG {
			old := w.plat.path
			w.plat.path = dest
			w.setCurrentPath(dest)
			w.plat.stamp = stampFromLinux(dstSt)
			w.plat.haveStamp = true
			w.plat.absent = false
			if newDir := filepath.Dir(dest); newDir != w.plat.dir {
				w.plat.dir = newDir
				w.addDirWatchLinux(newDir)
			}
			w.addFileWatchLinux(dest)
			w.enqueue(Event{Kind: Moved, Path: dest, OldPath: old})
			return 0
		}
	}

	w.rmFileWatchLinux()
	var dirSt unix.Stat_t
	if unix.Stat(w.plat.dir, &dirSt) != nil {
		w.rmDirWatchLinux()
	}
	w.plat.haveStamp = false
	if !w.plat.absent {
		w.plat.absent = true
		w.enqueue(Event{Kind: Missing, Path: w.plat.path})
	}
	return 0
}

func (w *Watcher) findMovedLinux() string {
	if w.plat.movedDest != "" && !inTrashPath(w.plat.movedDest) {
		return w.plat.movedDest
	}
	if !w.plat.haveStamp {
		return ""
	}
	entries, err := os.ReadDir(w.plat.dir)
	if err != nil {
		return ""
	}
	var found string
	for _, entry := range entries {
		if entry.IsDir() {
			continue
		}
		candidate := filepath.Join(w.plat.dir, entry.Name())
		if inTrashPath(candidate) {
			continue
		}
		var st unix.Stat_t
		if unix.Lstat(candidate, &st) == nil &&
			uint64(st.Dev) == w.plat.stamp.dev &&
			uint64(st.Ino) == w.plat.stamp.ino {
			if found != "" {
				return "" // ambiguous hard link
			}
			found = candidate
		}
	}
	return found
}

func (w *Watcher) addDirWatchLinux(dir string) {
	w.rmDirWatchLinux()
	wd, err := unix.InotifyAddWatch(w.plat.fd, dir, linuxDirMask)
	if err == nil {
		w.plat.dirWD = int32(wd)
	}
}

func (w *Watcher) addFileWatchLinux(path string) {
	w.rmFileWatchLinux()
	wd, err := unix.InotifyAddWatch(w.plat.fd, path, linuxFileMask)
	if err == nil {
		w.plat.fileWD = int32(wd)
	}
}

func (w *Watcher) rmDirWatchLinux() {
	if w.plat.dirWD >= 0 {
		_, _ = unix.InotifyRmWatch(w.plat.fd, uint32(w.plat.dirWD))
		w.plat.dirWD = -1
	}
}

func (w *Watcher) rmFileWatchLinux() {
	if w.plat.fileWD >= 0 {
		_, _ = unix.InotifyRmWatch(w.plat.fd, uint32(w.plat.fileWD))
		w.plat.fileWD = -1
	}
}

func (w *Watcher) closeAllLinux() {
	w.rmFileWatchLinux()
	w.rmDirWatchLinux()
	if w.plat.fd >= 0 {
		_ = unix.Close(w.plat.fd)
		w.plat.fd = -1
	}
	if w.plat.wakeR >= 0 {
		_ = unix.Close(w.plat.wakeR)
		w.plat.wakeR = -1
	}
	w.wakeMu.Lock()
	if w.plat.wakeW >= 0 {
		_ = unix.Close(w.plat.wakeW)
		w.plat.wakeW = -1
	}
	w.wakeMu.Unlock()
}
