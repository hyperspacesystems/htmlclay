package aitools

import (
	"errors"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
)

// The most a folder agy reads may hold: it is copied first.
var (
	agyViewMaxFiles     = 20000
	agyViewMaxCopyBytes = int64(512 << 20)
)

var errViewTooBig = errors.New("aitools: the folder is too big to copy for agy")

func dotName(name string) bool { return strings.HasPrefix(name, ".") }

// hasDotPart reports a relative path with any part that starts with a dot,
// "." and ".." included.
func hasDotPart(rel string) bool {
	for _, part := range strings.FieldsFunc(rel, func(r rune) bool { return r == '/' || r == filepath.Separator }) {
		if dotName(part) {
			return true
		}
	}
	return false
}

// buildAgyView copies folder into view, leaving out every file and folder
// whose name starts with a dot. agy reads anything inside its working folder,
// and its rules match exact paths that compare letter case, so on a Mac a
// rule for .env does not stop .ENV (agy 1.5.19 spike, 2026-11-28); agy runs
// in the view instead. Plain files are cloned where the volume can, else
// copied. Links are copied as links: one out of the folder still points out
// of agy's working folder and is refused, and one into a dot folder points
// at nothing. Other entries, and files HTML Clay cannot read, are left out.
func buildAgyView(folder, view string) error {
	if err := os.MkdirAll(view, 0o700); err != nil {
		return err
	}
	files := 0
	var copied int64
	return filepath.WalkDir(folder, func(p string, d fs.DirEntry, err error) error {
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
		if files++; files > agyViewMaxFiles {
			return errViewTooBig
		}
		if cloneFile(p, dst) == nil {
			return nil
		}
		n, err := copyFile(p, dst, agyViewMaxCopyBytes-copied+1)
		copied += n
		if copied > agyViewMaxCopyBytes {
			return errViewTooBig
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
