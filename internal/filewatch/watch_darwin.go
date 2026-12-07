//go:build darwin

package filewatch

import (
	"bytes"
	"path/filepath"
	"runtime"
	"time"
	"unsafe"

	"golang.org/x/sys/unix"
)

const (
	oEvtOnly  = 0x8000
	wakeIdent = 1
	dirFlags  = unix.NOTE_WRITE | unix.NOTE_RENAME | unix.NOTE_DELETE
	fileFlags = unix.NOTE_WRITE | unix.NOTE_EXTEND | unix.NOTE_ATTRIB | unix.NOTE_DELETE | unix.NOTE_RENAME
)

type darwinStamp struct {
	dev       int32
	ino       uint64
	size      int64
	mtimeNano int64
}

func stampFromDarwin(st unix.Stat_t) darwinStamp {
	return darwinStamp{
		dev:       st.Dev,
		ino:       st.Ino,
		size:      st.Size,
		mtimeNano: st.Mtim.Nano(),
	}
}

type platformState struct {
	kq        int
	dirFD     int
	fileFD    int
	path      string
	dir       string
	stamp     darwinStamp
	haveStamp bool
	absent    bool
}

func (w *Watcher) initPlatform(path string) error {
	kq, err := unix.Kqueue()
	if err != nil {
		return err
	}
	unix.CloseOnExec(kq)
	reg := []unix.Kevent_t{{
		Ident:  wakeIdent,
		Filter: unix.EVFILT_USER,
		Flags:  unix.EV_ADD | unix.EV_CLEAR,
	}}
	if _, err := unix.Kevent(kq, reg, nil, nil); err != nil {
		_ = unix.Close(kq)
		return err
	}
	w.plat = platformState{
		kq:     kq,
		dirFD:  -1,
		fileFD: -1,
	}
	w.armTarget(path)
	return nil
}

func (w *Watcher) wakePlatform() {
	w.wakeMu.Lock()
	kq := w.plat.kq
	if kq >= 0 {
		trig := []unix.Kevent_t{{
			Ident:  wakeIdent,
			Filter: unix.EVFILT_USER,
			Fflags: unix.NOTE_TRIGGER,
		}}
		_, _ = unix.Kevent(kq, trig, nil, nil)
	}
	w.wakeMu.Unlock()
}

