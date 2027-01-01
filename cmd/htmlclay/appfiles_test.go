//go:build darwin || linux

package main

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/panphora/htmlclay/internal/appcore"
	"github.com/panphora/htmlclay/internal/appworker"
	"github.com/panphora/htmlclay/internal/htmlfileapps"
)

// waitNative waits for the host's native step for one call id.
func (r *bridgeRig) waitNative(id string) htmlfileapps.Frame {
	r.t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		for _, f := range r.sent() {
			if f.Type == "reply" && f.ID == id && f.Native {
				return f
			}
		}
		time.Sleep(2 * time.Millisecond)
	}
	r.t.Fatalf("no native step for %s; frames %+v", id, r.sent())
	return htmlfileapps.Frame{}
}

// answerPick waits for the host's native step and reports a panel's choice.
func (r *bridgeRig) answerPick(id, path string) {
	r.t.Helper()
	r.waitNative(id)
	if path == "" {
		r.sess.Frame(htmlfileapps.Frame{Type: "native", ID: id, Value: json.RawMessage("null")})
		return
	}
	value, err := json.Marshal(map[string]string{"path": path})
	if err != nil {
		r.t.Fatal(err)
	}
	r.sess.Frame(htmlfileapps.Frame{Type: "native", ID: id, Value: value})
}

// finalReply waits for the answer to a call that had a native step first.
func (r *bridgeRig) finalReply(id string) htmlfileapps.Frame {
	r.t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		for _, f := range r.sent() {
			if f.Type == "reply" && f.ID == id && !f.Native {
				return f
			}
		}
		time.Sleep(2 * time.Millisecond)
	}
	r.t.Fatalf("no answer for %s; frames %+v", id, r.sent())
	return htmlfileapps.Frame{}
}

// handleOf reads the handle a pick answered with.
func (r *bridgeRig) handleOf(id string) handle {
	r.t.Helper()
	f := r.finalReply(id)
	var h handle
	if !f.OK || json.Unmarshal(f.Value, &h) != nil || h.ID == "" {
		r.t.Fatalf("pick %s answered %+v", id, f)
	}
	return h
}

// TestPickReadWriteInAFolder: an app picks a folder, then writes and reads a
// file in it through the worker. Bug that fails it: fileOp sending the page's
// path as the root.
func TestPickReadWriteInAFolder(t *testing.T) {
	r := newBridgeRig(t, appBridgeHTML)
	r.startWorker()
	r.freshLoad()
	folder := t.TempDir()
	r.call("1.1", "files", "chooseFolder", nil)
	r.answerPick("1.1", folder)
	h := r.handleOf("1.1")
	if h.Kind != "directory" {
		t.Fatalf("handle = %+v, want a folder", h)
	}
	r.call("1.2", "files", "mkdir", map[string]any{"handle": h.ID, "path": "notes"})
	if f := r.reply("1.2"); !f.OK {
		t.Fatalf("mkdir = %+v", f)
	}
	r.call("1.3", "files", "writeText", map[string]any{"handle": h.ID, "path": "notes/a.md", "text": "hello"})
	if f := r.reply("1.3"); !f.OK {
		t.Fatalf("write = %+v", f)
	}
	r.call("1.4", "files", "readText", map[string]any{"handle": h.ID, "path": "notes/a.md"})
	f := r.reply("1.4")
	var text string
	if !f.OK || json.Unmarshal(f.Value, &text) != nil || text != "hello" {
		t.Fatalf("read = %+v", f)
	}
	if data, err := os.ReadFile(filepath.Join(folder, "notes", "a.md")); err != nil || string(data) != "hello" {
		t.Fatalf("the file on disk = %q, %v", data, err)
	}
}

