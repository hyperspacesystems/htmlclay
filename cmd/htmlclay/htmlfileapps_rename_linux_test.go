//go:build linux

package main

import (
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/panphora/htmlclay/internal/htmlfileapps"
)

// A desktop file the person renamed is still the app's: start finds it by its
// install id and records its new name, Rename in Settings replaces it instead
// of leaving a second launcher, and Uninstall moves a renamed one to the Trash.
// Bug that fails it: a lookup that knows only the recorded path (2.2.1, where
// appsForBundleID was nil on Windows and Linux), which left the renamed
// launcher in the app grid after Uninstall, opening nothing.
func TestRenamedDesktopFileStaysTheApps(t *testing.T) {
	a, doc, _ := htmlFileAppsTestApp(t)
	go answerInstall(t, a, installAnswerInstall)
	if err := a.installHTMLFileApp(doc); err != nil {
		t.Fatal(err)
	}
	r, ok := a.htmlFileApps.store.ForDocument(doc)
	if !ok {
		t.Fatal("the app was not installed")
	}
	renamed := filepath.Join(filepath.Dir(r.LauncherPath), "my-timer.desktop")
	if err := os.Rename(r.LauncherPath, renamed); err != nil {
		t.Fatal(err)
	}
	a.serveHTMLFileApps()
	<-a.htmlFileApps.startupDone
	if got, _ := a.htmlFileApps.store.Get(r.ID); got.LauncherPath != renamed {
		t.Fatalf("after start the record names %s, want the renamed %s", got.LauncherPath, renamed)
	}
	if err := a.renameHTMLFileApp(r.ID, "Deep Work"); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(renamed); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("Rename left the renamed launcher beside the new one")
	}
	current, _ := a.htmlFileApps.store.Get(r.ID)
	if !htmlfileapps.LauncherOf(current.LauncherPath, r.ID) {
		t.Fatalf("after Rename the record names %s, which is not the app's", current.LauncherPath)
	}
	moved := filepath.Join(filepath.Dir(current.LauncherPath), "deep.desktop")
	if err := os.Rename(current.LauncherPath, moved); err != nil {
		t.Fatal(err)
	}
	if err := a.uninstallHTMLFileAppByID(r.ID); err != nil {
		t.Fatal(err)
	}
	if left := htmlfileapps.LaunchersIn(filepath.Dir(moved), r.ID); len(left) != 0 {
		t.Fatalf("Uninstall left the renamed launcher: %q", left)
	}
}