func (w *Watcher) runPlatform() {
	defer w.closeAllFDs()

	var events [8]unix.Kevent_t
	var settling bool
	var burstStart time.Time
	var deadline time.Time

	for {
		if w.stopping() {
			return
		}
		if next, ok := w.takeRetarget(); ok {
			w.armTarget(next)
			settling = false
		}

		var timeout *unix.Timespec
		if settling {
			wait := time.Until(deadline)
			if wait <= 0 {
				settling = false
				if hold := w.inspectDarwin(burstStart); hold > 0 {
					settling = true
					deadline = time.Now().Add(hold)
					continue
				}
				continue
			}
			ts := unix.NsecToTimespec(wait.Nanoseconds())
			timeout = &ts
		}

		n, err := unix.Kevent(w.plat.kq, nil, events[:], timeout)
		if w.stopping() {
			return
		}
		if err != nil {
			if err == unix.EINTR {
				continue
			}
			return
		}
		if next, ok := w.takeRetarget(); ok {
			w.armTarget(next)
			settling = false
			continue
		}
		if n == 0 {
			if settling {
				settling = false
				if hold := w.inspectDarwin(burstStart); hold > 0 {
					settling = true
					deadline = time.Now().Add(hold)
				}
			}
			continue
		}

		sawVnode := false
		for i := 0; i < n; i++ {
			if events[i].Filter == unix.EVFILT_VNODE {
				sawVnode = true
			}
		}
		if !sawVnode {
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

func (w *Watcher) armTarget(path string) {
	w.closeFileFD()
	w.closeDirFD()
	w.plat.path = path
	w.plat.dir = filepath.Dir(path)
	w.reopenDirFD(w.plat.dir)

	var st unix.Stat_t
	if err := unix.Stat(path, &st); err == nil && (st.Mode&unix.S_IFMT) == unix.S_IFREG && !inTrashPath(path) {
		w.reopenFileFD(path)
		if w.plat.fileFD >= 0 {
			var fst unix.Stat_t
			if unix.Fstat(w.plat.fileFD, &fst) == nil {
				st = fst
			}
		}
		w.plat.stamp = stampFromDarwin(st)
		w.plat.haveStamp = true
		w.plat.absent = false
		return
	}
	w.plat.stamp = darwinStamp{}
	w.plat.haveStamp = false
	w.plat.absent = true
}

// inspectDarwin examines the watched path once a burst settles. It returns a
// positive hold duration when a non-empty file just truncated to zero bytes and
// may still be mid-write.
func (w *Watcher) inspectDarwin(burstStart time.Time) time.Duration {
	var st unix.Stat_t
	err := unix.Stat(w.plat.path, &st)
	if err == nil && (st.Mode&unix.S_IFMT) == unix.S_IFREG && !inTrashPath(w.plat.path) {
		if st.Size == 0 && w.plat.haveStamp && w.plat.stamp.size > 0 {
			if rem := emptySettleDelay - time.Since(burstStart); rem > 0 {
				return rem
			}
		}
		cur := stampFromDarwin(st)
		if w.plat.dirFD < 0 {
			w.reopenDirFD(w.plat.dir)
		}
		if w.plat.fileFD < 0 || !w.plat.haveStamp || cur.dev != w.plat.stamp.dev || cur.ino != w.plat.stamp.ino {
			w.reopenFileFD(w.plat.path)
			if w.plat.fileFD >= 0 {
				var fst unix.Stat_t
				if unix.Fstat(w.plat.fileFD, &fst) == nil {
					cur = stampFromDarwin(fst)
				}
			}
		}
		if !w.plat.haveStamp || w.plat.absent || cur != w.plat.stamp {
			w.plat.stamp = cur
			w.plat.haveStamp = true
			w.plat.absent = false
			w.enqueue(Event{Kind: Changed, Path: w.plat.path})
		}
		return 0
	}

	// Nothing regular sits at w.plat.path. Check whether the open file descriptor
	// moved to a new path outside the Trash.
	if w.plat.fileFD >= 0 {
		if resolved, rerr := fdPathDarwin(w.plat.fileFD); rerr == nil && resolved != "" {
			resolved = canonicalWatchPath(resolved)
			var fdSt, resSt unix.Stat_t
			if !inTrashPath(resolved) &&
				unix.Fstat(w.plat.fileFD, &fdSt) == nil && fdSt.Nlink > 0 &&
				unix.Stat(resolved, &resSt) == nil &&
				resSt.Dev == fdSt.Dev && resSt.Ino == fdSt.Ino {
				if resolved != w.plat.path {
					old := w.plat.path
					w.plat.path = resolved
					w.setCurrentPath(resolved)
					w.plat.stamp = stampFromDarwin(resSt)
					w.plat.haveStamp = true
					w.plat.absent = false
					if newDir := filepath.Dir(resolved); newDir != w.plat.dir {
						w.plat.dir = newDir
						w.reopenDirFD(newDir)
					}
					w.enqueue(Event{Kind: Moved, Path: resolved, OldPath: old})
				}
				return 0
			}
		}
	}

	w.closeFileFD()
	var dirSt unix.Stat_t
	if unix.Stat(w.plat.dir, &dirSt) != nil {
		w.closeDirFD()
	}
	w.plat.haveStamp = false
	if !w.plat.absent {
		w.plat.absent = true
		w.enqueue(Event{Kind: Missing, Path: w.plat.path})
	}
	return 0
}

func (w *Watcher) reopenDirFD(dir string) {
	w.closeDirFD()
	fd, err := unix.Open(dir, oEvtOnly|unix.O_CLOEXEC, 0)
	if err != nil {
		return
	}
	reg := []unix.Kevent_t{{
		Ident:  uint64(fd),
		Filter: unix.EVFILT_VNODE,
		Flags:  unix.EV_ADD | unix.EV_CLEAR,
		Fflags: dirFlags,
	}}
	if _, err := unix.Kevent(w.plat.kq, reg, nil, nil); err != nil {
		_ = unix.Close(fd)
		return
	}
	w.plat.dirFD = fd
}

func (w *Watcher) reopenFileFD(path string) {
	w.closeFileFD()
	fd, err := unix.Open(path, oEvtOnly|unix.O_CLOEXEC, 0)
	if err != nil {
		return
	}
	reg := []unix.Kevent_t{{
		Ident:  uint64(fd),
		Filter: unix.EVFILT_VNODE,
		Flags:  unix.EV_ADD | unix.EV_CLEAR,
		Fflags: fileFlags,
	}}
	if _, err := unix.Kevent(w.plat.kq, reg, nil, nil); err != nil {
		_ = unix.Close(fd)
		return
	}
	w.plat.fileFD = fd
}

func (w *Watcher) closeFileFD() {
	if w.plat.fileFD >= 0 {
		_ = unix.Close(w.plat.fileFD)
		w.plat.fileFD = -1
	}
}

func (w *Watcher) closeDirFD() {
	if w.plat.dirFD >= 0 {
		_ = unix.Close(w.plat.dirFD)
		w.plat.dirFD = -1
	}
}

func (w *Watcher) closeAllFDs() {
	w.closeFileFD()
	w.closeDirFD()
	w.wakeMu.Lock()
	if w.plat.kq >= 0 {
		_ = unix.Close(w.plat.kq)
		w.plat.kq = -1
	}
	w.wakeMu.Unlock()
}

func fdPathDarwin(fd int) (string, error) {
	buf := make([]byte, unix.PathMax)
	_, _, errno := unix.Syscall(unix.SYS_FCNTL, uintptr(fd), unix.F_GETPATH, uintptr(unsafe.Pointer(&buf[0])))
	runtime.KeepAlive(buf)
	if errno != 0 {
		return "", errno
	}
	if n := bytes.IndexByte(buf, 0); n >= 0 {
		return string(buf[:n]), nil
	}
	return string(buf), nil
}
