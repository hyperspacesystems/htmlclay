//go:build darwin || linux

package main

import (
	"context"
	"encoding/json"
	"fmt"
	"github.com/panphora/htmlclay/internal/aiedit"
	"os"
	"path/filepath"
	"slices"
	"syscall"
	"testing"
	"time"

	"github.com/panphora/htmlclay/internal/appcore"
	"github.com/panphora/htmlclay/internal/appworker"
	"github.com/panphora/htmlclay/internal/codeset"
	"github.com/panphora/htmlclay/internal/confirm"
	"github.com/panphora/htmlclay/internal/htmlfileapps"
	"github.com/panphora/htmlclay/internal/procsweep"
	"github.com/panphora/htmlclay/internal/tier"
)

// fullAccessHTML is the file these tests install: it declares full access and
// one script, so its code hash changes when the script does.
const fullAccessHTML = `<!DOCTYPE html><html><head><title>Journal</title>` +
	`<script type="text/x-clay-app">{"can":["full-access"]}</script>` +
	`<script>function mount() { return 1; }</script></head><body></body></html>`

// TestCommandEnv: a command gets the person's login environment without HTML
// Clay's own names, and the page's env on top. Guards D18: a command never sees
// HTML Clay's secrets, and keeps the person's SSH agent. Bug that fails it: the
// name check comparing case sensitively, so htmlclay_port leaks.
func TestCommandEnv(t *testing.T) {
	login := []string{"PATH=/a", "HOME=/h", "SSH_AUTH_SOCK=/s", "HTMLCLAY_TOKEN=x", "htmlclay_port=1"}
	extra := map[string]string{"PATH": "/b", "GIT_PAGER": "cat"}
	want := []string{"HOME=/h", "SSH_AUTH_SOCK=/s", "GIT_PAGER=cat", "PATH=/b"}
	if got := commandEnv(login, extra); !slices.Equal(got, want) {
		t.Fatalf("commandEnv = %q, want %q", got, want)
	}
}

// fullRig is a bridge rig whose file declares full access and is the person's.
func fullRig(t *testing.T) *bridgeRig {
	t.Helper()
	r := newBridgeRig(t, fullAccessHTML)
	madeHere(t, r.a, r.doc)
	r.startWorker()
	return r
}

// marker is the test's own name for the commands it starts, so a sweep on this
// shared Mac can tell them from anyone else's processes.
func markerFor(t *testing.T) string {
	t.Helper()
	m := fmt.Sprintf("m4full-%d-%d", os.Getpid(), time.Now().UnixNano())
	t.Setenv(procsweep.TestMarkerEnv, m)
	return m
}

// sleepArgv is a long sleep whose command line carries the marker: macOS sleep
// rejects a duration with letters in it, so the marker rides in argv[0].
func sleepArgv(m string) []string {
	return []string{"/bin/bash", "-c", "exec -a sleep-" + m + " /bin/sleep 300"}
}

