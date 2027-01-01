package htmlfileapps

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"testing"
)

const (
	notesID = "0123456789abcdef"
	timerID = "fedcba9876543210"
)

func appsFolders(t *testing.T) (old, folder string) {
	t.Helper()
	folder = filepath.Join(t.TempDir(), AppsFolderName)
	old = OldAppsFolder(folder)
	if old == "" || old == folder {
		t.Fatalf("the old folder of %s is %q", folder, old)
	}
	return old, folder
}

func putShortcut(t *testing.T, folder, name, id string) string {
	t.Helper()
	data, err := BuildLNK(LNKSpec{Target: `C:\htmlclay.exe`, Arguments: "--app " + id, AppUserModel: WindowsAppID(id)})
	if err != nil {
		t.Fatal(err)
	}
	return putFile(t, filepath.Join(folder, name), data)
}

func putFile(t *testing.T, path string, data []byte) string {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, data, 0o644); err != nil {
		t.Fatal(err)
	}
	return path
}

func wantGone(t *testing.T, path string) {
	t.Helper()
	if _, err := os.Lstat(path); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("%s is still there (%v)", path, err)
	}
}

// The whole folder takes the new name, so what the person put in it comes along
// and a Dock item that points at the folder still finds it. Bug that fails it:
// making a new folder and moving only the apps.
func TestMoveAppsFolderRenamesTheFolderItself(t *testing.T) {
	old, folder := appsFolders(t)
	putShortcut(t, old, "Notes.lnk", notesID)
	putFile(t, filepath.Join(old, "read me.txt"), []byte("mine"))
	before, err := os.Stat(old)
	if err != nil {
		t.Fatal(err)
	}
	// On Windows a FileInfo looks up which folder it is only when asked, by its path, so ask before the move.
	os.SameFile(before, before)
	if err := os.Mkdir(folder, 0o755); err != nil { // an empty one is no obstacle
		t.Fatal(err)
	}
	for range 2 { // a second run has nothing to do
		if err := MoveAppsFolder(old, folder); err != nil {
			t.Fatal(err)
		}
	}
	after, err := os.Stat(folder)
	if err != nil || !os.SameFile(before, after) {
		t.Fatalf("%s is not the folder that was at %s (%v)", folder, old, err)
	}
	wantGone(t, old)
	if got := LaunchersIn(folder, notesID); len(got) != 1 {
		t.Fatalf("launchers of the app = %v, want one", got)
	}
	if data, err := os.ReadFile(filepath.Join(folder, "read me.txt")); err != nil || string(data) != "mine" {
		t.Fatalf("the person's own file: %q, %v", data, err)
	}
}

// With both folders in use, as after a downgrade that installed one more app,
// every app ends up in the new one and none replaces another. Bug that fails
// it: renaming onto a name that is taken, which deletes the app that had it.
func TestMoveAppsFolderMergesIntoAFolderInUse(t *testing.T) {
	old, folder := appsFolders(t)
	putShortcut(t, old, "Notes.lnk", notesID)
	putFile(t, filepath.Join(old, ".DS_Store"), []byte("x"))
	kept := putShortcut(t, folder, "Notes.lnk", timerID)
	if err := MoveAppsFolder(old, folder); err != nil {
		t.Fatal(err)
	}
	if id := InstallIDOf(kept); id != timerID {
		t.Fatalf("the app that was in the new folder is now %q", id)
	}
	if got := LaunchersIn(folder, notesID); len(got) != 1 || got[0] != filepath.Join(folder, "Notes 2.lnk") {
		t.Fatalf("the moved app is at %v", got)
	}
	wantGone(t, old)
}

// A file that is not an app's stays where the person put it, and so does the
// folder around it. Bug that fails it: deleting the old folder with what is in it.
func TestMoveAppsFolderLeavesOtherFilesInAMerge(t *testing.T) {
	old, folder := appsFolders(t)
	putShortcut(t, old, "Notes.lnk", notesID)
	mine := putFile(t, filepath.Join(old, "read me.txt"), []byte("mine"))
	putShortcut(t, folder, "Timer.lnk", timerID)
	if err := MoveAppsFolder(old, folder); err != nil {
		t.Fatal(err)
	}
	if data, err := os.ReadFile(mine); err != nil || string(data) != "mine" {
		t.Fatalf("the person's own file: %q, %v", data, err)
	}
	if got := LaunchersIn(folder, notesID); len(got) != 1 {
		t.Fatalf("launchers of the moved app = %v, want one", got)
	}
}

// Linux keeps launchers in a folder shared with every other app. Bug that fails
// it: answering a folder beside it, which the move would then rename onto it.
func TestOldAppsFolderIsOnlyForAFolderNamedAfterTheApp(t *testing.T) {
	if got := OldAppsFolder("/home/a/.local/share/applications"); got != "" {
		t.Fatalf("OldAppsFolder = %q, want none", got)
	}
}
