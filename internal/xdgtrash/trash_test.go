//go:build !windows

package xdgtrash

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func setup(t *testing.T) (home, trash string) {
	t.Helper()
	root := t.TempDir()
	t.Setenv("XDG_DATA_HOME", filepath.Join(root, "data"))
	now = func() time.Time { return time.Date(2026, 11, 28, 9, 30, 0, 0, time.Local) }
	t.Cleanup(func() { now = time.Now })
	home = filepath.Join(root, "home")
	os.MkdirAll(home, 0o755)
	return home, filepath.Join(root, "data", "Trash")
}

// The file moves into files/ and its info names where it was, escaped. Bug
// that fails it: writing the path unescaped, which a file manager reads wrong
// for a name with a space or a percent sign.
func TestTrashMovesTheFileAndWritesItsInfo(t *testing.T) {
	home, trash := setup(t)
	path := filepath.Join(home, "my notes%.html")
	os.WriteFile(path, []byte("x"), 0o644)
	if err := Trash(path); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatal("the file is still where it was")
	}
	if _, err := os.Stat(filepath.Join(trash, "files", "my notes%.html")); err != nil {
		t.Fatal(err)
	}
	info, _ := os.ReadFile(filepath.Join(trash, "info", "my notes%.html.trashinfo"))
	want := "Path=" + strings.ReplaceAll(strings.ReplaceAll(filepath.Join(home, "my notes%.html"), "%", "%25"), " ", "%20")
	if !strings.Contains(string(info), want+"\n") || !strings.Contains(string(info), "DeletionDate=2026-11-28T09:30:00\n") {
		t.Fatalf("info:\n%s\nwant %s", info, want)
	}
}

// A second file of the same name gets the next number and its own info. Bug
// that fails it: opening the info file without O_EXCL, so the second trashing
// overwrites the first one's info and the first file can never be put back.
func TestTrashNumbersASecondFileOfTheSameName(t *testing.T) {
	home, trash := setup(t)
	for _, dir := range []string{"a", "b"} {
		os.MkdirAll(filepath.Join(home, dir), 0o755)
		path := filepath.Join(home, dir, "notes.html")
		os.WriteFile(path, []byte(dir), 0o644)
		if err := Trash(path); err != nil {
			t.Fatal(err)
		}
	}
	second, err := os.ReadFile(filepath.Join(trash, "files", "notes.2.html"))
	if err != nil || string(second) != "b" {
		t.Fatalf("second file %q, %v", second, err)
	}
	first, _ := os.ReadFile(filepath.Join(trash, "info", "notes.html.trashinfo"))
	if !strings.Contains(string(first), "/a/notes.html") {
		t.Fatalf("first info:\n%s", first)
	}
}

// A file that is not there is an error and leaves nothing behind.
func TestTrashOfAMissingFileFails(t *testing.T) {
	home, trash := setup(t)
	if err := Trash(filepath.Join(home, "gone.html")); err == nil {
		t.Fatal("no error")
	}
	if entries, _ := os.ReadDir(filepath.Join(trash, "info")); len(entries) != 0 {
		t.Fatalf("left %d info files", len(entries))
	}
}
