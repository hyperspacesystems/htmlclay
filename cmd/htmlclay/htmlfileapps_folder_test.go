//go:build darwin

package main

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/panphora/htmlclay/internal/htmlfileapps"
	"github.com/panphora/htmlclay/internal/update"
)

// installedInOldFolder is a host with one app installed, whose folder still has
// the name an older version gave it.
func installedInOldFolder(t *testing.T) (a *app, r htmlfileapps.Record, old string, opened *[]string) {
	t.Helper()
	a, doc, opened := htmlFileAppsTestApp(t)
	stubHTMLFileAppFS(t)
	go answerInstall(t, a, installAnswerInstall)
	if err := a.installHTMLFileApp(doc); err != nil {
		t.Fatal(err)
	}
	r, ok := a.htmlFileApps.store.ForDocument(doc)
	if !ok {
		t.Fatal("the app was not installed")
	}
	old = htmlfileapps.OldAppsFolder(a.htmlFileApps.appsFolder)
	if err := os.Rename(a.htmlFileApps.appsFolder, old); err != nil {
		t.Fatal(err)
	}
	r, err := a.htmlFileApps.store.Update(r.ID, func(x *htmlfileapps.Record) {
		x.LauncherPath = filepath.Join(old, filepath.Base(x.LauncherPath))
	})
	if err != nil {
		t.Fatal(err)
	}
	*opened = nil
	t.Setenv("HOME", a.rt.home)
	a.rt.configDir = standardConfigDir()
	return a, r, old, opened
}

func stayedInOldFolder(t *testing.T, a *app, r htmlfileapps.Record) {
	t.Helper()
	now, ok := a.htmlFileApps.store.Get(r.ID)
	if !ok || now.LauncherPath != r.LauncherPath || !htmlfileapps.LauncherOf(r.LauncherPath, r.ID) {
		t.Fatalf("record = %+v, want the app still at %s", now, r.LauncherPath)
	}
}

// The first start after the rename moves the folder and the record follows, and
// the launcher keeps its seal. Bugs that fail it: a record left on the old path,
// which the next sweep would forget, or a launcher Spotlight was never told about.
func TestInstalledAppsMoveToTheNewFolder(t *testing.T) {
	a, r, old, opened := installedInOldFolder(t)
	a.moveAppsFolder()
	want := filepath.Join(a.htmlFileApps.appsFolder, filepath.Base(r.LauncherPath))
	now, ok := a.htmlFileApps.store.Get(r.ID)
	if !ok || now.LauncherPath != want || now.CDHash != r.CDHash {
		t.Fatalf("record = %+v, want it at %s", now, want)
	}
	if hash, err := htmlfileapps.CDHash(want); err != nil || hash != r.CDHash {
		t.Fatalf("the moved launcher's code hash is %q (%v), want %q", hash, err, r.CDHash)
	}
	if _, err := os.Lstat(old); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("%s is still there", old)
	}
	if !slices.Contains(*opened, "registered:"+want) {
		t.Fatalf("registered %v, want %s", *opened, want)
	}
	a.sweepHTMLFileApps()
	if _, ok := a.htmlFileApps.store.Get(r.ID); !ok {
		t.Fatal("the sweep forgot the moved app")
	}
}

// A start stopped after the app moved and before its record was written, and the
// old folder is still there because the person keeps a file in it. Settings then
// sweeps before the next move runs. Bug that fails it: a sweep that takes the
// app for one the person threw away and deletes what it stored.
func TestTheSweepFollowsAnAppThatAStoppedStartMoved(t *testing.T) {
	a, r, old, _ := installedInOldFolder(t)
	for _, path := range []string{filepath.Join(old, "mine.txt"), filepath.Join(a.htmlFileApps.appsFolder, "also mine.txt")} {
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, nil, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	if err := htmlfileapps.MoveAppsFolder(old, a.htmlFileApps.appsFolder); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(old); err != nil || htmlfileapps.LauncherPresent(r.LauncherPath) {
		t.Fatalf("want the old folder kept without the app: %v", err)
	}
	a.sweepHTMLFileApps()
	if now, ok := a.htmlFileApps.store.Get(r.ID); !ok || !htmlfileapps.LauncherOf(now.LauncherPath, r.ID) {
		t.Fatalf("record = %+v (%v), want the app at its new place", now, ok)
	}
}

// An app the person sorted into a folder of their own moves with it. Bug that
// fails it: following only the apps directly in the folder, so this one leaves
// Settings and its page offers to install it a second time.
func TestAnAppInAFolderOfTheirOwnFollows(t *testing.T) {
	a, r, old, opened := installedInOldFolder(t)
	was := filepath.Join(old, "Work", filepath.Base(r.LauncherPath))
	if err := os.Mkdir(filepath.Dir(was), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(r.LauncherPath, was); err != nil {
		t.Fatal(err)
	}
	if _, err := a.htmlFileApps.store.Update(r.ID, func(x *htmlfileapps.Record) { x.LauncherPath = was }); err != nil {
		t.Fatal(err)
	}
	a.moveAppsFolder()
	want := filepath.Join(a.htmlFileApps.appsFolder, "Work", filepath.Base(was))
	if now, _ := a.htmlFileApps.store.Get(r.ID); now.LauncherPath != want || !slices.Contains(*opened, "registered:"+want) {
		t.Fatalf("record = %+v, registered %v, want %s", now, *opened, want)
	}
}

// A candidate build opened beside the installed app has no record of its apps.
// Bug that fails it: moving their folder, so the installed app loses them.
func TestACandidateBuildLeavesTheFolderAlone(t *testing.T) {
	a, r, _, _ := installedInOldFolder(t)
	a.rt.configDir = t.TempDir()
	a.moveAppsFolder()
	stayedInOldFolder(t, a, r)
}

// An open app keeps its folder until a later start. Bug that fails it: moving a
// bundle out from under its running window.
func TestAnOpenAppKeepsTheOldFolder(t *testing.T) {
	a, r, old, _ := installedInOldFolder(t)
	saved := launcherRunning
	launcherRunning = func(dir string) bool { return dir == old }
	t.Cleanup(func() { launcherRunning = saved })
	a.moveAppsFolder()
	stayedInOldFolder(t, a, r)
}

// After a rollback the older version is what runs next, and it looks in the old
// folder. Bug that fails it: moving before the update is judged.
func TestARolledBackUpdateMovesNothing(t *testing.T) {
	a, r, _, _ := installedInOldFolder(t)
	dir := update.UpdatesDir(a.rt.configDir)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	state := `{"schema":1,"phase":"rolledBack","from":"2.4.0","to":"2.5.0","time":"` + time.Now().UTC().Format(time.RFC3339) + `"}`
	if err := os.WriteFile(filepath.Join(dir, "state.json"), []byte(state), 0o600); err != nil {
		t.Fatal(err)
	}
	if a.updateStays() {
		t.Fatal("the rolled back state was not read")
	}
	a.moveAppsFolder()
	stayedInOldFolder(t, a, r)
}
