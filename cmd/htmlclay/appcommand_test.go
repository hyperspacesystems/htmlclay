//go:build darwin || linux

package main

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/panphora/htmlclay/internal/appcore"
	"github.com/panphora/htmlclay/internal/appworker"
	"github.com/panphora/htmlclay/internal/confirm"
	"github.com/panphora/htmlclay/internal/htmlfileapps"
)

// ran is a run call's result, or a failure when it never ran.
func (r *bridgeRig) ran(id string) runReply {
	r.t.Helper()
	reply := r.reply(id)
	var out runReply
	if err := json.Unmarshal(reply.Value, &out); err != nil || reply.Code != "" {
		r.t.Fatalf("run %s = %+v, want a result", id, reply)
	}
	return out
}

// TestAnAppIsAskedAboutOneCommandFirst allows one exact command and then tries
// what that answer must not cover. Bugs that fail it: the answer stored as full
// access, matched without its arguments or folder, or never matched, so the app
// asks about the same command each time.
func TestAnAppIsAskedAboutOneCommandFirst(t *testing.T) {
	r := fullRig(t)
	r.freshLoad()
	tool := writeTool(t, filepath.Join(r.a.rt.home, "bin", "search"))
	run := func(id string, args map[string]any) {
		r.call(id, "full-access", "run", args)
	}
	run("1.1", map[string]any{"command": "~/bin/search", "args": []string{"todo"}, "stream": true})
	ask := r.answer(appcore.RequestRunCommand, "allow-file")
	if ask.Action != tool+" todo" || ask.Target != "search" || ask.Dir != filepath.Dir(r.doc) || ask.Program != r.rec.ID ||
		!slices.Equal(ask.Answers, []string{"deny", "never", "allow-file", anyCommand}) {
		t.Fatalf("the question = %+v, want the program's full path, its folder and four answers", ask)
	}
	if out := r.ran("1.1"); out.Stdout != tool+" todo\n" {
		t.Fatalf("the command printed %q", out.Stdout)
	}
	var started struct {
		PID     int
		Command string
		Started time.Time
	}
	for _, f := range r.sent() {
		if f.Type == "event" && f.ID == "1.1" && f.Name == "started" {
			json.Unmarshal(f.Data, &started)
		}
	}
	if started.PID == 0 || started.Command != tool+" todo" || started.Started.IsZero() {
		t.Fatalf("the page heard %+v about its run, want what running() lists", started)
	}
	run("1.2", map[string]any{"command": tool, "args": []string{"todo"}, "stdin": "words"})
	r.ran("1.2")
	if rows := r.rows(); len(rows) != 1 || rows[0].Power != htmlfileapps.PowerCommand || rows[0].Answer != htmlfileapps.AnswerAllow {
		t.Fatalf("the answer is stored as %+v, want one row about one command", rows)
	}
	for id, c := range map[string]struct {
		kind, method string
		args         map[string]any
	}{
		"1.11": {appcore.RequestRunCommand, "run", map[string]any{"command": tool, "args": []string{"done"}}},
		"1.12": {appcore.RequestRunCommand, "run", map[string]any{"command": tool, "args": []string{"todo"}, "cwd": filepath.Dir(tool)}},
		"1.13": {appcore.RequestAppFullAccess, "run", map[string]any{"command": tool, "args": []string{"todo"}, "env": map[string]string{"A": "b"}}},
		"1.14": {appcore.RequestAppFullAccess, "readText", map[string]any{"path": tool}},
	} {
		r.a.htmlFileApps.quietFor(r.rec.ID, "full-access", 0)
		r.call(id, "full-access", c.method, c.args)
		r.answer(c.kind, "deny")
		if reply := r.reply(id); reply.Code != "dismissed" {
			t.Fatalf("%s %v = %+v, want its own question and the No to hold", c.method, c.args, reply)
		}
	}
}

// TestAMissingProgramAsksNothingInAnAppWindow refuses it with how to fix it.
// Bug that fails it: a question about a program this computer does not have.
func TestAMissingProgramAsksNothingInAnAppWindow(t *testing.T) {
	r := fullRig(t)
	r.freshLoad()
	r.call("1.1", "full-access", "run", map[string]any{"command": "clay-no-such-program"})
	if reply := r.reply("1.1"); reply.Code != "invalid" || reply.Message != commandNotFoundText() {
		t.Fatalf("a missing program = %+v, want invalid with how to fix it", reply)
	}
}

