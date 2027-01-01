package filewatch

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"
	"unicode"
	"unsafe"

	"golang.org/x/sys/windows"

	"github.com/panphora/htmlclay/internal/platform"
)

const (
	// driveBuffer is how much Windows keeps for a drive between two reads, about 5,000 reports. More than that is lost, and
	// Windows says so.
	driveBuffer = 1 << 20
	// driveRest is how long a drive is left alone after a few reports, so that a program that writes all day wakes Hyperclay
	// Desktop ten times a second and not a thousand times.
	driveRest = 100 * time.Millisecond

	driveNews = windows.FILE_NOTIFY_CHANGE_FILE_NAME | windows.FILE_NOTIFY_CHANGE_DIR_NAME |
		windows.FILE_NOTIFY_CHANGE_SIZE | windows.FILE_NOTIFY_CHANGE_LAST_WRITE |
		// The bytes of an online-only file that arrive change nothing else.
		windows.FILE_NOTIFY_CHANGE_ATTRIBUTES
)

// driveRetry is how long a drive that stopped reporting is left before it is asked again.
var driveRetry = time.Minute

// drive hears every change on one fixed drive, for all the folders watched on it. Its handle is on the drive's top folder,
// because Windows refuses to rename a folder while anything below it is open, and the top folder has no name to change.
type drive struct {
	top    string
	handle windows.Handle
	event  windows.Handle
	asked  windows.Overlapped
	said   []byte
	halt   chan struct{}
	done   chan struct{}

	mu    sync.Mutex
	trees []*winTree
	live  bool
}

// drives are the ones that somebody watches a folder on.
var drives = struct {
	sync.Mutex
	open map[string]*drive
}{open: make(map[string]*drive)}

// winTree is one watched folder's share of what its drive reports.
type winTree struct {
	tree  *Tree
	drive *drive
	skip  func(rel string) bool
	logf  func(format string, args ...any)
	// path is the watched folder as the disk spells it, and way the names from the drive's top folder down to it.
	path string
	way  []folderName
}

// folderName is one folder's name and its short name, such as PROGRA~1, both in capitals. When a program opened a file
// through short names, the report about it has them too.
type folderName struct{ long, short []uint16 }

