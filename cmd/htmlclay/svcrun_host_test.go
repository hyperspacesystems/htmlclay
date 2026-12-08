//go:build darwin || linux

package main

import (
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/panphora/htmlclay/internal/appcore"
	"github.com/panphora/htmlclay/internal/confirm"
	"github.com/panphora/htmlclay/internal/htmlfileapps"
	"github.com/panphora/htmlclay/internal/server"
	"github.com/panphora/htmlclay/internal/svcrun"
	"github.com/panphora/htmlclay/internal/tier"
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
	if out, err := exec.Command(node, "--version").Output(); err != nil || string(out[:3]) != "v24" {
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

// answerInstallWithText answers the first install question with choice and text,
// and answers the answers it offered.
func answerInstallWithText(t *testing.T, a *app, choice, text string) ([]string, error) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		for _, p := range a.registry().Pending() {
			if p.Ask.Kind != appcore.RequestInstallApp {
				continue
			}
			err := a.registry().Answer(p.ID, p.Revision, choice, "", text)
			return slices.Clone(p.Ask.Answers), err
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Errorf("no install question was asked")
	return nil, nil
}

// pendingInstall answers the install question waiting now, without answering it.
func pendingInstall(t *testing.T, a *app) confirm.Pending {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		for _, p := range a.registry().Pending() {
			if p.Ask.Kind == appcore.RequestInstallApp {
				return p
			}
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatal("no install question was asked")
	return confirm.Pending{}
}

// A headless service installs with no desktop launcher at all: nothing lands in
// the apps folder, a sweep leaves it alone, and a double-click opens the file in
// the browser instead of a window. Bugs that fail it: building a launcher for a
// windowless service, or sweeping it because its launcher path is empty.
func TestHeadlessServiceInstallMakesNoLauncher(t *testing.T) {
	a, _, opened := htmlFileAppsTestApp(t)
	doc := filepath.Join(a.rt.home, "local-search.htmlclay")
	if err := os.WriteFile(doc, []byte(serviceDoc(searchDeclaration, searchCode)), 0o644); err != nil {
		t.Fatal(err)
	}
	if offered := a.htmlFileAppOffer(doc, false); offered != server.AppOfferInstall {
		t.Fatalf("offer = %v, want install", offered)
	}
	go answerInstallWithText(t, a, installAnswerInstall, "")
	if err := a.installHTMLFileApp(doc); err != nil {
		t.Fatalf("install: %v", err)
	}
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
	if offered := a.htmlFileAppOffer(doc, false); offered == server.AppOfferInstall {
		t.Fatal("the page menu still offers to install an installed service")
	}
}

// A service from somewhere else installs only after the person makes the file
// their own: the question offers Deny and This File Is Mine, asks for the typed
// phrase, and installs the file as theirs and claimed. Bugs that fail it:
// offering Install for a downloaded service, or installing one without the
// claim.
func TestHeadlessServiceFromElsewhereClaims(t *testing.T) {
	a, _, _ := htmlFileAppsTestApp(t)
	doc := filepath.Join(a.rt.home, "downloaded-search.htmlclay")
	if err := os.WriteFile(doc, []byte(serviceDoc(searchDeclaration, searchCode)), 0o644); err != nil {
		t.Fatal(err)
	}
	markDownloaded(t, doc)
	done := make(chan error, 1)
	go func() { done <- a.installHTMLFileApp(doc) }()
	pending := pendingInstall(t, a)
	if !slices.Equal(pending.Ask.Answers, []string{installAnswerDeny, installAnswerMine}) {
		t.Fatalf("a downloaded service was offered %v, want Deny then This File Is Mine", pending.Ask.Answers)
	}
	if !pending.Ask.Typed || pending.Ask.CodeChange == nil {
		t.Fatalf("the question = %+v, want the typed phrase and the code it will run", pending.Ask)
	}
	if !pending.Ask.Service || pending.Ask.ServiceName != "local-search" || !slices.Equal(pending.Ask.ServiceOps, []string{"Find"}) {
		t.Fatalf("the question = %+v, want the service's name and ops", pending.Ask)
	}
	if err := a.registry().Answer(pending.ID, pending.Revision, installAnswerMine, "", "yes"); err != confirm.ErrPhrase {
		t.Fatalf("answering without the phrase = %v, want ErrPhrase", err)
	}
	if err := a.registry().Answer(pending.ID, pending.Revision, installAnswerMine, "", confirm.TypedPhrase); err != nil {
		t.Fatalf("answering with the phrase: %v", err)
	}
	if err := <-done; err != nil {
		t.Fatalf("install: %v", err)
	}
	rec := installedFor(t, a, doc)
	if rec.Owner != htmlfileapps.OwnerYours || !rec.Claimed || !rec.Windowless || rec.ServiceName != "local-search" {
		t.Fatalf("record = %+v, want the claimed service", rec)
	}
	if v, _ := a.readTier(doc); v.Tier != tier.Mine {
		t.Fatalf("the file's tier = %+v, want it the person's own", v)
	}
}

// Installing a service that provides a name an installed one provides replaces
// it: one record, one worker, no leftovers.
func TestHeadlessServiceReplacesByName(t *testing.T) {
	a, _, _ := htmlFileAppsTestApp(t)
	first := filepath.Join(a.rt.home, "search-one.htmlclay")
	if err := os.WriteFile(first, []byte(serviceDoc(searchDeclaration, searchCode)), 0o644); err != nil {
		t.Fatal(err)
	}
	go answerInstallWithText(t, a, installAnswerInstall, "")
	if err := a.installHTMLFileApp(first); err != nil {
		t.Fatalf("first install: %v", err)
	}
	old := installedFor(t, a, first)

	second := filepath.Join(a.rt.home, "search-two.htmlclay")
	if err := os.WriteFile(second, []byte(serviceDoc(searchDeclaration, searchCode)), 0o644); err != nil {
		t.Fatal(err)
	}
	go func() {
		pending := pendingInstall(t, a)
		if pending.Ask.ReplaceService == "" {
			t.Errorf("the question does not say which service it replaces")
		}
		if err := a.registry().Answer(pending.ID, pending.Revision, installAnswerInstall, "", ""); err != nil {
			t.Errorf("answer: %v", err)
		}
	}()
	if err := a.installHTMLFileApp(second); err != nil {
		t.Fatalf("second install: %v", err)
	}
	rec := installedFor(t, a, second)
	if rec.ID == old.ID {
		t.Fatal("the replacement kept the old record's id")
	}
	if _, ok := a.htmlFileApps.store.Get(old.ID); ok {
		t.Fatal("the replaced service is still installed")
	}
	if n := len(a.htmlFileApps.store.List()); n != 1 {
		t.Fatalf("%d records, want one service", n)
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
	go answerInstallWithText(t, a, installAnswerInstall, "")
	if err := a.installHTMLFileApp(doc); err != nil {
		t.Fatalf("install: %v", err)
	}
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
		if item.AppID == rec.ID && item.Kind == "service" && item.AppName == "local-search" {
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
