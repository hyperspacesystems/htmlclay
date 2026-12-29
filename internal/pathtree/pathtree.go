// Package pathtree answers whether one path lies in another's folder, for the
// stores that keep an answer for a whole folder.
package pathtree

import (
	"path/filepath"
	"strings"
)

// Inside reports whether path is dir or lies anywhere under it, so /a/bc is not
// inside /a/b. It compares the paths as written and never reads the disk, so
// callers pass real paths.
func Inside(dir, path string) bool {
	if dir == "" || path == "" {
		return false
	}
	dir, path = filepath.Clean(dir), filepath.Clean(path)
	if path == dir {
		return true
	}
	rel, err := filepath.Rel(dir, path)
	if err != nil {
		return false
	}
	return rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
}
