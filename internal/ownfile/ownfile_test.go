package ownfile

import (
	"errors"
	"os"
	"path/filepath"
	"runtime"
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
		want := tc.want
		if tc.goos != "windows" {
			want = filepath.FromSlash(want)
		}
		got, ok := Target(tc.goos, tc.file)
		if got != want || ok != (want != "") {
			t.Errorf("Target(%s, %s) = %q, %v; want %q", tc.goos, tc.file, got, ok, want)
		}
	}
}

func TestAProgramInTempOrDownloadsTakesTheOlderCopysPlace(t *testing.T) {
	const temp, downloads = `C:\Users\Ann\AppData\Local\Temp`, `C:\Users\Ann\Downloads`
	const installed = `C:\Users\Ann\AppData\Local\Programs\HTMLClay\htmlclay.exe`
	for _, tc := range []struct {
		exe, old string
		want     bool
	}{
		{`C:\Users\Ann\AppData\Local\Temp\Temp1_Hyperclay-Desktop-windows-amd64.zip\hyperclay.exe`, installed, true},
		{`c:\users\ann\appdata\local\temp\x\hyperclay.exe`, `C:\Users\Ann\Downloads\htmlclay\htmlclay.exe`, true},
		{`C:\Users\Ann\Downloads\Hyperclay-Desktop-windows-amd64\hyperclay.exe`, installed, true},
		{`C:\Users\Ann\Downloads\Hyperclay-Desktop-windows-amd64\hyperclay.exe`, `C:\Users\Ann\Downloads\htmlclay-windows-amd64\htmlclay.exe`, false},
		{`C:\Users\Ann\AppData\Local\Programs\Hyperclay Desktop\hyperclay.exe`, installed, false},
		{`D:\Tools\hyperclay.exe`, installed, false},
		{`C:\Users\Ann\Downloads2\hyperclay.exe`, installed, false},
	} {
		if got := MovesFirst(tc.exe, tc.old, temp, downloads+`\`); got != tc.want {
			t.Errorf("MovesFirst(%s, %s) = %v", tc.exe, tc.old, got)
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
	if runtime.GOOS == "windows" {
		t.Skip("Windows lets an ordinary account make no link, so the app leaves none there")
	}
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
