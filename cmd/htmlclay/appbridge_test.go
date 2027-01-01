//go:build darwin || linux

package main

import (
	"bufio"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/panphora/htmlclay/internal/appcore"
	"github.com/panphora/htmlclay/internal/appworker"
	"github.com/panphora/htmlclay/internal/codeset"
	"github.com/panphora/htmlclay/internal/confirm"
	"github.com/panphora/htmlclay/internal/dashboard"
	"github.com/panphora/htmlclay/internal/htmlfileapps"
)

// bridgeRig is one installed app with one connected window, and every frame the
// host sent it.
type bridgeRig struct {
	t      *testing.T
	a      *app
	doc    string
	rec    htmlfileapps.Record
	sess   *appSession
	mu     sync.Mutex
	frames []htmlfileapps.Frame

	workerIn io.WriteCloser
}

// appBridgeHTML is the file every rig installs: it declares files and one
// script, so its code hash changes when the script does.
const appBridgeHTML = `<!DOCTYPE html><html><head><title>Journal</title>` +
	`<script type="text/x-clay-app">{"can":["files"]}</script>` +
	`<script>function mount() { return 1; }</script></head><body></body></html>`

// appBridgeFullHTML is appBridgeHTML plus full access, for a test that keeps a
// folder and commands in one app.
const appBridgeFullHTML = `<!DOCTYPE html><html><head><title>Journal</title>` +
	`<script type="text/x-clay-app">{"can":["files","full-access"]}</script>` +
	`<script>function mount() { return 1; }</script></head><body></body></html>`

func newBridgeRig(t *testing.T, html string) *bridgeRig {
	t.Helper()
	return newBridgeRigPrepared(t, html, nil)
}

func newElsewhereRig(t *testing.T, html string) *bridgeRig {
	t.Helper()
	return newBridgeRigPrepared(t, html, func(a *app, doc string) { downloadedHere(t, a, doc) })
}

// newBridgeRigPrepared is newBridgeRig with prepare run on the app and its
// document after the file is written and before the install reads it.
func newBridgeRigPrepared(t *testing.T, html string, prepare func(*app, string)) *bridgeRig {
	t.Helper()
	a, doc, _ := htmlFileAppsTestApp(t)
	if err := os.WriteFile(doc, []byte(html), 0o644); err != nil {
		t.Fatal(err)
	}
	if prepare != nil {
		prepare(a, doc)
	}
	go answerInstall(t, a, installAnswerInstall)
	if err := a.installHTMLFileApp(doc); err != nil {
		t.Fatal(err)
	}
	var rec htmlfileapps.Record
	for _, r := range a.htmlFileApps.store.List() {
		if canonicalPath(r.DocumentPath) == canonicalPath(doc) {
			rec = r
		}
	}
	if rec.ID == "" {
		t.Fatal("the install left no record")
	}
	r := &bridgeRig{t: t, a: a, doc: doc, rec: rec}
	r.sess = a.openAppSession(rec, 4242, r.send).(*appSession)
	t.Cleanup(r.sess.Close)
	return r
}

func (r *bridgeRig) send(f htmlfileapps.Frame) bool {
	r.mu.Lock()
	worker := r.workerIn
	r.frames = append(r.frames, f)
	r.mu.Unlock()
	if f.Type == "worker" && worker != nil && len(f.Data) > 0 {
		worker.Write(append(append([]byte(nil), f.Data...), '\n'))
	}
	return true
}

// newSession opens another window on the same app, and makes it the one the
// worker's results go to.
func (r *bridgeRig) newSession(pid int) *appSession {
	r.t.Helper()
	s := r.a.openAppSession(r.rec, pid, r.send).(*appSession)
	r.t.Cleanup(s.Close)
	r.sess = s
	return s
}

// sent is every frame so far.
func (r *bridgeRig) sent() []htmlfileapps.Frame {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]htmlfileapps.Frame(nil), r.frames...)
}

// drop forgets the frames so far, so a test can wait for what comes next.
func (r *bridgeRig) drop() {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.frames = nil
}

// rewrite writes new code to the app's HTML file and returns its v2 hash.
func (r *bridgeRig) rewrite(html string) string {
	r.t.Helper()
	if err := os.WriteFile(r.doc, []byte(html), 0o644); err != nil {
		r.t.Fatal(err)
	}
	return r.loadedCode()
}

// ownSave writes html to the app's HTML file and runs the host's own-save hook,
// returning its v2 hash.
func (r *bridgeRig) ownSave(html string) string {
	r.t.Helper()
	if err := os.WriteFile(r.doc, []byte(html), 0o644); err != nil {
		r.t.Fatal(err)
	}
	r.a.documentSaved(r.doc, []byte(html))
	return r.loadedCode()
}

// loadedCode is the version 2 code hash the file holds now.
func (r *bridgeRig) loadedCode() string {
	r.t.Helper()
	data, err := os.ReadFile(r.doc)
	if err != nil {
		r.t.Fatal(err)
	}
	set, err := codeset.Of(data)
	if err != nil || set.HashV2 == "" {
		r.t.Fatal("the file has no v2 code hash")
	}
	return set.HashV2
}

// load starts a load whose response carried the nonce for the file as it is now.
func (r *bridgeRig) load(nonce string) {
	r.sess.Frame(htmlfileapps.Frame{Type: "page", ID: "1", Served: nonce})
}

// freshLoad serves the file's current bytes and starts a load from their nonce.
func (r *bridgeRig) freshLoad() {
	r.t.Helper()
	data, err := os.ReadFile(r.doc)
	if err != nil {
		r.t.Fatal(err)
	}
	nonce, _ := r.a.appServed(r.doc, data, data, "http://127.0.0.1:1212/"+filepath.Base(r.doc))
	r.load(nonce)
}

