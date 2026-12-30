package served

import (
	"slices"
	"sync"
	"syscall"
	"unsafe"

	"golang.org/x/sys/windows"
)

// folderRow is how one name in a listing begins, in FILE_ID_BOTH_DIR_INFO and in FILE_FULL_DIR_INFO alike. A direct look
// fills in the same fields.
type folderRow struct {
	next, index                     uint32
	created, read, written, changed windows.Filetime
	size, space                     int64
	attributes, nameBytes, tag      uint32
}

// look is one name opened for a moment. Windows refuses to rename a folder while anything in it is open, so a look promises
// to give way, which Windows calls an oplock: a rename that comes meanwhile waits until the look is over. A disk that knows
// no such promise is looked at without one.
type look struct {
	rows    [8 << 10]uint64 // what Windows fills at a time has to begin at a multiple of 8
	file    windows.Handle
	promise windows.Overlapped
	asked   struct {
		version, length uint16
		level, flags    uint32
	}
	answer [6]uint32
	read   windows.Overlapped
}

// looks keeps them off the stack, because Windows writes into a look until it is over.
var looks = sync.Pool{New: func() any { return new(look) }}

// entry is what Windows says of one name. id is the disk's number for it, zero or all ones where the disk has none. A file's change
// time is left out: cloud clients, backup and security programs write their own marks into a file's record, and each mark
// would look like an edit.
func (r *folderRow) entry(id uint64) watchEntry {
	const (
		away = windows.FILE_ATTRIBUTE_OFFLINE | windows.FILE_ATTRIBUTE_RECALL_ON_OPEN | windows.FILE_ATTRIBUTE_RECALL_ON_DATA_ACCESS
		// elsewhere is in the tag of every name that stands for another one: a link, a junction, a disk mounted in a folder.
		// What a cloud drive keeps has a tag without it.
		elsewhere = 0x20000000
		socket    = 0x80000023
	)
	link := r.attributes&windows.FILE_ATTRIBUTE_REPARSE_POINT != 0 && (r.tag&elsewhere != 0 || r.tag == socket)
	if r.attributes&windows.FILE_ATTRIBUTE_DIRECTORY == 0 || link {
		return watchEntry{kind: watchFile, size: r.size, mtime: r.written.Nanoseconds(), remote: r.attributes&away != 0, link: link}
	}
	// Two disks can give two folders the same number, and a disk without numbers gives every folder the same one.
	id ^= uint64(r.created.Nanoseconds())
	changed := r.changed
	if changed == (windows.Filetime{}) {
		// exFAT keeps none. A listing gives the modified time instead, and a direct look nothing.
		changed = r.written
	}
	return watchEntry{kind: watchDir, mtime: r.written.Nanoseconds(), ctime: changed.Nanoseconds(), id: id}
}

func beginLook(path string, access, flags uint32) (*look, error) {
	const (
		everybody     = windows.FILE_SHARE_READ | windows.FILE_SHARE_WRITE | windows.FILE_SHARE_DELETE
		requestOplock = 0x00090240
		readAndHandle = 1 | 2
	)
	name, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return nil, err
	}
	event, err := windows.CreateEvent(nil, 1, 0, nil)
	if err != nil {
		return nil, err
	}
	l := looks.Get().(*look)
	l.promise = windows.Overlapped{HEvent: event}
	l.asked.version, l.asked.length, l.asked.level, l.asked.flags = 1, uint16(unsafe.Sizeof(l.asked)), readAndHandle, 1
	// From here to the promise a rename is refused, so nothing else is done in between.
	l.file, err = windows.CreateFile(name, access, everybody, nil, windows.OPEN_EXISTING,
		windows.FILE_FLAG_BACKUP_SEMANTICS|windows.FILE_FLAG_OVERLAPPED|flags, 0)
	if err != nil {
		windows.CloseHandle(event)
		looks.Put(l)
		return nil, err
	}
	err = windows.DeviceIoControl(l.file, requestOplock, (*byte)(unsafe.Pointer(&l.asked)), uint32(unsafe.Sizeof(l.asked)),
		(*byte)(unsafe.Pointer(&l.answer)), uint32(unsafe.Sizeof(l.answer)), nil, &l.promise)
	if err != windows.ERROR_IO_PENDING {
		windows.SetEvent(event)
	}
	return l, nil
}

func (l *look) end() {
	windows.CloseHandle(l.file)
	windows.WaitForSingleObject(l.promise.HEvent, windows.INFINITE)
	windows.CloseHandle(l.promise.HEvent)
	looks.Put(l)
}

func ask[T any](l *look, class uint32, into *T) error {
	return windows.GetFileInformationByHandleEx(l.file, class, (*byte)(unsafe.Pointer(into)), uint32(unsafe.Sizeof(*into)))
}