// gone waits for a process to disappear.
func gone(t *testing.T, pid int, what string) {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for processAlive(pid) {
		if time.Now().After(deadline) {
			killProcess(pid)
			t.Fatalf("%s (%d) is still running", what, pid)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// TestFullAccessAsksOnceForAFileThatIsMine: one question covers every command
// and file call of that code version, and the answer's row is what lets the
// next call go. Bug that fails it: askFullAccess writing the row with the
// file's current code instead of the loaded code, so a harmless edit asks
// again.
func TestFullAccessAsksOnceForAFileThatIsMine(t *testing.T) {
	r := fullRig(t)
	r.freshLoad()
	r.call("1.1", "full-access", "run", map[string]any{"command": "/bin/echo", "args": []string{"hi"}})
	ask := r.answer(appcore.RequestAppFullAccess, "allow")
	if ask.Typed || !slices.Contains(ask.Answers, "allow-follow") {
		t.Fatalf("the question = %+v, want one click with the checkbox", ask)
	}
	if ask.Action != "/bin/echo hi" {
		t.Fatalf("the question named %q, want the command", ask.Action)
	}
	reply := r.reply("1.1")
	var out runReply
	if err := json.Unmarshal(reply.Value, &out); err != nil || reply.Code != "" {
		t.Fatalf("reply = %+v, want a result", reply)
	}
	if out.Stdout != "hi\n" || out.End != "exited" || out.ExitCode == nil || *out.ExitCode != 0 {
		t.Fatalf("reply = %+v, want hi and exit 0", out)
	}
	// A second command of the same code asks nothing.
	r.call("1.2", "full-access", "run", map[string]any{"command": "/bin/echo", "args": []string{"again"}})
	r.reply("1.2")
	if n := len(r.a.registry().Pending()); n != 0 {
		t.Fatalf("%d questions are open after one answer", n)
	}
}

// TestTypedWarningForSomeoneElsesFile: the typed warning is refused unless the
// person typed the phrase, and the host checks it again itself, so even a
// presenter that hands back any answer cannot settle a grant. Bug that fails
// it: askFullAccess skipping its own PhraseOK check.
func TestTypedWarningForSomeoneElsesFile(t *testing.T) {
	r := fullRig(t)
	r.freshLoad()
	s := r.sess
	s.mu.Lock()
	loaded := s.loaded
	s.mu.Unlock()
	out := gateOut{rec: r.rec, in: htmlfileapps.Input{
		Verdict: tier.Verdict{Tier: tier.Unknown}, Loaded: codeset.Set{Hash: loaded.Hash}, Declared: loaded.Can, Key: "full-access",
		Rows: r.rows(),
	}, decision: htmlfileapps.Decision{Kind: htmlfileapps.AskTyped}}
	done := make(chan struct{})
	go func() {
		s.askFullAccess(context.Background(), out, "/bin/echo hi", "")
		close(done)
	}()
	var ask confirm.Ask
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) && ask.Kind == "" {
		for _, p := range r.a.registry().Pending() {
			if p.Ask.Kind == appcore.RequestAppFullAccess {
				ask = p.Ask
				if err := r.a.registry().Answer(p.ID, p.Revision, "allow", "", "i understand"); err == nil {
					t.Fatal("a lowercase phrase settled the warning")
				}
			}
		}
		time.Sleep(2 * time.Millisecond)
	}
	if ask.Kind == "" || !ask.Typed || slices.Contains(ask.Answers, "allow-follow") {
		t.Fatalf("the question = %+v, want the typed warning with no checkbox", ask)
	}
	if len(r.rows()) != 0 {
		t.Fatalf("a wrong phrase stored %+v", r.rows())
	}

	// A file that is still not the person's is what writes the typed row; this
	// rig's file is the person's, so askFullAccess asks again once the verdict
	// it judged changed under it, and the row is left to the report's own path.
	for _, p := range r.a.registry().Pending() {
		if p.Ask.Kind == appcore.RequestAppFullAccess {
			if err := r.a.registry().Answer(p.ID, p.Revision, "deny", "", ""); err != nil {
				t.Fatal(err)
			}
		}
	}
	select {
	case <-done:
	case <-time.After(10 * time.Second):
		t.Fatal("the question never closed")
	}
}

// TestUnpinnedRefusesFullAccess: a file with an outside script no hash covers
// never reaches the full-access question. Guards D8. Bug that fails it:
// fullAccessCall asking before check.
func TestUnpinnedRefusesFullAccess(t *testing.T) {
	r := newBridgeRig(t, `<!DOCTYPE html><html><head><title>Journal</title>`+
		`<script type="text/x-clay-app">{"can":["full-access"]}</script>`+
		`<script src="https://cdn.example/x.js"></script></head><body></body></html>`)
	madeHere(t, r.a, r.doc)
	r.startWorker()
	r.freshLoad()
	r.call("1.1", "full-access", "run", map[string]any{"command": "/bin/echo", "args": []string{"hi"}})
	reply := r.reply("1.1")
	if reply.Code != "unpinned_script" || reply.URL != "https://cdn.example/x.js" {
		t.Fatalf("reply = %+v, want unpinned_script naming https://cdn.example/x.js in url", reply)
	}
	for _, p := range r.a.registry().Pending() {
		if p.Ask.Kind == appcore.RequestAppFullAccess {
			t.Fatal("the unpinned file opened the full-access question")
		}
	}
}

// TestStopEndsTheCommand: Stop answers stopped and leaves nothing running.
// Bug that fails it: execute returning on ctx.Done without sending kill.
func TestStopEndsTheCommand(t *testing.T) {
	m := markerFor(t)
	r := fullRig(t)
	r.freshLoad()
	r.call("1.1", "full-access", "run", map[string]any{"command": "/bin/bash", "args": []string{"-c", "exec -a sleep-" + m + " /bin/sleep 300"}})
	r.answer(appcore.RequestAppFullAccess, "allow")
	pid := r.waitCommandStart("1.1")
	if !r.a.stopRun(r.rec.ID, r.waitRunningID()) {
		t.Fatal("Stop found no running command")
	}
	reply := r.replyWithin("1.1", 20*time.Second)
	var out runReply
	json.Unmarshal(reply.Value, &out)
	if out.End != "stopped" || out.ExitCode != nil {
		t.Fatalf("reply = %+v, want stopped with no exit code", out)
	}
	gone(t, pid, "the stopped command")
	if n := processAlive(pid); n {
		t.Fatal("the sleep survived Stop")
	}
	// Settings words the log from installedAppFacts: the start and end name the
	// command, the end says how it ended, and the stop is not Ask AI's.
	var start, end, stop *appcore.AppActivity
	for _, app := range r.a.installedAppFacts() {
		if app.ID != r.rec.ID {
			continue
		}
		for i, act := range app.Activity {
			switch {
			case act.Kind == "command" && act.Phase == "start":
				start = &app.Activity[i]
			case act.Kind == "command" && act.Phase == "end":
				end = &app.Activity[i]
			case act.Kind == "stop":
				stop = &app.Activity[i]
			}
		}
	}
	if start == nil || end == nil || stop == nil {
		t.Fatalf("Settings activity has start %v, end %v, stop %v; want all three", start, end, stop)
	}
	if len(start.Argv) == 0 || start.Argv[0] != "/bin/bash" || len(end.Argv) == 0 || end.Argv[0] != "/bin/bash" || end.End != "stopped" || start.Run == "" || start.Run != end.Run {
		t.Errorf("Settings activity start %+v, end %+v; want both naming /bin/bash, one run, the end stopped", *start, *end)
	}
	if stop.Power != "full-access" {
		t.Errorf("the stop record names power %q, want full-access (Settings says Ask AI otherwise)", stop.Power)
	}
}

// TestReloadStopsTheOldLoadsCommands: a new page load stops the old load's
// commands before their calls end, and the log says reload. Bug that fails it:
// page cancelling the calls before stopCommands.
func TestReloadStopsTheOldLoadsCommands(t *testing.T) {
	m := markerFor(t)
	r := fullRig(t)
	r.freshLoad()
	r.call("1.1", "full-access", "run", map[string]any{"command": "/bin/bash", "args": []string{"-c", "exec -a sleep-" + m + " /bin/sleep 300"}})
	r.answer(appcore.RequestAppFullAccess, "allow")
	pid := r.waitCommandStart("1.1")
	r.sess.Frame(htmlfileapps.Frame{Type: "page", ID: "2"})
	reply := r.replyWithin("1.1", 20*time.Second)
	var out runReply
	json.Unmarshal(reply.Value, &out)
	if out.End != "stopped" {
		t.Fatalf("the old load's command answered %+v, want stopped", out)
	}
	gone(t, pid, "the old load's command")
}

// TestRevokingFullAccessStopsCommands: taking full access back stops what the
// app runs. Bug that fails it: revoke checking "full_access" instead of
// "full-access".
func TestRevokingFullAccessStopsCommands(t *testing.T) {
	m := markerFor(t)
	r := fullRig(t)
	r.freshLoad()
	r.call("1.1", "full-access", "run", map[string]any{"command": "/bin/bash", "args": []string{"-c", "exec -a sleep-" + m + " /bin/sleep 300"}})
	r.answer(appcore.RequestAppFullAccess, "allow")
	pid := r.waitCommandStart("1.1")
	if err := r.a.revokeGrants(r.rec.ID, func(g htmlfileapps.Grant) bool {
		return g.Answer == htmlfileapps.AnswerAllow && g.Power == "full-access"
	}, false); err != nil {
		t.Fatal(err)
	}
	gone(t, pid, "the revoked command")
	if rows := r.rows(); len(rows) != 0 {
		t.Fatalf("rows after revoke = %+v", rows)
	}
}

// waitCommandStart waits for the exec's start line and returns its pid.
func (r *bridgeRig) waitCommandStart(id string) int {
	r.t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		for _, f := range r.sent() {
			if f.Type == "reply" && f.ID == id && f.Code != "" {
				r.t.Fatalf("the command answered %+v before it started", f)
			}
		}
		for _, run := range r.a.htmlFileApps.runningNow() {
			if run.Kind == "command" {
				for _, act := range htmlfileapps.RecentActivity(r.a.rt.configDir, r.rec.ID, 20) {
					if act.Kind == "command" && act.Phase == "start" && act.PID > 1 {
						return act.PID
					}
				}
			}
		}
		time.Sleep(10 * time.Millisecond)
	}
	r.t.Fatal("the command never started")
	return 0
}

// waitRunningID is the Running now id of the newest command.
func (r *bridgeRig) waitRunningID() string {
	r.t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		for _, run := range r.a.htmlFileApps.runningNow() {
			if run.Kind == "command" {
				return run.ID
			}
		}
		time.Sleep(10 * time.Millisecond)
	}
	r.t.Fatal("no command is running")
	return ""
}