// call sends one call frame.
func (r *bridgeRig) call(id, power, method string, args any) {
	var raw json.RawMessage
	if args != nil {
		data, err := json.Marshal(args)
		if err != nil {
			r.t.Fatal(err)
		}
		raw = data
	}
	r.sess.Frame(htmlfileapps.Frame{Type: "call", ID: id, Power: power, Method: method, Args: raw})
}

// callByClick sends one call frame the window marked as started by a click.
func (r *bridgeRig) callByClick(id, power, method string, args any) {
	data, err := json.Marshal(args)
	if err != nil {
		r.t.Fatal(err)
	}
	r.sess.Frame(htmlfileapps.Frame{Type: "call", ID: id, Power: power, Method: method, Args: data, User: true})
}

// reply waits for the reply to one call id.
func (r *bridgeRig) reply(id string) htmlfileapps.Frame {
	r.t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		for _, f := range r.sent() {
			if f.Type == "reply" && f.ID == id {
				return f
			}
		}
		time.Sleep(2 * time.Millisecond)
	}
	r.t.Fatalf("no reply to %s; frames %+v", id, r.sent())
	return htmlfileapps.Frame{}
}

// count counts the frames of one type, and one push name when name is set.
func (r *bridgeRig) count(typ, name string) int {
	n := 0
	for _, f := range r.sent() {
		if f.Type == typ && (name == "" || f.Name == name) {
			n++
		}
	}
	return n
}

// waitPush waits for one push of a name.
func (r *bridgeRig) waitPush(name string) {
	r.t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if r.count("push", name) > 0 {
			return
		}
		time.Sleep(2 * time.Millisecond)
	}
	r.t.Fatalf("no %q push; frames %+v", name, r.sent())
}

// answer chooses one answer for the first open question of a kind.
func (r *bridgeRig) answer(kind, choice string) confirm.Ask {
	r.t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		for _, p := range r.a.registry().Pending() {
			if p.Ask.Kind == kind {
				if err := r.a.registry().Answer(p.ID, p.Revision, choice, "", ""); err != nil {
					r.t.Fatalf("answer: %v", err)
				}
				return p.Ask
			}
		}
		time.Sleep(2 * time.Millisecond)
	}
	r.t.Fatalf("no %s question was asked", kind)
	return confirm.Ask{}
}

// rows is every grant row the app holds.
func (r *bridgeRig) rows() []htmlfileapps.Grant { return r.a.htmlFileApps.grants.Rows(r.rec.ID) }

// TestACallBeforeAnyLoadedCodeIsCodeChangedAndReloads: a page whose nonce the
// host never minted has no loaded code, so every gated call answers
// code_changed and asks for one reload, not one per call. Bug that fails it:
// page keeps the previous load's loaded code.
func TestACallBeforeAnyLoadedCodeIsCodeChangedAndReloads(t *testing.T) {
	r := newBridgeRig(t, appBridgeHTML)
	r.freshLoad()
	r.load("unknown-nonce")
	r.call("1.1", "files", "use", nil)
	if reply := r.reply("1.1"); reply.Code != "code_changed" {
		t.Fatalf("reply = %+v, want code_changed", reply)
	}
	r.waitPush("reload")
	r.call("1.2", "files", "use", nil)
	r.reply("1.2")
	if n := r.count("push", "reload"); n != 1 {
		t.Fatalf("sent %d reload pushes within ten seconds, want 1", n)
	}
}

// TestAnOldLoadsCallsStopAtTheNextPage: a new load stops the running calls and
// ignores frames that carry the old load's number. Bug that fails it: page not
// cancelling the old load's calls.
func TestAnOldLoadsCallsStopAtTheNextPage(t *testing.T) {
	t.Setenv("MOCK_MODEL", "1")
	r := newBridgeRig(t, appBridgeHTML)
	r.freshLoad()
	r.call("1.1", "ai", "ask", map[string]string{"prompt": "hello [mock:hang]"})
	deadline := time.Now().Add(5 * time.Second)
	for len(r.sess.snapshotCalls()) == 0 && time.Now().Before(deadline) {
		time.Sleep(2 * time.Millisecond)
	}
	r.sess.Frame(htmlfileapps.Frame{Type: "page", ID: "2"})
	if reply := r.reply("1.1"); reply.Code != "stopped" {
		t.Fatalf("the old load's call answered %+v, want stopped", reply)
	}
	r.call("1.2", "files", "use", nil)
	time.Sleep(50 * time.Millisecond)
	for _, f := range r.sent() {
		if f.Type == "reply" && f.ID == "1.2" {
			t.Fatalf("a call using the old load's number was answered: %+v", f)
		}
	}
}

