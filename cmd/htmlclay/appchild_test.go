//go:build darwin || linux

package main

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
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

// Hyperclay Desktop starts a window process, serves it after its secret, sends it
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
		t.Fatal("Hyperclay Desktop never saw the window process end")
	}
	d.childMu.Lock()
	left := len(d.children)
	d.childMu.Unlock()
	if left != 0 || procsweep.Refused() != 0 {
		t.Fatalf("children %d, refused %d", left, procsweep.Refused())
	}
}

// TestWindowsWebViewSweepAndUninstallKeepsInstalledProfiles guards W3.2's host
// rules: startup's sweepWindowsWebViewProfiles removes leftover app-<id>
// profiles of uninstalled apps while preserving every installed app's profile,
// Default, Local State and pre-W3 legacy per-app EBWebView storage; and
// forgetHTMLFileApp deletes the uninstalled app's profile and per-app folder
// without touching sibling apps' profiles or the shared WebView2 root.
// Bugs that fail it: sweeping installed profiles on startup, wiping the shared
// WebView2 folder on uninstall, or leaving an uninstalled app's profile behind.
func TestWindowsWebViewSweepAndUninstallKeepsInstalledProfiles(t *testing.T) {
	localAppData := t.TempDir()
	t.Setenv("LOCALAPPDATA", localAppData)

	a := newTestApp(t, t.TempDir())
	store, err := htmlfileapps.OpenStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	grants, err := htmlfileapps.OpenGrants(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	keepRec := htmlfileapps.Record{
		ID: "0123456789abcdef", Name: "Keep", DocumentPath: filepath.Join(a.rt.home, "keep.htmlclay"),
		BundleID: htmlfileapps.WindowsAppID("0123456789abcdef"), InstalledAt: time.Now().UTC(),
	}
	dropRec := htmlfileapps.Record{
		ID: "fedcba9876543210", Name: "Drop", DocumentPath: filepath.Join(a.rt.home, "drop.htmlclay"),
		BundleID: htmlfileapps.WindowsAppID("fedcba9876543210"), InstalledAt: time.Now().UTC(),
	}
	legacyRec := htmlfileapps.Record{
		ID: "1111222233334444", Name: "Legacy", DocumentPath: filepath.Join(a.rt.home, "legacy.htmlclay"),
		BundleID: htmlfileapps.WindowsAppID("1111222233334444"), InstalledAt: time.Now().UTC(),
	}
	for _, r := range []htmlfileapps.Record{keepRec, dropRec, legacyRec} {
		if err := store.Put(r); err != nil {
			t.Fatal(err)
		}
	}
	a.htmlFileApps = &htmlFileAppsHost{store: store, grants: grants, children: map[string]*appChild{}}

	shared := htmlfileapps.WindowsWebViewSharedDir(a.rt.home)
	keepProf := filepath.Join(shared, "EBWebView", "app-"+keepRec.ID)
	dropProf := filepath.Join(shared, "EBWebView", "Profile 4")
	orphanProf := filepath.Join(shared, "EBWebView", "app-9999aaaabbbbcccc")
	localState := filepath.Join(shared, "EBWebView", "Local State")
	legacyCookies := filepath.Join(htmlfileapps.WindowsAppDataDir(a.rt.home, legacyRec.ID), "EBWebView", "Default", "Network", "Cookies")
	dropAppDir := htmlfileapps.WindowsAppDataDir(a.rt.home, dropRec.ID)

	for _, dir := range []string{keepProf, dropProf, orphanProf, filepath.Dir(legacyCookies), dropAppDir} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(localState, []byte(`{"os_crypt":{}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(legacyCookies, []byte("pre-w3-cookies"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := htmlfileapps.WindowsRecordProfilePath(dropAppDir, shared, dropRec.ID, dropProf); err != nil {
		t.Fatal(err)
	}

	// A host on its own config folder (HTMLCLAY_CONFIG_BASE, a candidate build)
	// has its own app list, so it leaves the shared profiles alone.
	a.sweepWindowsWebViewProfiles()
	if _, err := os.Stat(orphanProf); err != nil {
		t.Fatalf("a host on a test config folder swept %s: %v", orphanProf, err)
	}

	// Startup sweep removes orphanProf, keeps keepProf, dropProf, localState and legacyCookies.
	standard := standardConfigDir()
	if standard == "" {
		t.Skip("no standard config folder on this system")
	}
	testConfigDir := a.rt.configDir
	a.rt.configDir = standard
	a.sweepWindowsWebViewProfiles()
	a.rt.configDir = testConfigDir
	if _, err := os.Stat(orphanProf); !os.IsNotExist(err) {
		t.Fatalf("orphan profile %s survived startup sweep", orphanProf)
	}
	for _, preserved := range []string{keepProf, dropProf, localState, legacyCookies} {
		if _, err := os.Stat(preserved); err != nil {
			t.Fatalf("startup sweep deleted %s: %v", preserved, err)
		}
	}

	// Uninstalling dropRec deletes its recorded profile and per-app folder while
	// preserving keepProf, localState and legacyCookies.
	a.forgetHTMLFileApp(dropRec)
	for _, removed := range []string{dropProf, dropAppDir} {
		if _, err := os.Stat(removed); !os.IsNotExist(err) {
			t.Fatalf("uninstall left %s behind", removed)
		}
	}
	for _, preserved := range []string{keepProf, localState, legacyCookies} {
		if _, err := os.Stat(preserved); err != nil {
			t.Fatalf("uninstall deleted sibling or shared file %s: %v", preserved, err)
		}
	}
}
