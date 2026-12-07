package aitools

import (
	"path/filepath"
	"strings"
)

// dotName reports a name that starts with a dot.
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