// TestUseNeverAsks: clay.use never raises a question, even in a drifted window
// that holds a kept row, and answers never when the person said Never. Bug
// that fails it: use going through check, which asks the code-change question.
func TestUseNeverAsks(t *testing.T) {
	r := newElsewhereRig(t, appBridgeHTML)
	r.freshLoad()
	r.call("1.1", "files", "use", nil)
	if reply := r.reply("1.1"); !reply.OK {
		t.Fatalf("use = %+v, want an empty yes", reply)
	}
	if n := len(r.a.registry().Pending()); n != 0 {
		t.Fatalf("%d questions for a use", n)
	}
	root := htmlfileapps.Root{ID: newHandleID(), Kind: "directory", Path: t.TempDir(), Writable: true}
	if err := r.a.htmlFileApps.grants.Put(htmlfileapps.Grant{AppID: r.rec.ID, Power: "files", Scope: root.ID, Answer: htmlfileapps.AnswerAllow,
		Code: r.loadedCode(), Root: &root, At: time.Now()}); err != nil {
		t.Fatal(err)
	}
	r.ownSave(appBridgeHTML2)
	r.call("1.2", "files", "use", nil)
	if reply := r.reply("1.2"); !reply.OK {
		t.Fatalf("use in a drifted window = %+v, want an empty yes", reply)
	}
	if n := len(r.a.registry().Pending()); n != 0 {
		t.Fatalf("%d questions for a use in a drifted window", n)
	}
	if err := r.a.htmlFileApps.grants.Put(htmlfileapps.Grant{AppID: r.rec.ID, Power: "files", Answer: htmlfileapps.AnswerNever, At: time.Now()}); err != nil {
		t.Fatal(err)
	}
	r.drop()
	r.call("1.3", "files", "use", nil)
	if reply := r.reply("1.3"); reply.Code != "never" {
		t.Fatalf("use under Never = %+v, want never", reply)
	}
}

// snapshotCalls is how many calls the session has running.
func (s *appSession) snapshotCalls() []*appCall {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]*appCall, 0, len(s.calls))
	for _, c := range s.calls {
		out = append(out, c)
	}
	return out
}

// appBridgeHTML3 is the same app with a third version of its code.
const appBridgeHTML3 = `<!DOCTYPE html><html><head><title>Journal</title>` +
	`<script type="text/x-clay-app">{"can":["files"]}</script>` +
	`<script>function mount() { return 3; }</script></head><body></body></html>`

// appBridgeHTML2 is the same app with different code, so its hash changes.
const appBridgeHTML2 = `<!DOCTYPE html><html><head><title>Journal</title>` +
	`<script type="text/x-clay-app">{"can":["files"]}</script>` +
	`<script>function mount() { return 2; }</script></head><body></body></html>`

// keepRoot gives the app a files row for one folder, for code, and keeps the
// code's snapshot the way the keep question does, so a later change has a diff.
func (r *bridgeRig) keepRoot(root htmlfileapps.Root, code string) {
	r.t.Helper()
	root.Writable = true
	row := htmlfileapps.Grant{AppID: r.rec.ID, Power: "files", Scope: root.ID, Answer: htmlfileapps.AnswerAllow, Code: code, Root: &root, At: time.Now()}
	if err := r.a.htmlFileApps.grants.Put(row); err != nil {
		r.t.Fatal(err)
	}
	data, err := os.ReadFile(r.doc)
	if err != nil {
		r.t.Fatal(err)
	}
	snap, err := htmlfileapps.TakeSnapshot(data, code, []string{"files"})
	if err != nil {
		r.t.Fatal(err)
	}
	r.a.saveSnapshot(r.rec.ID, snap)
}

// startWorker wires a real app worker into the window, so file operations run
// the code the launcher starts.
func (r *bridgeRig) startWorker() {
	r.t.Helper()
	inR, inW := io.Pipe()
	outR, outW := io.Pipe()
	go appworker.Run(inR, outW)
	r.workerIn = inW
	go func() {
		reader := bufio.NewReader(outR)
		for {
			line, err := reader.ReadString('\n')
			if err != nil {
				return
			}
			r.sess.Frame(htmlfileapps.Frame{Type: "worker", Data: json.RawMessage(line)})
		}
	}()
}

// TestCodeChangeQuestionOnAFreshLoadCopiesTheRows: an own save of new code on
// an app from elsewhere asks once in one click with no "Never", shows the
// changed line and the outside addresses the new code adds, and Allow accepts
// the new code onto the record with its reach. Bugs that fail it: AcceptCode
// not called, "never" still offered on RequestAppCodeChange, the added address
// not shown, or the reach not moving with the accepted code.
func TestCodeChangeQuestionOnAFreshLoadCopiesTheRows(t *testing.T) {
	r := newElsewhereRig(t, appBridgeHTML)
	r.startWorker()
	root := htmlfileapps.Root{ID: newHandleID(), Kind: "directory", Path: t.TempDir()}
	if err := os.WriteFile(filepath.Join(root.Path, "note.txt"), []byte("kept"), 0o644); err != nil {
		t.Fatal(err)
	}
	r.keepRoot(root, r.loadedCode())
	code := r.ownSave(strings.Replace(appBridgeHTML2, "return 2;", "fetch('https://new.example.com/x'); return 2;", 1))
	r.freshLoad()
	r.call("1.1", "files", "readText", map[string]any{"handle": root.ID, "path": "note.txt"})
	ask := r.answer(appcore.RequestAppCodeChange, "allow")
	if !slices.Equal(ask.Addresses, []string{"https://new.example.com"}) {
		t.Fatalf("the code-change question shows addresses %q, want the one the new code adds", ask.Addresses)
	}
	if !slices.Equal(ask.Answers, []string{"deny", "allow"}) || ask.Typed {
		t.Fatalf("the code-change question = %+v, want one-click deny/allow with no never", ask)
	}
	if ask.CodeChange == nil {
		t.Fatal("the code-change question carried no change")
	}
	if len(ask.CodeChange.Held) != 1 || ask.CodeChange.Held[0] != "files" {
		t.Fatalf("the question covers %v, want files", ask.CodeChange.Held)
	}
	found := false
	for _, line := range ask.CodeChange.Diff {
		if strings.Contains(line, "return 2") {
			found = true
		}
	}
	if !found {
		t.Fatalf("the diff does not show the changed script: %v", ask.CodeChange.Diff)
	}
	if reply := r.reply("1.1"); !reply.OK {
		t.Fatalf("the call after Allow = %+v, want it to go on", reply)
	}
	if n := r.count("push", "reload"); n != 0 {
		t.Fatalf("%d reload pushes for a fresh load, want none", n)
	}
	recNow, _ := r.a.htmlFileApps.store.Get(r.rec.ID)
	if !slices.Contains(recNow.Code.Accepted, code) || recNow.Code.Pending != "" || !slices.Equal(recNow.Code.Reach, []string{"https://new.example.com"}) {
		t.Fatalf("record code state after Allow = %+v, want %s accepted with its reach and Pending empty", recNow.Code, code)
	}
}

