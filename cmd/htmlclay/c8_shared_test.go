//go:build darwin || linux

package main

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/panphora/htmlclay/internal/appcore"
	"github.com/panphora/htmlclay/internal/codeset"
	"github.com/panphora/htmlclay/internal/htmlfileapps"
	"github.com/panphora/htmlclay/internal/platform"
	"github.com/panphora/htmlclay/internal/tray"
)

// TestSharedFolderSwitch guards C8.1 and C8.2 through the host: a folder in
// Dropbox shows a switch naming Dropbox and a plain folder shows none; with
// the switch off your app's own save of new code runs at once, with it on the
// code waits for the person, and turning it off again lets the next save run;
// the Add Folder sheet's preview names the service and its "shared" answer
// turns the new folder's switch on. Bugs that fail it: the callers still
// passing false for shared; the row reading the switch by path or not at all;
// the add actions dropping "shared"; the preview leaving the service out.
func TestSharedFolderSwitch(t *testing.T) {
	a, _, _ := htmlFileAppsTestApp(t)
	ctx := context.Background()

	dropbox := filepath.Join(a.rt.home, "Dropbox", "apps")
	plain := filepath.Join(a.rt.home, "plain")
	project := filepath.Join(a.rt.home, "code", "notes")
	for _, dir := range []string{dropbox, plain, project} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	writeTestFile(t, filepath.Join(project, ".git", "config"), "[remote \"origin\"]\n\turl = https://github.com/someone/notes.git\n")

	for _, dir := range []string{dropbox, plain} {
		if _, refusal := a.do(ctx, coreAction(t, "trust-"+filepath.Base(dir), "folder.trust", map[string]any{"path": dir}), ChannelShell); refusal != nil {
			t.Fatalf("trust %s: %+v", dir, refusal)
		}
	}
	row := func(path string) appcore.Folder {
		t.Helper()
		for _, f := range a.snapshot().Folders {
			if f.Path == path {
				return f
			}
		}
		t.Fatalf("no folder row for %s", path)
		return appcore.Folder{}
	}
	if s := row(plain).Shared; s != nil {
		t.Fatalf("a plain folder has a shared switch: %+v", s)
	}
	if s := row(dropbox).Shared; s == nil || s.Service != "Dropbox" || s.On {
		t.Fatalf("the Dropbox folder's switch is %+v, want Dropbox and off", s)
	}

	doc := filepath.Join(dropbox, "board.htmlclay")
	writeTestFile(t, doc, `<!DOCTYPE html><html><head><title>Board</title></head><body><script>document.title = "v1"</script></body></html>`)
	go answerInstall(t, a, installAnswerInstall)
	if err := a.installHTMLFileApp(doc); err != nil {
		t.Fatalf("install: %v", err)
	}
	record := func() htmlfileapps.Record {
		t.Helper()
		for _, r := range a.htmlFileApps.store.List() {
			if r.DocumentPath == canonicalPath(doc) {
				return r
			}
		}
		t.Fatal("the app is not installed")
		return htmlfileapps.Record{}
	}
	if record().Owner != htmlfileapps.OwnerYours {
		t.Fatalf("owner %q, want yours", record().Owner)
	}
	save := func(version string) string {
		t.Helper()
		data := []byte(`<!DOCTYPE html><html><head><title>Board</title></head><body><script>document.title = "` + version + `"</script></body></html>`)
		if err := os.WriteFile(doc, data, 0o644); err != nil {
			t.Fatal(err)
		}
		a.noteHTMLFileAppSaved(doc, data)
		set, err := codeset.Of(data)
		if err != nil {
			t.Fatal(err)
		}
		return set.HashV2
	}

	save("v2")
	if p := record().Code.Pending; p != "" {
		t.Fatalf("with the switch off an own save waits: %s", p)
	}

	if _, refusal := a.do(ctx, coreAction(t, "shared-on", "folder.setShared", map[string]any{"id": row(dropbox).ID, "on": true}), ChannelDashboard); refusal != nil {
		t.Fatalf("turn the switch on from the dashboard: %+v", refusal)
	}
	if s := row(dropbox).Shared; s == nil || !s.On {
		t.Fatalf("after on the switch is %+v", s)
	}
	if f, ok := a.rt.cfg.SharedFolderFor(dropbox, platform.DirIdentity); !ok || !f.On || f.Service != "Dropbox" {
		t.Fatalf("the switch is not kept: %+v, %v", f, ok)
	}
	v3 := save("v3")
	if p := record().Code.Pending; p != v3 {
		t.Fatalf("with the switch on an own save of new code does not wait: pending %q, want %q", p, v3)
	}

	if _, refusal := a.do(ctx, coreAction(t, "shared-off", "folder.setShared", map[string]any{"id": row(dropbox).ID, "on": false}), ChannelShell); refusal != nil {
		t.Fatalf("turn the switch off: %+v", refusal)
	}
	save("v4")
	if p := record().Code.Pending; p != "" {
		t.Fatalf("with the switch off again an own save still waits: %s", p)
	}

	preview, refusal := shellBackend{a}.Check(coreAction(t, "check-notes", "folder.trust", map[string]any{"path": project}))
	if refusal != nil || preview.SharedService != "git: github.com" {
		t.Fatalf("the Add Folder preview names %q (refusal %+v), want git: github.com", preview.SharedService, refusal)
	}
	if _, refusal := a.do(ctx, coreAction(t, "trust-notes", "folder.trust", map[string]any{"path": project, "shared": true}), ChannelShell); refusal != nil {
		t.Fatalf("trust with the switch on: %+v", refusal)
	}
	if s := row(project).Shared; s == nil || s.Service != "git: github.com" || !s.On {
		t.Fatalf("a folder added with the switch on shows %+v", s)
	}
}

