package agyview

import (
	"context"
	"errors"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
)

// The most a folder agy reads may hold: it is copied first.
var (
	maxFiles     = 20000
	maxCopyBytes = int64(512 << 20)
)

// ErrTooBig is a folder past the copy's file or byte limit.
var ErrTooBig = errors.New("agyview: the folder is too big to copy for agy")

// dotName reports a name that starts with a dot, which Hyperclay Desktop keeps out of
// the copy.
func dotName(name string) bool { return strings.HasPrefix(name, ".") }

// Build copies folder into view, leaving out every file and folder
// whose name starts with a dot. agy reads anything inside its working folder,
// and its rules match exact paths that compare letter case, so on a Mac a
// rule for .env does not stop .ENV (agy 1.5.19 spike, 2026-11-28); agy runs
// in the view instead. Plain files are cloned where the volume can, else
// copied. Links are copied as links: one out of the folder still points out
// of agy's working folder and is refused, and one into a dot folder points
// at nothing. Other entries, and files Hyperclay Desktop cannot read, are left out.
func Build(ctx context.Context, folder, view string) error {
	if err := os.MkdirAll(view, 0o700); err != nil {
		return err
	}
	files := 0
	var copied int64
	return filepath.WalkDir(folder, func(p string, d fs.DirEntry, err error) error {
		if err := ctx.Err(); err != nil {
			return err
		}
		if p == folder {
			return err
		}
		if dotName(d.Name()) {
			if d.IsDir() {
				return filepath.SkipDir
			}
			return nil
		}
		if err != nil {
			if d.IsDir() {
				return filepath.SkipDir
			}
			return nil
		}
		rel, err := filepath.Rel(folder, p)
		if err != nil {
			return err
		}
		dst := filepath.Join(view, rel)
		switch {
		case d.IsDir():
			return os.Mkdir(dst, 0o700)
		case d.Type()&fs.ModeSymlink != 0:
			target, err := os.Readlink(p)
			if err != nil {
				return nil
			}
			return os.Symlink(target, dst)
		case !d.Type().IsRegular():
			return nil
		}
		if files++; files > maxFiles {
			return ErrTooBig
		}
		if cloneFile(p, dst) == nil {
			return nil
		}
		n, err := copyFile(p, dst, maxCopyBytes-copied+1)
		copied += n
		if copied > maxCopyBytes {
			return ErrTooBig
		}
		if err != nil {
			os.Remove(dst)
		}
		return nil
	})
}

// copyFile copies at most limit bytes of src into a new file dst.
func copyFile(src, dst string, limit int64) (int64, error) {
	in, err := os.Open(src)
	if err != nil {
		return 0, err
	}
	defer in.Close()
	out, err := os.OpenFile(dst, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return 0, err
	}
	n, err := io.CopyN(out, in, limit)
	if errors.Is(err, io.EOF) {
		err = nil
	}
	if cerr := out.Close(); err == nil {
		err = cerr
	}
	return n, err
}
