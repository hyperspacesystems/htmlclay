package main

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/panphora/htmlclay/internal/macfs"
	"github.com/panphora/htmlclay/internal/update"
)

func macCopy(t *testing.T, path, version string) string {
	t.Helper()
	if err := os.MkdirAll(filepath.Join(path, "Contents", "MacOS"), 0o755); err != nil {
		t.Fatal(err)
	}
	plist := `<?xml version="1.0" encoding="UTF-8"?><plist version="1.0"><dict><key>CFBundleVersion</key><string>` + version + `</string></dict></plist>`
	if err := os.WriteFile(filepath.Join(path, "Contents", "Info.plist"), []byte(plist), 0o644); err != nil {
		t.Fatal(err)
	}
	return path
}

// macFolders stands in for /Applications and ~/Applications, with a Trash of its own.
func macFolders(t *testing.T) (apps, homeApps, trash string) {
	t.Helper()
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	apps, homeApps, trash = filepath.Join(root, "Applications"), filepath.Join(root, "home", "Applications"), filepath.Join(root, "Trash")
	for _, dir := range []string{apps, homeApps, trash} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	oldFolders, oldOurs, oldTrash := macAppFolders, ourMacApp, trashPath
	macAppFolders = func() []string { return []string{apps, homeApps} }
	ourMacApp = func(string) bool { return true }
	trashPath = func(path string) error { return os.Rename(path, filepath.Join(trash, filepath.Base(path))) }
	t.Cleanup(func() { macAppFolders, ourMacApp, trashPath = oldFolders, oldOurs, oldTrash })
	return apps, homeApps, trash
}

func wantVersion(t *testing.T, bundle, want string) {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(bundle, "Contents", "Info.plist"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(data), "<string>"+want+"</string>") {
		t.Fatalf("%s is not %s: %s", bundle, want, data)
	}
}

func TestAnUpdatedMacAppTakesTheNewName(t *testing.T) {
	apps, _, _ := macFolders(t)
	old, target := macCopy(t, filepath.Join(apps, "HTMLClay.app"), "2.5.0"), filepath.Join(apps, "Hyperclay Desktop.app")
	pin, err := macfs.Bookmark(old)
	if err != nil {
		t.Fatal(err)
	}
	if got := settleMacCopies(old); got != "moved "+target {
		t.Fatalf("answered %q", got)
	}
	wantVersion(t, target, "2.5.0")
	wantVersion(t, old, "2.5.0")
	if isAppBundle(old) {
		t.Fatal("the old path is still an app of its own")
	}
	if at, _, err := macfs.ResolveBookmark(pin); err != nil || at != target {
		t.Fatalf("a Dock icon made for the old app opens %q, %v", at, err)
	}
	if got := settleMacCopies(target); got != "stay" {
		t.Fatalf("the next start answered %q", got)
	}
}

// Dragging the new download beside the old app must not leave two apps, or a
// Dock icon that opens the Trash.
func TestANewDownloadReplacesTheOlderApp(t *testing.T) {
	for _, home := range []bool{false, true} {
		apps, homeApps, trash := macFolders(t)
		folder := apps
		if home {
			folder = homeApps
		}
		old := macCopy(t, filepath.Join(folder, "HTMLClay.app"), "2.4.0")
		bundle := macCopy(t, filepath.Join(apps, "Hyperclay Desktop.app"), "2.5.0")
		pin, err := macfs.Bookmark(old)
		if err != nil {
			t.Fatal(err)
		}
		if got := settleMacCopies(bundle); got != "moved "+bundle {
			t.Fatalf("answered %q", got)
		}
		wantVersion(t, bundle, "2.5.0")
		wantVersion(t, old, "2.5.0")
		if isAppBundle(old) {
			t.Fatal("two apps are left")
		}
		wantVersion(t, filepath.Join(trash, "Hyperclay Desktop.app"), "2.4.0")
		if at, _, err := macfs.ResolveBookmark(pin); err != nil || at != bundle {
			t.Fatalf("a Dock icon made for the old app opens %q, %v", at, err)
		}
	}
}

func TestTheOlderAppStaysWhenTheTrashRefuses(t *testing.T) {
	apps, _, _ := macFolders(t)
	trashPath = func(string) error { return errors.New("no") }
	old := macCopy(t, filepath.Join(apps, "HTMLClay.app"), "2.4.0")
	bundle := macCopy(t, filepath.Join(apps, "Hyperclay Desktop.app"), "2.5.0")
	if got := settleMacCopies(bundle); got != "stay" {
		t.Fatalf("answered %q", got)
	}
	wantVersion(t, old, "2.4.0")
	wantVersion(t, bundle, "2.5.0")
}

