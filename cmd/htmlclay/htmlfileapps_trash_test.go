//go:build darwin || linux

package main

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

// TestTrashedAppDataWaitsAtMostThirtyDays: data held for an app in the Trash
// goes after 30 days even when the Trash cannot be read. Bug that fails it:
// data kept for ever on a computer that hides its Trash from Hyperclay Desktop.
func TestTrashedAppDataWaitsAtMostThirtyDays(t *testing.T) {
	a, _, _ := htmlFileAppsTestApp(t)
	launcher := filepath.Join(a.rt.home, ".Trash", "Focus Timer.app")
	data := filepath.Join(a.rt.home, "Library", "WebKit", "com.htmlclay.app.x")
	for _, dir := range []string{launcher, data} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	now := time.Now()
	if err := a.holdTrashedData(trashedApp{ID: "x", Launcher: launcher, Since: now, Paths: []string{data}}); err != nil {
		t.Fatal(err)
	}
	a.emptyTrashedApps(now.Add(29 * 24 * time.Hour))
	if _, err := os.Stat(data); err != nil {
		t.Fatalf("data deleted before 30 days while the app is in the Trash: %v", err)
	}
	a.emptyTrashedApps(now.Add(31 * 24 * time.Hour))
	if _, err := os.Stat(data); !os.IsNotExist(err) {
		t.Fatalf("data kept after 30 days: %v", err)
	}
}

// TestTrashedAppDataGoesWhenNoAppIsStale: an app held in trashed.json whose
// launcher left the Trash is emptied while Hyperclay Desktop runs, even though no
// recorded app is missing its launcher. Bug that fails it: the data kept for
// ever because only a stale live app starts the sweep.
func TestTrashedAppDataGoesWhenNoAppIsStale(t *testing.T) {
	a, _, _ := htmlFileAppsTestApp(t)
	launcher := filepath.Join(a.rt.home, ".Trash", "Focus Timer.app")
	data := filepath.Join(a.rt.home, "Library", "WebKit", "com.htmlclay.app.x")
	if err := os.MkdirAll(data, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := a.holdTrashedData(trashedApp{ID: "x", Launcher: launcher, Since: time.Now(), Paths: []string{data}}); err != nil {
		t.Fatal(err)
	}
	a.installedAppFacts()
	waitFor(t, "the held app's data to go", func() bool {
		_, err := os.Stat(data)
		return os.IsNotExist(err)
	})
}
