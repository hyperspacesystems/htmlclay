//go:build !windows

package served

import (
	"io/fs"
	"os"
)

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

// folderTime is a folder's own time.
func folderTime(path string) (int64, error) {
	info, err := os.Lstat(path)
	if err != nil {
		return 0, err
	}
	return info.ModTime().UnixNano(), nil
}

func readPage(path string) ([]byte, error) { return os.ReadFile(path) }