// TestADriftedWindowWithARowIsAskedThenReloaded: a window that keeps running
// older code asks the code-change question, and Allow then reloads the window
// onto the accepted version. Bug that fails it: g.Stale ignored.
func TestADriftedWindowWithARowIsAskedThenReloaded(t *testing.T) {
	r := newElsewhereRig(t, appBridgeHTML)
	r.startWorker()
	root := htmlfileapps.Root{ID: newHandleID(), Kind: "directory", Path: t.TempDir()}
	if err := os.WriteFile(filepath.Join(root.Path, "note.txt"), []byte("kept"), 0o644); err != nil {
		t.Fatal(err)
	}
	r.keepRoot(root, r.loadedCode())
	r.freshLoad()
	code := r.ownSave(appBridgeHTML2)
	r.call("1.1", "files", "readText", map[string]any{"handle": root.ID, "path": "note.txt"})
	r.answer(appcore.RequestAppCodeChange, "allow")
	if reply := r.reply("1.1"); reply.Code != "code_changed" {
		t.Fatalf("the drifted call = %+v, want code_changed", reply)
	}
	r.waitPush("reload")
	recNow, _ := r.a.htmlFileApps.store.Get(r.rec.ID)
	if !slices.Contains(recNow.Code.Accepted, code) || recNow.Code.Pending != "" {
		t.Fatalf("record code state after Allow = %+v, want %s accepted", recNow.Code, code)
	}
}

// TestAnUnheardWriteIsAskedAboutOnAnAppFromElsewhere: code Hyperclay Desktop never
// heard written (a write while it was not running) is asked about before a
// kept folder works on an app from elsewhere, and Allow accepts exactly the
// code the window loaded. A window still running accepted code reloads first,
// so the question is asked about the code on disk. Bugs that fail it: Decide
// judging only Pending, so code the person never accepted runs with the app's
// powers, or Judge letting a window go on over unheard code on disk.
func TestAnUnheardWriteIsAskedAboutOnAnAppFromElsewhere(t *testing.T) {
	r := newElsewhereRig(t, appBridgeHTML)
	r.startWorker()
	root := htmlfileapps.Root{ID: newHandleID(), Kind: "directory", Path: t.TempDir()}
	if err := os.WriteFile(filepath.Join(root.Path, "note.txt"), []byte("kept"), 0o644); err != nil {
		t.Fatal(err)
	}
	r.keepRoot(root, r.loadedCode())
	r.freshLoad()
	code := r.rewrite(appBridgeHTML2)
	r.call("1.0", "files", "readText", map[string]any{"handle": root.ID, "path": "note.txt"})
	if reply := r.reply("1.0"); reply.Code != "code_changed" {
		t.Fatalf("a window over unheard code on disk = %+v, want code_changed", reply)
	}
	r.waitPush("reload")
	r.freshLoad()
	r.call("1.1", "files", "readText", map[string]any{"handle": root.ID, "path": "note.txt"})
	r.answer(appcore.RequestAppCodeChange, "allow")
	if reply := r.reply("1.1"); !reply.OK {
		t.Fatalf("the call after Allow = %+v, want it to go on", reply)
	}
	if recNow, _ := r.a.htmlFileApps.store.Get(r.rec.ID); !slices.Contains(recNow.Code.Accepted, code) || recNow.Code.Pending != "" {
		t.Fatalf("record code state after Allow = %+v, want %s accepted", recNow.Code, code)
	}
}

// TestNotNowIsQuietForAMinute: one Not Now settles the call and keeps the same
// question quiet for a minute. Bug that fails it: quietFor keyed on the wrong
// scope.
func TestNotNowIsQuietForAMinute(t *testing.T) {
	r := newElsewhereRig(t, appBridgeHTML)
	r.startWorker()
	root := htmlfileapps.Root{ID: newHandleID(), Kind: "directory", Path: t.TempDir()}
	r.keepRoot(root, r.loadedCode())
	r.freshLoad()
	r.ownSave(appBridgeHTML2)
	r.call("1.1", "files", "readText", map[string]any{"handle": root.ID, "path": "x.txt"})
	r.answer(appcore.RequestAppCodeChange, "deny")
	if reply := r.reply("1.1"); reply.Code != "dismissed" {
		t.Fatalf("Not Now answered = %+v, want dismissed", reply)
	}
	r.drop()
	r.call("1.2", "files", "readText", map[string]any{"handle": root.ID, "path": "x.txt"})
	if reply := r.reply("1.2"); reply.Code != "dismissed" {
		t.Fatalf("the second call = %+v, want dismissed without a question", reply)
	}
	if n := len(r.a.registry().Pending()); n != 0 {
		t.Fatalf("%d questions within the quiet minute, want none", n)
	}
}

