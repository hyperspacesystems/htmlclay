//go:build !windows

package xdgtrash

import (
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"
)

var errNoName = errors.New("xdgtrash: no free name in the Trash")

// now is the deletion time; tests replace it.
var now = time.Now

// Trash moves path into the Trash and writes its .trashinfo, so the file
// manager can put it back.
func Trash(path string) error {
	abs, err := filepath.Abs(path)
	if err != nil {
		return err
	}
	info, err := os.Lstat(abs)
	if err != nil {
		return err
	}
	dir, top, err := trashFor(abs, info)
	if err != nil {
		return err
	}
	files, infos := filepath.Join(dir, "files"), filepath.Join(dir, "info")
	if err := os.MkdirAll(files, 0o700); err != nil {
		return err
	}
	if err := os.MkdirAll(infos, 0o700); err != nil {
		return err
	}
	original := abs
	if top != "" {
		original, _ = filepath.Rel(top, abs)
	}
	base := filepath.Base(abs)
	for n := 1; n < 10000; n++ {
		name := numbered(base, n)
		if _, err := os.Lstat(filepath.Join(files, name)); err == nil {
			continue
		}
		infoPath := filepath.Join(infos, name+".trashinfo")
		f, err := os.OpenFile(infoPath, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
		if errors.Is(err, os.ErrExist) {
			continue
		}
		if err != nil {
			return err
		}
		_, werr := f.WriteString(trashInfo(original, now()))
		if cerr := f.Close(); werr == nil {
			werr = cerr
		}
		if werr != nil {
			os.Remove(infoPath)
			return werr
		}
		if err := os.Rename(abs, filepath.Join(files, name)); err != nil {
			os.Remove(infoPath)
			return err
		}
		return nil
	}
	return errNoName
}

// trashInfo is a .trashinfo file: the original path with each segment
// percent-escaped, and the local deletion time.
func trashInfo(original string, at time.Time) string {
	segments := strings.Split(original, "/")
	for i, s := range segments {
		segments[i] = url.PathEscape(s)
	}
	return fmt.Sprintf("[Trash Info]\nPath=%s\nDeletionDate=%s\n", strings.Join(segments, "/"), at.Format("2006-01-02T15:04:05"))
}

// numbered is the n-th name for base: "notes.html", then "notes.2.html".
func numbered(base string, n int) string {
	if n == 1 {
		return base
	}
	ext := filepath.Ext(base)
	stem := strings.TrimSuffix(base, ext)
	if stem == "" {
		stem, ext = base, ""
	}
	return stem + "." + strconv.Itoa(n) + ext
}

func dataHome() string {
	if d := os.Getenv("XDG_DATA_HOME"); filepath.IsAbs(d) {
		return d
	}
	home, _ := os.UserHomeDir()
	return filepath.Join(home, ".local", "share")
}

func device(info os.FileInfo) uint64 {
	if st, ok := info.Sys().(*syscall.Stat_t); ok {
		return uint64(st.Dev)
	}
	return 0
}

// trashFor picks the trash for abs: the home trash on the home's device,
// else the top of abs's device. top is that device's top folder, which the
// info file's path is relative to, or "" for the home trash.
func trashFor(abs string, info os.FileInfo) (dir, top string, err error) {
	home := filepath.Join(dataHome(), "Trash")
	probe := home
	for {
		if hi, err := os.Stat(probe); err == nil {
			if device(hi) == device(info) {
				return home, "", nil
			}
			break
		}
		parent := filepath.Dir(probe)
		if parent == probe {
			break
		}
		probe = parent
	}
	top = filepath.Dir(abs)
	for {
		parent := filepath.Dir(top)
		pi, err := os.Stat(parent)
		if parent == top || err != nil || device(pi) != device(info) {
			break
		}
		top = parent
	}
	uid := strconv.Itoa(os.Getuid())
	shared := filepath.Join(top, ".Trash")
	if si, err := os.Lstat(shared); err == nil && si.IsDir() && si.Mode()&os.ModeSticky != 0 {
		return filepath.Join(shared, uid), top, nil
	}
	return filepath.Join(top, ".Trash-"+uid), top, nil
}
