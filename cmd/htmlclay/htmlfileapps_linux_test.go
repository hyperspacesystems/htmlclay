//go:build linux

package main

import (
	"errors"
	"path/filepath"
	"testing"

	"github.com/panphora/htmlclay/internal/appworker"
	"github.com/panphora/htmlclay/internal/htmlfileapps"
)

// appTestHost is a Linux host with apps and desktop grants on, its desktop
// files in the test's home, and its app windows recorded in opened instead of
// started. Linux has no bookmarks; the tests that read a kept folder's row get
// one as on the Mac.
func appTestHost(t *testing.T, home string, opened *[]string) *app {
	t.Helper()
	t.Setenv("XDG_DATA_HOME", filepath.Join(home, ".local", "share"))
	t.Setenv("XDG_CACHE_HOME", filepath.Join(home, ".cache"))
	savedCan, savedOpen, savedUnregister := appWindowsCanOpen, openAppWith, unregisterLauncher
	savedBookmark, savedResolve := bookmarkFor, resolveBookmark
	savedWorkerBM, savedWorkerResolve := appworker.Bookmark, appworker.ResolveBookmark
	appWindowsCanOpen = func() bool { return true }
	openAppWith = func(_ *app, r htmlfileapps.Record) error { *opened = append(*opened, r.LauncherPath); return nil }
	unregisterLauncher = func(string) error { return nil }
	bookmarkFor = func(string) ([]byte, error) { return []byte("bm"), nil }
	resolveBookmark = func([]byte) (string, bool, error) { return "", false, errors.New("no bookmark") }
	appworker.Bookmark = func(string) ([]byte, error) { return []byte("bm"), nil }
	appworker.ResolveBookmark = func([]byte) (string, bool, error) { return "", false, errors.New("no bookmark") }
	t.Cleanup(func() {
		appWindowsCanOpen, openAppWith, unregisterLauncher = savedCan, savedOpen, savedUnregister
		bookmarkFor, resolveBookmark = savedBookmark, savedResolve
		appworker.Bookmark, appworker.ResolveBookmark = savedWorkerBM, savedWorkerResolve
	})
	a := newTestApp(t, home)
	a.nativeGrants = true
	a.startHTMLFileApps()
	return a
}
