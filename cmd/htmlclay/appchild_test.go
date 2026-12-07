//go:build darwin || linux

package main

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/panphora/htmlclay/internal/htmlfileapps"
	"github.com/panphora/htmlclay/internal/procsweep"
)

// appChildGone: the process ended (a zombie counts as ended).
func appChildGone(pid int) bool {
	if errors.Is(syscall.Kill(pid, 0), syscall.ESRCH) {
		return true
	}
	if data, err := os.ReadFile("/proc/" + strconv.Itoa(pid) + "/stat"); err == nil {
		if i := strings.LastIndexByte(string(data), ')'); i >= 0 && i+2 < len(data) {
			return data[i+2] == 'Z'
		}
	}
	out, err := exec.Command("ps", "-o", "stat=", "-p", strconv.Itoa(pid)).Output()
	if err != nil {
		return false
	}
	s := strings.TrimSpace(string(out))
	return s == "" || strings.HasPrefix(s, "Z")
}

// HTML Clay starts a window process, serves it after its secret, sends it
// focus with the token, and once it ends stops the command it left behind.
// Bugs that fail it: skipping the session sweep in watchAppChild (the sleep
// lives on), or starting a second process for an open app.
func TestAppChildIsServedFocusedAndCleanedUp(t *testing.T) {
	marker := fmt.Sprintf("appchild-%d-%d", os.Getpid(), time.Now().UnixNano())
	t.Setenv(procsweep.TestMarkerEnv, marker)
	t.Setenv(appChildHelperMode, "1")
	saved := appWindowExecutable
	appWindowExecutable = func() (string, error) { return os.Executable() }
	t.Cleanup(func() { appWindowExecutable = saved })

	a := newTestApp(t, t.TempDir())
	store, err := htmlfileapps.OpenStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	rec := htmlfileapps.Record{ID: htmlfileapps.NewID(), Name: "Notes", DocumentPath: "/tmp/notes.htmlclay", InstalledAt: time.Now().UTC()}
	if err := store.Put(rec); err != nil {
		t.Fatal(err)
	}
	grants, err := htmlfileapps.OpenGrants(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	opened := make(chan string, 8)
	d := &htmlFileAppsHost{store: store, grants: grants, children: map[string]*appChild{}}
	d.server = &htmlfileapps.Server{Store: store, Logger: a.rt.logger,
		Resolve: func(htmlfileapps.Record) htmlfileapps.Launch {
			return htmlfileapps.Launch{Type: "launch", URL: "http://127.0.0.1:9/notes.htmlclay"}
		},
		OpenURL: func(_ htmlfileapps.Record, u string) { opened <- u }}
	a.htmlFileApps = d

	var pid int
	t.Cleanup(func() {
		a.endAppWindows()
		if pid > 1 {
			_ = syscall.Kill(-pid, syscall.SIGKILL)
			_ = syscall.Kill(pid, syscall.SIGKILL)
		}
	})

	if err := a.openAppWindow(rec, ""); err != nil {
		t.Fatal(err)
	}
	select {
	case u := <-opened:
		pid, _ = strconv.Atoi(strings.TrimPrefix(u, "https://pid.test/"))
	case <-time.After(10 * time.Second):
		t.Fatal("the window process was never served")
	}
	if pid <= 0 || appChildGone(pid) {
		t.Fatalf("command pid %d", pid)
	}
	if err := a.openAppWindow(rec, "tok_9"); err != nil {
		t.Fatal(err)
	}
	select {
	case u := <-opened:
		if u != "https://focus.test/tok_9" {
			t.Fatalf("second open sent %q", u)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("no focus for an open app")
	}
	d.childMu.Lock()
	child := d.children[rec.ID]
	d.childMu.Unlock()
	if !d.server.Quit(rec.ID, 5*time.Second) {
		t.Fatal("quit did not end the window")
	}
	for deadline := time.Now().Add(5 * time.Second); !appChildGone(pid); time.Sleep(50 * time.Millisecond) {
		if time.Now().After(deadline) {
			syscall.Kill(pid, syscall.SIGKILL)
			t.Fatal("the command outlived its window process")
		}
	}
	select {
	case <-child.done:
	case <-time.After(5 * time.Second):
		t.Fatal("HTML Clay never saw the window process end")
	}
	d.childMu.Lock()
	left := len(d.children)
	d.childMu.Unlock()
	if left != 0 || procsweep.Refused() != 0 {
		t.Fatalf("children %d, refused %d", left, procsweep.Refused())
	}
}
