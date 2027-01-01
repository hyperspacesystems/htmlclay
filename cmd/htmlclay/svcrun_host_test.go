//go:build darwin || linux

package main

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/panphora/htmlclay/internal/appcore"
	"github.com/panphora/htmlclay/internal/htmlfileapps"
	"github.com/panphora/htmlclay/internal/server"
	"github.com/panphora/htmlclay/internal/svcrun"
)

// serviceDoc is a headless service's HTML file: the declaration that makes it
// one, and the code its worker runs.
func serviceDoc(declaration, code string) string {
	return "<!DOCTYPE html><html><head><title>Local Search</title>" +
		`<script type="text/x-clay-app">` + declaration + `</script>` +
		`<script type="text/x-clay-service">` + code + "</script></head><body></body></html>"
}

const searchDeclaration = `{"window":"none","can":["files"],"provides":{"name":"local-search","ops":{"find":{"label":"Find","args":{"q":{"type":"string"}}}}}}`

const searchCode = `globalThis.clay.provide('find', async (args) => {
  const files = await clay.use('files');
  const kept = await files.kept();
  if (!kept || kept.length === 0) return 'no-kept-folder';
  return await files.readText(kept[0], args.q);
});`

// useRealServiceRunner points the host at the service runner this repository
// ships, run by the node this Mac has.
func useRealServiceRunner(t *testing.T) {
	t.Helper()
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("node is not installed")
	}
	if out, err := exec.Command(node, "--version").Output(); err != nil || !strings.HasPrefix(strings.TrimSpace(string(out)), "v24.") {
		t.Skipf("the service runner needs Node 24, this node says %q", out)
	}
	script, err := filepath.Abs(filepath.Join("..", "..", "service", "svc.cjs"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(script); err != nil {
		t.Fatalf("service/svc.cjs is missing: %v", err)
	}
	t.Setenv("HTMLCLAY_SVC_CMD", node+" "+script)
	t.Setenv("HTMLCLAY_SERVICE_CMD", "")
}

// An installed service has no desktop launcher: a sweep leaves it alone, and a
// double-click opens the file in the browser instead of a window. Bug that
// fails it: sweeping it because its launcher path is empty.
func TestAnInstalledServiceHasNoLauncher(t *testing.T) {
	a, _, opened := htmlFileAppsTestApp(t)
	doc := filepath.Join(a.rt.home, "local-search.htmlclay")
	if err := os.WriteFile(doc, []byte(serviceDoc(searchDeclaration, searchCode)), 0o644); err != nil {
		t.Fatal(err)
	}
	if offered := a.htmlFileAppOffer(doc, false); offered != server.AppOfferInstallService {
		t.Fatalf("offer = %v, want install service", offered)
	}
	installServiceAsBefore(t, a, doc)
	rec := installedFor(t, a, doc)
	if !rec.Windowless || rec.ServiceName != "local-search" || rec.LauncherPath != "" {
		t.Fatalf("record = %+v, want a windowless service with no launcher", rec)
	}
	entries, err := os.ReadDir(a.htmlFileApps.appsFolder)
	if err != nil && !os.IsNotExist(err) {
		t.Fatal(err)
	}
	if len(entries) != 0 {
		t.Fatalf("%s holds %d entries, want no launcher for a service", a.htmlFileApps.appsFolder, len(entries))
	}
	if len(*opened) != 0 {
		t.Fatalf("opened %v, want no launcher opened for a service", *opened)
	}
	a.sweepHTMLFileApps()
	if _, ok := a.htmlFileApps.store.Get(rec.ID); !ok {
		t.Fatal("a sweep forgot the service because its launcher path is empty")
	}
	if a.openInstalledApp(doc) {
		t.Fatal("a double-click opened a window for a windowless service")
	}
	if offered := a.htmlFileAppOffer(doc, false); offered != server.AppOfferNone {
		t.Fatalf("offer = %v, want none for an installed service", offered)
	}
}

// refusesNewService checks that installing doc as a background service is
// refused at once with the message that says what to use instead, asks nothing
// and records nothing.
func refusesNewService(t *testing.T, a *app, doc string) {
	t.Helper()
	before := len(a.htmlFileApps.store.List())
	want := appcore.RefusalText[appcore.RefuseServicesRetired]
	var refusal server.ActionRefusal
	if err := a.installHTMLFileApp(doc); !errors.As(err, &refusal) || refusal.Message != want {
		t.Fatalf("the page menu's install = %v, want %q", err, want)
	}
	if refused := a.installAppEffect(doc); refused == nil || refused.Code != appcore.RefuseServicesRetired {
		t.Fatalf("app.install = %+v, want %s", refused, appcore.RefuseServicesRetired)
	}
	if pending := a.registry().Pending(); len(pending) != 0 {
		t.Fatalf("a refused service asked %+v", pending)
	}
	if after := len(a.htmlFileApps.store.List()); after != before {
		t.Fatalf("a refused service left %d records, want %d", after, before)
	}
}

// Someone follows an old guide and installs a background service: Hyperclay Desktop
// refuses and says what to use instead, for their own file, a downloaded one,
// one that takes an installed service's name, and one they removed before.
// Bugs that fail it: a question asked for a new service, a new file replacing
// an installed service, or a removed service coming back.
func TestNewBackgroundServicesAreRefused(t *testing.T) {
	a, _, _ := htmlFileAppsTestApp(t)
	service := func(name string) string {
		doc := filepath.Join(a.rt.home, name)
		if err := os.WriteFile(doc, []byte(serviceDoc(searchDeclaration, searchCode)), 0o644); err != nil {
			t.Fatal(err)
		}
		return doc
	}
	refusesNewService(t, a, service("mine.htmlclay"))
	downloaded := service("downloaded.htmlclay")
	markDownloaded(t, downloaded)
	refusesNewService(t, a, downloaded)

	installed := service("installed.htmlclay")
	rec := installServiceAsBefore(t, a, installed)
	refusesNewService(t, a, service("same-name.htmlclay"))
	if _, ok := a.htmlFileApps.store.Get(rec.ID); !ok {
		t.Fatal("a refused service replaced the installed one")
	}
	if err := a.uninstallHTMLFileAppByID(rec.ID); err != nil {
		t.Fatal(err)
	}
	refusesNewService(t, a, installed)
}

// An HTML file that becomes a background service while its install question is
// open is refused after the answer. Bug that fails it: checking the file only
// before the question.
func TestAFileThatTurnsIntoAServiceIsNotInstalled(t *testing.T) {
	a, doc, _ := htmlFileAppsTestApp(t)
	done := make(chan error, 1)
	go func() { done <- a.installHTMLFileApp(doc) }()
	answerInstallAfter(t, a, installAnswerInstall, func() {
		if err := os.WriteFile(doc, []byte(serviceDoc(searchDeclaration, searchCode)), 0o644); err != nil {
			t.Error(err)
		}
	})
	select {
	case err := <-done:
		if want := appcore.RefusalText[appcore.RefuseServicesRetired]; err == nil || err.Error() != want {
			t.Fatalf("install = %v, want %q", err, want)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the install asked again instead of refusing")
	}
	if n := len(a.htmlFileApps.store.List()); n != 0 {
		t.Fatalf("%d records, want none", n)
	}
}

// Someone moves an installed service's HTML file while Hyperclay Desktop is closed and
// chooses Install as service again: it is the service they have, so nothing is
// refused and its record follows the file. Bug that fails it: looking for a
// launcher, which a service never has, so the moved file counts as new.
func TestAMovedServiceFileIsTheSameService(t *testing.T) {
	a, _, _ := htmlFileAppsTestApp(t)
	doc := filepath.Join(a.rt.home, "local-search.htmlclay")
	html := strings.Replace(serviceDoc(searchDeclaration, searchCode), "<html>", `<html documentid="5e7c1c5a4f0b4d8f9a3b2c1d">`, 1)
	if err := os.WriteFile(doc, []byte(html), 0o644); err != nil {
		t.Fatal(err)
	}
	rec := installServiceAsBefore(t, a, doc)
	if rec.DocumentID == "" {
		t.Fatal("the service's file has no document id, so nothing can follow it")
	}
	a.htmlFileApps.stopAllAppWatches()
	moved := filepath.Join(a.rt.home, "moved-search.htmlclay")
	if err := os.Rename(doc, moved); err != nil {
		t.Fatal(err)
	}
	if err := a.installHTMLFileApp(moved); err != nil {
		t.Fatalf("installing the moved file = %v, want the installed service", err)
	}
	got, ok := a.htmlFileApps.store.Get(rec.ID)
	if !ok || got.DocumentPath != canonicalPath(moved) {
		t.Fatalf("record = %+v, want it to follow the file to %s", got, moved)
	}
}

// An installed service that runs a command asks what it always asked, about
// full access, and hears only the command's output. Bugs that fail it: asking a
// service about one command, or passing on the event that says a command
// started, which the service's runner takes for output.
func TestAServiceKeepsItsFullAccessQuestion(t *testing.T) {
	a, _, _ := htmlFileAppsTestApp(t)
	rec := installBridgeService(t, a, "powered-search", poweredServiceDeclaration, bridgeServiceCode)
	asked := make(chan string, 1)
	go func() {
		deadline := time.Now().Add(5 * time.Second)
		for time.Now().Before(deadline) {
			for _, p := range a.registry().Pending() {
				asked <- string(p.Ask.Kind)
				if err := a.registry().Answer(p.ID, p.Revision, "allow", "", ""); err != nil {
					t.Errorf("answer: %v", err)
				}
				return
			}
			time.Sleep(10 * time.Millisecond)
		}
		asked <- "nothing"
	}()
	var mu sync.Mutex
	var events []string
	reply := a.headlessPowerCall(context.Background(), rec.ID, svcrun.PowerCall{Power: "full-access", Method: "run",
		Args: json.RawMessage(`{"command":"echo","args":["hi"],"cwd":"","env":{},"stdin":"","timeoutMs":0,"stream":true}`),
		OnEvent: func(stream string, data json.RawMessage) {
			mu.Lock()
			events = append(events, stream+" "+string(data))
			mu.Unlock()
		}})
	if kind := <-asked; kind != string(appcore.RequestAppFullAccess) {
		t.Fatalf("the service was asked %q, want %q", kind, appcore.RequestAppFullAccess)
	}
	if !reply.OK {
		t.Fatalf("run = %+v, want it to finish", reply)
	}
	mu.Lock()
	defer mu.Unlock()
	if len(events) != 1 || events[0] != `stdout "hi\n"` {
		t.Fatalf("the service heard %q, want only its output", events)
	}
}

// A service's op runs in Node with its powers brokered through the host: it
// reads a file in the folder it keeps through an app worker, and an outside
// edit to its HTML file stops the running worker at once. Bugs that fail it: an
// appSession that never wires an app worker, or an outside edit that leaves the
// old code running.
func TestHeadlessServiceCallAndOutsideEdit(t *testing.T) {
	useRealServiceRunner(t)
	a, _, _ := htmlFileAppsTestApp(t)
	kept := filepath.Join(a.rt.home, "kept")
	if err := os.MkdirAll(kept, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(kept, "notes.txt"), []byte("hello from the kept folder"), 0o644); err != nil {
		t.Fatal(err)
	}
	doc := filepath.Join(a.rt.home, "local-search.htmlclay")
	if err := os.WriteFile(doc, []byte(serviceDoc(searchDeclaration, searchCode)), 0o644); err != nil {
		t.Fatal(err)
	}
	installServiceAsBefore(t, a, doc)
	rec := installedFor(t, a, doc)
	rootID := "0123456789abcdef0123456789abcdef"
	if err := a.htmlFileApps.grants.Put(htmlfileapps.Grant{AppID: rec.ID, Power: "files", Scope: rootID,
		Answer: htmlfileapps.AnswerAllow, Code: hashV2(t, doc),
		Root: &htmlfileapps.Root{ID: rootID, Kind: "directory", Path: kept, Writable: true}}); err != nil {
		t.Fatal(err)
	}

	out, err := a.callHeadlessService(context.Background(), "local-search", svcrun.CallRequest{Op: "find", Args: json.RawMessage(`{"q":"notes.txt"}`)})
	if err != nil {
		t.Fatalf("call: %v", err)
	}
	if string(out) != `"hello from the kept folder"` {
		t.Fatalf("find = %s, want the file's text through the app worker", out)
	}
	if state := a.htmlFileApps.svcMgr.State(rec.ID); state.Status != svcrun.StatusRunning {
		t.Fatalf("state after a call = %+v, want running", state)
	}
	running := false
	for _, item := range a.runningNowFacts() {
		if item.AppID == rec.ID && item.Kind == "service" && item.AppName == rec.Name {
			running = true
		}
	}
	if !running {
		t.Fatalf("Running now = %+v, want the running service with its Stop", a.runningNowFacts())
	}
	pid := a.htmlFileApps.svcMgr.State(rec.ID).PID

	edited, err := os.ReadFile(doc)
	if err != nil {
		t.Fatal(err)
	}
	edited = []byte(strings.Replace(string(edited), "no-kept-folder", "no-folder-kept", 1))
	if err := os.WriteFile(doc, edited, 0o644); err != nil {
		t.Fatal(err)
	}
	a.documentOutsideEdited(doc, edited)
	if state := a.htmlFileApps.svcMgr.State(rec.ID); state.Status != svcrun.StatusStopped {
		t.Fatalf("state after an outside edit = %+v, want the worker stopped", state)
	}
	if pid > 0 && processAlive(pid) {
		t.Fatalf("process %d is still running after an outside edit", pid)
	}
	for _, item := range a.runningNowFacts() {
		if item.AppID == rec.ID {
			t.Fatalf("Running now = %+v, want no row for a stopped service", a.runningNowFacts())
		}
	}
}

// Concurrent power uses on a cold bridge share one bridge: Promise.all of four
// clay.use calls all resolve non-null. Bug: two callers each built a bridge and
// closed the other's session, so a use answered null.
func TestHeadlessServiceConcurrentUseDoesNotRace(t *testing.T) {
	useRealServiceRunner(t)
	a, _, _ := htmlFileAppsTestApp(t)
	const declaration = `{"window":"none","can":["files"],"provides":{"name":"local-search","ops":{"race":{"label":"Race"}}}}`
	const code = `globalThis.clay.provide('race', async () => {
  const [a, b, c, d] = await Promise.all([clay.use('files'), clay.use('data'), clay.use('files'), clay.use('data')]);
  return { a: a !== null, b: b !== null, c: c !== null, d: d !== null };
});`
	doc := filepath.Join(a.rt.home, "local-search.htmlclay")
	if err := os.WriteFile(doc, []byte(serviceDoc(declaration, code)), 0o644); err != nil {
		t.Fatal(err)
	}
	installServiceAsBefore(t, a, doc)
	out, err := a.callHeadlessService(context.Background(), "local-search", svcrun.CallRequest{Op: "race", Args: json.RawMessage(`{}`)})
	if err != nil {
		t.Fatalf("race: %v", err)
	}
	var got map[string]bool
	if err := json.Unmarshal(out, &got); err != nil {
		t.Fatalf("race answered %s: %v", out, err)
	}
	for _, name := range []string{"a", "b", "c", "d"} {
		if !got[name] {
			t.Fatalf("concurrent clay.use answered %s = false, want every use resolved", out)
		}
	}
}

// A save that adds an op stops the running worker, records what the service
// provides now, and starts the keepRunning service again, so the new op runs.
func TestHeadlessServiceSaveRefreshesProvidesAndRestartsKeepRunning(t *testing.T) {
	useRealServiceRunner(t)
	a, _, _ := htmlFileAppsTestApp(t)
	const before = `{"window":"none","can":["files"],"provides":{"name":"local-search","keepRunning":true,"ops":{"find":{"label":"Find"}}}}`
	const after = `{"window":"none","can":["files"],"provides":{"name":"local-search","keepRunning":true,"ops":{"find":{"label":"Find"},"added":{"label":"Added"}}}}`
	code := `globalThis.clay.provide('find', async () => 'first');
globalThis.clay.provide('added', async () => 'second');`
	doc := filepath.Join(a.rt.home, "local-search.htmlclay")
	if err := os.WriteFile(doc, []byte(serviceDoc(before, code)), 0o644); err != nil {
		t.Fatal(err)
	}
	installServiceAsBefore(t, a, doc)
	rec := installedFor(t, a, doc)
	waitFor(t, "the keepRunning service to run", func() bool {
		return a.htmlFileApps.svcMgr != nil && a.htmlFileApps.svcMgr.State(rec.ID).Status == svcrun.StatusRunning
	})

	data := []byte(serviceDoc(after, code))
	if err := os.WriteFile(doc, data, 0o644); err != nil {
		t.Fatal(err)
	}
	a.documentSaved(doc, data)
	want := htmlfileapps.ServiceCodeHash(data)
	if want == "" {
		t.Fatal("the edited service has no code hash")
	}
	waitFor(t, "the service to run its new code", func() bool {
		state := a.htmlFileApps.svcMgr.State(rec.ID)
		return state.Status == svcrun.StatusRunning && state.CodeHash == want
	})
	now, ok := a.htmlFileApps.store.Get(rec.ID)
	if !ok || now.Provides == nil || now.Provides.Ops["added"].Label != "Added" {
		t.Fatalf("stored provides = %+v, want the added op", now.Provides)
	}
	out, err := a.callHeadlessService(context.Background(), "local-search", svcrun.CallRequest{Op: "added", Args: json.RawMessage(`{}`)})
	if err != nil {
		t.Fatalf("the added op: %v", err)
	}
	if string(out) != `"second"` {
		t.Fatalf("added = %s, want the restarted worker's answer", out)
	}
}

// A headless service renames without building a launcher, refuses a Locate File
// onto a file from elsewhere, and a second install of its own file opens no
// window and adds no record.
func TestHeadlessServiceRenameLocateAndDuplicateInstall(t *testing.T) {
	a, _, opened := htmlFileAppsTestApp(t)
	doc := filepath.Join(a.rt.home, "local-search.htmlclay")
	if err := os.WriteFile(doc, []byte(serviceDoc(searchDeclaration, searchCode)), 0o644); err != nil {
		t.Fatal(err)
	}
	installServiceAsBefore(t, a, doc)
	rec := installedFor(t, a, doc)

	if err := a.renameHTMLFileApp(rec.ID, "Renamed Search"); err != nil {
		t.Fatalf("rename: %v", err)
	}
	if renamed, ok := a.htmlFileApps.store.Get(rec.ID); !ok || renamed.Name != htmlfileapps.SafeName("Renamed Search", rec.Name) {
		t.Fatalf("renamed record = %+v, want the new name", renamed)
	}
	if entries, err := os.ReadDir(a.htmlFileApps.appsFolder); err == nil && len(entries) != 0 {
		t.Fatalf("rename made %d entries in %s, want no launcher for a service", len(entries), a.htmlFileApps.appsFolder)
	}

	downloaded := filepath.Join(a.rt.home, "downloaded.htmlclay")
	if err := os.WriteFile(downloaded, []byte(serviceDoc(searchDeclaration, searchCode)), 0o644); err != nil {
		t.Fatal(err)
	}
	markDownloaded(t, downloaded)
	if _, err := a.locateFile(rec, downloaded); !errors.Is(err, errNotClaimable) {
		t.Fatalf("locate onto a file from elsewhere = %v, want errNotClaimable", err)
	}

	before := len(a.htmlFileApps.store.List())
	if err := a.installHTMLFileApp(doc); err != nil {
		t.Fatalf("a duplicate install: %v", err)
	}
	if after := len(a.htmlFileApps.store.List()); after != before {
		t.Fatalf("a duplicate install made %d records, want %d", after, before)
	}
	if len(*opened) != 0 {
		t.Fatalf("a duplicate install opened %v, want no window", *opened)
	}
}