// installBeside installs another app whose HTML file is name in the rig app's
// folder, prepared (made here or downloaded) before the install reads it.
func (r *bridgeRig) installBeside(name, html string, prepare func(*testing.T, *app, string)) htmlfileapps.Record {
	r.t.Helper()
	doc := filepath.Join(filepath.Dir(r.doc), name)
	if err := os.WriteFile(doc, []byte(html), 0o644); err != nil {
		r.t.Fatal(err)
	}
	prepare(r.t, r.a, doc)
	go answerInstall(r.t, r.a, installAnswerInstall)
	if err := r.a.installHTMLFileApp(doc); err != nil {
		r.t.Fatal(err)
	}
	return installedFor(r.t, r.a, doc)
}

// TestAFilesCallNeverChangesAnInstalledApp: a folder an app picked may hold
// installed apps' HTML files, its own among them, and a files call never
// writes or removes one, even through a hard link, while the rest of the folder
// works. Bug that fails it: fileOp writing any file in the root, so an app
// from elsewhere rewrites its own code or a neighbour app's, and Hyperclay Desktop
// hears it as an edit the person made.
func TestAFilesCallNeverChangesAnInstalledApp(t *testing.T) {
	r := newElsewhereRig(t, appBridgeHTML)
	r.startWorker()
	r.freshLoad()
	neighbour := r.installBeside("neighbour.htmlclay", appBridgeHTML2, func(t *testing.T, a *app, doc string) { madeHere(t, a, doc) })
	if err := os.Link(r.doc, filepath.Join(filepath.Dir(r.doc), "copy.htmlclay")); err != nil {
		t.Fatal(err)
	}
	r.call("1.1", "files", "chooseFolder", map[string]any{"writable": true})
	r.answerPick("1.1", filepath.Dir(r.doc))
	h := r.handleOf("1.1")
	for i, call := range []struct{ method, name string }{
		{"writeText", filepath.Base(r.doc)},
		{"writeText", filepath.Base(neighbour.DocumentPath)},
		{"writeText", "copy.htmlclay"},
		{"remove", filepath.Base(neighbour.DocumentPath)},
	} {
		id := fmt.Sprintf("1.%d", i+2)
		r.call(id, "files", call.method, map[string]any{"handle": h.ID, "path": call.name, "text": appBridgeHTML3})
		if f := r.reply(id); f.Code != "permission_denied" {
			t.Fatalf("%s on %s answered %+v, want permission_denied", call.method, call.name, f)
		}
	}
	if data, _ := os.ReadFile(r.doc); string(data) != appBridgeHTML {
		t.Fatalf("the app's own file changed: %q", data)
	}
	if data, _ := os.ReadFile(neighbour.DocumentPath); string(data) != appBridgeHTML2 {
		t.Fatalf("the neighbour app's file changed: %q", data)
	}
	r.call("1.9", "files", "writeText", map[string]any{"handle": h.ID, "path": "notes.txt", "text": "hello"})
	if f := r.reply("1.9"); !f.OK {
		t.Fatalf("a write beside the apps = %+v, want it to go on", f)
	}
}

// TestAPickThatNamesAForbiddenPlaceIsRefused: a panel that names the config
// folder or a dot folder gets no handle, and the panel opens again with the
// reason; cancelling then answers permission_denied. Bug that fails it: pick
// skipping RootAllowed.
func TestAPickThatNamesAForbiddenPlaceIsRefused(t *testing.T) {
	r := newBridgeRig(t, appBridgeHTML)
	r.freshLoad()
	hidden := filepath.Join(t.TempDir(), ".ssh")
	if err := os.MkdirAll(hidden, 0o755); err != nil {
		t.Fatal(err)
	}
	configPick := strings.ToUpper(r.a.rt.configDir)
	if _, err := os.Stat(configPick); err != nil {
		configPick = r.a.rt.configDir
	}
	for i, path := range []string{configPick, hidden} {
		id := []string{"1.1", "1.2"}[i]
		r.call(id, "files", "chooseFolder", nil)
		r.answerPick(id, path)
		if steps := r.waitNatives(id, 2); steps[1].Message == "" {
			t.Fatalf("%s reopened the panel with no reason", path)
		}
		r.sendPick(id, "")
		if f := r.finalReply(id); f.Code != "permission_denied" {
			t.Fatalf("%s answered %+v, want permission_denied", path, f)
		}
	}
}