// TestFullAccessFromBeforeIsNeverAskedAgain opens an app whose grants file was
// written before one-command answers existed, on the person's own app and on one
// from elsewhere. Bug that fails it: the one-command question asked before the
// full-access answer is read.
func TestFullAccessFromBeforeIsNeverAskedAgain(t *testing.T) {
	for name, make := range map[string]func(*testing.T, string) *bridgeRig{"mine": newBridgeRig, "elsewhere": newElsewhereRig} {
		t.Run(name, func(t *testing.T) {
			r := make(t, fullAccessHTML)
			path := filepath.Join(htmlfileapps.Dir(r.a.rt.configDir), "grants-v2.json")
			old := `{"version": 2, "minReader": 2, "grants": [{"appId": "` + r.rec.ID +
				`", "power": "full-access", "answer": "allow", "typed": true, "at": "2026-12-01T10:00:00Z"}]}`
			if err := os.WriteFile(path, []byte(old), 0o600); err != nil {
				t.Fatal(err)
			}
			grants, err := htmlfileapps.OpenGrants(r.a.rt.configDir)
			if err != nil {
				t.Fatal(err)
			}
			r.a.htmlFileApps.grants = grants
			r.startWorker()
			r.freshLoad()
			r.call("1.1", "full-access", "run", map[string]any{"command": "/bin/echo", "args": []string{"hi"}})
			r.call("1.2", "full-access", "stat", map[string]any{"path": r.doc})
			if out := r.ran("1.1"); out.Stdout != "hi\n" {
				t.Fatalf("the command printed %q", out.Stdout)
			}
			if reply := r.reply("1.2"); !reply.OK {
				t.Fatalf("stat = %+v", reply)
			}
		})
	}
}

// TestNeverForOneCommandHoldsUnderFullAccess refuses that command and lets the
// others run. Bug that fails it: full access read before the Never.
func TestNeverForOneCommandHoldsUnderFullAccess(t *testing.T) {
	r := fullRig(t)
	r.freshLoad()
	r.call("1.1", "full-access", "run", map[string]any{"command": "/bin/echo", "args": []string{"no"}})
	r.answer(appcore.RequestRunCommand, "never")
	if reply := r.reply("1.1"); reply.Code != "never" {
		t.Fatalf("the refused command = %+v, want never", reply)
	}
	if app := r.a.installedAppFacts()[0]; len(app.Never) != 0 || len(app.Commands) != 1 || app.Commands[0].Answer != "never" {
		t.Fatalf("Settings lists never %v and commands %+v, want the one refused command", app.Never, app.Commands)
	}
	r.call("1.2", "full-access", "run", map[string]any{"command": "/bin/echo", "args": []string{"yes"}})
	r.allowFull()
	r.ran("1.2")
	r.call("1.3", "full-access", "run", map[string]any{"command": "/bin/echo", "args": []string{"no"}})
	if reply := r.reply("1.3"); reply.Code != "never" {
		t.Fatalf("the refused command under full access = %+v, want never", reply)
	}
}

// TestTwoRunsAtOnceAskOnce starts the same command twice before the first
// answer. Bug that fails it: the second call asking what was just answered.
func TestTwoRunsAtOnceAskOnce(t *testing.T) {
	r := fullRig(t)
	r.freshLoad()
	for _, id := range []string{"1.1", "1.2"} {
		r.call(id, "full-access", "run", map[string]any{"command": "/bin/echo", "args": []string{"hi"}})
	}
	r.answer(appcore.RequestRunCommand, "allow-file")
	r.ran("1.1")
	r.ran("1.2")
}

