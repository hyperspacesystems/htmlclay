//go:build darwin && cgo

package macfs

import (
	"os"
	"path/filepath"
	"testing"
)

// A bookmark keeps finding an HTML file after Finder moves it. Bug that fails
// it: returning the bookmark's original path instead of resolving it.
func TestBookmarkFollowsAMovedFile(t *testing.T) {
	dir := t.TempDir()
	old := filepath.Join(dir, "a.htmlclay")
	if err := os.WriteFile(old, []byte("<html></html>"), 0o644); err != nil {
		t.Fatal(err)
	}
	bookmark, err := Bookmark(old)
	if err != nil {
		t.Fatal(err)
	}
	sub := filepath.Join(dir, "sub")
	if err := os.Mkdir(sub, 0o755); err != nil {
		t.Fatal(err)
	}
	moved := filepath.Join(sub, "renamed.htmlclay")
	if err := os.Rename(old, moved); err != nil {
		t.Fatal(err)
	}
	got, _, err := ResolveBookmark(bookmark)
	if err != nil {
		t.Fatal(err)
	}
	want, err := filepath.EvalSymlinks(moved)
	if err != nil {
		t.Fatal(err)
	}
	if got != want {
		t.Fatalf("ResolveBookmark = %q, want %q", got, want)
	}
}

// A renamed launcher is found by its bundle ID through Launch Services. Bug
// that fails it: reading Spotlight instead, or refusing every id.
func TestAppsForBundleIDUsesLaunchServices(t *testing.T) {
	apps := AppsForBundleID("com.apple.finder")
	if len(apps) == 0 {
		t.Fatal("AppsForBundleID(finder) is empty")
	}
	if filepath.Base(apps[0]) != "Finder.app" {
		t.Fatalf("AppsForBundleID(finder) = %v", apps)
	}
	if got := AppsForBundleID("com.htmlclay.none.0000"); got != nil {
		t.Fatalf("AppsForBundleID(unknown) = %v", got)
	}
}