// TestANativeFrameNobodyAskedForIsIgnored: a page cannot answer a pick the host
// never opened. Bug that fails it: native creating a waiter.
func TestANativeFrameNobodyAskedForIsIgnored(t *testing.T) {
	r := newBridgeRig(t, appBridgeHTML)
	r.freshLoad()
	r.sess.Frame(htmlfileapps.Frame{Type: "native", ID: "9.9", Value: json.RawMessage(`{"path":"/tmp"}`)})
	folder := t.TempDir()
	r.call("1.1", "files", "chooseFolder", nil)
	r.answerPick("1.1", folder)
	if h := r.handleOf("1.1"); h.Name != filepath.Base(folder) {
		t.Fatalf("handle = %+v, want the folder this pick named", h)
	}
}

// TestFileHandlesIgnoreThePagePath: a file handle reads its own file whatever
// path the page sends. Bug that fails it: file handles using the page's path.
func TestFileHandlesIgnoreThePagePath(t *testing.T) {
	r := newBridgeRig(t, appBridgeHTML)
	r.startWorker()
	r.freshLoad()
	folder := t.TempDir()
	if err := os.WriteFile(filepath.Join(folder, "a.txt"), []byte("plain"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(folder, "secret.txt"), []byte("secret"), 0o644); err != nil {
		t.Fatal(err)
	}
	r.call("1.1", "files", "chooseFile", nil)
	r.answerPick("1.1", filepath.Join(folder, "a.txt"))
	h := r.handleOf("1.1")
	r.call("1.2", "files", "readText", map[string]any{"handle": h.ID, "path": "../secret.txt"})
	var text string
	if f := r.reply("1.2"); !f.OK || json.Unmarshal(f.Value, &text) != nil || text != "plain" {
		t.Fatalf("read = %+v (%q)", f, text)
	}
}

// TestKeepComesBackNextLaunch: keeping a picked folder asks nothing beyond the
// system picker, makes and follows its Mac bookmark inside the app's worker
// rather than Hyperclay Desktop's host process (so macOS attributes any privacy prompt
// to the app), writes the row, and a new window lists the folder again after a
// Finder move without asking. Bugs that
// fail it: the kept list minting new handles instead of the row's root, or
// keep/followRoot calling bookmarkFor/resolveBookmark in the host process.
func TestKeepComesBackNextLaunch(t *testing.T) {
	r := newBridgeRig(t, appBridgeHTML)
	savedHostBM, savedHostResolve := bookmarkFor, resolveBookmark
	savedWorkerBM, savedWorkerResolve := appworker.Bookmark, appworker.ResolveBookmark
	t.Cleanup(func() {
		bookmarkFor, resolveBookmark = savedHostBM, savedHostResolve
		appworker.Bookmark, appworker.ResolveBookmark = savedWorkerBM, savedWorkerResolve
	})
	bookmarkFor = func(path string) ([]byte, error) {
		t.Fatalf("host created bookmark for %s instead of app worker", path)
		return nil, nil
	}
	resolveBookmark = func([]byte) (string, bool, error) {
		t.Fatal("host resolved kept-folder bookmark instead of app worker")
		return "", false, nil
	}
	var currentPath string
	appworker.Bookmark = func(path string) ([]byte, error) {
		return []byte("worker-bm:" + path), nil
	}
	appworker.ResolveBookmark = func(data []byte) (string, bool, error) {
		if !strings.HasPrefix(string(data), "worker-bm:") {
			return "", false, os.ErrNotExist
		}
		return currentPath, false, nil
	}
	r.startWorker()
	r.freshLoad()
	base := t.TempDir()
	folder := filepath.Join(base, "m3-notes")
	if err := os.MkdirAll(folder, 0o755); err != nil {
		t.Fatal(err)
	}
	currentPath = folder
	r.call("1.1", "files", "chooseFolder", map[string]any{"keep": true})
	r.answerPick("1.1", folder)
	r.noQuestion(appcore.RequestAppPower, 100*time.Millisecond)
	h := r.handleOf("1.1")
	var row htmlfileapps.Grant
	for _, candidate := range r.rows() {
		if candidate.Power == "files" && candidate.Scope == h.ID {
			row = candidate
		}
	}
	if row.Answer != htmlfileapps.AnswerAllow || row.Code != r.loadedCode() || row.Root == nil || !strings.HasPrefix(string(row.Root.Bookmark), "worker-bm:") {
		t.Fatalf("the kept row = %+v", row)
	}
	moved := filepath.Join(base, "m3-notes-moved")
	if err := os.Rename(folder, moved); err != nil {
		t.Fatal(err)
	}
	currentPath = moved
	next := r.newSession(1)
	data := mustReadFile(t, r.doc)
	nonce, _ := r.a.appServed(r.doc, data, data, "http://127.0.0.1:1212/"+filepath.Base(r.doc))
	next.Frame(htmlfileapps.Frame{Type: "page", ID: "7", Served: nonce})
	next.Frame(htmlfileapps.Frame{Type: "call", ID: "7.1", Power: "files", Method: "kept"})
	r.drop()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) && r.count("reply", "") == 0 {
		time.Sleep(2 * time.Millisecond)
	}
	for _, f := range r.sent() {
		if f.Type == "reply" && f.ID == "7.1" {
			var list []handle
			if !f.OK || json.Unmarshal(f.Value, &list) != nil || len(list) != 1 || list[0].ID != h.ID || list[0].Name != "m3-notes-moved" {
				t.Fatalf("kept = %+v (%v)", f, list)
			}
			if n := len(r.a.registry().Pending()); n != 0 {
				t.Fatalf("%d questions for a kept folder of the same code", n)
			}
			return
		}
	}
	t.Fatal("kept was never answered")
}

