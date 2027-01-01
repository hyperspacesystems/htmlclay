package filewatch

import (
	"errors"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"golang.org/x/sys/unix"
)

const (
	// linuxTreeMask has no IN_MODIFY: a download or a log makes thousands of those before the close, which is reported.
	linuxTreeMask = unix.IN_CLOSE_WRITE | unix.IN_ATTRIB | unix.IN_CREATE | unix.IN_DELETE | unix.IN_MOVED_FROM | unix.IN_MOVED_TO |
		unix.IN_ONLYDIR | unix.IN_DONT_FOLLOW

	// linuxGather is how long events are collected after some were read, so that a checkout wakes the watcher 20 times a
	// second and not for every file.
	linuxGather = 50 * time.Millisecond
)

// linuxTree reads inotify for a Tree. inotify watches one folder and not what is below it, so whoever lists folders says so
// before each listing. A watch belongs to the folder and not to its name: it goes along when the folder is moved, and ends
// when the folder is deleted. No folder is held open, so a drive can be unmounted.
type linuxTree struct {
	tree *Tree
	// root is the folder's path without links, which is how the table of mounts names it.
	root string
	skip func(rel string) bool
	logf func(format string, args ...any)
	// most is how many folders all trees together watch at most.
	most int

	inotify, mounts, halt int
	done                  chan struct{}

	mu sync.Mutex
	// watches is the watch on each folder, and names is every name that the folder of a watch is known by. One that was moved
	// has its old name too until that is forgotten, because it may be back there before anybody looks.
	watches map[string]int32
	names   map[int32][]string
	short   bool
}

// linuxWatched is how many folders are watched now, by every tree together.
var linuxWatched atomic.Int64

// WatchTree opens the reports about root. The error is ErrNoReports for a disk that others can change without this Linux.
func WatchTree(root string, o TreeOptions) (*Tree, error) {
	return watchLinux(root, o, linuxShare())
}

func watchLinux(root string, o TreeOptions, most int) (*Tree, error) {
	root, err := filepath.EvalSymlinks(root)
	if err != nil {
		return nil, err
	}
	kind, err := diskKind(root)
	if err != nil {
		return nil, err
	}
	if !reportingDisk(kind) {
		return nil, fmt.Errorf("%w, because it is on a network drive or another disk that Linux does not watch (type %#x)", ErrNoReports, kind)
	}
	l := &linuxTree{
		tree: newTree(), root: root, skip: o.Skip, logf: o.Logf, most: most,
		done: make(chan struct{}), watches: make(map[string]int32), names: make(map[int32][]string),
	}
	l.tree.system = l
	if l.inotify, err = unix.InotifyInit1(unix.IN_CLOEXEC | unix.IN_NONBLOCK); err != nil {
		return nil, fmt.Errorf("Linux gives this user no more change reports (fs.inotify.max_user_instances): %w", err)
	}
	if l.halt, err = unix.Eventfd(0, unix.EFD_CLOEXEC); err != nil {
		_ = unix.Close(l.inotify)
		return nil, err
	}
	// Without the table this is -1, which poll leaves out.
	l.mounts, _ = unix.Open("/proc/self/mountinfo", unix.O_RDONLY|unix.O_CLOEXEC, 0)
	go l.tend(l.mounted())
	return l.tree, nil
}

// linuxShare is a quarter of the folders this user may watch. An editor or a build tool that finds none left does not start.
func linuxShare() int {
	limit, _ := os.ReadFile("/proc/sys/fs/inotify/max_user_watches")
	n, err := strconv.Atoi(strings.TrimSpace(string(limit)))
	if err != nil {
		return math.MaxInt
	}
	return n / 4
}

func diskKind(path string) (int64, error) {
	var disk unix.Statfs_t
	if err := unix.Statfs(path, &disk); err != nil {
		return 0, &os.PathError{Op: "statfs", Path: path, Err: err}
	}
	return disk.Type, nil
}

// reportingDisk names the disks that change only through this Linux. On any other, such as a server, a cloud drive or a
// folder shared with a virtual machine's host, inotify is silent about what others do.
func reportingDisk(kind int64) bool {
	switch kind {
	case unix.EXT4_SUPER_MAGIC, unix.BTRFS_SUPER_MAGIC, unix.XFS_SUPER_MAGIC, unix.F2FS_SUPER_MAGIC, unix.BCACHEFS_SUPER_MAGIC,
		unix.TMPFS_MAGIC, unix.OVERLAYFS_SUPER_MAGIC, unix.ECRYPTFS_SUPER_MAGIC, unix.MSDOS_SUPER_MAGIC, unix.EXFAT_SUPER_MAGIC,
		0x2fc12fc1, // ZFS
		0x7366746e: // NTFS
		return true
	}
	return false
}

