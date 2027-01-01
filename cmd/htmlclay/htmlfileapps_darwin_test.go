//go:build darwin

package main

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/panphora/htmlclay/internal/appcore"
	"github.com/panphora/htmlclay/internal/appworker"
	"github.com/panphora/htmlclay/internal/confirm"
	"github.com/panphora/htmlclay/internal/htmlfileapps"
	"github.com/panphora/htmlclay/internal/server"
	"github.com/panphora/htmlclay/internal/update"
	"golang.org/x/sys/unix"
)

// appTestHost is a host the Mac app runs, with a launcher template, whose
// launches are recorded in opened.
func appTestHost(t *testing.T, home string, opened *[]string) *app {
	t.Helper()
	template := filepath.Join(t.TempDir(), "template")
	data, err := os.ReadFile("/usr/bin/true")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(template, data, 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv(htmlFileAppTemplateEnv, template)
	a := newShellTestApp(t, home)
	a.startHTMLFileApps()
	if a.htmlFileApps != nil {
		a.htmlFileApps.appsFolder = filepath.Join(home, "Applications", htmlfileapps.AppsFolderName)
	}
	saved := openLauncher
	openLauncher = func(path string) error { noteOpened(opened, path); return nil }
	t.Cleanup(func() { openLauncher = saved })
	return a
}

// Install asks once in Hyperclay Desktop's window, then builds the launcher in
// ~/Applications/Hyperclay Desktop Apps, registers it and opens it. Bugs that fail it:
// building anywhere else, or opening before the launcher is registered.
func TestInstallHTMLFileAppAsksThenBuildsAndOpens(t *testing.T) {
	a, doc, opened := htmlFileAppsTestApp(t)
	if got := a.htmlFileAppOffer(doc, false); got != server.AppOfferInstall {
		t.Fatalf("offer before install = %v, want install", got)
	}
	if got := a.htmlFileAppOffer(doc, true); got != server.AppOfferNone {
		t.Fatalf("offer inside the app window = %v, want none", got)
	}
	go answerInstall(t, a, installAnswerInstall)
	if err := a.installHTMLFileApp(doc); err != nil {
		t.Fatalf("install: %v", err)
	}
	launcher := filepath.Join(a.rt.home, "Applications", "Hyperclay Desktop Apps", "Focus & Timer.app")
	if len(*opened) != 2 || (*opened)[0] != "registered:"+launcher || (*opened)[1] != launcher {
		t.Fatalf("opened %v, want %s registered, then opened", *opened, launcher)
	}
	record, ok := a.htmlFileApps.store.ForDocument(doc)
	if !ok || record.LauncherPath != launcher || len(record.CDHash) != 40 || record.Loader != htmlfileapps.LoaderVersion {
		t.Fatalf("record = %+v, %v", record, ok)
	}
	if got := a.htmlFileAppOffer(doc, false); got != server.AppOfferOpen {
		t.Fatalf("offer after install = %v, want open", got)
	}
	a.rt.cfg.SetHTMLFileAppsEnabled(false)
	if got := a.htmlFileAppOffer(doc, false); got != server.AppOfferNone {
		t.Fatalf("offer with the item hidden = %v, want none", got)
	}
	other := filepath.Join(a.rt.home, "other.htmlclay")
	if err := os.WriteFile(other, []byte("<title>Other</title>"), 0o644); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() { done <- a.installHTMLFileApp(other) }()
	select {
	case err := <-done:
		var refusal server.ActionRefusal
		if !errors.As(err, &refusal) || refusal.Message != textInstallHidden {
			t.Fatalf("install with the item hidden = %v, want %q", err, textInstallHidden)
		}
	case <-time.After(2 * time.Second):
		answerInstall(t, a, installAnswerDeny)
		<-done
		t.Fatal("install with the item hidden asked the person instead of refusing")
	}
}

// Don't install leaves nothing behind and tells the page why. Bugs that fail it:
// treating any answer but deny as install, or building before the answer, which
// leaves a launcher behind after the person said no.
func TestInstallHTMLFileAppDeclined(t *testing.T) {
	a, doc, opened := htmlFileAppsTestApp(t)
	go answerInstall(t, a, installAnswerDeny)
	err := a.installHTMLFileApp(doc)
	var refusal server.ActionRefusal
	if !errors.As(err, &refusal) || refusal.Message != textInstallDeclined {
		t.Fatalf("declined install = %v", err)
	}
	if entries, _ := os.ReadDir(a.htmlFileApps.appsFolder); len(entries) != 0 {
		t.Fatalf("a declined install left %v", entries)
	}
	if len(*opened) != 0 {
		t.Fatalf("opened %v", *opened)
	}
}

// After Don't install, the document's install posts are refused for a while
// without a question, so a page cannot raise the install question in a loop; once
// that time is over the next install asks again. Bug that fails it: not recording
// the Don't install answer.
func TestADeclinedInstallStaysQuiet(t *testing.T) {
	a, doc, _ := htmlFileAppsTestApp(t)
	go answerInstall(t, a, installAnswerDeny)
	var refusal server.ActionRefusal
	if err := a.installHTMLFileApp(doc); !errors.As(err, &refusal) || refusal.Message != textInstallDeclined {
		t.Fatalf("declined install = %v", err)
	}
	done := make(chan error, 1)
	go func() { done <- a.installHTMLFileApp(doc) }()
	select {
	case err := <-done:
		if !errors.As(err, &refusal) || refusal.Message != textInstallQuiet {
			t.Fatalf("install right after Don't install = %v, want %q", err, textInstallQuiet)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("an install right after Don't install asked the question again")
	}
	if n := len(a.registry().Pending()); n != 0 {
		t.Fatalf("%d questions pending after Don't install", n)
	}
	a.htmlFileApps.declinedMu.Lock()
	a.htmlFileApps.declinedAt[doc] = time.Now().Add(-installQuietFor)
	a.htmlFileApps.declinedMu.Unlock()
	go answerInstall(t, a, installAnswerDeny)
	if err := a.installHTMLFileApp(doc); !errors.As(err, &refusal) || refusal.Message != textInstallDeclined {
		t.Fatalf("install after the quiet time = %v, want a fresh question and %q", err, textInstallDeclined)
	}
}

// Two quick clicks on Install as app share one question, and one answer makes one
// app that both clicks open. Bug that fails it: building after the answer without
// looking again, which left "Focus & Timer.app" and "Focus & Timer 2.app".
func TestInstallHTMLFileAppTwiceAtOnceMakesOneApp(t *testing.T) {
	a, doc, opened := htmlFileAppsTestApp(t)
	errs := make(chan error, 2)
	for range 2 {
		go func() { errs <- a.installHTMLFileApp(doc) }()
	}
	deadline := time.Now().Add(5 * time.Second)
	for len(a.registry().Pending()) == 0 && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	time.Sleep(200 * time.Millisecond)
	if n := len(a.registry().Pending()); n != 1 {
		t.Fatalf("two clicks raised %d questions, want 1 shared", n)
	}
	answerInstall(t, a, installAnswerInstall)
	for range 2 {
		if err := <-errs; err != nil {
			t.Fatalf("install: %v", err)
		}
	}
	apps, _ := filepath.Glob(filepath.Join(a.htmlFileApps.appsFolder, "*.app"))
	if len(apps) != 1 {
		t.Fatalf("two clicks made %d launchers: %v", len(apps), apps)
	}
	var launches []string
	for _, p := range *opened {
		if !strings.HasPrefix(p, "registered:") {
			launches = append(launches, p)
		}
	}
	if len(launches) != 2 || launches[0] != launches[1] {
		t.Fatalf("opened %v, want the one launcher twice", *opened)
	}
}

// A launcher is told where its document serves now, and a moved document is a
// refusal that names the path, never a URL. Bug that fails it: a stale URL kept in
// the record, or serving a path that no longer exists.
func TestResolveLaunch(t *testing.T) {
	a, doc, _ := htmlFileAppsTestApp(t)
	record := htmlfileapps.Record{ID: htmlfileapps.NewID(), Name: "Focus Timer", DocumentPath: doc}
	launch := a.resolveLaunch(record)
	if launch.Type != "launch" || !strings.HasPrefix(launch.URL, launch.Origin+"/") || !strings.HasSuffix(launch.URL, "/timer.htmlclay") {
		t.Fatalf("launch = %+v", launch)
	}
	if err := os.Remove(doc); err != nil {
		t.Fatal(err)
	}
	launch = a.resolveLaunch(record)
	if launch.Type != "refuse" || launch.Code != htmlfileapps.RefuseMissing || launch.URL != "" || launch.Path != doc {
		t.Fatalf("missing document: %+v", launch)
	}
}

// The app's name is the document's first <title>. Bugs that fail it: a greedy
// pattern that runs from the head's title to an SVG's closing </title>, or not
// decoding entities.
func TestDocumentTitle(t *testing.T) {
	cases := map[string]string{
		"<html><head><title>First</title></head><body><svg><title>Icon</title></svg></body></html>": "First",
		"<html><head><title> Focus &amp; Timer </title></head></html>":                              "Focus & Timer",
		"<TITLE>Caps</TITLE>":                "Caps",
		"<html><body>no title</body></html>": "",
	}
	for in, want := range cases {
		if got := documentTitle([]byte(in)); got != want {
			t.Errorf("documentTitle(%q) = %q, want %q", in, got, want)
		}
	}
}

// stubHTMLFileAppFS keeps a test away from Launch Services, the Trash and bookmarks.
func stubHTMLFileAppFS(t *testing.T) {
	t.Helper()
	savedApps, savedTrash, savedBookmark, savedResolve, savedUnregister := appsForBundleID, trashPath, bookmarkFor, resolveBookmark, unregisterLauncher
	savedWorkerBM, savedWorkerResolve := appworker.Bookmark, appworker.ResolveBookmark
	appsForBundleID = func(string) []string { return nil }
	trashPath = func(path string) error { return os.RemoveAll(path) }
	bookmarkFor = func(string) ([]byte, error) { return []byte("bm"), nil }
	resolveBookmark = func([]byte) (string, bool, error) { return "", false, errors.New("no bookmark") }
	appworker.Bookmark = func(string) ([]byte, error) { return []byte("bm"), nil }
	appworker.ResolveBookmark = func([]byte) (string, bool, error) { return "", false, errors.New("no bookmark") }
	unregisterLauncher = func(string) error { return nil }
	t.Cleanup(func() {
		appsForBundleID, trashPath, bookmarkFor, resolveBookmark, unregisterLauncher = savedApps, savedTrash, savedBookmark, savedResolve, savedUnregister
		appworker.Bookmark, appworker.ResolveBookmark = savedWorkerBM, savedWorkerResolve
	})
}

// fakeLauncher makes an app bundle folder at path that carries install id, the
// way BuildLauncher's Info.plist does, without signing anything.
func fakeLauncher(t *testing.T, path, id string) string {
	t.Helper()
	contents := filepath.Join(path, "Contents")
	if err := os.MkdirAll(contents, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(contents, "Info.plist"), htmlfileapps.InfoPlist(htmlfileapps.LauncherInfo{ID: id, Name: strings.TrimSuffix(filepath.Base(path), ".app")}), 0o644); err != nil {
		t.Fatal(err)
	}
	return path
}

// A double-clicked HTML file opens its installed app instead of the browser.
// Bug that fails it: the file.open action going straight to the browser.
func TestADoubleClickedFileOpensItsApp(t *testing.T) {
	a, doc, opened := htmlFileAppsTestApp(t)
	stubHTMLFileAppFS(t)
	go answerInstall(t, a, installAnswerInstall)
	if err := a.installHTMLFileApp(doc); err != nil {
		t.Fatal(err)
	}
	*opened = nil
	browsed := ""
	a.rt.launchBrowser = func(target string) error { browsed = target; return nil }
	if refusal := a.runEffect(context.Background(), appcore.Effect{Type: "file.open", Path: doc}); refusal != nil {
		t.Fatalf("file.open: %+v", refusal)
	}
	if len(*opened) != 1 || !strings.HasSuffix((*opened)[0], "Focus & Timer.app") {
		t.Fatalf("opened %v", *opened)
	}
	if browsed != "" {
		t.Fatalf("the browser got %q", browsed)
	}
}

// A missing HTML file is found again by its documentid, and the record follows
// it. Bug that fails it: matching only on the recorded path.
func TestAMovedFileIsFoundByItsDocumentID(t *testing.T) {
	a, doc, _ := htmlFileAppsTestApp(t)
	stubHTMLFileAppFS(t)
	id := htmlfileapps.NewID()
	launcher := fakeLauncher(t, filepath.Join(t.TempDir(), "Old.app"), id)
	old := filepath.Join(a.rt.home, "old", "a.htmlclay")
	record := htmlfileapps.Record{ID: id, Name: "Old", DocumentPath: old, DocumentID: "x", LauncherPath: launcher, InstalledAt: time.Now().UTC()}
	if err := a.htmlFileApps.store.Put(record); err != nil {
		t.Fatal(err)
	}
	movedDir := filepath.Join(a.rt.home, "new")
	if err := os.MkdirAll(movedDir, 0o755); err != nil {
		t.Fatal(err)
	}
	moved := filepath.Join(movedDir, "b.htmlclay")
	if err := os.WriteFile(moved, []byte(`<html documentid="x"><title>Old</title></html>`), 0o644); err != nil {
		t.Fatal(err)
	}
	if got := a.htmlFileAppOffer(moved, false); got != server.AppOfferOpen {
		t.Fatalf("offer for the moved file = %v, want open", got)
	}
	if kept, _ := a.htmlFileApps.store.Get(id); kept.DocumentPath != old {
		t.Fatalf("a page menu moved the app to %s", kept.DocumentPath)
	}
	if err := a.openHTMLFileApp(moved); err != nil {
		t.Fatalf("openHTMLFileApp: %v", err)
	}
	got, ok := a.htmlFileApps.store.Get(id)
	if !ok || got.DocumentPath != canonicalPath(moved) {
		t.Fatalf("record = %+v, %v", got, ok)
	}
	other := filepath.Join(movedDir, "other.htmlclay")
	if err := os.WriteFile(other, []byte(`<html documentid="y"></html>`), 0o644); err != nil {
		t.Fatal(err)
	}
	if got := a.htmlFileAppOffer(other, false); got != server.AppOfferInstall {
		t.Fatalf("offer for another file = %v, want install", got)
	}
	_ = doc
}

// A launch follows an HTML file that Finder moved, through its bookmark. A file
// in the Trash is never followed. Bug that fails it: trusting the bookmark
// without checking the Trash.
func TestALaunchFollowsAMovedFileByBookmark(t *testing.T) {
	a, _, _ := htmlFileAppsTestApp(t)
	stubHTMLFileAppFS(t)
	old := filepath.Join(a.rt.home, "old.htmlclay")
	moved := filepath.Join(a.rt.home, "new.htmlclay")
	if err := os.WriteFile(moved, []byte("<title>Moved</title>"), 0o644); err != nil {
		t.Fatal(err)
	}
	record := htmlfileapps.Record{ID: htmlfileapps.NewID(), Name: "Moved", DocumentPath: old, Bookmark: []byte("bm")}
	resolveBookmark = func(data []byte) (string, bool, error) { return moved, false, nil }
	launch := a.resolveLaunch(record)
	if launch.Type != "launch" || launch.Path != canonicalPath(moved) {
		t.Fatalf("launch = %+v", launch)
	}
	trashed := filepath.Join(a.rt.home, ".Trash", "new.htmlclay")
	resolveBookmark = func([]byte) (string, bool, error) { return trashed, false, nil }
	launch = a.resolveLaunch(record)
	if launch.Type != "refuse" || launch.Code != htmlfileapps.RefuseMissing {
		t.Fatalf("launch for a trashed file = %+v", launch)
	}
}

// A launcher renamed in Finder is found again by its bundle ID. Bug that fails
// it: giving up on the recorded path instead of asking Launch Services.
func TestARenamedLauncherIsFoundByBundleID(t *testing.T) {
	a, doc, _ := htmlFileAppsTestApp(t)
	stubHTMLFileAppFS(t)
	id := htmlfileapps.NewID()
	renamed := filepath.Join(t.TempDir(), "Renamed.app")
	contents := filepath.Join(renamed, "Contents")
	if err := os.MkdirAll(contents, 0o755); err != nil {
		t.Fatal(err)
	}
	info := htmlfileapps.LauncherInfo{ID: id, Name: "Renamed", HostBundleID: a.htmlFileApps.hostID, HostAppPath: a.htmlFileApps.hostApp, SocketPath: a.htmlFileApps.socketPath, OwnerUID: "501"}
	if err := os.WriteFile(filepath.Join(contents, "Info.plist"), htmlfileapps.InfoPlist(info), 0o644); err != nil {
		t.Fatal(err)
	}
	bundleID := htmlfileapps.BundleIDPrefix + id
	record := htmlfileapps.Record{ID: id, Name: "Renamed", DocumentPath: doc, LauncherPath: filepath.Join(t.TempDir(), "Gone.app"), BundleID: bundleID, InstalledAt: time.Now().UTC()}
	if err := a.htmlFileApps.store.Put(record); err != nil {
		t.Fatal(err)
	}
	appsForBundleID = func(got string) []string {
		if got == bundleID {
			return []string{renamed}
		}
		return nil
	}
	got, ok := a.findHTMLFileApp(doc, true)
	if !ok || got.LauncherPath != renamed {
		t.Fatalf("findHTMLFileApp = %+v, %v", got, ok)
	}
	if kept, ok := a.htmlFileApps.store.Get(id); !ok || kept.LauncherPath != renamed {
		t.Fatalf("store = %+v, %v", kept, ok)
	}
}

// Dragging an app to the Trash uninstalls it: the record and grants go at once,
// its web storage and folder wait until the Trash is emptied, and the HTML file
// stays. Bug that fails it: the data deleted while the app is still in the
// Trash, or kept after the Trash was emptied.
func TestAThrownAwayAppWaitsForTheTrashToEmpty(t *testing.T) {
	a, doc, _ := htmlFileAppsTestApp(t)
	stubHTMLFileAppFS(t)
	id := htmlfileapps.NewID()
	trash := fakeLauncher(t, filepath.Join(t.TempDir(), ".Trash", "X.app"), id)
	bundleID := htmlfileapps.BundleIDPrefix + id
	record := htmlfileapps.Record{ID: id, Name: "X", DocumentPath: doc, LauncherPath: trash, BundleID: bundleID, InstalledAt: time.Now().UTC()}
	if err := a.htmlFileApps.store.Put(record); err != nil {
		t.Fatal(err)
	}
	keptID := htmlfileapps.NewID()
	kept := fakeLauncher(t, filepath.Join(t.TempDir(), "Kept.app"), keptID)
	if err := a.htmlFileApps.store.Put(htmlfileapps.Record{ID: keptID, Name: "Kept", DocumentPath: filepath.Join(t.TempDir(), "k.htmlclay"), LauncherPath: kept, BundleID: htmlfileapps.BundleIDPrefix + keptID, InstalledAt: time.Now().UTC()}); err != nil {
		t.Fatal(err)
	}
	webkit := filepath.Join(a.rt.home, "Library", "WebKit", bundleID)
	if err := os.MkdirAll(webkit, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := a.htmlFileApps.grants.Put(htmlfileapps.Grant{AppID: id, Power: "ai", Answer: htmlfileapps.AnswerNever, At: time.Now()}); err != nil {
		t.Fatal(err)
	}
	if err := htmlfileapps.Log(a.rt.configDir, id, htmlfileapps.Activity{Kind: "install"}); err != nil {
		t.Fatal(err)
	}
	a.sweepHTMLFileApps()
	if _, ok := a.htmlFileApps.store.Get(id); ok {
		t.Fatal("the thrown-away app is still recorded")
	}
	if _, err := os.Stat(webkit); err != nil {
		t.Fatalf("web storage deleted while the app is in the Trash: %v", err)
	}
	if _, ok := a.htmlFileApps.store.Get(keptID); !ok {
		t.Fatal("a live app was forgotten")
	}
	if rows := a.htmlFileApps.grants.Rows(id); len(rows) != 0 {
		t.Fatalf("the thrown-away app kept its grants: %+v", rows)
	}
	if _, err := os.Stat(htmlfileapps.AppDir(a.rt.configDir, id)); err != nil {
		t.Fatalf("its activity and snapshots deleted while the app is in the Trash: %v", err)
	}
	if held := a.readTrashedApps(); len(held) != 1 || held[0].ID != id {
		t.Fatalf("apps waiting for the Trash = %+v, want this one", held)
	}

	if err := os.RemoveAll(trash); err != nil {
		t.Fatal(err)
	}
	a.sweepHTMLFileApps()
	if _, err := os.Stat(webkit); !os.IsNotExist(err) {
		t.Fatalf("web storage kept after the Trash was emptied: %v", err)
	}
	if _, err := os.Stat(htmlfileapps.AppDir(a.rt.configDir, id)); !os.IsNotExist(err) {
		t.Fatalf("its activity and snapshots kept after the Trash was emptied: %v", err)
	}
	if len(a.readTrashedApps()) != 0 {
		t.Fatal("the emptied app is still waiting")
	}
}

// moveToTrash is a trashPath that moves each path into a temp folder instead of
// the real Trash, and records what it was given.
func moveToTrash(t *testing.T) *[]string {
	t.Helper()
	folder := t.TempDir()
	var trashed []string
	trashPath = func(path string) error {
		trashed = append(trashed, path)
		return os.Rename(path, filepath.Join(folder, filepath.Base(path)))
	}
	return &trashed
}

// Uninstall moves the launcher to the Trash, forgets the record and the app's
// web storage, and leaves the HTML file alone. Bug that fails it: uninstalling
// without forgetting the record.
func TestUninstallTrashesTheAppAndForgetsIt(t *testing.T) {
	a, doc, _ := htmlFileAppsTestApp(t)
	stubHTMLFileAppFS(t)
	trashed := moveToTrash(t)
	go answerInstall(t, a, installAnswerInstall)
	if err := a.installHTMLFileApp(doc); err != nil {
		t.Fatal(err)
	}
	record, ok := a.htmlFileApps.store.ForDocument(doc)
	if !ok {
		t.Fatal("the app was not installed")
	}
	before, err := os.ReadFile(doc)
	if err != nil {
		t.Fatal(err)
	}
	for _, p := range htmlfileapps.AppDataPaths(a.rt.home, record.BundleID) {
		if err := os.MkdirAll(p, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if err := a.uninstallHTMLFileAppByID(record.ID); err != nil {
		t.Fatalf("uninstall: %v", err)
	}
	if len(*trashed) != 1 || (*trashed)[0] != record.LauncherPath {
		t.Fatalf("trashed %v, want %s", *trashed, record.LauncherPath)
	}
	if _, ok := a.htmlFileApps.store.Get(record.ID); ok {
		t.Fatal("the record is still there")
	}
	for _, p := range htmlfileapps.AppDataPaths(a.rt.home, record.BundleID) {
		if _, err := os.Stat(p); !os.IsNotExist(err) {
			t.Fatalf("%s is still there: %v", p, err)
		}
	}
	after, err := os.ReadFile(doc)
	if err != nil || string(after) != string(before) {
		t.Fatalf("the HTML file changed: %v", err)
	}
}

// Rename builds a new launcher under the new name with the same bundle ID, moves
// the old one to the Trash, and refuses empty or taken names. Bugs that fail it:
// a new bundle ID, or a name check that ignores case.
func TestRenameKeepsTheBundleIDAndMovesTheOldLauncherToTheTrash(t *testing.T) {
	a, doc, opened := htmlFileAppsTestApp(t)
	stubHTMLFileAppFS(t)
	trashed := moveToTrash(t)
	go answerInstall(t, a, installAnswerInstall)
	if err := a.installHTMLFileApp(doc); err != nil {
		t.Fatal(err)
	}
	record, _ := a.htmlFileApps.store.ForDocument(doc)
	old := record.LauncherPath
	*opened = nil
	if err := a.renameHTMLFileApp(record.ID, "Timer"); err != nil {
		t.Fatalf("rename: %v", err)
	}
	renamed, ok := a.htmlFileApps.store.Get(record.ID)
	if !ok || renamed.Name != "Timer" || !strings.HasSuffix(renamed.LauncherPath, "/Timer.app") {
		t.Fatalf("renamed = %+v, %v", renamed, ok)
	}
	if renamed.BundleID != record.BundleID {
		t.Fatalf("bundle ID changed: %q -> %q", record.BundleID, renamed.BundleID)
	}
	if len(*trashed) != 1 || (*trashed)[0] != old {
		t.Fatalf("trashed %v, want %s", *trashed, old)
	}
	if len(*opened) != 1 || (*opened)[0] != "registered:"+renamed.LauncherPath {
		t.Fatalf("registered %v", *opened)
	}
	if err := a.renameHTMLFileApp(record.ID, "   "); !errors.Is(err, errAppNameEmpty) {
		t.Fatalf("blank rename = %v", err)
	}
	other := filepath.Join(a.rt.home, "notes.htmlclay")
	if err := os.WriteFile(other, []byte("<title>Jot</title>"), 0o644); err != nil {
		t.Fatal(err)
	}
	go answerInstall(t, a, installAnswerInstall)
	if err := a.installHTMLFileApp(other); err != nil {
		t.Fatal(err)
	}
	notes, ok := a.htmlFileApps.store.ForDocument(other)
	if !ok {
		t.Fatal("the second app was not installed")
	}
	if err := a.renameHTMLFileApp(notes.ID, "timer"); !errors.Is(err, errAppNameTaken) {
		t.Fatalf("taken rename = %v", err)
	}
}

// The install question names where the file came from and the powers its
// declaration lists. Bug that fails it: not parsing the declaration into the
// question.
func TestInstallQuestionNamesOriginAndPowers(t *testing.T) {
	a, doc, _ := htmlFileAppsTestApp(t)
	stubHTMLFileAppFS(t)
	withDeclaration := `<html><head><title>Focus</title></head><body>` +
		`<script type="text/x-clay-app">{"can":["notifications","files"]}</script></body></html>`
	if err := os.WriteFile(doc, []byte(withDeclaration), 0o644); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() { done <- a.installHTMLFileApp(doc) }()
	deadline := time.Now().Add(5 * time.Second)
	var ask confirm.Ask
	found := false
	for !found && time.Now().Before(deadline) {
		for _, p := range a.registry().Pending() {
			if p.Ask.Kind == appcore.RequestInstallApp {
				ask = p.Ask
				found = true
				if err := a.registry().Answer(p.ID, p.Revision, installAnswerInstall, "", ""); err != nil {
					t.Fatal(err)
				}
			}
		}
		time.Sleep(10 * time.Millisecond)
	}
	if !found {
		t.Fatal("no install question was asked")
	}
	if err := <-done; err != nil {
		t.Fatalf("install: %v", err)
	}
	if strings.Join(ask.MayAskFor, ",") != "files,notifications" {
		t.Fatalf("MayAskFor = %v", ask.MayAskFor)
	}
	if ask.Origin == "" {
		t.Fatal("the question did not name where the file came from")
	}
}

// A launch carries the window size the HTML file declares. Bug that fails it:
// dropping the declaration from the launch.
func TestLaunchCarriesTheDeclaredWindow(t *testing.T) {
	a, doc, _ := htmlFileAppsTestApp(t)
	stubHTMLFileAppFS(t)
	declared := `<html><head><title>Focus</title><script type="text/x-clay-app">{"window":{"width":420,"height":560}}</script></head></html>`
	if err := os.WriteFile(doc, []byte(declared), 0o644); err != nil {
		t.Fatal(err)
	}
	record := htmlfileapps.Record{ID: htmlfileapps.NewID(), Name: "Focus", DocumentPath: doc}
	launch := a.resolveLaunch(record)
	if launch.Window == nil || launch.Window.Width != 420 || launch.Window.Height != 560 {
		t.Fatalf("window = %+v", launch.Window)
	}
	plain := filepath.Join(a.rt.home, "plain.htmlclay")
	if err := os.WriteFile(plain, []byte("<title>Plain</title>"), 0o644); err != nil {
		t.Fatal(err)
	}
	if launch := a.resolveLaunch(htmlfileapps.Record{ID: htmlfileapps.NewID(), Name: "Plain", DocumentPath: plain}); launch.Window != nil {
		t.Fatalf("window without a declaration = %+v", launch.Window)
	}
}

// Locate File… refuses anything that is not an HTML file and points the app at
// the file the person picked. Bug that fails it: accepting any file.
func TestLocateRefusesAFileThatIsNotHTML(t *testing.T) {
	a, doc, _ := htmlFileAppsTestApp(t)
	stubHTMLFileAppFS(t)
	go answerInstall(t, a, installAnswerInstall)
	if err := a.installHTMLFileApp(doc); err != nil {
		t.Fatal(err)
	}
	record, _ := a.htmlFileApps.store.ForDocument(doc)
	notes := filepath.Join(a.rt.home, "notes.txt")
	if err := os.WriteFile(notes, []byte("hi"), 0o644); err != nil {
		t.Fatal(err)
	}
	if answer := a.locateHTMLFileApp(record, notes); answer.Type != "refuse" || answer.Code != htmlfileapps.RefuseNotHTML {
		t.Fatalf("locate a text file = %+v", answer)
	}
	picked := filepath.Join(a.rt.home, "picked.htmlclay")
	if err := os.WriteFile(picked, []byte("<title>Picked</title>"), 0o644); err != nil {
		t.Fatal(err)
	}
	if answer := a.locateHTMLFileApp(record, picked); answer.Type != "launch" {
		t.Fatalf("locate an HTML file = %+v", answer)
	}
	if got, _ := a.htmlFileApps.store.Get(record.ID); got.DocumentPath != canonicalPath(picked) {
		t.Fatalf("record path = %s, want %s", got.DocumentPath, canonicalPath(picked))
	}
}

// Uninstalling an app whose recorded launcher path now holds another app (the
// person renamed launchers in Finder) never moves that other app to the Trash.
// Bug that fails it: trusting any app folder at the recorded path.
func TestUninstallNeverTrashesAnotherAppsLauncher(t *testing.T) {
	a, _, _ := htmlFileAppsTestApp(t)
	stubHTMLFileAppFS(t)
	notesID, todoID := htmlfileapps.NewID(), htmlfileapps.NewID()
	shared := fakeLauncher(t, filepath.Join(a.htmlFileApps.appsFolder, "Todo.app"), notesID)
	for _, r := range []htmlfileapps.Record{
		{ID: notesID, Name: "Notes", DocumentPath: filepath.Join(a.rt.home, "notes.htmlclay"), LauncherPath: shared, BundleID: htmlfileapps.BundleIDPrefix + notesID, InstalledAt: time.Now().UTC()},
		{ID: todoID, Name: "Todo", DocumentPath: filepath.Join(a.rt.home, "todo.htmlclay"), LauncherPath: shared, BundleID: htmlfileapps.BundleIDPrefix + todoID, InstalledAt: time.Now().UTC()},
	} {
		if err := a.htmlFileApps.store.Put(r); err != nil {
			t.Fatal(err)
		}
	}
	if err := a.uninstallHTMLFileAppByID(todoID); err != nil {
		t.Fatal(err)
	}
	if !htmlfileapps.LauncherPresent(shared) {
		t.Fatal("uninstalling Todo trashed the Notes app")
	}
	if _, ok := a.htmlFileApps.store.Get(todoID); ok {
		t.Fatal("Todo is still installed")
	}
	if _, ok := a.htmlFileApps.store.Get(notesID); !ok {
		t.Fatal("Notes was forgotten")
	}
}

// An app whose file was renamed in Finder is not moved onto a copy of the file
// or onto a file in the Trash that carries the same documentid: the bookmark
// finds the renamed original first, and the Trash never matches. Bugs that
// fail it: matching by documentid before trying the bookmark, or matching a
// file in the Trash.
func TestACopyOrATrashedFileNeverTakesOverAnApp(t *testing.T) {
	a, _, _ := htmlFileAppsTestApp(t)
	stubHTMLFileAppFS(t)
	id := htmlfileapps.NewID()
	launcher := fakeLauncher(t, filepath.Join(t.TempDir(), "Journal.app"), id)
	write := func(name string) string {
		p := filepath.Join(a.rt.home, name)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(`<html documentid="j"><title>Journal</title></html>`), 0o644); err != nil {
			t.Fatal(err)
		}
		return canonicalPath(p)
	}
	renamed := write("2026-journal.htmlclay")
	backup := write("journal copy.htmlclay")
	trashed := write(filepath.Join(".Trash", "journal.htmlclay"))
	original := filepath.Join(a.rt.home, "journal.htmlclay")
	record := htmlfileapps.Record{ID: id, Name: "Journal", DocumentPath: original, DocumentID: "j", LauncherPath: launcher, Bookmark: []byte("bm"), InstalledAt: time.Now().UTC()}
	if err := a.htmlFileApps.store.Put(record); err != nil {
		t.Fatal(err)
	}
	if got := a.htmlFileAppOffer(trashed, false); got != server.AppOfferInstall {
		t.Fatalf("offer for the file in the Trash = %v, want install", got)
	}
	resolveBookmark = func([]byte) (string, bool, error) { return renamed, false, nil }
	if got := a.htmlFileAppOffer(backup, false); got != server.AppOfferInstall {
		t.Fatalf("offer for the backup copy = %v, want install", got)
	}
	if got, _ := a.htmlFileApps.store.Get(id); got.DocumentPath != renamed {
		t.Fatalf("app follows %s, want the renamed original %s", got.DocumentPath, renamed)
	}
}

// An app follows its HTML file after the file is saved and then moved in
// Finder. A save writes a new file over the old one, so the bookmark made at
// install no longer finds it. Bug that fails it: not refreshing the bookmark
// when the file is saved.
func TestASavedFileIsStillFollowedAfterAMove(t *testing.T) {
	a, doc, _ := htmlFileAppsTestApp(t)
	id := htmlfileapps.NewID()
	launcher := fakeLauncher(t, filepath.Join(t.TempDir(), "Timer.app"), id)
	path := canonicalPath(doc)
	bookmark, err := bookmarkFor(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := a.htmlFileApps.store.Put(htmlfileapps.Record{ID: id, Name: "Timer", DocumentPath: path, LauncherPath: launcher, Bookmark: bookmark, InstalledAt: time.Now().UTC()}); err != nil {
		t.Fatal(err)
	}
	saved := []byte("<!DOCTYPE html><html><head><title>Timer</title></head><body>1</body></html>")
	tmp := path + ".saving"
	if err := os.WriteFile(tmp, saved, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(tmp, path); err != nil {
		t.Fatal(err)
	}
	a.documentSaved(path, saved)
	moved := filepath.Join(filepath.Dir(path), "renamed timer.htmlclay")
	if err := os.Rename(path, moved); err != nil {
		t.Fatal(err)
	}
	r, _ := a.htmlFileApps.store.Get(id)
	if launch := a.resolveLaunch(r); launch.Type != "launch" || launch.Path != canonicalPath(moved) {
		t.Fatalf("launch after a save and a move = %+v", launch)
	}
}

// Locate File… records nothing when Hyperclay Desktop cannot open the picked file, so
// the app keeps offering Locate File…. Bug that fails it: recording the pick
// before asking whether it can be served.
func TestLocateRecordsNothingHTMLClayCannotOpen(t *testing.T) {
	a, _, _ := htmlFileAppsTestApp(t)
	stubHTMLFileAppFS(t)
	id := htmlfileapps.NewID()
	missing := filepath.Join(a.rt.home, "gone.htmlclay")
	if err := a.htmlFileApps.store.Put(htmlfileapps.Record{ID: id, Name: "Gone", DocumentPath: missing, LauncherPath: fakeLauncher(t, filepath.Join(t.TempDir(), "Gone.app"), id), InstalledAt: time.Now().UTC()}); err != nil {
		t.Fatal(err)
	}
	outside := filepath.Join(t.TempDir(), "outside.htmlclay")
	if err := os.WriteFile(outside, []byte("<title>Outside</title>"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := a.locateHTMLFileAppAt(id, outside); err == nil {
		t.Fatal("Settings' Locate accepted a file Hyperclay Desktop cannot open")
	}
	r, _ := a.htmlFileApps.store.Get(id)
	if launch := a.locateHTMLFileApp(r, outside); launch.Type != "refuse" {
		t.Fatalf("the app's Locate = %+v, want a refusal", launch)
	}
	if got, _ := a.htmlFileApps.store.Get(id); got.DocumentPath != missing {
		t.Fatalf("record moved to %s", got.DocumentPath)
	}
}

// A rename that changes only letter case gives the launcher exactly the new
// name, not "Name 2". Bug that fails it: leaving the launcher where the build
// put it while the old name still held the folder.
func TestARenameThatChangesOnlyCaseKeepsTheName(t *testing.T) {
	a, doc, _ := htmlFileAppsTestApp(t)
	stubHTMLFileAppFS(t)
	go answerInstall(t, a, installAnswerInstall)
	if err := a.installHTMLFileApp(doc); err != nil {
		t.Fatal(err)
	}
	r := a.htmlFileApps.store.List()[0]
	lower := strings.ToLower(r.Name)
	if err := a.renameHTMLFileApp(r.ID, lower); err != nil {
		t.Fatal(err)
	}
	got, _ := a.htmlFileApps.store.Get(r.ID)
	if filepath.Base(got.LauncherPath) != lower+".app" {
		t.Fatalf("launcher = %s, want %s.app", got.LauncherPath, lower)
	}
	if !htmlfileapps.LauncherOf(got.LauncherPath, r.ID) {
		t.Fatal("the renamed launcher is missing")
	}
}

// TestResealSwapsInPlaceAndUpdatesTheCodeHash: an app built by an older Hyperclay
// Desktop is rebuilt at the same path, keeps its identity, its icon and a custom
// icon the person pasted in Finder, and its record names the new code and
// loader. Bugs that fail it: the record written before the swap, so a failed
// swap leaves a record no launcher matches, a record left at loader 0, so every
// start rebuilds it again, or a rebuild that drops the pasted icon.
func TestResealSwapsInPlaceAndUpdatesTheCodeHash(t *testing.T) {
	a, doc, _ := htmlFileAppsTestApp(t)
	stubHTMLFileAppFS(t)
	trashed := moveToTrash(t)
	go answerInstall(t, a, installAnswerInstall)
	if err := a.installHTMLFileApp(doc); err != nil {
		t.Fatal(err)
	}
	rec, ok := a.htmlFileApps.store.ForDocument(doc)
	if !ok {
		t.Fatal("the app was not installed")
	}
	icon := filepath.Join(rec.LauncherPath, "Contents", "Resources", "AppIcon.icns")
	if err := os.WriteFile(icon, []byte("old-icon"), 0o644); err != nil {
		t.Fatal(err)
	}
	custom := filepath.Join(rec.LauncherPath, "Icon\r")
	finderInfo := append([]byte{0, 0, 0, 0, 0, 0, 0, 0, 0x04, 0}, make([]byte, 22)...)
	if err := os.WriteFile(custom, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := unix.Setxattr(custom, "com.apple.ResourceFork", []byte("pasted-icon"), 0); err != nil {
		t.Fatal(err)
	}
	if err := unix.Setxattr(rec.LauncherPath, "com.apple.FinderInfo", finderInfo, 0); err != nil {
		t.Fatal(err)
	}
	rec, err := a.htmlFileApps.store.Update(rec.ID, func(x *htmlfileapps.Record) { x.Loader = 0 })
	if err != nil {
		t.Fatal(err)
	}
	a.resealHTMLFileApp(rec)
	after, ok := a.htmlFileApps.store.Get(rec.ID)
	if !ok {
		t.Fatal("reseal forgot the app")
	}
	fork := make([]byte, 64)
	if n, err := unix.Getxattr(custom, "com.apple.ResourceFork", fork); err != nil || string(fork[:n]) != "pasted-icon" {
		t.Fatalf("the rebuilt app lost its custom icon: %q, %v", fork[:max(n, 0)], err)
	}
	info := make([]byte, 32)
	if n, err := unix.Getxattr(rec.LauncherPath, "com.apple.FinderInfo", info); err != nil || n != 32 || info[8]&0x04 == 0 {
		t.Fatalf("the rebuilt app no longer shows its custom icon: %v %v", info, err)
	}
	if after.LauncherPath != rec.LauncherPath {
		t.Fatalf("reseal moved the launcher to %s", after.LauncherPath)
	}
	if !htmlfileapps.LauncherOf(after.LauncherPath, rec.ID) {
		t.Fatal("the rebuilt launcher is not the same app")
	}
	want, err := htmlfileapps.CDHash(after.LauncherPath)
	if err != nil {
		t.Fatal(err)
	}
	if after.CDHash != want {
		t.Fatalf("the record names %s, the launcher is %s", after.CDHash, want)
	}
	if after.Loader != htmlfileapps.LoaderVersion {
		t.Fatalf("the rebuilt record says loader %d, want %d", after.Loader, htmlfileapps.LoaderVersion)
	}
	if data, err := os.ReadFile(icon); err != nil || string(data) != "old-icon" {
		t.Fatalf("the rebuilt launcher's icon = %q, %v", data, err)
	}
	if len(*trashed) == 0 {
		t.Fatal("the old launcher did not go to the Trash")
	}
}

// TestResealFollowsAMovedLauncher: a launcher the person moved in Finder is
// rebuilt where it now is, and the record names the new code there. Bug that
// fails it: resealing at the recorded path, which builds a bundle there, swaps
// it with itself, trashes it, and leaves the moved launcher refused.
func TestResealFollowsAMovedLauncher(t *testing.T) {
	a, doc, _ := htmlFileAppsTestApp(t)
	stubHTMLFileAppFS(t)
	moveToTrash(t)
	go answerInstall(t, a, installAnswerInstall)
	if err := a.installHTMLFileApp(doc); err != nil {
		t.Fatal(err)
	}
	rec, ok := a.htmlFileApps.store.ForDocument(doc)
	if !ok {
		t.Fatal("the app was not installed")
	}
	moved := filepath.Join(t.TempDir(), "Journal.app")
	if err := os.Rename(rec.LauncherPath, moved); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(moved, "Contents", "Resources", "AppIcon.icns"), []byte("old-icon"), 0o644); err != nil {
		t.Fatal(err)
	}
	appsForBundleID = func(got string) []string {
		if got == rec.BundleID {
			return []string{moved}
		}
		return nil
	}
	a.resealHTMLFileApp(rec)
	after, ok := a.htmlFileApps.store.Get(rec.ID)
	if !ok {
		t.Fatal("reseal forgot the app")
	}
	if after.LauncherPath != moved {
		t.Fatalf("the record names %s, the launcher is at %s", after.LauncherPath, moved)
	}
	if after.CDHash == rec.CDHash {
		t.Fatal("the moved launcher was not rebuilt")
	}
	want, err := htmlfileapps.CDHash(moved)
	if err != nil {
		t.Fatal(err)
	}
	if after.CDHash != want {
		t.Fatalf("the record names %s, the moved launcher is %s", after.CDHash, want)
	}
	if _, err := os.Stat(rec.LauncherPath); err == nil {
		t.Fatal("a launcher was left at the old path")
	}
}

// TestResealSkipsAChangedRecord: a record resealed since the window opened is
// left alone, so a second close never rebuilds it again. A moved launcher is
// followed instead (TestResealFollowsAMovedLauncher).
func TestResealSkipsAChangedRecord(t *testing.T) {
	a, doc, _ := htmlFileAppsTestApp(t)
	stubHTMLFileAppFS(t)
	moveToTrash(t)
	go answerInstall(t, a, installAnswerInstall)
	if err := a.installHTMLFileApp(doc); err != nil {
		t.Fatal(err)
	}
	rec, ok := a.htmlFileApps.store.ForDocument(doc)
	if !ok {
		t.Fatal("the app was not installed")
	}
	stale := rec
	stale.CDHash = "0000000000000000000000000000000000000000"
	a.resealHTMLFileApp(stale)
	if now, _ := a.htmlFileApps.store.Get(rec.ID); now.CDHash != rec.CDHash {
		t.Fatal("reseal rebuilt a launcher whose record had changed")
	}
}

// At start, a bundle an older Hyperclay Desktop built with a full copy of the window
// program (Loader 0) is rebuilt with the loader at the same path, once: a
// second start leaves it alone, and a bundle whose window is still open from
// before the start waits for that window's close. Nothing is rebuilt after an
// update rolled back, because the Hyperclay Desktop put back cannot open a loader
// bundle. Bugs that fail it: rebuilding at every start, rebuilding an open app
// under its window, rebuilding after a rollback, or a record that keeps Loader
// 0 after the rebuild.
func TestStartRebuildsEachOldBundleOnce(t *testing.T) {
	a, doc, _ := htmlFileAppsTestApp(t)
	stubHTMLFileAppFS(t)
	trashed := moveToTrash(t)
	go answerInstall(t, a, installAnswerInstall)
	if err := a.installHTMLFileApp(doc); err != nil {
		t.Fatal(err)
	}
	rec, ok := a.htmlFileApps.store.ForDocument(doc)
	if !ok {
		t.Fatal("the app was not installed")
	}
	appJSON := filepath.Join(rec.LauncherPath, "Contents", "Resources", "app.json")
	if err := os.Remove(appJSON); err != nil {
		t.Fatal(err)
	}
	if _, err := a.htmlFileApps.store.Update(rec.ID, func(x *htmlfileapps.Record) { x.Loader = 0 }); err != nil {
		t.Fatal(err)
	}
	saved := launcherRunning
	t.Cleanup(func() { launcherRunning = saved })
	launcherRunning = func(path string) bool { return path == rec.LauncherPath }
	a.repairHTMLFileAppLaunchers()
	if now, _ := a.htmlFileApps.store.Get(rec.ID); now.Loader != 0 || len(*trashed) != 0 {
		t.Fatalf("an open app was rebuilt: loader %d, trashed %v", now.Loader, *trashed)
	}
	launcherRunning = func(string) bool { return false }
	writeUpdateState(t, a.rt.configDir, update.PhaseRolledBack)
	a.repairHTMLFileAppLaunchers()
	if now, _ := a.htmlFileApps.store.Get(rec.ID); now.Loader != 0 || len(*trashed) != 0 {
		t.Fatalf("a rolled-back update rebuilt the app for a version that is gone: loader %d, trashed %v", now.Loader, *trashed)
	}
	writeUpdateState(t, a.rt.configDir, update.PhaseDone)
	a.repairHTMLFileAppLaunchers()
	now, ok := a.htmlFileApps.store.Get(rec.ID)
	if !ok || now.Loader != htmlfileapps.LoaderVersion || now.LauncherPath != rec.LauncherPath {
		t.Fatalf("after the first start: %+v, %v", now, ok)
	}
	if _, err := os.Stat(appJSON); err != nil || len(*trashed) != 1 {
		t.Fatalf("the old bundle was not replaced: app.json %v, trashed %v", err, *trashed)
	}
	a.repairHTMLFileAppLaunchers()
	if len(*trashed) != 1 {
		t.Fatalf("a second start rebuilt it again: trashed %v", *trashed)
	}
}

// A window library without a team (an ad hoc build), or no bundle at all, names
// the release team, so the apps a tester's unsigned build installs open once a
// signed Hyperclay Desktop is installed. Bug that fails it: writing an empty team,
// which every loader refuses until the app is installed again.
func TestWindowLibraryTeamFallsBackToTheReleaseTeam(t *testing.T) {
	a := newShellTestApp(t, t.TempDir())
	bundle := filepath.Join(t.TempDir(), "Hyperclay Desktop.app")
	library := filepath.Join(bundle, "Contents", "Frameworks", htmlfileapps.LibraryName)
	data, err := os.ReadFile("/usr/bin/true")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Dir(library), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(library, data, 0o755); err != nil {
		t.Fatal(err)
	}
	for _, b := range []string{"", bundle, filepath.Join(t.TempDir(), "Missing.app")} {
		if got := a.windowLibraryTeam(b); got != htmlfileapps.ReleaseTeamID {
			t.Fatalf("windowLibraryTeam(%q) = %q, want %s", b, got, htmlfileapps.ReleaseTeamID)
		}
	}
}

// TestATrashedBundleLaunchServicesKnowsNeedsNoInstallID: a bundle in the Trash
// that Launch Services names for the app's bundle id is the app's launcher even
// when Hyperclay Desktop may not read its Info.plist for the install id, so its data
// waits instead of going at once. Bug that fails it: asking only for the
// install id, which a Trash macOS hides from Hyperclay Desktop cannot give.
func TestATrashedBundleLaunchServicesKnowsNeedsNoInstallID(t *testing.T) {
	a, doc, _ := htmlFileAppsTestApp(t)
	saved := appsForBundleID
	t.Cleanup(func() { appsForBundleID = saved })
	trashed := filepath.Join(t.TempDir(), ".Trash", "X.app")
	if err := os.MkdirAll(trashed, 0o755); err != nil {
		t.Fatal(err)
	}
	id := htmlfileapps.NewID()
	bundleID := htmlfileapps.BundleIDPrefix + id
	appsForBundleID = func(got string) []string {
		if got == bundleID {
			return []string{trashed}
		}
		return nil
	}
	r := htmlfileapps.Record{ID: id, DocumentPath: doc, BundleID: bundleID}
	if got := a.htmlFileApps.trashedLauncher(a.rt.home, r); got != trashed {
		t.Fatalf("trashedLauncher = %q, want %q", got, trashed)
	}
}