// lookAt is what is at one path now, without following a link and without reading the file.
func lookAt(path string) (watchEntry, error) {
	l, err := beginLook(path, windows.FILE_READ_ATTRIBUTES, windows.FILE_FLAG_OPEN_REPARSE_POINT)
	if err != nil {
		if nothingThere(err) {
			err = nil
		}
		return watchEntry{}, err
	}
	defer l.end()
	var record windows.ByHandleFileInformation
	if err := windows.GetFileInformationByHandle(l.file, &record); err != nil {
		return watchEntry{}, err
	}
	var times struct {
		_                               [0]uint64 // begins at a multiple of 8
		created, read, written, changed windows.Filetime
		attributes, _                   uint32
	}
	if err := ask(l, windows.FileBasicInfo, &times); err != nil {
		return watchEntry{}, err
	}
	var tag struct{ attributes, tag uint32 }
	if record.FileAttributes&windows.FILE_ATTRIBUTE_REPARSE_POINT != 0 {
		if err := ask(l, windows.FileAttributeTagInfo, &tag); err != nil {
			return watchEntry{}, err
		}
	}
	row := folderRow{
		created: times.created, written: times.written, changed: times.changed,
		size:       int64(record.FileSizeHigh)<<32 | int64(record.FileSizeLow),
		attributes: record.FileAttributes, tag: tag.tag,
	}
	return row.entry(uint64(record.FileIndexHigh)<<32 | uint64(record.FileIndexLow)), nil
}

// folderTime is a folder's own time. It opens nothing, where os.Lstat opens a cloud drive's folder and lets nobody else in.
func folderTime(path string) (int64, error) {
	name, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return 0, err
	}
	var record windows.Win32FileAttributeData
	if err := windows.GetFileAttributesEx(name, windows.GetFileExInfoStandard, (*byte)(unsafe.Pointer(&record))); err != nil {
		return 0, err
	}
	return record.LastWriteTime.Nanoseconds(), nil
}

// listFolder is every name in one folder that is not ignored. An error means the listing cannot be believed, so no name may
// be taken as gone.
func listFolder(dir string) ([]watchName, error) {
	l, err := beginLook(dir, windows.FILE_LIST_DIRECTORY, 0)
	if err != nil {
		return nil, err
	}
	defer l.end()
	// Where a row of the first kind has the disk's number and the name. A disk without numbers answers only the second kind.
	class, idAt, nameAt := uint32(windows.FileIdBothDirectoryInfo), 96, 104
	listed := []watchName{}
	for first := true; ; first = false {
		err := ask(l, class, &l.rows)
		if err != nil && first {
			class, idAt, nameAt = windows.FileFullDirectoryInfo, 0, 68
			err = ask(l, class, &l.rows)
		}
		if err == windows.ERROR_NO_MORE_FILES || err == windows.ERROR_FILE_NOT_FOUND {
			return listed, nil
		}
		if err == windows.ERROR_INVALID_PARAMETER {
			return nil, syscall.ENOTDIR
		}
		if err != nil {
			return nil, err
		}
		for at := uint32(0); ; {
			start := unsafe.Add(unsafe.Pointer(&l.rows), at)
			row, id := (*folderRow)(start), uint64(0)
			if idAt > 0 {
				id = *(*uint64)(unsafe.Add(start, idAt))
			}
			name := windows.UTF16ToString(unsafe.Slice((*uint16)(unsafe.Add(start, nameAt)), row.nameBytes/2))
			if !watcherIgnoredName(name) {
				listed = append(listed, watchName{name: name, watchEntry: row.entry(id)})
			}
			if row.next == 0 {
				break
			}
			at += row.next
		}
	}
}

// readPage is os.ReadFile, except that a rename waits for it.
func readPage(path string) ([]byte, error) {
	l, err := beginLook(path, windows.GENERIC_READ, 0)
	if err != nil {
		return nil, err
	}
	defer l.end()
	// Without an event of its own, the end of a read cannot be told from the end of the promise.
	arrived, err := windows.CreateEvent(nil, 1, 0, nil)
	if err != nil {
		return nil, err
	}
	defer windows.CloseHandle(arrived)
	for page := []byte{}; ; {
		page = slices.Grow(page, 64<<10)
		l.read = windows.Overlapped{Offset: uint32(len(page)), OffsetHigh: uint32(len(page) >> 32), HEvent: arrived}
		var n uint32
		err := windows.ReadFile(l.file, page[len(page):cap(page)], &n, &l.read)
		if err == nil || err == windows.ERROR_IO_PENDING {
			err = windows.GetOverlappedResult(l.file, &l.read, &n, true)
		}
		if err == windows.ERROR_HANDLE_EOF || err == nil && n == 0 {
			return page, nil
		}
		if err != nil {
			return nil, err
		}
		page = page[:len(page)+int(n)]
	}
}
