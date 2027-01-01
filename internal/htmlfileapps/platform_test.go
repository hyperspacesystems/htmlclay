package htmlfileapps

import (
	"io/fs"
	"runtime"
	"testing"
)

// skipOnWindows skips a test of the launcher socket, which Hyperclay Desktop opens
// only on macOS (cmd/htmlclay/htmlfileapps_darwin.go).
func skipOnWindows(t *testing.T) {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("the launcher socket runs only on macOS")
	}
}

// privateMode reports whether a file only its owner can read. Windows has no
// mode bits (every writable file reports 0666): there the per-user profile
// folder's access list keeps the file private, so any mode passes.
func privateMode(info fs.FileInfo) bool {
	return runtime.GOOS == "windows" || info.Mode().Perm() == 0o600
}
