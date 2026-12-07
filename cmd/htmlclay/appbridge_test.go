//go:build darwin

package main

import (
	"bufio"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/panphora/htmlclay/internal/appcore"
	"github.com/panphora/htmlclay/internal/appworker"
	"github.com/panphora/htmlclay/internal/confirm"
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
	t.Cleanup(func() { a.htmlFileApps.listener.Close() })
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

// rewrite writes new code to the app's HTML file and returns the hash it has now.
func (r *bridgeRig) rewrite(html string) string {
	r.t.Helper()
	if err := os.WriteFile(r.doc, []byte(html), 0o644); err != nil {
		r.t.Fatal(err)
	}
	verdict, _ := r.a.readTier(r.doc)
	if verdict.Code == "" {
		r.t.Fatal("the rewritten file has no code hash")
	}
	return verdict.Code
}

// loadedCode is the code the file holds now.
func (r *bridgeRig) loadedCode() string {
	r.t.Helper()
	verdict, _ := r.a.readTier(r.doc)
	return verdict.Code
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
	r := newBridgeRig(t, appBridgeHTML)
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
	r.rewrite(appBridgeHTML + "\n")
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

// TestCodeChangeQuestionOnAFreshLoadCopiesTheRows: editing an app's script asks
// again, names the code it covers, shows the changed line, and Allow copies the
// kept folder to the new code. Bug that fails it: Approve's versions swapped.
func TestCodeChangeQuestionOnAFreshLoadCopiesTheRows(t *testing.T) {
	r := newBridgeRig(t, appBridgeHTML)
	r.startWorker()
	root := htmlfileapps.Root{ID: newHandleID(), Kind: "directory", Path: t.TempDir()}
	if err := os.WriteFile(filepath.Join(root.Path, "note.txt"), []byte("kept"), 0o644); err != nil {
		t.Fatal(err)
	}
	r.keepRoot(root, r.loadedCode())
	r.rewrite(appBridgeHTML2)
	r.freshLoad()
	r.call("1.1", "files", "readText", map[string]any{"handle": root.ID, "path": "note.txt"})
	ask := r.answer(appcore.RequestAppCodeChange, "allow")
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
	code := r.loadedCode()
	found = false
	for _, row := range r.rows() {
		if row.Code == code && row.Scope == root.ID && row.Answer == htmlfileapps.AnswerAllow {
			found = true
		}
	}
	if !found {
		t.Fatalf("rows after Allow = %+v, want the kept folder for %s", r.rows(), code)
	}
}

// TestADriftedWindowWithARowIsAskedThenReloaded: a window that keeps running
// older code asks the code-change question, and Allow then reloads the window
// so the page never keeps running code the person approved by name. Bug that
// fails it: g.Stale ignored.
func TestADriftedWindowWithARowIsAskedThenReloaded(t *testing.T) {
	r := newBridgeRig(t, appBridgeHTML)
	r.startWorker()
	root := htmlfileapps.Root{ID: newHandleID(), Kind: "directory", Path: t.TempDir()}
	if err := os.WriteFile(filepath.Join(root.Path, "note.txt"), []byte("kept"), 0o644); err != nil {
		t.Fatal(err)
	}
	r.keepRoot(root, r.loadedCode())
	r.freshLoad()
	r.rewrite(appBridgeHTML2)
	r.call("1.1", "files", "readText", map[string]any{"handle": root.ID, "path": "note.txt"})
	r.answer(appcore.RequestAppCodeChange, "allow")
	if reply := r.reply("1.1"); reply.Code != "code_changed" {
		t.Fatalf("the drifted call = %+v, want code_changed", reply)
	}
	r.waitPush("reload")
	code := r.loadedCode()
	found := false
	for _, row := range r.rows() {
		if row.Code == code && row.Scope == root.ID && row.Answer == htmlfileapps.AnswerAllow {
			found = true
		}
	}
	if !found {
		t.Fatalf("rows after Allow = %+v, want the kept folder for the new code %s", r.rows(), code)
	}
}

// TestNotNowIsQuietForAMinute: one Not Now settles the call and keeps the same
// question quiet for a minute. Bug that fails it: quietFor keyed on the wrong
// scope.
func TestNotNowIsQuietForAMinute(t *testing.T) {
	r := newBridgeRig(t, appBridgeHTML)
	r.startWorker()
	root := htmlfileapps.Root{ID: newHandleID(), Kind: "directory", Path: t.TempDir()}
	r.keepRoot(root, r.loadedCode())
	r.freshLoad()
	r.rewrite(appBridgeHTML2)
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

// TestAnAnswerForCodeThatChangedMeanwhileIsAskedAgain: an approval names the
// code it covers, so a file that changed while the question was open is asked
// about again. Bug that fails it: the re-check after ask is dropped.
func TestAnAnswerForCodeThatChangedMeanwhileIsAskedAgain(t *testing.T) {
	r := newBridgeRig(t, appBridgeHTML)
	r.startWorker()
	root := htmlfileapps.Root{ID: newHandleID(), Kind: "directory", Path: t.TempDir()}
	r.keepRoot(root, r.loadedCode())
	r.freshLoad()
	second := r.rewrite(appBridgeHTML2)
	asked := make(chan confirm.Ask, 2)
	go func() {
		first := r.waitPending(appcore.RequestAppCodeChange, 1)[0]
		asked <- first.Ask
		r.rewrite(appBridgeHTML3)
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
	for _, row := range r.rows() {
		if row.Code == second {
			t.Fatalf("a row covers %s, code that no person approved", second)
		}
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
	r := newBridgeRig(t, appBridgeHTML)
	r.startWorker()
	first := htmlfileapps.Root{ID: newHandleID(), Kind: "directory", Path: t.TempDir()}
	second := htmlfileapps.Root{ID: newHandleID(), Kind: "directory", Path: t.TempDir()}
	r.keepRoot(first, r.loadedCode())
	r.keepRoot(second, r.loadedCode())
	r.freshLoad()
	r.rewrite(appBridgeHTML2)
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

// TestAFileLeavingMineEndsTheFollow: a followed app holding full access and a
// kept folder loses only full access when its file stops being the person's
// own; the folder stays for the code it was answered for, and both lines are
// logged. Guards: the follow ends for the whole app. Bug that fails it: the
// unfollow done only for full access calls, as the old DropRow was.
func TestAFileLeavingMineEndsTheFollow(t *testing.T) {
	r := newBridgeRig(t, appBridgeFullHTML)
	madeHere(t, r.a, r.doc)
	r.startWorker()
	r.freshLoad()
	folder := t.TempDir()
	r.call("1.1", "files", "chooseFolder", map[string]any{"keep": true})
	r.answerPick("1.1", folder)
	r.answer(appcore.RequestAppPower, "allow-follow")
	h := r.handleOf("1.1")
	r.call("1.2", "full-access", "stat", map[string]any{"path": folder})
	r.answer(appcore.RequestAppFullAccess, "allow")
	r.reply("1.2")
	followed := 0
	for _, row := range r.rows() {
		if row.Follow == htmlfileapps.FollowMine {
			followed++
		}
	}
	if followed != 2 {
		t.Fatalf("rows = %+v, want the kept folder and full access following", r.rows())
	}

	// A new small power approved with the box at the new code must not hide the
	// notice that full access ran on that code under its older follow row.
	hash := r.rewrite(strings.Replace(appBridgeFullHTML, "mount()", "mount2()", 1))
	r.freshLoad()
	if err := r.a.htmlFileApps.grants.Put(htmlfileapps.Grant{AppID: r.rec.ID, Power: "notifications", Answer: htmlfileapps.AnswerAllow, Code: hash, Follow: htmlfileapps.FollowMine, Tier: "mine", At: time.Now().UTC()}); err != nil {
		t.Fatal(err)
	}
	r.drop()
	r.call("1.9", "full-access", "stat", map[string]any{"path": folder})
	r.reply("1.9")
	logged := 0
	for _, act := range htmlfileapps.RecentActivity(r.a.rt.configDir, r.rec.ID, 20) {
		if act.Kind == "code-change" && act.Follow && act.Code == hash {
			logged++
		}
	}
	if logged != 1 {
		t.Fatalf("%d followed code-change lines for %s, want one", logged, hash)
	}
	r.rewrite(appBridgeFullHTML)
	r.freshLoad()

	// The file stops being the person's own: a download mark the person denied.
	if err := r.a.tierStore().Deny(r.doc); err != nil {
		t.Fatal(err)
	}
	r.drop()
	r.call("1.3", "files", "kept", nil)
	var list []handle
	if reply := r.reply("1.3"); !reply.OK || json.Unmarshal(reply.Value, &list) != nil || len(list) != 1 || list[0].ID != h.ID {
		t.Fatalf("kept after the file left = %+v (%v), want the folder for its answered code", reply, list)
	}
	for _, row := range r.rows() {
		if row.Power == "full-access" {
			t.Fatalf("full access survived the file leaving: %+v", row)
		}
		if row.Follow != "" {
			t.Fatalf("row %+v still follows", row)
		}
	}
	revoked, unfollowed := false, false
	for _, act := range htmlfileapps.RecentActivity(r.a.rt.configDir, r.rec.ID, 20) {
		if act.Kind == "revoke" && act.Power == "full-access" {
			revoked = true
		}
		if act.Kind == "unfollow" && act.End == "not-mine" {
			unfollowed = true
		}
	}
	if !revoked || !unfollowed {
		t.Fatalf("activity = %+v, want a revoke and an unfollow that ended not-mine", htmlfileapps.RecentActivity(r.a.rt.configDir, r.rec.ID, 20))
	}
}
