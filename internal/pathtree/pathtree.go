// Package pathtree answers whether one path lies in another's folder, for the
// stores that keep an answer for a whole folder.
package pathtree

import (
	"path/filepath"
	"runtime"
	"slices"
	"strings"
)

// Fold is path in the one spelling its disk treats as the same file: lower case
// on a Mac and on Windows, which ignore letter case, as internal/tier does.
func Fold(path string) string {
	if runtime.GOOS == "darwin" || runtime.GOOS == "windows" {
		return strings.ToLower(path)
	}
	return path
}

// Same reports whether two paths, as written, name the same file.
func Same(a, b string) bool { return Fold(a) == Fold(b) }

// SameCommand reports whether two command lines run the same program with the
// same arguments.
func SameCommand(a, b []string) bool {
	return len(a) == len(b) && (len(a) == 0 || Same(a[0], b[0]) && slices.Equal(a[1:], b[1:]))
}

// Inside reports whether path is dir or lies anywhere under it, so /a/bc is not
// inside /a/b. It compares the paths as written and never reads the disk, so
// callers pass real paths.
func Inside(dir, path string) bool {
	if dir == "" || path == "" {
		return false
	}
	dir, path = Fold(filepath.Clean(dir)), Fold(filepath.Clean(path))
	if path == dir {
		return true
	}
	rel, err := filepath.Rel(dir, path)
	if err != nil {
		return false
	}
	return rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
}