// TestRemovingAOneCommandAnswerStopsItsRunOnly removes one of two answers whose
// commands both run. Bugs that fail it: Remove leaving the run going, stopping
// every command of the app, telling the page it lost full access, or a run that
// its gate let through starting after Remove.
func TestRemovingAOneCommandAnswerStopsItsRunOnly(t *testing.T) {
	m := markerFor(t)
	r := fullRig(t)
	r.freshLoad()
	sleep := func(id, n string) {
		r.call(id, "full-access", "run", map[string]any{"command": "/bin/bash", "args": []string{"-c", "exec -a sleep-" + m + " /bin/sleep " + n}})
		r.answer(appcore.RequestRunCommand, "allow-file")
		waitFor(t, "the command to start", func() bool { return len(r.a.htmlFileApps.runningNow()) == int(id[2]-'0') })
	}
	sleep("1.1", "300")
	sleep("1.2", "301")
	first := r.rows()[0]
	listed := r.a.installedAppFacts()[0].Commands
	if len(listed) != 2 || listed[1].Command != commandText(first.Command) || listed[1].Dir != first.Dir || first.Dir == "" || listed[1].Answer != "allow" {
		t.Fatalf("Settings lists %+v, want both commands, newest first", listed)
	}
	if refused := r.a.runAppEffect(appcore.Effect{Type: "app.removeCommand", DocumentID: r.rec.ID, Key: listed[1].ID}); refused != nil {
		t.Fatalf("Remove was refused: %+v", refused)
	}
	reply := r.replyWithin("1.1", 20*time.Second)
	var out runReply
	json.Unmarshal(reply.Value, &out)
	if out.End != "revoked" {
		t.Fatalf("the removed command's run = %+v, want revoked", reply)
	}
	if n := len(r.a.htmlFileApps.runningNow()); n != 1 {
		t.Fatalf("%d commands run after Remove, want the other one", n)
	}
	if n := r.count("push", "revoke"); n != 0 {
		t.Fatal("the page was told it lost full access, though it only has to ask again")
	}
	in := htmlfileapps.Input{Rec: r.rec, Power: "full-access", Declared: []string{"full-access"}, Command: first.Command, Dir: first.Dir, Code: "x"}
	if r.sess.holdCommand(&appCall{}, in) {
		t.Fatal("a run let through just before Remove would start after it")
	}
	r.call("1.3", "full-access", "run", map[string]any{"command": first.Command[0], "args": first.Command[1:]})
	r.answer(appcore.RequestRunCommand, "deny")
}

// TestRemovingFullAccessLeavesAOneCommandRun removes full access while a run its
// own answer allowed goes on. Bug that fails it: a backup the person still
// allows stopping halfway.
func TestRemovingFullAccessLeavesAOneCommandRun(t *testing.T) {
	m := markerFor(t)
	r := fullRig(t)
	r.freshLoad()
	run := func(id, n string) {
		r.call(id, "full-access", "run", map[string]any{"command": "/bin/bash", "args": []string{"-c", "exec -a sleep-" + m + " /bin/sleep " + n}})
	}
	running := func(n int) {
		waitFor(t, "the commands to start", func() bool { return len(r.a.htmlFileApps.runningNow()) == n })
	}
	run("1.1", "300")
	r.answer(appcore.RequestRunCommand, "allow-file")
	running(1)
	if err := r.a.htmlFileApps.grants.Answer(r.rec, "full-access", "", htmlfileapps.AnswerAllow, true, ""); err != nil {
		t.Fatal(err)
	}
	run("1.2", "301")
	running(2)
	if err := r.a.revokeGrants(r.rec.ID, func(g htmlfileapps.Grant) bool { return g.Power == "full-access" }, false); err != nil {
		t.Fatal(err)
	}
	reply := r.replyWithin("1.2", 20*time.Second)
	var out runReply
	json.Unmarshal(reply.Value, &out)
	if out.End != "revoked" {
		t.Fatalf("the full-access run = %+v, want revoked", reply)
	}
	if n := len(r.a.htmlFileApps.runningNow()); n != 1 {
		t.Fatalf("%d commands run, want the one with its own answer", n)
	}
}

