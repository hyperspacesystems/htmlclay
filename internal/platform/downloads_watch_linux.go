//go:build linux

package platform

import (
	"bytes"
	"os"
	"path/filepath"
	"unsafe"

	"golang.org/x/sys/unix"
)

// downloadsEvents are the inotify events that bring a file or a folder into a
// watched folder: a write that finished, a move in, a new folder.
const downloadsEvents = unix.IN_CLOSE_WRITE | unix.IN_MOVED_TO | unix.IN_CREATE

// WatchDownloads opens the table at table and notes every HTML file that lands
// in dir, the Downloads folder, or in a folder inside it down to
// downloadsDepth: the ones there now, and each one a browser finishes writing
// or moves in, or an unpacked archive puts in a new folder, while Hyperclay Desktop
// runs. MarkDigest then knows the file as downloaded wherever it goes on the
// same disk. stop ends the watch and closes the table; it is safe to call when
// err is not nil.
func WatchDownloads(table, dir string) (stop func(), err error) {
	t, err := openDownloads(table, dir)
	if err != nil {
		return func() {}, err
	}
	setDownloads(t)
	stop = func() { setDownloads(nil) }
	fd, err := unix.InotifyInit1(unix.IN_CLOEXEC | unix.IN_NONBLOCK)
	if err != nil {
		return stop, err
	}
	wd, err := unix.InotifyAddWatch(fd, t.dir, downloadsEvents)
	if err != nil {
		unix.Close(fd)
		return stop, err
	}
	w := &downloadsWatch{t: t, fd: fd, dirs: map[int32]watchedDir{int32(wd): {path: t.dir}}}
	events := os.NewFile(uintptr(fd), "inotify")
	t.noteTree(t.dir, 0, func(dir string, depth int) {
		if depth > 0 {
			w.add(dir, depth)
		}
	})
	go w.run(events)
	return func() {
		events.Close()
		setDownloads(nil)
	}, nil
}

type watchedDir struct {
	path  string
	depth int
}

// downloadsWatch is the inotify watch on Downloads and the folders in it. Only
// WatchDownloads, before the watch runs, and the watch itself touch dirs.
type downloadsWatch struct {
	t    *downloadsTable
	fd   int
	dirs map[int32]watchedDir
}

// add watches a folder inside Downloads. A folder moved out stops being watched.
func (w *downloadsWatch) add(dir string, depth int) {
	wd, err := unix.InotifyAddWatch(w.fd, dir, downloadsEvents|unix.IN_MOVE_SELF)
	if err == nil {
		w.dirs[int32(wd)] = watchedDir{path: dir, depth: depth}
	}
}

// run handles inotify events until events closes.
func (w *downloadsWatch) run(events *os.File) {
	buf := make([]byte, 64<<10)
	for {
		n, err := events.Read(buf)
		if err != nil {
			return
		}
		for at := 0; at+unix.SizeofInotifyEvent <= n; {
			ev := (*unix.InotifyEvent)(unsafe.Pointer(&buf[at]))
			start := at + unix.SizeofInotifyEvent
			end := min(start+int(ev.Len), n)
			w.handle(ev.Wd, ev.Mask, string(bytes.TrimRight(buf[start:end], "\x00")))
			at = end
		}
	}
}

// handle notes the HTML file an event names, and walks and watches a folder
// that came in.
func (w *downloadsWatch) handle(wd int32, mask uint32, name string) {
	dir, ok := w.dirs[wd]
	switch {
	case !ok:
	case mask&(unix.IN_MOVE_SELF|unix.IN_IGNORED) != 0:
		if mask&unix.IN_MOVE_SELF != 0 {
			_, _ = unix.InotifyRmWatch(w.fd, uint32(wd))
		}
		delete(w.dirs, wd)
	case name == "":
	case mask&unix.IN_ISDIR != 0:
		if mask&(unix.IN_CREATE|unix.IN_MOVED_TO) != 0 && dir.depth < downloadsDepth {
			w.t.noteTree(filepath.Join(dir.path, name), dir.depth+1, w.add)
		}
	case mask&(unix.IN_CLOSE_WRITE|unix.IN_MOVED_TO) != 0 && isHTMLName(name):
		w.t.note(filepath.Join(dir.path, name))
	}
}
