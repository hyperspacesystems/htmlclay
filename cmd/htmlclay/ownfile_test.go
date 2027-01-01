package main

import (
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"testing"
	"time"

	"github.com/panphora/htmlclay/internal/update"
)

// ownNameApp is an app whose program is a real file with the old name.
func ownNameApp(t *testing.T, goos, name string) (a *app, exe string) {
	t.Helper()
	a = confirmTestApp(t)
	exe = filepath.Join(t.TempDir(), name)
	if err := os.WriteFile(exe, []byte("new version"), 0o755); err != nil {
		t.Fatal(err)
	}
	oldOS, oldProgram, oldChannel := ownFileOS, ownProgram, updateChannel
	ownFileOS, ownProgram, updateChannel = goos, func() (string, error) { return exe, nil }, "stable"
	t.Cleanup(func() { ownFileOS, ownProgram, updateChannel = oldOS, oldProgram, oldChannel })
	return a, exe
}

func TestOnlyAReleaseThatMayChangeItsFileTakesTheNewName(t *testing.T) {
	for name, tc := range map[string]struct {
		change func(t *testing.T, a *app, exe string)
		want   bool
	}{
		"release":              {func(*testing.T, *app, string) {}, true},
		"development build":    {func(*testing.T, *app, string) { updateChannel = "" }, false},
		"run without the tray": {func(_ *testing.T, a *app, _ string) { a.noTray = true }, false},
		"host of the Mac app":  {func(_ *testing.T, a *app, _ string) { a.shell = true }, false},
		"new name in use": {func(t *testing.T, _ *app, exe string) {
			if err := os.WriteFile(filepath.Join(filepath.Dir(exe), "hyperclay"), nil, 0o755); err != nil {
				t.Fatal(err)
			}
		}, false},
	} {
		t.Run(name, func(t *testing.T) {
			a, exe := ownNameApp(t, "linux", "htmlclay")
			tc.change(t, a, exe)
			if _, _, ok := a.newNameTarget(); ok != tc.want {
				t.Fatalf("newNameTarget ok = %v, want %v", ok, tc.want)
			}
		})
	}
}

// The supervisor of an update works on the path the app had when the update
// began, so nothing moves before its verdict.
func TestTheNameWaitsForTheVerdict(t *testing.T) {
	a, exe := ownNameApp(t, "linux", "htmlclay")
	writeConfirmState(t, a.rt.configDir, update.PhaseApplying)
	a.holdSavesWhileUnjudged()
	if a.takeNewName() {
		t.Fatal("the program was renamed while its update was being judged")
	}
	if _, err := os.Stat(exe); err != nil {
		t.Fatal(err)
	}
	if !a.waitsForNewName() {
		t.Fatal("an update that keeps the old name does not wait for its restart")
	}
}

// A page that saves every second leaves a pause sooner or later. One try right
// after the update found none and left the old name until the next start.
func TestTheNameRestartWaitsForAPauseInSaves(t *testing.T) {
	a, _ := ownNameApp(t, "linux", "htmlclay")
	writeConfirmState(t, a.rt.configDir, update.PhaseApplying)
	a.holdSavesWhileUnjudged()
	writeConfirmState(t, a.rt.configDir, update.PhaseDone)
	defer func(q, l time.Duration) { updateQuietFor, updateQuietLimit = q, l }(updateQuietFor, updateQuietLimit)
	updateQuietFor, updateQuietLimit = 20*time.Millisecond, 100*time.Millisecond
	restarted := false
	a.rt.restartHost = func() { restarted = true }

	a.rt.writesInFlight.Add(1)
	time.AfterFunc(300*time.Millisecond, func() { a.rt.writesInFlight.Add(-1) })
	if !a.restartForNewName() || !restarted {
		t.Fatal("a save in flight at the first try left the old name")
	}

	defer func(d time.Duration) { nameRestartWithin = d }(nameRestartWithin)
	nameRestartWithin = 0
	a.updating.Store(false)
	a.reopenWrites()
	a.rt.writesInFlight.Add(1)
	restarted = false
	if a.restartForNewName() || restarted {
		t.Fatal("it restarted over a save in flight")
	}
	if a.updating.Load() || a.rt.writesClosed {
		t.Fatal("giving up left the app refusing saves")
	}
}

// Without this a program that cannot be renamed would restart for ever.
func TestAnOrdinaryStartNeverRestartsForTheName(t *testing.T) {
	a, _ := ownNameApp(t, "linux", "htmlclay")
	writeConfirmState(t, a.rt.configDir, update.PhaseDone)
	a.holdSavesWhileUnjudged()
	if a.waitsForNewName() || a.restartForNewName() {
		t.Fatal("a start that no update made restarts for the name")
	}
}

func TestRenamedArgs(t *testing.T) {
	got := renamedArgs([]string{"--after-pid=12", "--autostart", "/home/ann/notes.htmlclay"}, 99)
	if want := []string{"--after-pid=99", "--autostart", "/home/ann/notes.htmlclay"}; !slices.Equal(got, want) {
		t.Fatalf("renamedArgs = %q, want %q", got, want)
	}
}

func TestNameDueAnswersTheMacApp(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("only the Mac app asks, and appBundleFor reads a slash-separated path")
	}
	a := confirmTestApp(t)
	bundle := filepath.Join(t.TempDir(), "HTMLClay.app")
	macos := filepath.Join(bundle, "Contents", "MacOS")
	if err := os.MkdirAll(macos, 0o755); err != nil {
		t.Fatal(err)
	}
	oldPath := shellInstallPath
	shellInstallPath = func() (string, error) { return filepath.Join(macos, "htmlclay-host"), nil }
	t.Cleanup(func() { shellInstallPath = oldPath })
	ask := func() string { return a.handleInstanceCommand("name-due") }

	if got := ask(); got != "no" {
		t.Fatalf("a run the Mac app did not start answered %q", got)
	}
	a.shell = true
	if got := ask(); got != "no" {
		t.Fatalf("an ordinary start answered %q", got)
	}
	writeConfirmState(t, a.rt.configDir, update.PhaseApplying)
	a.holdSavesWhileUnjudged()
	if got := ask(); got != "wait" {
		t.Fatalf("while the update is judged: %q", got)
	}
	writeConfirmState(t, a.rt.configDir, update.PhaseDone)
	if got := ask(); got != "yes" {
		t.Fatalf("after the verdict: %q", got)
	}
	if err := os.Mkdir(filepath.Join(filepath.Dir(bundle), "Hyperclay Desktop.app"), 0o755); err != nil {
		t.Fatal(err)
	}
	if got := ask(); got != "no" {
		t.Fatalf("with the new name in use: %q", got)
	}
}