// mustReadFile reads a test file.
func mustReadFile(t *testing.T, path string) []byte {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return data
}

// TestAPickWithoutKeepWritesNoRow: a never row for files blocks picks and
// use, while picking without keep works for this load without writing a grant
// row. Bug that fails it: keep writing a row when args.Keep is false.
func TestAPickWithoutKeepWritesNoRow(t *testing.T) {
	r := newBridgeRig(t, appBridgeHTML)
	r.startWorker()
	r.freshLoad()
	folder := t.TempDir()
	if err := os.WriteFile(filepath.Join(folder, "a.txt"), []byte("plain"), 0o644); err != nil {
		t.Fatal(err)
	}
	r.call("1.1", "files", "chooseFolder", nil)
	r.answerPick("1.1", folder)
	h := r.handleOf("1.1")
	if len(r.rows()) != 0 {
		t.Fatalf("a non-kept pick wrote rows %+v", r.rows())
	}
	r.call("1.2", "files", "readText", map[string]any{"handle": h.ID, "path": "a.txt"})
	var text string
	if f := r.reply("1.2"); !f.OK || json.Unmarshal(f.Value, &text) != nil || text != "plain" {
		t.Fatalf("read on picked folder = %+v (%q)", f, text)
	}
	if err := r.a.htmlFileApps.grants.Answer(r.rec, "files", "", htmlfileapps.AnswerNever, false, ""); err != nil {
		t.Fatal(err)
	}
	r.call("1.3", "files", "use", nil)
	if f := r.reply("1.3"); f.Code != "never" {
		t.Fatalf("files.use under Never = %+v, want never", f)
	}
}