// TestInstallFromScreens guards C8.3: the dashboard's install (a host
// confirmed grant whose file picker the host shows) and the tray's install row
// write the same record as installing the file from its page. Bugs that fail
// it: app.install missing from the grants a dashboard may ask for; the tray
// row missing or running nothing; the picker's path not reaching the install.
func TestInstallFromScreens(t *testing.T) {
	a, _, opened := htmlFileAppsTestApp(t)
	a.nativeGrants = true
	page := `<!DOCTYPE html><html><head><title>Tally</title></head><body><script>document.title = "Tally"</script></body></html>`
	fromPage := filepath.Join(a.rt.home, "page", "tally.htmlclay")
	fromDashboard := filepath.Join(a.rt.home, "dashboard", "tally.htmlclay")
	fromTray := filepath.Join(a.rt.home, "tray", "tally.htmlclay")
	for _, p := range []string{fromPage, fromDashboard, fromTray} {
		writeTestFile(t, p, page)
	}
	installed := func(path string) (htmlfileapps.Record, bool) {
		for _, r := range a.htmlFileApps.store.List() {
			if r.DocumentPath == canonicalPath(path) {
				return r, true
			}
		}
		return htmlfileapps.Record{}, false
	}
	// An install from a screen finishes in the background by opening the app;
	// waiting for that keeps its goroutine out of the next test.
	installedAndOpened := func(path string) func() bool {
		return func() bool {
			r, ok := installed(path)
			if !ok {
				return false
			}
			openedMu.Lock()
			defer openedMu.Unlock()
			return slices.Contains(*opened, r.LauncherPath)
		}
	}

	go answerInstall(t, a, installAnswerInstall)
	if err := a.installHTMLFileApp(fromPage); err != nil {
		t.Fatalf("install from the page: %v", err)
	}
	want, _ := installed(fromPage)

	var prompts []string
	pick := func(path string) {
		a.rt.selectFile = func(prompt string) (string, bool, error) {
			prompts = append(prompts, prompt)
			return path, true, nil
		}
	}
	pick(fromDashboard)
	go answerInstall(t, a, installAnswerInstall)
	if _, refusal := a.do(context.Background(), coreAction(t, "dash-install", "app.install", map[string]any{}), ChannelDashboard); refusal == nil || refusal.Code != appcore.RefusePending {
		t.Fatalf("app.install from the dashboard = %+v, want pending while the host asks", refusal)
	}
	waitFor(t, "the dashboard install", installedAndOpened(fromDashboard))

	if !slicesContainsRow(a.trayMenuRows(), appcore.MenuInstallApp) {
		t.Fatal("the tray menu has no install row")
	}
	pick(fromTray)
	go answerInstall(t, a, installAnswerInstall)
	a.doTrayMenu(appcore.MenuInstallApp)
	waitFor(t, "the tray install", installedAndOpened(fromTray))

	for _, path := range []string{fromDashboard, fromTray} {
		got, _ := installed(path)
		if got.Owner != want.Owner || got.Name != want.Name || !slices.Equal(got.Code.Accepted, want.Code.Accepted) || !slices.Equal(got.Code.Reach, want.Code.Reach) {
			t.Errorf("%s installed as %+v, want the page's %+v", path, got, want)
		}
	}
	if len(prompts) != 2 || prompts[0] != appcore.TextGrantInstallPick || prompts[1] != appcore.TextGrantInstallPick {
		t.Errorf("the pickers asked %q", prompts)
	}
}

func slicesContainsRow(rows []tray.MenuItem, id string) bool {
	for _, r := range rows {
		if r.ID == id {
			return true
		}
	}
	return false
}