// typedAnswer answers the first open question of a kind with its typed words.
func (r *bridgeRig) typedAnswer(kind, choice, text string) confirm.Ask {
	r.t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		for _, p := range r.a.registry().Pending() {
			if p.Ask.Kind == kind {
				if err := r.a.registry().Answer(p.ID, p.Revision, choice, "", text); err != nil {
					r.t.Fatalf("answer: %v", err)
				}
				return p.Ask
			}
		}
		time.Sleep(2 * time.Millisecond)
	}
	r.t.Fatalf("no %s question was asked; frames %+v", kind, r.sent())
	return confirm.Ask{}
}

// TestCheckRunRefusesBadArguments: every malformed run call is refused before
// any question. Bug that fails it: the env check running after the question.
func TestCheckRunRefusesBadArguments(t *testing.T) {
	doc := filepath.Join(t.TempDir(), "app.html")
	bad := []string{
		`{"command":""}`,
		`{"command":"/bin/echo","args":["a\u0000b"]}`,
		`{"command":"/bin/echo","env":{"HTMLCLAY_TOKEN":"x"}}`,
		`{"command":"/bin/echo","env":{"1BAD":"x"}}`,
		`{"command":"/bin/echo","cwd":"relative"}`,
		`{"command":"/bin/echo","timeoutMs":-1}`,
	}
	for _, raw := range bad {
		if _, ok := checkRun(json.RawMessage(raw), doc); ok {
			t.Errorf("checkRun accepted %s", raw)
		}
	}
	if _, ok := checkRun(json.RawMessage(`{"command":"/bin/echo","args":["hi"],"cwd":"/tmp"}`), doc); !ok {
		t.Error("checkRun refused a good call")
	}
}