// TestRemovedFolderStopsAtTheNextCall: taking a kept folder away in Settings
// stops the next call on it. The window that picked and kept the folder stops
// too. Bug that fails it: revokeGrants leaving the pick in the session, or
// handleRoot caching roots in the session after they were removed.
func TestRemovedFolderStopsAtTheNextCall(t *testing.T) {
	r := newBridgeRig(t, appBridgeHTML)
	r.startWorker()
	r.freshLoad()
	folder := t.TempDir()
	if err := os.WriteFile(filepath.Join(folder, "a.txt"), []byte("plain"), 0o644); err != nil {
		t.Fatal(err)
	}
	r.call("1.1", "files", "chooseFolder", map[string]any{"keep": true})
	r.answerPick("1.1", folder)
	kept := r.handleOf("1.1")
	// A new window for the same code gets the kept folder by its row, not by a
	// pick, so what Settings removes stops it.
	next := r.newSession(2)
	data := mustReadFile(t, r.doc)
	nonce, _ := r.a.appServed(r.doc, data, data, "http://127.0.0.1:1212/"+filepath.Base(r.doc))
	next.Frame(htmlfileapps.Frame{Type: "page", ID: "7", Served: nonce})
	r.drop()
	next.Frame(htmlfileapps.Frame{Type: "call", ID: "7.1", Power: "files", Method: "readText", Args: argsJSON(t, map[string]any{"handle": kept.ID, "path": "a.txt"})})
	if f := r.reply("7.1"); !f.OK {
		t.Fatalf("read before the removal = %+v", f)
	}
	if err := r.a.revokeGrants(r.rec.ID, func(g htmlfileapps.Grant) bool { return g.Power == "files" && g.Scope == kept.ID }, false); err != nil {
		t.Fatal(err)
	}
	next.Frame(htmlfileapps.Frame{Type: "call", ID: "7.2", Power: "files", Method: "readText", Args: argsJSON(t, map[string]any{"handle": kept.ID, "path": "a.txt"})})
	if f := r.reply("7.2"); f.Code != "revoked" {
		t.Fatalf("read after the removal = %+v, want revoked", f)
	}
	// The window that picked and kept a folder in this same load stops too.
	r.call("7.3", "files", "chooseFolder", map[string]any{"keep": true})
	r.answerPick("7.3", folder)
	picked := r.handleOf("7.3")
	if err := r.a.revokeGrants(r.rec.ID, func(g htmlfileapps.Grant) bool { return g.Power == "files" && g.Scope == picked.ID }, false); err != nil {
		t.Fatal(err)
	}
	next.Frame(htmlfileapps.Frame{Type: "call", ID: "7.4", Power: "files", Method: "readText", Args: argsJSON(t, map[string]any{"handle": picked.ID, "path": "a.txt"})})
	if f := r.reply("7.4"); f.Code != "revoked" {
		t.Fatalf("read in the window that picked and kept it, after the removal = %+v, want revoked", f)
	}
}

// TestTheWorkerGoingAwayFailsWaitingOps: the launcher's word that the worker is
// gone fails every op waiting on it. Bug that fails it: workerFrame ignoring
// "gone".
func TestTheWorkerGoingAwayFailsWaitingOps(t *testing.T) {
	r := newBridgeRig(t, appBridgeHTML)
	r.freshLoad()
	folder := t.TempDir()
	r.call("1.1", "files", "chooseFolder", nil)
	r.answerPick("1.1", folder)
	h := r.handleOf("1.1")
	r.call("1.2", "files", "readText", map[string]any{"handle": h.ID, "path": "a.txt"})
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) && !r.sentWorkerOp() {
		time.Sleep(2 * time.Millisecond)
	}
	r.sess.Frame(htmlfileapps.Frame{Type: "worker", Name: "gone"})
	if f := r.reply("1.2"); f.Code != "io_error" {
		t.Fatalf("the waiting op answered %+v, want io_error", f)
	}
}

// argsJSON is a test's arguments as frames carry them.
func argsJSON(t *testing.T, v any) json.RawMessage {
	t.Helper()
	data, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return data
}

// sentWorkerOp reports whether the host sent an op to the worker.
func (r *bridgeRig) sentWorkerOp() bool { return r.count("worker", "") > 0 }