// TestAClickAsksAgainInsideTheQuietMinute: after Not Now, a call the person
// started asks again at once, while a call the page makes by itself stays
// quiet. Bug that fails it: the quiet minute ignoring Frame.User, which
// refused a second click for about 90 seconds.
func TestAClickAsksAgainInsideTheQuietMinute(t *testing.T) {
	r := newElsewhereRig(t, appBridgeHTML)
	r.startWorker()
	root := htmlfileapps.Root{ID: newHandleID(), Kind: "directory", Path: t.TempDir()}
	r.keepRoot(root, r.loadedCode())
	r.freshLoad()
	r.ownSave(appBridgeHTML2)
	r.call("1.1", "files", "readText", map[string]any{"handle": root.ID, "path": "x.txt"})
	r.answer(appcore.RequestAppCodeChange, "deny")
	if reply := r.reply("1.1"); reply.Code != "dismissed" {
		t.Fatalf("Not Now answered = %+v, want dismissed", reply)
	}
	r.drop()
	r.callByClick("1.2", "files", "readText", map[string]any{"handle": root.ID, "path": "x.txt"})
	r.answer(appcore.RequestAppCodeChange, "deny")
	if reply := r.reply("1.2"); reply.Code != "dismissed" {
		t.Fatalf("the clicked call = %+v, want asked and then dismissed", reply)
	}
	r.drop()
	r.call("1.3", "files", "readText", map[string]any{"handle": root.ID, "path": "x.txt"})
	if reply := r.reply("1.3"); reply.Code != "dismissed" {
		t.Fatalf("the page's own call = %+v, want dismissed without a question", reply)
	}
	if n := len(r.a.registry().Pending()); n != 0 {
		t.Fatalf("%d questions for the page's own call, want none", n)
	}
}

// TestAnAnswerForCodeThatChangedMeanwhileIsAskedAgain: an approval names the
// code it covers, so a file that changed while the question was open is asked
// about again. Bug that fails it: the re-check after ask is dropped.
func TestAnAnswerForCodeThatChangedMeanwhileIsAskedAgain(t *testing.T) {
	r := newElsewhereRig(t, appBridgeHTML)
	r.startWorker()
	root := htmlfileapps.Root{ID: newHandleID(), Kind: "directory", Path: t.TempDir()}
	r.keepRoot(root, r.loadedCode())
	r.freshLoad()
	second := r.ownSave(appBridgeHTML2)
	asked := make(chan confirm.Ask, 2)
	go func() {
		first := r.waitPending(appcore.RequestAppCodeChange, 1)[0]
		asked <- first.Ask
		r.ownSave(appBridgeHTML3)
		r.a.registry().Answer(first.ID, first.Revision, "allow", "", "")
		next := r.waitForNewPending(appcore.RequestAppCodeChange, first.ID)
		asked <- next.Ask
		r.a.registry().Answer(next.ID, next.Revision, "deny", "", "")
	}()
	r.call("1.1", "files", "readText", map[string]any{"handle": root.ID, "path": "x.txt"})
	r.reply("1.1")
	if n := len(asked); n != 2 {
		t.Fatalf("%d questions, want a second one after the file changed", n)
	}
	recNow, _ := r.a.htmlFileApps.store.Get(r.rec.ID)
	if slices.Contains(recNow.Code.Accepted, second) {
		t.Fatalf("Accepted holds %s, code that no person approved", second)
	}
}

// waitForNewPending waits for a question of one kind other than one already seen.
func (r *bridgeRig) waitForNewPending(kind, seen string) confirm.Pending {
	r.t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		for _, p := range r.a.registry().Pending() {
			if p.Ask.Kind == kind && p.ID != seen {
				return p
			}
		}
		time.Sleep(2 * time.Millisecond)
	}
	r.t.Fatalf("no second %s question after the file changed", kind)
	return confirm.Pending{}
}

// waitPending waits for n questions of one kind, in order, answering nothing.
func (r *bridgeRig) waitPending(kind string, n int) []confirm.Pending {
	r.t.Helper()
	var seen []confirm.Pending
	ids := map[string]bool{}
	deadline := time.Now().Add(10 * time.Second)
	for len(seen) < n && time.Now().Before(deadline) {
		for _, p := range r.a.registry().Pending() {
			if p.Ask.Kind == kind && !ids[p.ID] {
				ids[p.ID] = true
				seen = append(seen, p)
			}
		}
		time.Sleep(2 * time.Millisecond)
	}
	if len(seen) < n {
		r.t.Fatalf("%d questions of kind %s, want %d", len(seen), kind, n)
	}
	return seen
}

// TestOneQuestionPerAppAtATime: two calls that both need an answer get one
// question at a time. Bug that fails it: no semaphore.
func TestOneQuestionPerAppAtATime(t *testing.T) {
	r := newElsewhereRig(t, appBridgeHTML)
	r.startWorker()
	first := htmlfileapps.Root{ID: newHandleID(), Kind: "directory", Path: t.TempDir()}
	second := htmlfileapps.Root{ID: newHandleID(), Kind: "directory", Path: t.TempDir()}
	r.keepRoot(first, r.loadedCode())
	r.keepRoot(second, r.loadedCode())
	r.freshLoad()
	r.ownSave(appBridgeHTML2)
	r.call("1.1", "files", "readText", map[string]any{"handle": first.ID, "path": "x.txt"})
	r.call("1.2", "files", "readText", map[string]any{"handle": second.ID, "path": "x.txt"})
	deadline := time.Now().Add(5 * time.Second)
	for len(r.a.registry().Pending()) == 0 && time.Now().Before(deadline) {
		time.Sleep(2 * time.Millisecond)
	}
	time.Sleep(100 * time.Millisecond)
	if n := len(r.a.registry().Pending()); n != 1 {
		t.Fatalf("%d questions open at once, want 1", n)
	}
	r.answer(appcore.RequestAppCodeChange, "deny")
}