// Whichever of two copies starts, one app is left, the newer one, and the start
// goes on in it. A copy that opened the other and quit would lose the file Finder
// sent it.
func TestTheNewerMacAppWins(t *testing.T) {
	for _, tc := range []struct {
		old, new, want string
	}{{"2.6.0", "2.5.0", "2.6.0"}, {"2.5.0", "2.6.0", "2.6.0"}, {"2.5.0", "2.5.0", "2.5.0"}} {
		for _, startsOld := range []bool{true, false} {
			apps, _, trash := macFolders(t)
			old := macCopy(t, filepath.Join(apps, "HTMLClay.app"), tc.old)
			target := macCopy(t, filepath.Join(apps, "Hyperclay Desktop.app"), tc.new)
			started := target
			if startsOld {
				started = old
			}
			if got := settleMacCopies(started); got != "moved "+target {
				t.Fatalf("%s beside %s, starting %s, answered %q", tc.old, tc.new, filepath.Base(started), got)
			}
			wantVersion(t, target, tc.want)
			if isAppBundle(old) {
				t.Fatal("two apps are left")
			}
			if left, err := os.ReadDir(trash); err != nil || len(left) != 1 {
				t.Fatalf("the Trash holds %v, %v", left, err)
			}
		}
	}
}

func TestAFolderThatMayNotChangeKeepsBothMacApps(t *testing.T) {
	apps, homeApps, trash := macFolders(t)
	old := macCopy(t, filepath.Join(apps, "HTMLClay.app"), "2.4.0")
	bundle := macCopy(t, filepath.Join(homeApps, "Hyperclay Desktop.app"), "2.5.0")
	if err := os.Chmod(apps, 0o555); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.Chmod(apps, 0o755) })
	if got := settleMacCopies(bundle); got != "stay" {
		t.Fatalf("answered %q", got)
	}
	wantVersion(t, old, "2.4.0")
	wantVersion(t, bundle, "2.5.0")
	if left, _ := os.ReadDir(trash); len(left) != 0 {
		t.Fatalf("the Trash holds %v", left)
	}
}

// 2.4.0 installs an update it has waiting as it quits, and its supervisor works
// on the old path until the verdict.
func TestANewDownloadWaitsForTheOlderCopysUpdate(t *testing.T) {
	apps, _, _ := macFolders(t)
	old := macCopy(t, filepath.Join(apps, "HTMLClay.app"), "2.4.0")
	bundle := macCopy(t, filepath.Join(apps, "Hyperclay Desktop.app"), "2.5.0")
	dir := t.TempDir()
	state := func(phase string) {
		data, err := json.Marshal(update.State{Schema: update.StateSchema, Phase: phase, Time: time.Now()})
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, "state.json"), data, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	before := olderUpdateWithin
	t.Cleanup(func() { olderUpdateWithin = before })

	state(update.PhaseApplying)
	olderUpdateWithin = 300 * time.Millisecond
	if updateSettles(dir, bundle) {
		t.Fatal("it did not wait for the verdict")
	}
	olderUpdateWithin = time.Minute
	began := time.Now()
	if updateSettles(dir, old) || time.Since(began) > 10*time.Second {
		t.Fatal("the copy being judged waited for its own verdict")
	}
	time.AfterFunc(500*time.Millisecond, func() { state(update.PhaseRolledBack) })
	if !updateSettles(dir, bundle) {
		t.Fatal("it gave up although the verdict came")
	}
}

func TestOtherMacAppsAreLeftAlone(t *testing.T) {
	apps, _, _ := macFolders(t)
	installed := macCopy(t, filepath.Join(apps, "HTMLClay.app"), "2.4.0")
	tried := macCopy(t, filepath.Join(t.TempDir(), "Hyperclay Desktop.app"), "2.5.0")
	if got := settleMacCopies(tried); got != "stay" {
		t.Fatalf("a copy outside Applications answered %q", got)
	}
	wantVersion(t, installed, "2.4.0")

	ourMacApp = func(path string) bool { return path != installed }
	bundle := macCopy(t, filepath.Join(apps, "Hyperclay Desktop.app"), "2.5.0")
	if got := settleMacCopies(bundle); got != "stay" {
		t.Fatalf("beside an app that is not ours it answered %q", got)
	}
	wantVersion(t, installed, "2.4.0")
}