// TestFullFileWriteAndRead: a full-access file call reads and writes any path
// the person can reach, and still refuses HTML Clay's own config folder. Bug
// that fails it: checkFile dropping Deny, so the worker never refuses it.
func TestFullFileWriteAndRead(t *testing.T) {
	r := fullRig(t)
	r.freshLoad()
	path := filepath.Join(t.TempDir(), "note.txt")
	r.call("1.1", "full-access", "writeText", map[string]any{"path": path, "text": "hello"})
	if ask := r.answer(appcore.RequestAppFullAccess, "allow"); ask.Action != "write" || ask.Target != path {
		t.Errorf("the question names action %q and target %q, want write and %s, so the Mac app can word the file call", ask.Action, ask.Target, path)
	}
	r.reply("1.1")
	if data, err := os.ReadFile(path); err != nil || string(data) != "hello" {
		t.Fatalf("the write left %q, %v", data, err)
	}
	r.call("1.2", "full-access", "readText", map[string]any{"path": path})
	reply := r.reply("1.2")
	var text string
	json.Unmarshal(reply.Value, &text)
	if text != "hello" {
		t.Fatalf("readText = %q", text)
	}
	r.call("1.3", "full-access", "readText", map[string]any{"path": filepath.Join(r.a.rt.configDir, "grants.json")})
	if reply := r.reply("1.3"); reply.Code != "permission_denied" {
		t.Fatalf("the config folder answered %+v, want permission_denied", reply)
	}
}