// TestAppBridge guards the rewired v2 bridge rules:
//  1. Your app after an outside edit with new code runs kept folders and full
//     access with no question and no reload, and records the new code as
//     accepted and the app as edited.
//  2. An app from elsewhere after an own save of new code keeps notifications
//     working with no question or reload, while full access asks once in one
//     click with no "Never".
//
// Bugs that fail it: Judge returning StepReload for OwnerYours, check not
// recording disk edits on OwnerYours, Decide gating notifications on Pending,
// or codeChange offering "never" or asking a typed phrase.
func TestAppBridge(t *testing.T) {
	t.Run("your app after outside edit has no question and no reload", func(t *testing.T) {
		r := newBridgeRig(t, appBridgeFullHTML)
		r.startWorker()
		r.freshLoad()
		folder := t.TempDir()
		notePath := filepath.Join(folder, "note.txt")
		if err := os.WriteFile(notePath, []byte("v1"), 0o644); err != nil {
			t.Fatal(err)
		}
		r.call("1.1", "files", "chooseFolder", map[string]any{"keep": true})
		r.answerPick("1.1", folder)
		h := r.handleOf("1.1")
		r.call("1.2", "full-access", "stat", map[string]any{"path": notePath})
		r.answer(appcore.RequestAppFullAccess, "allow")
		if reply := r.reply("1.2"); !reply.OK {
			t.Fatalf("initial full-access stat = %+v", reply)
		}

		// Outside edit while the window stays on load 1: no question, no reload.
		r.drop()
		editedHTML := strings.Replace(appBridgeFullHTML, "return 1;", "return 99;", 1)
		newHash := r.rewrite(editedHTML)
		r.call("1.3", "full-access", "stat", map[string]any{"path": notePath})
		r.noQuestion(appcore.RequestAppCodeChange, 150*time.Millisecond)
		r.noQuestion(appcore.RequestAppFullAccess, 50*time.Millisecond)
		if reply := r.reply("1.3"); !reply.OK {
			t.Fatalf("full-access after outside edit = %+v, want OK with no reload", reply)
		}
		r.call("1.4", "files", "readText", map[string]any{"handle": h.ID, "path": "note.txt"})
		if reply := r.reply("1.4"); !reply.OK {
			t.Fatalf("kept folder read after outside edit = %+v, want OK", reply)
		}
		if n := r.count("push", "reload"); n != 0 {
			t.Fatalf("sent %d reload pushes on your app after outside edit, want 0", n)
		}
		recNow, _ := r.a.htmlFileApps.store.Get(r.rec.ID)
		if !slices.Contains(recNow.Code.Accepted, newHash) || !recNow.Code.Edited {
			t.Fatalf("record code state = %+v, want %s in Accepted and Edited true", recNow.Code, newHash)
		}
	})

	t.Run("elsewhere own save asks once on full access while notifications still work", func(t *testing.T) {
		const elsewhereHTML = `<!DOCTYPE html><html><head><title>Elsewhere</title>` +
			`<script type="text/x-clay-app">{"can":["notifications","full-access"]}</script>` +
			`<script>function boot() { return 1; }</script></head><body></body></html>`
		r := newElsewhereRig(t, elsewhereHTML)
		r.startWorker()
		r.freshLoad()
		target := filepath.Join(t.TempDir(), "check.txt")
		if err := os.WriteFile(target, []byte("ok"), 0o644); err != nil {
			t.Fatal(err)
		}
		r.call("1.1", "full-access", "stat", map[string]any{"path": target})
		r.typedAnswer(appcore.RequestAppFullAccess, "allow", confirm.TypedPhrase)
		if reply := r.reply("1.1"); !reply.OK {
			t.Fatalf("initial typed full-access = %+v", reply)
		}

		// Own save of new code sets Pending; reload brings the window onto it.
		r.ownSave(strings.Replace(elsewhereHTML, "return 1;", "return 2;", 1))
		r.freshLoad()
		r.drop()

		// Notifications keep working with Pending set: no question, no reload.
		r.call("1.2", "notifications", "show", map[string]string{"title": "Saved"})
		r.noQuestion(appcore.RequestAppCodeChange, 150*time.Millisecond)
		if reply := r.reply("1.2"); !reply.OK || !reply.Native {
			t.Fatalf("notifications with Pending code = %+v, want native yes", reply)
		}

		// Full access asks once in one click with no "Never".
		r.call("1.3", "full-access", "stat", map[string]any{"path": target})
		ask := r.answer(appcore.RequestAppCodeChange, "allow")
		if ask.Typed || !slices.Equal(ask.Answers, []string{"deny", "allow"}) {
			t.Fatalf("code-change question = %+v, want untyped [deny allow]", ask)
		}
		if reply := r.reply("1.3"); !reply.OK {
			t.Fatalf("full-access after code-change allow = %+v", reply)
		}

		// Subsequent full-access call asks nothing.
		r.call("1.4", "full-access", "stat", map[string]any{"path": target})
		r.noQuestion(appcore.RequestAppCodeChange, 100*time.Millisecond)
		if reply := r.reply("1.4"); !reply.OK {
			t.Fatalf("second full-access call = %+v", reply)
		}
	})
}

func waitQuestionFrame(t *testing.T, r *bridgeRig) htmlfileapps.Question {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		frames := r.sent()
		for i := len(frames) - 1; i >= 0; i-- {
			if frames[i].Type == "question" {
				var q htmlfileapps.Question
				if err := json.Unmarshal(frames[i].Data, &q); err != nil {
					t.Fatalf("unmarshal question frame: %v", err)
				}
				return q
			}
		}
		time.Sleep(2 * time.Millisecond)
	}
	t.Fatalf("no question frame sent; frames = %+v", r.sent())
	return htmlfileapps.Question{}
}

