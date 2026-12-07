//go:build darwin || linux

package main

import (
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/panphora/htmlclay/internal/appcore"
)

// htmlFileAppsTestApp is a host that installs and opens apps, with every
// launch and desktop registration recorded instead of made, and its apps
// folder inside the test's own home. appTestHost is the per-OS part.
func htmlFileAppsTestApp(t *testing.T) (*app, string, *[]string) {
	t.Helper()
	home, _ := filepath.EvalSymlinks(t.TempDir())
	opened := new([]string)
	a := appTestHost(t, home, opened)
	a.rt.notify = func(string, string) error { return nil }
	if a.htmlFileApps == nil {
		t.Fatal("startHTMLFileApps left htmlFileApps nil")
	}
	t.Cleanup(a.closeHTMLFileApps)
	saved := registerLauncher
	registerLauncher = func(path string) error { noteOpened(opened, "registered:"+path); return nil }
	t.Cleanup(func() { registerLauncher = saved })
	doc := filepath.Join(home, "timer.htmlclay")
	if err := os.WriteFile(doc, []byte("<!DOCTYPE html><html><head><title>Focus &amp; Timer</title></head><body>0</body></html>"), 0o644); err != nil {
		t.Fatal(err)
	}
	return a, doc, opened
}

// asAppWindow makes r a load from the app's own window, which carries the
// window key cookie every window driver sets; a browser tab at the address of
// an app from somewhere else gets the placeholder instead (C7.3).
func asAppWindow(a *app, r *http.Request, appID string) {
	r.AddCookie(&http.Cookie{Name: windowCookieName, Value: a.windowKey(appID)})
}

// openedMu guards every test host's opened list: app.install finishes its
// install in the background.
var openedMu sync.Mutex

// noteOpened records one launcher a test host registered or opened.
func noteOpened(opened *[]string, entry string) {
	openedMu.Lock()
	defer openedMu.Unlock()
	*opened = append(*opened, entry)
}

// waitOpened waits until the test host registered or opened n launchers, so a
// test ends after the background installs it started.
func waitOpened(t *testing.T, opened *[]string, n int) {
	t.Helper()
	waitFor(t, fmt.Sprintf("%d launchers registered or opened", n), func() bool {
		openedMu.Lock()
		defer openedMu.Unlock()
		return len(*opened) >= n
	})
}

// answerInstall answers the first install question with choice once it appears.
func answerInstall(t *testing.T, a *app, choice string) {
	t.Helper()
	answerQuestion(t, a, appcore.RequestInstallApp, choice)
}

// answerQuestion answers the first question of kind with choice once it appears.
func answerQuestion(t *testing.T, a *app, kind, choice string) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		for _, p := range a.registry().Pending() {
			if p.Ask.Kind == kind {
				if err := a.registry().Answer(p.ID, p.Revision, choice, "", ""); err != nil {
					t.Errorf("answer: %v", err)
				}
				return
			}
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Errorf("no %s question was asked", kind)
}