// TestAskUsesAHandConfiguredEngineOnlyWithFullAccess is decision 64: an app
// that holds full access may ask a hand-configured engine, which is a command.
// Bug that fails it: holdsFullAccess not passed to AskReady.
func TestAskUsesAHandConfiguredEngineOnlyWithFullAccess(t *testing.T) {
	r := fullRig(t)
	r.a.rt.cfg.SetAIEditEngine("mine", []string{"/bin/echo", "{prompt}"})
	r.a.rt.cfg.SetAIEditDefault("mine")
	r.freshLoad()
	r.call("1.1", "ai", "available", nil)
	var before struct {
		Ready bool `json:"ready"`
	}
	json.Unmarshal(r.reply("1.1").Value, &before)
	if before.Ready {
		t.Fatal("a hand-configured engine was ready with no full-access row")
	}
	if err := r.a.htmlFileApps.grants.Put(htmlfileapps.Grant{AppID: r.rec.ID, Power: "full-access", Answer: htmlfileapps.AnswerAllow,
		Code: r.loadedCode(), Tier: "mine", At: time.Now().UTC()}); err != nil {
		t.Fatal(err)
	}
	r.call("1.2", "ai", "available", nil)
	var after struct {
		Ready bool `json:"ready"`
	}
	json.Unmarshal(r.reply("1.2").Value, &after)
	if !after.Ready {
		t.Fatal("full access did not make the hand-configured engine ready")
	}
	// Taking full access back stops an ask already running on that engine.
	// Bug that fails it: revoke stopping only calls whose power is full-access.
	started := make(chan struct{})
	fakeAsk(t, func(ctx context.Context, q aiedit.AskRequest, o aiedit.AskOptions, onText func(string)) (aiedit.AskResult, error) {
		close(started)
		<-ctx.Done()
		return aiedit.AskResult{}, ctx.Err()
	})
	r.call("1.3", "ai", "ask", map[string]string{"prompt": "tidy my notes"})
	select {
	case <-started:
	case <-time.After(5 * time.Second):
		t.Fatal("the ask never reached the engine")
	}
	if err := r.a.revokeGrants(r.rec.ID, func(g htmlfileapps.Grant) bool {
		return g.Answer == htmlfileapps.AnswerAllow && g.Power == "full-access"
	}, false); err != nil {
		t.Fatal(err)
	}
	if reply := r.replyWithin("1.3", 5*time.Second); reply.Code != "revoked" {
		t.Fatalf("the ask on the hand-configured engine answered %+v after revoke, want revoked", reply)
	}
}

// replyWithin waits for the reply to one call id, giving a stopped command its
// killWait to answer.
func (r *bridgeRig) replyWithin(id string, wait time.Duration) htmlfileapps.Frame {
	r.t.Helper()
	deadline := time.Now().Add(wait)
	for time.Now().Before(deadline) {
		for _, f := range r.sent() {
			if f.Type == "reply" && f.ID == id {
				return f
			}
		}
		time.Sleep(5 * time.Millisecond)
	}
	r.t.Fatalf("no reply to %s", id)
	return htmlfileapps.Frame{}
}

// processAlive reports whether pid exists.
func processAlive(pid int) bool { return syscall.Kill(pid, 0) == nil }

// killProcess ends one of the test's own processes.
func killProcess(pid int) { syscall.Kill(pid, syscall.SIGKILL) }

var _ = appworker.MaxFile