func (l *linuxTree) tend(mounted string) {
	defer close(l.done)
	raw := make([]byte, 64<<10)
	waits := []unix.PollFd{{Fd: int32(l.halt), Events: unix.POLLIN}, {Fd: int32(l.inotify), Events: unix.POLLIN}, {Fd: int32(l.mounts), Events: unix.POLLPRI}}
	for {
		// A signal ends the wait early, and then there is nothing to read.
		_, _ = unix.Poll(waits, -1)
		if waits[0].Revents != 0 {
			return
		}
		if waits[2].Revents != 0 {
			if now := l.mounted(); now != mounted {
				mounted = now
				l.tree.noteAll()
			}
		}
		n, _ := unix.Read(l.inotify, raw)
		if n > 0 {
			l.report(raw[:n])
		}
		if n < len(raw)/2 {
			_, _ = unix.Poll(waits[:1], int(linuxGather.Milliseconds()))
		}
	}
}

// mountNames undoes how the table of mounts writes a path that has a space in it.
var mountNames = strings.NewReplacer(`\040`, " ", `\011`, "\t", `\012`, "\n", `\134`, `\`)

// mounted is every mount the folder is in and every mount in the folder. inotify says nothing when a drive or a server
// appears on top of a folder.
func (l *linuxTree) mounted() string {
	table, _ := os.ReadFile("/proc/self/mountinfo")
	var here strings.Builder
	for mount := range strings.Lines(string(table)) {
		fields := strings.Fields(mount)
		if len(fields) < 5 {
			continue
		}
		at := mountNames.Replace(fields[4])
		if isBelow(at, l.root) || isBelow(l.root, at) {
			here.WriteString(mount)
		}
	}
	return here.String()
}

func (l *linuxTree) report(raw []byte) {
	l.mu.Lock()
	defer l.mu.Unlock()
	for event, name := range inotifyEvents(raw) {
		if event.Mask&unix.IN_Q_OVERFLOW != 0 {
			l.tree.noteAll()
		}
		if event.Mask&unix.IN_MOVE_SELF != 0 {
			l.tree.note("", false)
		}
		for _, rel := range slices.Clone(l.names[event.Wd]) {
			if event.Mask&unix.IN_IGNORED != 0 {
				// The folder was deleted or its drive unmounted. One that was made again at once may even have the same
				// number on the disk, so nothing else tells that it needs a new watch.
				l.drop(rel)
			}
			if name == "" || !l.skip(strings.TrimPrefix(rel+"/"+name, "/")) {
				l.tree.note(rel, false)
			}
		}
	}
}

// listing puts a watch on a folder that is about to be listed. It asks Linux every time, because only Linux knows whether the
// watch from the last time is still there and on this folder.
func (l *linuxTree) listing(rel string) bool {
	// Held during the call to Linux, so that a report about the new watch waits for its name.
	l.mu.Lock()
	defer l.mu.Unlock()
	path, mask := filepath.Join(l.root, rel), uint32(linuxTreeMask)
	if rel == "" {
		mask |= unix.IN_MOVE_SELF
		l.watchAbove()
	}
	old, had := l.watches[rel]
	if !had && linuxWatched.Load() >= int64(l.most) {
		l.sayShort()
		return false
	}
	wd, err := unix.InotifyAddWatch(l.inotify, path, mask)
	watch := int32(wd)
	if had && watch == old {
		return true
	}
	l.drop(rel)
	if err != nil {
		if errors.Is(err, unix.ENOSPC) {
			l.sayShort()
		}
		return false
	}
	if l.names[watch] == nil {
		if kind, err := diskKind(path); err != nil || !reportingDisk(kind) {
			_, _ = unix.InotifyRmWatch(l.inotify, uint32(watch))
			return false
		}
		linuxWatched.Add(1)
	}
	l.watches[rel] = watch
	l.names[watch] = append(l.names[watch], rel)
	return true
}

// watchAbove has Linux report when a folder above the served one is moved, which takes the served one along.
func (l *linuxTree) watchAbove() {
	for dir := l.root; dir != "/"; {
		dir = filepath.Dir(dir)
		_, _ = unix.InotifyAddWatch(l.inotify, dir, unix.IN_MOVE_SELF|unix.IN_ONLYDIR)
	}
}

func (l *linuxTree) sayShort() {
	if !l.short {
		l.short = true
		l.logf("there are more folders than Hyperclay Desktop may watch (fs.inotify.max_user_watches); the others are checked at intervals")
	}
}

func (l *linuxTree) forget(rel string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.drop(rel)
}

// drop takes a name off its watch, and ends the watch with the last one.
func (l *linuxTree) drop(rel string) {
	watch, had := l.watches[rel]
	if !had {
		return
	}
	delete(l.watches, rel)
	l.names[watch] = slices.DeleteFunc(l.names[watch], func(name string) bool { return name == rel })
	if len(l.names[watch]) == 0 {
		delete(l.names, watch)
		linuxWatched.Add(-1)
		_, _ = unix.InotifyRmWatch(l.inotify, uint32(watch))
	}
}

// doubt has nothing to test: inotify does not fall silent, and it says when it lost something.
func (l *linuxTree) doubt() {}

func (l *linuxTree) close() {
	_, _ = unix.Write(l.halt, []byte{1, 0, 0, 0, 0, 0, 0, 0})
	<-l.done
	linuxWatched.Add(-int64(len(l.names)))
	for _, fd := range []int{l.inotify, l.mounts, l.halt} {
		_ = unix.Close(fd)
	}
}
