//go:build darwin

package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/panphora/htmlclay/internal/appcore"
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

// TestAPickThatNamesAForbiddenPlaceIsRefused: a panel that names the config
// folder or a dot folder gets no handle. Bug that fails it: pick skipping
// RootAllowed.
func TestAPickThatNamesAForbiddenPlaceIsRefused(t *testing.T) {
	r := newBridgeRig(t, appBridgeHTML)
	r.freshLoad()
	hidden := filepath.Join(t.TempDir(), ".ssh")
	if err := os.MkdirAll(hidden, 0o755); err != nil {
		t.Fatal(err)
	}
	for i, path := range []string{strings.ToUpper(r.a.rt.configDir), hidden} {
		id := []string{"1.1", "1.2"}[i]
		r.call(id, "files", "chooseFolder", nil)
		r.answerPick(id, path)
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

// TestKeepAsksOnceAndComesBackNextLaunch: keeping a picked folder asks once,
// writes the row for the code the window loaded, and a new window for the same
// code lists it again without asking. Bug that fails it: the kept list minting
// new handles instead of the row's root.
func TestKeepAsksOnceAndComesBackNextLaunch(t *testing.T) {
	r := newBridgeRig(t, appBridgeHTML)
	r.startWorker()
	r.freshLoad()
	folder := t.TempDir()
	r.call("1.1", "files", "chooseFolder", map[string]any{"keep": true})
	r.answerPick("1.1", folder)
	ask := r.answer(appcore.RequestAppPower, "allow")
	if ask.Power != htmlfileapps.KeyFilesKeep || ask.Target != filepath.Base(folder) {
		t.Fatalf("the keep question = %+v", ask)
	}
	h := r.handleOf("1.1")
	var row htmlfileapps.Grant
	for _, candidate := range r.rows() {
		if candidate.Power == "files" && candidate.Scope == h.ID {
			row = candidate
		}
	}
	if row.Answer != htmlfileapps.AnswerAllow || row.Code != r.loadedCode() || row.Root == nil || len(row.Root.Bookmark) == 0 {
		t.Fatalf("the kept row = %+v", row)
	}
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
			if !f.OK || json.Unmarshal(f.Value, &list) != nil || len(list) != 1 || list[0].ID != h.ID {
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

// TestNeverKeepingLeavesPicksWorking: Never on the keep question stores a
// files-keep row, the pick still works, and the next keep asks nothing. Bug
// that fails it: Never writing a plain files row, which would block every use.
func TestNeverKeepingLeavesPicksWorking(t *testing.T) {
	r := newBridgeRig(t, appBridgeHTML)
	r.startWorker()
	r.freshLoad()
	folder := t.TempDir()
	if err := os.WriteFile(filepath.Join(folder, "a.txt"), []byte("plain"), 0o644); err != nil {
		t.Fatal(err)
	}
	r.call("1.1", "files", "chooseFolder", map[string]any{"keep": true})
	r.answerPick("1.1", folder)
	r.answer(appcore.RequestAppPower, "never")
	h := r.handleOf("1.1")
	kept := false
	for _, row := range r.rows() {
		if row.Power == htmlfileapps.KeyFilesKeep && row.Answer == htmlfileapps.AnswerNever {
			kept = true
		}
		if row.Power == "files" {
			t.Fatalf("Never wrote a files row: %+v", row)
		}
	}
	if !kept {
		t.Fatalf("rows = %+v, want a files-keep never row", r.rows())
	}
	r.call("1.2", "files", "readText", map[string]any{"handle": h.ID, "path": "a.txt"})
	var text string
	if f := r.reply("1.2"); !f.OK || json.Unmarshal(f.Value, &text) != nil || text != "plain" {
		t.Fatalf("read after Never = %+v (%q)", f, text)
	}
	r.call("1.3", "files", "chooseFolder", map[string]any{"keep": true})
	r.answerPick("1.3", t.TempDir())
	r.handleOf("1.3")
	if n := len(r.a.registry().Pending()); n != 0 {
		t.Fatalf("%d questions for a second keep after Never", n)
	}
	r.call("1.4", "files", "use", nil)
	if f := r.reply("1.4"); !f.OK {
		t.Fatalf("files.use after Never = %+v", f)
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
	r.answer(appcore.RequestAppPower, "allow")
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
	r.answer(appcore.RequestAppPower, "allow")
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
