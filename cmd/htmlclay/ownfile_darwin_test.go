package main

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/panphora/htmlclay/internal/macfs"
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

func TestTheNewerMacAppWins(t *testing.T) {
	apps, _, trash := macFolders(t)
	old := macCopy(t, filepath.Join(apps, "HTMLClay.app"), "2.6.0")
	target := macCopy(t, filepath.Join(apps, "Hyperclay Desktop.app"), "2.5.0")
	if got := settleMacCopies(target); got != "open "+old {
		t.Fatalf("the older one answered %q", got)
	}
	if got := settleMacCopies(old); got != "moved "+target {
		t.Fatalf("the newer one answered %q", got)
	}
	wantVersion(t, target, "2.6.0")
	wantVersion(t, filepath.Join(trash, "Hyperclay Desktop.app"), "2.5.0")

	second := t.TempDir()
	same := macCopy(t, filepath.Join(second, "HTMLClay.app"), "2.5.0")
	other := macCopy(t, filepath.Join(second, "Hyperclay Desktop.app"), "2.5.0")
	if got := settleMacCopies(same); got != "open "+other {
		t.Fatalf("on the same version it answered %q", got)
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
