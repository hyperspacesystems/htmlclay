package served

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"syscall"
)

// watchIgnoredNames is root-observer's IGNORED list, which names folders and
// files a served root may hold but never reports; every leading-dot path is
// covered by the dot rule below.
var watchIgnoredNames = map[string]bool{
	"node_modules":   true,
	"sites-versions": true,
	"tailwindcss":    true,
	"Thumbs.db":      true,
}

func watcherIgnoredName(name string) bool {
	return strings.HasPrefix(name, ".") || watchIgnoredNames[name]
}

// watcherIgnored is root-observer's ignored test for one root-relative name.
func watcherIgnored(rel string) bool {
	for segment := range strings.SplitSeq(rel, "/") {
		if segment != "" && watcherIgnoredName(segment) {
			return true
		}
	}
	return false
}

type watchKind byte

const (
	watchNothing watchKind = iota
	watchFile
	watchDir
)

// watchEntry is what one name looked like. The zero value is a name with nothing there.
type watchEntry struct {
	kind  watchKind
	size  int64
	mtime int64
	// ctime is when the file's record last changed, which no program can set back. Zero where the system has none.
	ctime int64
	// id tells a folder from another folder that took its name.
	id uint64
	// remote is a file whose bytes are not on this disk: reading it would download it.
	remote bool
	// owed is a change that was reported while the bytes were away, so nobody has judged it yet.
	owed bool
	// link is a link, a pipe or a device, which the dashboard's list leaves out.
	link bool
}

// same reports whether nothing happened to a name between two looks. A folder is the same while it is a folder: what is in
// it is compared name by name.
func (e watchEntry) same(o watchEntry) bool {
	if e.kind != watchFile || o.kind != watchFile {
		return e.kind == o.kind
	}
	return e.size == o.size && e.mtime == o.mtime && !e.touched(o)
}

// touched is a file whose size and time are as they were and whose record changed: an edit that put the old time back, or
// only a new permission or tag. A file whose bytes a cloud client took away was not edited. One whose bytes arrived counts,
// because an edit made on another computer can show its new size and time before it can be read.
func (e watchEntry) touched(o watchEntry) bool {
	return !o.remote && (e.remote || e.ctime != 0 && o.ctime != 0 && e.ctime != o.ctime)
}

// moved is a folder whose record changed without a change of the names in it, which set both times. It may have been away
// and back since the last look, with an edit in between that no report named.
func (e watchEntry) moved(o watchEntry) bool {
	return e.ctime != o.ctime && o.ctime != o.mtime
}

type watchName struct {
	name string
	watchEntry
	// unread is a name that is there and cannot be looked at, such as a mount whose server is gone. What is known of it stands.
	unread bool
}

func watchEntryOf(info fs.FileInfo) watchEntry {
	ctime, id, remote := watchDetails(info)
	if info.IsDir() {
		return watchEntry{kind: watchDir, mtime: info.ModTime().UnixNano(), ctime: ctime, id: id}
	}
	return watchEntry{
		kind: watchFile, size: info.Size(), mtime: info.ModTime().UnixNano(), ctime: ctime, remote: remote,
		// Not "irregular": on Windows every file of a cloud folder is that.
		link: info.Mode()&(fs.ModeSymlink|fs.ModeNamedPipe|fs.ModeSocket|fs.ModeDevice) != 0,
	}
}

// nothingThere is an error that says a path does not exist, rather than that it could not be read.
func nothingThere(err error) bool {
	return errors.Is(err, fs.ErrNotExist) || errors.Is(err, syscall.ENOTDIR)
}

// lookAt is what is at one path now, without following a link and without reading the file.
func lookAt(path string) (watchEntry, error) {
	info, err := os.Lstat(path)
	if err != nil {
		if nothingThere(err) {
			err = nil
		}
		return watchEntry{}, err
	}
	return watchEntryOf(info), nil
}

// listFolder is every name in one folder that is not ignored. An error means the listing cannot be believed, so no name may
// be taken as gone.
func listFolder(dir string) ([]watchName, error) {
	folder, err := os.Open(dir)
	if err != nil {
		return nil, err
	}
	entries, err := folder.ReadDir(-1)
	folder.Close()
	if err != nil {
		return nil, err
	}
	listed := make([]watchName, 0, len(entries))
	for _, entry := range entries {
		if watcherIgnoredName(entry.Name()) {
			continue
		}
		info, err := entry.Info()
		if err != nil {
			if !nothingThere(err) {
				listed = append(listed, watchName{name: entry.Name(), unread: true})
			}
			continue
		}
		listed = append(listed, watchName{name: entry.Name(), watchEntry: watchEntryOf(info)})
	}
	return listed, nil
}

func parentOf(rel string) string {
	return rel[:max(strings.LastIndexByte(rel, '/'), 0)]
}

func nameOf(rel string) string {
	return rel[strings.LastIndexByte(rel, '/')+1:]
}

func childOf(dir, name string) string {
	if dir == "" {
		return name
	}
	return dir + "/" + name
}

func (w *rootWatcher) path(rel string) string {
	return filepath.Join(w.baseDir, filepath.FromSlash(rel))
}