// waitNatives waits for n native steps for one call id.
func (r *bridgeRig) waitNatives(id string, n int) []htmlfileapps.Frame {
	r.t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		var out []htmlfileapps.Frame
		for _, f := range r.sent() {
			if f.Type == "reply" && f.ID == id && f.Native {
				out = append(out, f)
			}
		}
		if len(out) >= n {
			return out
		}
		time.Sleep(2 * time.Millisecond)
	}
	r.t.Fatalf("no %d native steps for %s; frames %+v", n, id, r.sent())
	return nil
}

// sendPick reports a panel's choice without waiting for a step first.
func (r *bridgeRig) sendPick(id, path string) {
	r.t.Helper()
	if path == "" {
		r.sess.Frame(htmlfileapps.Frame{Type: "native", ID: id, Value: json.RawMessage("null")})
		return
	}
	value, err := json.Marshal(map[string]string{"path": path})
	if err != nil {
		r.t.Fatal(err)
	}
	r.sess.Frame(htmlfileapps.Frame{Type: "native", ID: id, Value: value})
}

// hasFinalReply reports whether the call has its answer yet.
func (r *bridgeRig) hasFinalReply(id string) bool {
	for _, f := range r.sent() {
		if f.Type == "reply" && f.ID == id && !f.Native {
			return true
		}
	}
	return false
}

// TestARefusedPickShowsThePanelAgain: a pick of the home folder reopens the
// panel with the reason at its top and the page gets no answer yet, so the
// person can pick again; Cancel after a refusal answers permission_denied, and
// Cancel with no refusal answers null. Guards D38 and D39. Bug that fails it:
// today's one round, which answers permission_denied at once with no message.
func TestARefusedPickShowsThePanelAgain(t *testing.T) {
	r := newBridgeRig(t, appBridgeHTML)
	r.freshLoad()
	home, err := os.UserHomeDir()
	if err != nil {
		t.Fatal(err)
	}

	r.call("1.1", "files", "chooseFolder", nil)
	r.answerPick("1.1", home)
	if steps := r.waitNatives("1.1", 2); steps[1].Message != pickRefusedHome {
		t.Fatalf("the second panel's message = %q, want the home folder's reason", steps[1].Message)
	}
	if r.hasFinalReply("1.1") {
		t.Fatal("the pick answered the page before the person picked again")
	}
	r.sendPick("1.1", t.TempDir())
	if h := r.handleOf("1.1"); h.Kind != "directory" {
		t.Fatalf("handle after the second pick = %+v, want the folder", h)
	}

	r.call("1.2", "files", "chooseFolder", nil)
	r.answerPick("1.2", home)
	r.waitNatives("1.2", 2)
	r.sendPick("1.2", "")
	if f := r.finalReply("1.2"); f.Code != "permission_denied" {
		t.Fatalf("Cancel after a refusal answered %+v, want permission_denied", f)
	}

	r.call("1.3", "files", "chooseFolder", nil)
	r.answerPick("1.3", "")
	if f := r.finalReply("1.3"); !f.OK || string(f.Value) != "null" {
		t.Fatalf("Cancel with no refusal answered %+v, want null", f)
	}
}

// TestKeepingTheSameFolderAgainKeepsOneRow: keeping the same folder path
// again replaces the previous row for that path instead of leaving duplicate
// rows. Bug that fails it: keep not deleting prior rows with the same Root.Path.
func TestKeepingTheSameFolderAgainKeepsOneRow(t *testing.T) {
	r := newBridgeRig(t, appBridgeHTML)
	r.startWorker()
	r.freshLoad()
	folder := t.TempDir()
	r.call("1.1", "files", "chooseFolder", map[string]any{"keep": true})
	r.answerPick("1.1", folder)
	first := r.handleOf("1.1")
	r.call("1.2", "files", "chooseFolder", map[string]any{"keep": true})
	r.answerPick("1.2", folder)
	second := r.handleOf("1.2")
	rows := r.rows()
	if len(rows) != 1 || rows[0].Scope != second.ID || rows[0].Scope == first.ID {
		t.Fatalf("rows after keeping the same folder twice = %+v, want one row for %s", rows, second.ID)
	}
}
