package main

import (
	"bytes"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/panphora/htmlclay/internal/htmlfileapps"
	"github.com/panphora/htmlclay/internal/platform"
)

// fakeInstance answers SendCommand from a script and records every frame.
type fakeInstance struct {
	answers []string // "!down" is nothing listening, "!old" is ErrNoAnswer
	frames  []string
}

func (f *fakeInstance) TryLock() (bool, error)        { return false, nil }
func (f *fakeInstance) SendFilePath(string) error     { return nil }
func (f *fakeInstance) OnFileReceived(func(string))   {}
func (f *fakeInstance) OnCommand(func(string) string) {}
func (f *fakeInstance) Unlock() error                 { return nil }
func (f *fakeInstance) SendCommand(cmd string) (string, error) {
	f.frames = append(f.frames, cmd)
	next := "!down"
	if len(f.answers) > 0 {
		next, f.answers = f.answers[0], f.answers[1:]
	}
	switch next {
	case "!down":
		return "", errors.New("connection refused")
	case "!old":
		return "", platform.ErrNoAnswer
	}
	return next, nil
}

func shortForward(t *testing.T) {
	t.Helper()
	retry, wait := forwardRetry, forwardWait
	forwardRetry, forwardWait = time.Millisecond, 2*time.Second
	t.Cleanup(func() { forwardRetry, forwardWait = retry, wait })
}

func env(m map[string]string) func(string) string {
	return func(k string) string { return m[k] }
}

// Nothing listening starts Hyperclay Desktop once, then resends through starting
// until ok, with the activation token. Bug that fails it: dropping the started
// guard, which starts a new Hyperclay Desktop on every retry.
func TestForwardAppStartsHTMLClayOnceAndResends(t *testing.T) {
	shortForward(t)
	id := htmlfileapps.NewID()
	si := &fakeInstance{answers: []string{"!down", "!down", "!down", "starting", "ok"}}
	starts := 0
	var stderr bytes.Buffer
	code := runForwardApp([]string{id}, si, func() error { starts++; return nil }, env(map[string]string{"XDG_ACTIVATION_TOKEN": "tok_1"}), &stderr)
	if code != 0 || starts != 1 {
		t.Fatalf("code %d, starts %d, stderr %q", code, starts, stderr.String())
	}
	if len(si.frames) != 5 || si.frames[4] != "open-app "+id+" tok_1" {
		t.Fatalf("frames %q", si.frames)
	}
}

// A bad id sends nothing; a token with a space is left out; unknown and an old
// Hyperclay Desktop end at once. Bug that fails it: sending the id unchecked, so a
// desktop file can make Hyperclay Desktop parse anything.
func TestForwardAppChecksWhatItSends(t *testing.T) {
	shortForward(t)
	si := &fakeInstance{}
	if code := runForwardApp([]string{"../x"}, si, nil, env(nil), &bytes.Buffer{}); code != 2 || len(si.frames) != 0 {
		t.Fatalf("bad id: code %d, frames %q", code, si.frames)
	}
	id := htmlfileapps.NewID()
	si = &fakeInstance{answers: []string{"unknown"}}
	if code := runForwardApp([]string{id}, si, nil, env(map[string]string{"DESKTOP_STARTUP_ID": "a b"}), &bytes.Buffer{}); code != 1 || si.frames[0] != "open-app "+id {
		t.Fatalf("unknown: code %d, frames %q", code, si.frames)
	}
	si = &fakeInstance{answers: []string{"!old"}}
	var stderr bytes.Buffer
	if code := runForwardApp([]string{id}, si, nil, env(nil), &stderr); code != 1 || !strings.Contains(stderr.String(), "update it") {
		t.Fatalf("old: code %d, %q", code, stderr.String())
	}
}

// Hyperclay Desktop that never comes up ends the forwarder. Bug that fails it: no
// deadline, so a desktop launcher hangs forever.
func TestForwardAppGivesUp(t *testing.T) {
	shortForward(t)
	forwardWait = 50 * time.Millisecond
	si := &fakeInstance{answers: []string{"!down"}}
	start := time.Now()
	if code := runForwardApp([]string{htmlfileapps.NewID()}, si, func() error { return nil }, env(nil), &bytes.Buffer{}); code != 1 {
		t.Fatalf("code %d", code)
	}
	if time.Since(start) > 2*time.Second {
		t.Fatal("took too long to give up")
	}
}

// Trashed HTML files inside FreeDesktop Trash folders are refused just like
// macOS ~/.Trash. Bug that fails it: inTrash checking only "/.Trash/".
func TestInTrashRecognizesLinuxTrash(t *testing.T) {
	if !inTrash("/home/sam/.local/share/Trash/files/notes.htmlclay") {
		t.Fatal("missed XDG Trash/files")
	}
	if !inTrash("/mnt/usb/.Trash-1000/files/notes.htmlclay") {
		t.Fatal("missed topdir .Trash-uid")
	}
	if inTrash("/home/sam/TrashCan/notes.htmlclay") {
		t.Fatal("matched plain folder")
	}
}

// From an AppImage, a shortcut clicked while Hyperclay Desktop is closed starts the
// AppImage file, not the binary inside its mount, which goes away when this
// forwarder exits. Bug that fails it: starting the running binary as it is.
func TestStartHostForAppStartsTheAppImage(t *testing.T) {
	appImage := filepath.Join(t.TempDir(), "Hyperclay Desktop.AppImage")
	if err := os.WriteFile(appImage, []byte("ELF"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("APPIMAGE", appImage)
	t.Setenv("APPDIR", runningFolder(t))
	var started []string
	saved := startDetached
	startDetached = func(path string, args ...string) (*exec.Cmd, error) {
		started = append([]string{path}, args...)
		return nil, nil
	}
	t.Cleanup(func() { startDetached = saved })
	if err := startHostForApp(); err != nil {
		t.Fatal(err)
	}
	if want := []string{appImage, "--autostart"}; !slices.Equal(started, want) {
		t.Fatalf("started %q, want %q", started, want)
	}
}

// runningFolder is the folder of the test binary, links resolved: what $APPDIR
// names when Hyperclay Desktop runs from an AppImage.
func runningFolder(t *testing.T) string {
	t.Helper()
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	if exe, err = filepath.EvalSymlinks(exe); err != nil {
		t.Fatal(err)
	}
	return filepath.Dir(exe)
}
