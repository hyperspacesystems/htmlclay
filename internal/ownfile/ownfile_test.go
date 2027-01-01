package ownfile

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
)

func TestTarget(t *testing.T) {
	for _, tc := range []struct{ goos, file, want string }{
		{"darwin", "/Applications/HTMLClay.app", "/Applications/Hyperclay Desktop.app"},
		{"darwin", "/Users/ann/Tools/HTMLClay.app", "/Users/ann/Tools/Hyperclay Desktop.app"},
		{"darwin", "/Applications/Hyperclay Desktop.app", ""},
		{"darwin", "/Applications/My editor.app", ""},
		{"linux", "/home/ann/.local/bin/htmlclay", "/home/ann/.local/bin/hyperclay"},
		{"linux", "/home/ann/.local/bin/hyperclay", ""},
		{"linux", "/home/ann/bin/htmlclay-2.4", ""},
		{"windows", `C:\Users\Ann\AppData\Local\Programs\HTMLClay\htmlclay.exe`, `C:\Users\Ann\AppData\Local\Programs\Hyperclay Desktop\hyperclay.exe`},
		{"windows", `C:\Users\Ann\AppData\Local\programs\htmlclay\HTMLClay.exe`, `C:\Users\Ann\AppData\Local\programs\Hyperclay Desktop\hyperclay.exe`},
		{"windows", `D:\Tools\HTMLClay\htmlclay.exe`, `D:\Tools\HTMLClay\hyperclay.exe`},
		{"windows", `D:\Tools\hyperclay.exe`, ""},
	} {
		got, ok := Target(tc.goos, tc.file)
		if got != tc.want || ok != (tc.want != "") {
			t.Errorf("Target(%s, %s) = %q, %v; want %q", tc.goos, tc.file, got, ok, tc.want)
		}
	}
}

func TestTakeMovesOnceAndNeverReplaces(t *testing.T) {
	dir := t.TempDir()
	file, target := filepath.Join(dir, "htmlclay"), filepath.Join(dir, "sub", "hyperclay")
	if err := os.WriteFile(file, []byte("new"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := Take(file, target); err != nil {
		t.Fatal(err)
	}
	if got, err := os.ReadFile(target); err != nil || string(got) != "new" {
		t.Fatalf("target holds %q, %v", got, err)
	}
	if err := os.WriteFile(file, []byte("another"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := Take(file, target); !errors.Is(err, ErrTaken) {
		t.Fatalf("taking a used name answered %v", err)
	}
	if got, _ := os.ReadFile(target); string(got) != "new" {
		t.Fatalf("a used name was replaced: %q", got)
	}
}

func TestTheOldPathStillRunsTheApp(t *testing.T) {
	dir := t.TempDir()
	file, target := filepath.Join(dir, "htmlclay"), filepath.Join(dir, "hyperclay")
	if err := os.WriteFile(file, []byte("app"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := Take(file, target); err != nil {
		t.Fatal(err)
	}
	if err := LeaveLink(file, target); err != nil {
		t.Fatal(err)
	}
	if got, err := os.ReadFile(file); err != nil || string(got) != "app" {
		t.Fatalf("the old path gives %q, %v", got, err)
	}
	// A link is never the app itself, so a start through it renames nothing.
	if err := Take(file, filepath.Join(dir, "third")); err == nil {
		t.Fatal("a link was renamed")
	}
}
