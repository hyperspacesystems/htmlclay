//go:build linux

package main

import (
	"errors"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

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
	openAppWith = func(_ *app, r htmlfileapps.Record) error { noteOpened(opened, r.LauncherPath); return nil }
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

// At start, an installed app's desktop file is pointed at the program running
// now: the AppImage file when Hyperclay Desktop runs from one. The app keeps its
// install id and data, and a second start writes nothing. Bugs that fail it:
// no repair at start, or a launcher left on the AppImage's mount, which is gone
// once Hyperclay Desktop quits.
func TestStartPointsEachLauncherAtTheRunningProgram(t *testing.T) {
	a, doc, _ := htmlFileAppsTestApp(t)
	go answerInstall(t, a, installAnswerInstall)
	if err := a.installHTMLFileApp(doc); err != nil {
		t.Fatal(err)
	}
	r, ok := a.htmlFileApps.store.ForDocument(doc)
	if !ok {
		t.Fatal("the app was not installed")
	}
	data, err := os.ReadFile(r.LauncherPath)
	if err != nil {
		t.Fatal(err)
	}
	moved := regexp.MustCompile(`(?m)^Exec=.*$`).ReplaceAll(data, []byte("Exec=/tmp/.mount_HTMLClold/usr/bin/htmlclay --app "+r.ID))
	if err := os.WriteFile(r.LauncherPath, moved, 0o644); err != nil {
		t.Fatal(err)
	}
	appImage := filepath.Join(a.rt.home, "Hyperclay Desktop.AppImage")
	if err := os.WriteFile(appImage, []byte("ELF"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("APPIMAGE", appImage)
	t.Setenv("APPDIR", runningFolder(t))
	a.serveHTMLFileApps()
	<-a.htmlFileApps.startupDone
	repaired, err := os.ReadFile(r.LauncherPath)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(repaired), appImage) || strings.Contains(string(repaired), ".mount_HTMLClold") {
		t.Fatalf("the launcher was not pointed at the AppImage:\n%s", repaired)
	}
	if !htmlfileapps.LauncherOf(r.LauncherPath, r.ID) {
		t.Fatal("the repaired launcher no longer names its install")
	}
	info, _ := os.Stat(r.LauncherPath)
	a.repairHTMLFileAppLaunchers()
	if again, _ := os.Stat(r.LauncherPath); !again.ModTime().Equal(info.ModTime()) {
		t.Fatal("a second start rewrote the launcher")
	}
	if _, ok := a.htmlFileApps.store.Get(r.ID); !ok {
		t.Fatal("the repair forgot the app")
	}
}

// An update closes the open app windows and lists them for the start after it.
// When that start restarts once more for its new name, the list stays for the
// next one. Bug that fails it: windows that open for a moment, are closed by the
// second restart before they are ready, and never come back.
func TestAppWindowsWaitForTheRestartThatTakesTheName(t *testing.T) {
	for _, restarts := range []bool{true, false} {
		a, _, _ := htmlFileAppsTestApp(t)
		exe := filepath.Join(t.TempDir(), "htmlclay")
		if err := os.WriteFile(exe, []byte("new version"), 0o755); err != nil {
			t.Fatal(err)
		}
		oldOS, oldProgram, oldChannel := ownFileOS, ownProgram, updateChannel
		ownFileOS, ownProgram, updateChannel = "linux", func() (string, error) { return exe, nil }, "stable"
		t.Cleanup(func() { ownFileOS, ownProgram, updateChannel = oldOS, oldProgram, oldChannel })
		a.judgedAtStart = restarts
		if a.waitsForNewName() != restarts {
			t.Fatalf("waitsForNewName = %v, want %v", !restarts, restarts)
		}
		list := reopenAppsPath(a.rt.configDir)
		if err := os.WriteFile(list, []byte(`["an-app-that-is-gone"]`), 0o600); err != nil {
			t.Fatal(err)
		}
		a.serveHTMLFileApps()
		<-a.htmlFileApps.startupDone
		if _, err := os.Stat(list); (err == nil) != restarts {
			t.Fatalf("with a restart to come (%v), reading the list gives %v", restarts, err)
		}
	}
}

// On Linux and Windows a deleted shortcut never forgets the app or its data:
// the app stays in Settings, where the person removes it, and opening its file
// still finds it. Bugs that fail it:
// hiding the app and sweeping it, which forgets it and deletes its window data
// ten seconds later, a lookup that still needs the shortcut, which offers
// Install again and builds a second app for the same file, or a Remove that
// fails because the shortcut it would throw away is already gone.
func TestAMissingShortcutKeepsTheApp(t *testing.T) {
	a, doc, _ := htmlFileAppsTestApp(t)
	go answerInstall(t, a, installAnswerInstall)
	if err := a.installHTMLFileApp(doc); err != nil {
		t.Fatal(err)
	}
	r, ok := a.htmlFileApps.store.ForDocument(doc)
	if !ok {
		t.Fatal("the app was not installed")
	}
	if err := os.Remove(r.LauncherPath); err != nil {
		t.Fatal(err)
	}
	if facts := a.installedAppFacts(); len(facts) != 1 || facts[0].ID != r.ID {
		t.Fatalf("Settings lost the app whose shortcut is gone: %+v", facts)
	}
	if found, ok := a.findHTMLFileApp(doc, false); !ok || found.ID != r.ID {
		t.Fatal("opening the app's file no longer finds the app")
	}
	if _, ok := a.htmlFileApps.store.ForDocument(doc); !ok {
		t.Fatal("the window no longer counts the file as an installed app's")
	}
	time.Sleep(100 * time.Millisecond)
	if _, ok := a.htmlFileApps.store.Get(r.ID); !ok {
		t.Fatal("the app was forgotten")
	}
	if err := a.uninstallHTMLFileAppByID(r.ID); err != nil {
		t.Fatalf("removing the app whose shortcut is gone: %v", err)
	}
	if _, ok := a.htmlFileApps.store.Get(r.ID); ok {
		t.Fatal("Remove left the app installed")
	}
}