func waitFrameType(t *testing.T, r *bridgeRig, typ, id string) htmlfileapps.Frame {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		for _, f := range r.sent() {
			if f.Type == typ && (id == "" || f.ID == id) {
				return f
			}
		}
		time.Sleep(2 * time.Millisecond)
	}
	t.Fatalf("no %s frame (id=%q); frames = %+v", typ, id, r.sent())
	return htmlfileapps.Frame{}
}

// TestAppWindowQuestions guards W5's host-to-window question and answer routing:
// a connected window that advertises native questions receives "question"
// frames (suppressing raiseDashboard's browser-tab open), settles typed and
// untyped requests through "answer" frames, re-pushes when a stale revision or
// bad phrase is rejected, focuses the window on Show, receives "question-close"
// when answered in the dashboard, cannot spoof answers for another app or
// non-app request, and falls back to raiseDashboard (/needs-you) when the
// window is closed or reports questions:false.
// Bugs that fail it: leaving core.go wired to a.changed instead of
// a.requestsChanged, opening the browser dashboard while the app window draws
// questions, skipping the Program==s.id ownership check in answerQuestion,
// omitting question-close on external dashboard answers, or dropping the
// fallback to raiseDashboard when questions:false or no window is open.
func TestAppWindowQuestions(t *testing.T) {
	const elsewhereHTML = `<!DOCTYPE html><html><head><title>Elsewhere</title>` +
		`<script type="text/x-clay-app">{"can":["clipboard","full-access"]}</script>` +
		`<script>function boot() { return 1; }</script></head><body></body></html>`

	r := newElsewhereRig(t, elsewhereHTML)
	board, err := dashboard.New(dashboard.Options{Host: "htmlclay.localhost:1212", ProductName: "Hyperclay Desktop", API: http.NotFoundHandler()})
	if err != nil {
		t.Fatal(err)
	}
	r.a.dashboard = board
	r.a.rt.port = 1212
	r.a.shell = false
	r.a.nativeGrants = true

	var openMu sync.Mutex
	var browserOpens []string
	r.a.rt.launchBrowser = func(u string) error {
		openMu.Lock()
		browserOpens = append(browserOpens, u)
		openMu.Unlock()
		return nil
	}
	opens := func() []string {
		openMu.Lock()
		defer openMu.Unlock()
		return append([]string(nil), browserOpens...)
	}

	r.startWorker()
	r.freshLoad()
	r.sess.Frame(htmlfileapps.Frame{Type: "questions", OK: true})
	r.drop()

	target := filepath.Join(t.TempDir(), "probe.txt")
	if err := os.WriteFile(target, []byte("ok"), 0o644); err != nil {
		t.Fatal(err)
	}

	// 1. Typed full-access goes to the window, opens no browser tab, re-pushes on
	// bad phrase, and grants when answered with I UNDERSTAND.
	r.call("1.1", "full-access", "stat", map[string]any{"path": target})
	q := waitQuestionFrame(t, r)
	if q.Kind != appcore.RequestAppFullAccess || !q.Typed || q.CodeChange == nil || len(q.CodeChange.Diff) == 0 {
		t.Fatalf("full-access question = %+v, want typed appFullAccess with code diff", q)
	}
	time.Sleep(30 * time.Millisecond)
	if got := opens(); len(got) != 0 {
		t.Fatalf("browser opened %v while app window draws questions", got)
	}

	r.drop()
	badAns, _ := json.Marshal(htmlfileapps.QuestionAnswer{Revision: q.Revision, Answer: "allow", Text: "wrong"})
	r.sess.Frame(htmlfileapps.Frame{Type: "answer", ID: q.ID, Data: badAns})
	repushed := waitQuestionFrame(t, r)
	if repushed.ID != q.ID {
		t.Fatalf("re-pushed question = %+v, want %s", repushed, q.ID)
	}

	goodAns, _ := json.Marshal(htmlfileapps.QuestionAnswer{Revision: q.Revision, Answer: "allow", Text: "I UNDERSTAND"})
	r.sess.Frame(htmlfileapps.Frame{Type: "answer", ID: q.ID, Data: goodAns})
	if reply := r.reply("1.1"); !reply.OK {
		t.Fatalf("full-access reply after window answer = %+v, want OK", reply)
	}

	// 2. Show focuses the window without opening a browser tab, and answering in
	// the dashboard sends question-close to the window.
	r.drop()
	r.call("1.2", "clipboard", "readText", nil)
	clipQ := waitQuestionFrame(t, r)
	if clipQ.Kind != appcore.RequestAppPower || clipQ.Power != htmlfileapps.KeyClipboardRead {
		t.Fatalf("clipboard question = %+v, want appPower clipboard-read", clipQ)
	}
	r.drop()
	if err := r.a.registry().Show(clipQ.ID); err != nil {
		t.Fatalf("Show(%s): %v", clipQ.ID, err)
	}
	waitFrameType(t, r, "push", "")
	if r.count("push", "focus") == 0 {
		t.Fatalf("Show did not focus the app window; frames = %+v", r.sent())
	}
	if got := opens(); len(got) != 0 {
		t.Fatalf("Show opened browser %v while app window draws questions", got)
	}

	r.drop()
	if err := r.a.registry().Answer(clipQ.ID, clipQ.Revision, "deny", "", ""); err != nil {
		t.Fatalf("dashboard Answer: %v", err)
	}
	waitFrameType(t, r, "question-close", clipQ.ID)
	if reply := r.reply("1.2"); reply.OK {
		t.Fatalf("clipboard reply after dashboard deny = %+v, want refused", reply)
	}

	// 3. Security: App A's window cannot answer another app's request or an install request.
	otherAppID := htmlfileapps.NewID()
	otherDone := make(chan confirm.Reply, 1)
	go func() {
		rep, _ := r.a.registry().Ask(context.Background(), confirm.Ask{
			Kind:    appcore.RequestAppPower,
			Program: otherAppID,
			Power:   "ai",
			Answers: []string{"deny", "allow"},
		})
		otherDone <- rep
	}()
	var otherPending confirm.Pending
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		for _, p := range r.a.registry().Pending() {
			if p.Ask.Program == otherAppID {
				otherPending = p
				break
			}
		}
		if otherPending.ID != "" {
			break
		}
		time.Sleep(2 * time.Millisecond)
	}
	if otherPending.ID == "" {
		t.Fatal("other app's question never reached Pending")
	}
	spoofAns, _ := json.Marshal(htmlfileapps.QuestionAnswer{Revision: otherPending.Revision, Answer: "allow"})
	r.sess.Frame(htmlfileapps.Frame{Type: "answer", ID: otherPending.ID, Data: spoofAns})
	select {
	case rep := <-otherDone:
		t.Fatalf("App A spoofed an answer for App B: %+v", rep)
	case <-time.After(30 * time.Millisecond):
	}
	r.a.registry().Close(otherPending.ID)
	<-otherDone

	// Nor a question of its own app that is not an app-window question, such
	// as an install question (bug: answerQuestion checking only Program).
	installDone := make(chan confirm.Reply, 1)
	go func() {
		rep, _ := r.a.registry().Ask(context.Background(), confirm.Ask{
			Kind:    appcore.RequestInstallApp,
			Program: r.sess.id,
			Answers: []string{"deny", "install"},
		})
		installDone <- rep
	}()
	var installPending confirm.Pending
	deadline = time.Now().Add(2 * time.Second)
	for installPending.ID == "" && time.Now().Before(deadline) {
		for _, p := range r.a.registry().Pending() {
			if p.Ask.Kind == appcore.RequestInstallApp {
				installPending = p
			}
		}
		time.Sleep(2 * time.Millisecond)
	}
	if installPending.ID == "" {
		t.Fatal("install question never reached Pending")
	}
	installAns, _ := json.Marshal(htmlfileapps.QuestionAnswer{Revision: installPending.Revision, Answer: "install"})
	r.sess.Frame(htmlfileapps.Frame{Type: "answer", ID: installPending.ID, Data: installAns})
	select {
	case rep := <-installDone:
		t.Fatalf("app window answered an install question: %+v", rep)
	case <-time.After(30 * time.Millisecond):
	}
	r.a.registry().Close(installPending.ID)
	<-installDone

	// 4. Fallback: reporting questions:false while a question is pending, or asking
	// when no window draws questions, opens /needs-you via launchBrowser.
	r.a.htmlFileApps.quietMu.Lock()
	clear(r.a.htmlFileApps.quiet)
	r.a.htmlFileApps.quietMu.Unlock()
	r.a.htmlFileApps.raiseMu.Lock()
	r.a.htmlFileApps.raisedAt = time.Time{}
	r.a.htmlFileApps.raiseMu.Unlock()

	r.drop()
	r.call("1.3", "clipboard", "readText", nil)
	fbQ := waitQuestionFrame(t, r)
	if len(opens()) != 0 {
		t.Fatalf("browser opened before fallback: %v", opens())
	}
	r.sess.Frame(htmlfileapps.Frame{Type: "questions", OK: false})
	deadline = time.Now().Add(2 * time.Second)
	for len(opens()) == 0 && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}
	if got := opens(); len(got) == 0 || !strings.Contains(got[0], "/enter?ticket=") {
		t.Fatalf("fallback after questions:false opened %v, want dashboard /enter?ticket=", got)
	}
	_ = r.a.registry().Answer(fbQ.ID, fbQ.Revision, "deny", "", "")
	r.reply("1.3")

	// 5. Closing the window while its question is open withdraws the question and
	// opens no browser tab (bug: Close falling back to the dashboard before the
	// cancelled asks withdraw, which opened an empty Needs you page).
	r.a.htmlFileApps.quietMu.Lock()
	clear(r.a.htmlFileApps.quiet)
	r.a.htmlFileApps.quietMu.Unlock()
	r.sess.Frame(htmlfileapps.Frame{Type: "questions", OK: true})
	r.drop()
	r.call("1.4", "clipboard", "readText", nil)
	closeQ := waitQuestionFrame(t, r)
	r.a.htmlFileApps.raiseMu.Lock()
	r.a.htmlFileApps.raisedAt = time.Time{}
	r.a.htmlFileApps.raiseMu.Unlock()
	before := len(opens())
	r.sess.Close()
	deadline = time.Now().Add(2 * time.Second)
	withdrawn := false
	for !withdrawn && time.Now().Before(deadline) {
		withdrawn = true
		for _, p := range r.a.registry().Pending() {
			if p.ID == closeQ.ID {
				withdrawn = false
			}
		}
		time.Sleep(5 * time.Millisecond)
	}
	if !withdrawn {
		t.Fatalf("question %s still pending after its window closed", closeQ.ID)
	}
	time.Sleep(50 * time.Millisecond)
	if got := opens(); len(got) != before {
		t.Fatalf("closing the window opened the browser: %v", got[before:])
	}
}