// WatchTree opens the reports about root. The error is ErrNoReports for a folder that is not on a drive that stays in this
// computer.
func WatchTree(root string, o TreeOptions) (*Tree, error) {
	path, err := locate(root)
	if err != nil {
		return nil, err
	}
	top := filepath.VolumeName(path) + `\`
	w := &winTree{tree: newTree(), skip: o.Skip, logf: o.Logf, path: path}
	for name := range strings.SplitSeq(path[len(top):], `\`) {
		if name != "" {
			w.way = append(w.way, folderName{long: capitals(name)})
		}
	}
	w.learnShortNames()
	w.tree.system = w
	if err := w.join(top); err != nil {
		return nil, err
	}
	return w.tree, nil
}

func (w *winTree) doubt() {}

func (w *winTree) join(top string) error {
	drives.Lock()
	defer drives.Unlock()
	d := drives.open[top]
	if d == nil {
		event, err := windows.CreateEvent(nil, 1, 0, nil)
		if err != nil {
			return err
		}
		d = &drive{top: top, event: event, said: make([]byte, driveBuffer), halt: make(chan struct{}), done: make(chan struct{}), live: true}
		if err := d.open(); err != nil {
			windows.CloseHandle(event)
			return err
		}
		drives.open[top] = d
		go d.listen()
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	w.drive = d
	d.trees = append(slices.Clip(d.trees), w)
	w.tree.live.Store(d.live)
	return nil
}

func (w *winTree) close() {
	drives.Lock()
	defer drives.Unlock()
	d := w.drive
	d.mu.Lock()
	others := slices.DeleteFunc(slices.Clone(d.trees), func(other *winTree) bool { return other == w })
	last := len(others) == 0 && len(d.trees) == 1
	d.trees = others
	if last {
		close(d.halt)
		windows.CancelIoEx(d.handle, nil)
	}
	d.mu.Unlock()
	if last {
		<-d.done
		delete(drives.open, d.top)
	}
}

// open asks for reports, so that everything that happens from now on is told.
func (d *drive) open() error {
	top, err := windows.UTF16PtrFromString(d.top)
	if err != nil {
		return err
	}
	const everybody = windows.FILE_SHARE_READ | windows.FILE_SHARE_WRITE | windows.FILE_SHARE_DELETE
	handle, err := windows.CreateFile(top, windows.FILE_LIST_DIRECTORY, everybody, nil, windows.OPEN_EXISTING,
		windows.FILE_FLAG_BACKUP_SEMANTICS|windows.FILE_FLAG_OVERLAPPED, 0)
	if err != nil {
		return err
	}
	d.mu.Lock()
	d.handle = handle
	d.mu.Unlock()
	if err := d.ask(); err != nil {
		d.shut()
		return err
	}
	return nil
}

func (d *drive) shut() {
	d.mu.Lock()
	defer d.mu.Unlock()
	windows.CloseHandle(d.handle)
	d.handle = windows.InvalidHandle
}

// ask has Windows fill the buffer with what happened since the last time, or with what happens next.
func (d *drive) ask() error {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.closing() {
		return windows.ERROR_OPERATION_ABORTED
	}
	d.asked = windows.Overlapped{HEvent: d.event}
	return windows.ReadDirectoryChanges(d.handle, &d.said[0], uint32(len(d.said)), true, driveNews, nil, &d.asked, 0)
}

func (d *drive) listen() {
	defer close(d.done)
	defer windows.CloseHandle(d.event)
	for {
		err := d.follow()
		d.shut()
		if d.closing() {
			return
		}
		d.turn(false, "Windows stopped reporting changes (%v); checking at intervals until reports are back", err)
		for err != nil {
			if !d.wait(driveRetry) {
				return
			}
			if err = staysHere(d.top); err == nil {
				err = d.open()
			}
		}
		d.turn(true, "reports are back")
	}
}

// follow passes on what Windows says until it stops with an error.
func (d *drive) follow() error {
	for {
		var n uint32
		err := windows.GetOverlappedResult(d.handle, &d.asked, &n, true)
		switch {
		case err == nil && n > 0:
			d.tell(d.said[:n])
			clear(d.said[:n])
		case err == nil || errors.Is(err, windows.ERROR_NOTIFY_ENUM_DIR):
			for _, w := range d.watched() {
				w.tree.noteAll()
			}
		default:
			return err
		}
		if n < driveBuffer/8 && !d.wait(driveRest) {
			return nil
		}
		if err := d.ask(); err != nil {
			return err
		}
	}
}

func (d *drive) tell(said []byte) {
	watched := d.watched()
	for {
		report := (*windows.FileNotifyInformation)(unsafe.Pointer(&said[0]))
		path := unsafe.Slice(&report.FileName, report.FileNameLength/2)
		for _, w := range watched {
			w.hear(report.Action, path)
		}
		if report.NextEntryOffset == 0 {
			return
		}
		said = said[report.NextEntryOffset:]
	}
}

// hear takes one report about the drive. Nearly all of them are about something else, so the path is compared with the
// folder's before anything is kept or converted.
func (w *winTree) hear(action uint32, path []uint16) {
	for _, folder := range w.way {
		end := slices.Index(path, '\\')
		if end < 0 {
			// The watched folder or one above it came, went or has another name. What is new in one has a report of its own.
			if folder.is(path) && action != windows.FILE_ACTION_MODIFIED {
				w.learnShortNames()
				w.tree.note("", false)
				w.tree.noteAll()
			}
			return
		}
		if !folder.is(path[:end]) {
			return
		}
		path = path[end+1:]
	}
	rel := filepath.ToSlash(windows.UTF16ToString(path))
	if !w.skip(rel) {
		w.tree.note(rel[:max(strings.LastIndexByte(rel, '/'), 0)], false)
	}
}

// learnShortNames asks for the short names again after a folder came back, because Windows may have given it another one.
func (w *winTree) learnShortNames() {
	path, err := windows.UTF16PtrFromString(w.path)
	if err != nil {
		return
	}
	short := make([]uint16, windows.MAX_LONG_PATH)
	n, err := windows.GetShortPathName(path, &short[0], uint32(len(short)))
	if err != nil || int(n) > len(short) {
		return
	}
	names := strings.Split(windows.UTF16ToString(short), `\`)[1:]
	for i := range w.way {
		if len(names) == len(w.way) {
			w.way[i].short = capitals(names[i])
		}
	}
}

func (f folderName) is(name []uint16) bool { return sameName(name, f.long) || sameName(name, f.short) }

func sameName(name, capitals []uint16) bool {
	if len(name) != len(capitals) {
		return false
	}
	for i, c := range name {
		if capital(c) != capitals[i] {
			return false
		}
	}
	return true
}

// capital is how a disk compares letters: one by one, in capitals.
func capital(c uint16) uint16 {
	switch {
	case 'a' <= c && c <= 'z':
		return c - 'a' + 'A'
	case c < 0x80:
		return c
	}
	return uint16(unicode.ToUpper(rune(c)))
}

func (d *drive) watched() []*winTree {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.trees
}

// turn tells every folder on the drive that reports stopped or are back. Either way something may have been missed.
func (d *drive) turn(live bool, format string, args ...any) {
	d.mu.Lock()
	d.live = live
	for _, w := range d.trees {
		w.tree.live.Store(live)
	}
	d.mu.Unlock()
	for _, w := range d.watched() {
		w.logf(format, args...)
		w.tree.noteAll()
	}
}

func (d *drive) closing() bool {
	select {
	case <-d.halt:
		return true
	default:
		return false
	}
}

func (d *drive) wait(rest time.Duration) bool {
	select {
	case <-d.halt:
		return false
	case <-time.After(rest):
		return true
	}
}

// locate is where a folder really is, as the disk spells it.
func locate(root string) (string, error) {
	folder, err := platform.OpenShared(root)
	if err != nil {
		return "", err
	}
	path, err := platform.RealPath(folder)
	folder.Close()
	if err != nil {
		return "", err
	}
	// A folder reached through a link, a junction or a drive letter that stands for a folder is on a second path too, and no
	// report about the first one says when that changes. EvalSymlinks follows only the links; it leaves the other two, and
	// changes the spelling.
	given, err := filepath.EvalSymlinks(root)
	if err != nil || linked(root) || !strings.EqualFold(given, path) {
		return "", noReports("the folder is on a network drive or reached through a link or a drive letter that stands for a folder")
	}
	top := filepath.VolumeName(path) + `\`
	if err := staysHere(top); err != nil {
		return "", err
	}
	name, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return "", err
	}
	mount := make([]uint16, windows.MAX_LONG_PATH)
	if err := windows.GetVolumePathName(name, &mount[0], uint32(len(mount))); err != nil {
		return "", err
	}
	if !strings.EqualFold(windows.UTF16ToString(mount), top) {
		return "", noReports("another disk is mounted there")
	}
	return path, nil
}

// linked reports whether path or a folder above it is a symbolic link.
func linked(path string) bool {
	for {
		if info, err := os.Lstat(path); err != nil || info.Mode()&os.ModeSymlink != 0 {
			return true
		}
		above := filepath.Dir(path)
		if above == path {
			return false
		}
		path = above
	}
}

func capitals(name string) []uint16 {
	units, err := windows.UTF16FromString(name)
	if err != nil {
		return nil
	}
	units = units[:len(units)-1]
	for i, c := range units {
		units[i] = capital(c)
	}
	return units
}

func noReports(why string) error { return fmt.Errorf("%w, because %s", ErrNoReports, why) }

// staysHere answers nil for a drive that a handle may stay open on: a disk of this computer that nobody can eject. An open
// handle keeps Windows from ejecting one.
func staysHere(top string) error {
	path, err := windows.UTF16PtrFromString(top)
	if err != nil {
		return err
	}
	if windows.GetDriveType(path) != windows.DRIVE_FIXED {
		return noReports("the drive is a network drive or can be taken out")
	}
	// A folder shared with a virtual machine and some cloud drives say they are a fixed disk.
	name := make([]uint16, windows.MAX_PATH+1)
	if err := windows.GetVolumeInformation(path, nil, 0, nil, nil, nil, &name[0], uint32(len(name))); err != nil {
		return err
	}
	if kind := windows.UTF16ToString(name); kind != "NTFS" {
		return noReports("the disk is " + kind + " and not NTFS")
	}
	if system, err := windows.GetSystemWindowsDirectory(); err == nil && strings.EqualFold(filepath.VolumeName(system), top[:2]) {
		return nil
	}
	if ejectable(top[:2]) {
		return noReports("the disk can be taken out")
	}
	return nil
}

// ejectable reports whether a disk can be taken out while the computer runs. One that does not say counts as ejectable.
func ejectable(letter string) bool {
	path, err := windows.UTF16PtrFromString(`\\.\` + letter)
	if err != nil {
		return true
	}
	disk, err := windows.CreateFile(path, 0, windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE, nil, windows.OPEN_EXISTING, 0, 0)
	if err != nil {
		return true
	}
	defer windows.CloseHandle(disk)
	const (
		queryProperty  = 0x2d1400 // IOCTL_STORAGE_QUERY_PROPERTY
		getHotplugInfo = 0x2d0c14 // IOCTL_STORAGE_GET_HOTPLUG_INFO
	)
	var (
		n     uint32
		query [3]uint32
		about struct {
			Version, Size            uint32
			Kind, KindDetail         byte
			RemovableMedia, Queueing byte
			Offsets                  [4]uint32
			Bus                      uint32
			Rest                     [1024]byte
		}
		hotplug struct {
			Size                                         uint32
			MediaRemovable, MediaHotplug, Hotplug, Cache bool
		}
	)
	if windows.DeviceIoControl(disk, queryProperty, (*byte)(unsafe.Pointer(&query)), uint32(unsafe.Sizeof(query)),
		(*byte)(unsafe.Pointer(&about)), uint32(unsafe.Sizeof(about)), &n, nil) != nil ||
		windows.DeviceIoControl(disk, getHotplugInfo, nil, 0, (*byte)(unsafe.Pointer(&hotplug)), uint32(unsafe.Sizeof(hotplug)), &n, nil) != nil {
		return true
	}
	// SCSI, ATA, RAID, SAS, SATA, a virtual machine's disk, Storage Spaces, NVMe and UFS. USB, FireWire, SD cards, iSCSI and
	// a disk that is a file are not among them.
	fixed := []uint32{1, 3, 8, 10, 11, 14, 16, 17, 19}
	return hotplug.MediaRemovable || hotplug.MediaHotplug || hotplug.Hotplug || !slices.Contains(fixed, about.Bus)
}