// TestRemovingFullAccessKeepsARunItsOwnAnswerAllows starts a command the person
// allowed by itself while full access is on too, then removes full access. Bug
// that fails it: a backup Settings still allows stopping halfway.
func TestRemovingFullAccessKeepsARunItsOwnAnswerAllows(t *testing.T) {
	m := markerFor(t)
	r := fullRig(t)
	r.freshLoad()
	run := func(id string) {
		r.call(id, "full-access", "run", map[string]any{"command": "/bin/bash", "args": []string{"-c", "exec -a sleep-" + m + " /bin/sleep 300"}})
	}
	running := func(n int) {
		waitFor(t, "the commands to start", func() bool { return len(r.a.htmlFileApps.runningNow()) == n })
	}
	run("1.1")
	r.answer(appcore.RequestRunCommand, "allow-file")
	running(1)
	if err := r.a.htmlFileApps.grants.Answer(r.rec, "full-access", "", htmlfileapps.AnswerAllow, true, ""); err != nil {
		t.Fatal(err)
	}
	run("1.2")
	running(2)
	if err := r.a.revokeGrants(r.rec.ID, func(g htmlfileapps.Grant) bool { return g.Power == "full-access" }, false); err != nil {
		t.Fatal(err)
	}
	r.sess.mu.Lock()
	for id, c := range r.sess.calls {
		if c.revoked {
			t.Errorf("run %s was stopped, though its own answer allows it", id)
		}
	}
	r.sess.mu.Unlock()
	if err := r.a.revokeGrants(r.rec.ID, func(g htmlfileapps.Grant) bool { return g.Power == htmlfileapps.PowerCommand }, false); err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{"1.1", "1.2"} {
		var out runReply
		json.Unmarshal(r.replyWithin(id, 20*time.Second).Value, &out)
		if out.End != "revoked" {
			t.Fatalf("run %s = %+v, want revoked with its last answer", id, out)
		}
	}
}

// TestAnAppCommandAlwaysNamesItsFolder is what the Mac app needs to read a
// snapshot at all. Bug that fails it: one answered command freezing the panel.
func TestAnAppCommandAlwaysNamesItsFolder(t *testing.T) {
	data, err := json.Marshal(appcore.AppCommand{ID: "x"})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(data), `"dir":`) {
		t.Fatalf("an answer without its folder is sent as %s", data)
	}
}

// TestAStoppedAppCallSendsNothingToItsWorker ends a call before its worker hears
// of it. Bug that fails it: a file deleted after the person removed full access.
func TestAStoppedAppCallSendsNothingToItsWorker(t *testing.T) {
	sent := 0
	s := &appSession{waiters: map[string]waiter{}, send: func(htmlfileapps.Frame) bool { sent++; return true }}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, code := s.workerOp(ctx, appworker.Op{Op: "fs", FS: &appworker.FSOp{Call: "remove", Path: "/x"}}); code != "stopped" {
		t.Fatalf("a stopped file call answers %q, want stopped", code)
	}
	res, ok := s.execute(ctx, &appCall{revoked: true}, gateOut{}, "", &appworker.ExecOp{Argv: []string{"x"}})
	if !ok || res.End != "revoked" {
		t.Fatalf("a stopped run ended %+v (%v), want revoked", res, ok)
	}
	if sent != 0 {
		t.Fatalf("the worker was sent %d operations of stopped calls", sent)
	}
}

// TestAWriteInOtherLetterCaseIsOurs writes an app's file under another spelling
// of its name. Bug that fails it: the file watcher taking the write for the
// person's own edit, so new code in an app from elsewhere runs unasked.
func TestAWriteInOtherLetterCaseIsOurs(t *testing.T) {
	if runtime.GOOS != "darwin" && runtime.GOOS != "windows" {
		t.Skip("letter case names different files here")
	}
	d := &htmlFileAppsHost{}
	d.recordOwnWrite("/Apps/focustimer.htmlclay", []byte("new"))
	if !d.isOwnWrite("/Apps/FocusTimer.htmlclay", []byte("new")) {
		t.Fatal("Hyperclay Desktop's write is read as someone else's edit")
	}
}

// TestATypedAnswerIsForOneCommand allows one command on an app from elsewhere
// with the typed words, once. Bug that fails it: the answer stored as untyped,
// so the app asks again.
func TestATypedAnswerIsForOneCommand(t *testing.T) {
	r := newElsewhereRig(t, fullAccessHTML)
	r.startWorker()
	r.freshLoad()
	for _, id := range []string{"1.1", "1.2"} {
		r.call(id, "full-access", "run", map[string]any{"command": "/bin/echo", "args": []string{"hi"}})
		if id == "1.1" {
			r.typedAnswer(appcore.RequestRunCommand, "allow-file", confirm.TypedPhrase)
		}
		r.ran(id)
	}
}
