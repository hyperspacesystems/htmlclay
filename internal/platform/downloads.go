//go:build !windows

package platform

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/panphora/htmlclay/internal/jsonkeep"
)

// downloadsVersion is the version of downloads-seen.json this build reads and
// writes; downloadsKeep is how long a file noted there is remembered.
const (
	downloadsVersion = 1
	downloadsKeep    = 90 * 24 * time.Hour
)

// downloadsDepth is how many folders deep under Downloads HTML Clay notes HTML
// files: an app unpacked from an archive lands a folder or two down.
const downloadsDepth = 3

// downloadsTable is what HTML Clay noted in the Downloads folder on Linux: each
// HTML file by device and inode, with when it was first seen there, so a file
// moved out of Downloads before HTML Clay ever opened it still counts as
// downloaded. Mark is the digest MarkDigest answers for it, made once at first
// sight, so an edit in place or a save that keeps the mark keeps it.
type downloadsTable struct {
	mu    sync.Mutex
	path  string
	dir   string
	now   func() time.Time
	files []seenFile
	extra map[string]json.RawMessage
}

type seenFile struct {
	Dev  uint64    `json:"dev"`
	Ino  uint64    `json:"ino"`
	At   time.Time `json:"at"`
	Mark string    `json:"mark"`
}

func (f seenFile) is(st dirStat) bool { return f.Dev == st.dev && f.Ino == st.ino }

type downloadsFile struct {
	Files []seenFile `json:"files"`
}

var opened struct {
	sync.Mutex
	table *downloadsTable
}

func setDownloads(t *downloadsTable) {
	opened.Lock()
	defer opened.Unlock()
	opened.table = t
}

func openedDownloads() *downloadsTable {
	opened.Lock()
	defer opened.Unlock()
	return opened.table
}

// openDownloads reads the table at path, or starts an empty one, for the
// Downloads folder dir.
func openDownloads(path, dir string) (*downloadsTable, error) {
	if real, err := filepath.EvalSymlinks(dir); err == nil {
		dir = real
	}
	t := &downloadsTable{path: path, dir: filepath.Clean(dir), now: time.Now}
	data, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return t, nil
	}
	if err != nil {
		return nil, err
	}
	var file downloadsFile
	if _, t.extra, err = jsonkeep.Read(data, downloadsVersion, &file); err != nil {
		return nil, fmt.Errorf("platform: %s: %w", path, err)
	}
	t.files = file.Files
	return t, nil
}

// seenMark is the digest of path's first sight in Downloads, or empty. A file
// still under the Downloads folder that was never noted is noted now: that is
// its first sight.
func seenMark(path string) (string, error) {
	t := openedDownloads()
	if t == nil {
		return "", nil
	}
	return t.mark(path)
}

func (t *downloadsTable) mark(path string) (string, error) {
	st, ok := statPath(path)
	if !ok {
		return "", fmt.Errorf("platform: cannot read %s", path)
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	if f, ok := t.find(st); ok {
		return f.Mark, nil
	}
	if !t.holds(path) || !isHTMLName(path) {
		return "", nil
	}
	return t.addLocked(st)
}

// note records path's first sight, once.
func (t *downloadsTable) note(path string) {
	st, ok := statPath(path)
	if !ok {
		return
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	if _, ok := t.find(st); !ok {
		_, _ = t.addLocked(st)
	}
}

// noteTree records every HTML file in dir, a folder depth folders below
// Downloads, and in the folders inside it down to downloadsDepth. watch, when
// not nil, is called for each folder before it is read, so a file that lands
// while the walk runs is not missed. Symlinks are not followed.
func (t *downloadsTable) noteTree(dir string, depth int, watch func(dir string, depth int)) {
	if watch != nil {
		watch(dir, depth)
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return
	}
	for _, e := range entries {
		path := filepath.Join(dir, e.Name())
		switch {
		case e.Type().IsRegular() && isHTMLName(e.Name()):
			t.note(path)
		case e.IsDir() && depth < downloadsDepth:
			t.noteTree(path, depth+1, watch)
		}
	}
}

// carry gives the file at to the first sight the file at from had. A copy
// gets a row of its own; a save, which renames to over from next, moves from's
// row to to, so saving a downloaded file never grows the table. A row to had
// already goes: its inode belonged to a file that is gone.
func (t *downloadsTable) carry(from, to string, move bool) {
	src, ok := statPath(from)
	if !ok {
		return
	}
	dst, ok := statPath(to)
	if !ok {
		return
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	f, ok := t.find(src)
	if !ok {
		return
	}
	t.files = slices.DeleteFunc(t.files, func(x seenFile) bool { return x.is(dst) || move && x.is(src) })
	f.Dev, f.Ino = dst.dev, dst.ino
	t.files = append(t.files, f)
	_ = t.saveLocked()
}

func carrySeen(from, to string, move bool) {
	if t := openedDownloads(); t != nil {
		t.carry(from, to, move)
	}
}

func (t *downloadsTable) find(st dirStat) (seenFile, bool) {
	i := slices.IndexFunc(t.files, func(f seenFile) bool { return f.is(st) })
	if i < 0 {
		return seenFile{}, false
	}
	return t.files[i], true
}

// holds reports whether path is under the Downloads folder, compared after
// resolving symlinks on both sides, as Fedora Silverblue's /home is.
func (t *downloadsTable) holds(path string) bool {
	if real, err := filepath.EvalSymlinks(path); err == nil {
		path = real
	}
	return strings.HasPrefix(filepath.Clean(path), t.dir+string(filepath.Separator))
}

func (t *downloadsTable) addLocked(st dirStat) (string, error) {
	at := t.now().UTC()
	f := seenFile{Dev: st.dev, Ino: st.ino, At: at, Mark: seenDigest(st.dev, st.ino, at)}
	t.files = append(t.files, f)
	return f.Mark, t.saveLocked()
}

// saveLocked drops what is older than downloadsKeep and writes the table.
func (t *downloadsTable) saveLocked() error {
	cutoff := t.now().Add(-downloadsKeep)
	t.files = slices.DeleteFunc(t.files, func(f seenFile) bool { return f.At.Before(cutoff) })
	data, err := jsonkeep.Write(downloadsFile{Files: t.files}, jsonkeep.Header{Version: downloadsVersion, MinReader: downloadsVersion}, t.extra)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(t.path), 0o700); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(filepath.Dir(t.path), ".downloads-seen-*")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	_, err = tmp.Write(data)
	if err == nil {
		err = tmp.Sync()
	}
	if closeErr := tmp.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		return err
	}
	if err := os.Chmod(tmp.Name(), 0o600); err != nil {
		return err
	}
	return os.Rename(tmp.Name(), t.path)
}

func isHTMLName(name string) bool {
	switch strings.ToLower(filepath.Ext(name)) {
	case ".html", ".htm", ".htmlclay":
		return true
	}
	return false
}
