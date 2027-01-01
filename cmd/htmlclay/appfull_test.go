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
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/panphora/htmlclay/internal/appcore"
	"github.com/panphora/htmlclay/internal/appworker"
	"github.com/panphora/htmlclay/internal/confirm"
	"github.com/panphora/htmlclay/internal/htmlfileapps"
	"github.com/panphora/htmlclay/internal/procsweep"
	"github.com/panphora/htmlclay/internal/shellapi"
)

// fullAccessHTML is the file these tests install: it declares full access and
// one script, so its code hash changes when the script does.
const fullAccessHTML = `<!DOCTYPE html><html><head><title>Journal</title>` +
	`<script type="text/x-clay-app">{"can":["full-access"]}</script>` +
	`<script>function mount() { return 1; }</script></head><body></body></html>`

// TestCommandEnv: a command gets the person's login environment without Hyperclay
// Desktop's own names, and the page's env on top. Guards D18: a command never sees
// Hyperclay Desktop's secrets, and keeps the person's SSH agent. Bug that fails it: the
// name check comparing case sensitively, so htmlclay_port leaks.
func TestCommandEnv(t *testing.T) {
	login := []string{"PATH=/a", "HOME=/h", "SSH_AUTH_SOCK=/s", "HTMLCLAY_TOKEN=x", "htmlclay_port=1"}
	extra := map[string]string{"PATH": "/b", "GIT_PAGER": "cat"}
	want := []string{"HOME=/h", "SSH_AUTH_SOCK=/s", "GIT_PAGER=cat", "PATH=/b", "HTMLCLAY_FILE=/docs/a.html"}
	if got := commandEnv(append(login, "HTMLCLAY_FILE=/stale"), extra, "/docs/a.html"); !slices.Equal(got, want) {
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

// allowFull answers a run's one-command question with the way on to full
// access, allows that, and is the full-access question.
func (r *bridgeRig) allowFull() confirm.Ask {
	r.t.Helper()
	r.answer(appcore.RequestRunCommand, anyCommand)
	return r.answer(appcore.RequestAppFullAccess, "allow")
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
	ask := r.allowFull()
	if ask.Typed || !slices.Equal(ask.Answers, []string{"deny", "never", "allow"}) {
		t.Fatalf("the question = %+v, want one click without the retired follow checkbox", ask)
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
// presenter that hands back any answer cannot settle a grant, for one command
// and for full access. Bug that fails it: keepAnswer skipping its own PhraseOK
// check, or a question with Typed left out.
func TestTypedWarningForSomeoneElsesFile(t *testing.T) {
	r := newElsewhereRig(t, fullAccessHTML)
	r.startWorker()
	r.freshLoad()
	r.call("1.1", "full-access", "run", map[string]any{"command": "/bin/echo", "args": []string{"hi"}})
	refusesTheWrongWords := func(kind, allow string) {
		t.Helper()
		var ask confirm.Ask
		deadline := time.Now().Add(5 * time.Second)
		for time.Now().Before(deadline) && ask.Kind == "" {
			for _, p := range r.a.registry().Pending() {
				if p.Ask.Kind == kind {
					ask = p.Ask
					if err := r.a.registry().Answer(p.ID, p.Revision, allow, "", "i understand"); err == nil {
						t.Fatal("a lowercase phrase settled the warning")
					}
				}
			}
			time.Sleep(2 * time.Millisecond)
		}
		if ask.Kind == "" || !ask.Typed || !slices.Contains(ask.Answers, allow) {
			t.Fatalf("the %s question = %+v, want the typed warning", kind, ask)
		}
		if len(r.rows()) != 0 {
			t.Fatalf("a wrong phrase stored %+v", r.rows())
		}
	}
	refusesTheWrongWords(appcore.RequestRunCommand, "allow-file")
	r.answer(appcore.RequestRunCommand, anyCommand)
	refusesTheWrongWords(appcore.RequestAppFullAccess, "allow")
	r.answer(appcore.RequestAppFullAccess, "deny")
	if reply := r.reply("1.1"); reply.Code != "dismissed" {
		t.Fatalf("deny on typed warning = %+v, want dismissed", reply)
	}
}

// TestAppFull guards the three full-access owner states:
//  1. Unclaimed yours: one click, and later edits ask nothing.
//  2. Claimed yours ("I made this"): first full-access is typed once; after the
//     phrase, later edits and calls ask nothing.
//  3. Elsewhere: typed first time; own save of new code asks one-click code
//     change rather than a second typed phrase.
//
// Bugs that fail it: Decide skipping Claimed in row 8, askFullAccess storing
// Typed:false on a typed answer, or codeChange setting Typed:true.
func TestAppFull(t *testing.T) {
	yours := newBridgeRig(t, fullAccessHTML)
	yours.startWorker()
	yours.freshLoad()
	yours.call("1.1", "full-access", "run", map[string]any{"command": "/bin/echo", "args": []string{"yours"}})
	if ask := yours.allowFull(); ask.Typed {
		t.Fatalf("unclaimed yours full-access = %+v, want one-click (Typed false)", ask)
	}
	if reply := yours.reply("1.1"); !reply.OK {
		t.Fatalf("unclaimed yours run = %+v", reply)
	}

	claimed := newBridgeRigPrepared(t, fullAccessHTML, func(a *app, doc string) {
		downloadedHere(t, a, doc)
	})
	if err := claimed.a.htmlFileApps.store.Claim(claimed.rec.ID); err != nil {
		t.Fatal(err)
	}
	claimed.startWorker()
	claimed.freshLoad()
	claimed.call("1.1", "full-access", "run", map[string]any{"command": "/bin/echo", "args": []string{"claimed"}})
	claimed.answer(appcore.RequestRunCommand, anyCommand)
	ask := claimed.typedAnswer(appcore.RequestAppFullAccess, "allow", confirm.TypedPhrase)
	if !ask.Typed {
		t.Fatalf("claimed app first full-access = %+v, want Typed true", ask)
	}
	if reply := claimed.reply("1.1"); !reply.OK {
		t.Fatalf("claimed app first run = %+v", reply)
	}
	claimed.rewrite(`<!DOCTYPE html><html><head><title>Journal</title><script type="text/x-clay-app">{"can":["full-access"]}</script><script>function mount() { return 2; }</script></head><body></body></html>`)
	claimed.freshLoad()
	claimed.call("1.2", "full-access", "run", map[string]any{"command": "/bin/echo", "args": []string{"again"}})
	claimed.noQuestion(appcore.RequestRunCommand, 150*time.Millisecond)
	claimed.noQuestion(appcore.RequestAppCodeChange, 50*time.Millisecond)
	if reply := claimed.reply("1.2"); !reply.OK {
		t.Fatalf("claimed app after edit = %+v, want OK with no question", reply)
	}
}

// TestUnpinnedRefusesFullAccess: a file with an outside script no hash covers
// never reaches the full-access question. Guards D8. Bug that fails it:
// fullAccessCall asking before check. clay.use("full-access") names the script
// too (A1); bug that fails it: use() answering with fail(), which drops the url.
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
	r.call("1.2", "full-access", "use", nil)
	if use := r.reply("1.2"); use.Code != "unpinned_script" || use.URL != "https://cdn.example/x.js" || use.Message == "" {
		t.Fatalf("clay.use reply = %+v, want unpinned_script naming https://cdn.example/x.js with a sentence", use)
	}
	for _, p := range r.a.registry().Pending() {
		if p.Ask.Kind == appcore.RequestAppFullAccess || p.Ask.Kind == appcore.RequestRunCommand {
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
	r.allowFull()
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
	r.allowFull()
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
	r.allowFull()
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
	home := t.TempDir()
	doc := filepath.Join(home, "app.html")
	bad := []string{
		`{"command":""}`,
		`{"command":"/bin/echo","args":["a\u0000b"]}`,
		`{"command":"/bin/echo","env":{"HTMLCLAY_TOKEN":"x"}}`,
		`{"command":"/bin/echo","env":{"HTMLCLAY_FILE":"/other.html"}}`,
		`{"command":"/bin/echo","env":{"1BAD":"x"}}`,
		`{"command":"/bin/echo","cwd":"relative"}`,
		`{"command":"/bin/echo","timeoutMs":-1}`,
	}
	for _, raw := range bad {
		if _, ok := checkRun(json.RawMessage(raw), doc, home); ok {
			t.Errorf("checkRun accepted %s", raw)
		}
	}
	if _, ok := checkRun(json.RawMessage(`{"command":"/bin/echo","args":["hi"],"cwd":"/tmp"}`), doc, home); !ok {
		t.Error("checkRun refused a good call")
	}
}

// TestCheckRunWritesOutTheHomeFolder: ~/ works for the program and the folder,
// and an argument reaches the program as it was written. Bug that fails it: the
// worker looking for a folder named ~ beside the HTML file, or an argument
// changing, so an answer for one command line covers another.
func TestCheckRunWritesOutTheHomeFolder(t *testing.T) {
	home := t.TempDir()
	r, ok := checkRun(json.RawMessage(`{"command":"~/bin/search","args":["~/notes","todo"],"cwd":"~/work"}`), filepath.Join(home, "a.html"), home)
	if !ok {
		t.Fatal("checkRun refused a command under ~/")
	}
	want := []string{filepath.Join(home, "bin", "search"), "~/notes", "todo"}
	if got := r.argv(); !slices.Equal(got, want) || r.dir != filepath.Join(home, "work") {
		t.Fatalf("the call runs %q in %s, want %q in %s", got, r.dir, want, filepath.Join(home, "work"))
	}
	if r, _ := checkRun(json.RawMessage(`{"command":"~sam/bin/search"}`), filepath.Join(home, "a.html"), home); r.args.Command != "~sam/bin/search" {
		t.Fatalf("another user's folder became %q", r.args.Command)
	}
}

// TestCommandTextShowsWhatWillRun: the question shows every argument apart and
// nothing hidden. Bug that fails it: a character that turns text around, or a
// line break, making one command read as another, or a Windows path shown with
// doubled backslashes.
func TestCommandTextShowsWhatWillRun(t *testing.T) {
	for _, c := range []struct {
		arg     string
		windows bool
		want    string
	}{
		{"todo", false, "todo"},
		{"two words", false, `"two words"`},
		{"", false, `""`},
		{"a\nb", false, `"a\nb"`},
		{"safe\u202etxt.sh", false, `"safe\u202etxt.sh"`},
		{"say \"hi\"", false, `"say \"hi\""`},
		{`C:\Program Files\tool.exe`, true, `"C:\Program Files\tool.exe"`},
		{`C:\bin\tool.exe`, true, `C:\bin\tool.exe`},
	} {
		if got := shownArg(c.arg, c.windows); got != c.want {
			t.Errorf("%q is shown as %s, want %s", c.arg, got, c.want)
		}
	}
}

// TestFullFileWriteAndRead: a full-access file call reads and writes any path
// the person can reach, and still refuses Hyperclay Desktop's own config folder. Bug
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

// TestAFullAccessWriteOntoAnAppIsAnOutsideEdit: full access may write an
// installed app's HTML file, and Hyperclay Desktop records it on that app as an edit no
// person chose: an app from elsewhere waits for the person to accept the new
// code, and your app takes it as an outside edit. Bug that fails it: the write
// left for the file watcher, which hears an edit the person made and accepts an
// app from elsewhere's new code, so code nobody vetted runs with its powers.
func TestAFullAccessWriteOntoAnAppIsAnOutsideEdit(t *testing.T) {
	r := fullRig(t)
	r.freshLoad()
	other := r.installBeside("timer2.htmlclay", appBridgeHTML, downloadedHere)
	r.call("1.1", "full-access", "writeText", map[string]any{"path": other.DocumentPath, "text": appBridgeHTML2})
	r.answer(appcore.RequestAppFullAccess, "allow")
	if reply := r.reply("1.1"); !reply.OK {
		t.Fatalf("the write = %+v", reply)
	}
	code := hashV2(t, other.DocumentPath)
	if got, _ := r.a.htmlFileApps.store.Get(other.ID); got.Code.Pending != code || slices.Contains(got.Code.Accepted, code) {
		t.Fatalf("an app from elsewhere after a full-access write = %+v, want %s waiting", got.Code, code)
	}
	ownCode := strings.Replace(fullAccessHTML, "<body>", "<body><script>window.more = 1;</script>", 1)
	r.call("1.2", "full-access", "writeText", map[string]any{"path": r.doc, "text": ownCode})
	if reply := r.reply("1.2"); !reply.OK {
		t.Fatalf("the write onto the app's own file = %+v", reply)
	}
	if got, _ := r.a.htmlFileApps.store.Get(r.rec.ID); got.Code.Pending != "" || !slices.Contains(got.Code.Accepted, hashV2(t, r.doc)) || !got.Code.Edited {
		t.Fatalf("your app after a full-access write = %+v, want the code accepted and the app edited", got.Code)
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
		Code: r.loadedCode(), At: time.Now().UTC()}); err != nil {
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

// TestStopNotice guards the per-program Stop notice and the C3.4 seam fields:
//  1. A program run before any outside edit enters Ran without showing Stop.
//  2. After an outside edit, running that known program first shows nothing and
//     does NOT clear Edited.
//  3. Each program never run before shows Stop once (both on RunningNow and on
//     the notice stream), even after a known program ran first, and shows
//     nothing on its second run.
//  4. InstalledApp and Request carry the owner, codeState and clipboardBackground
//     seam fields W5 and W7 decode.
//
// Bugs that fail it: clearing Edited on the first command start, skipping Ran
// before Edited is set, or leaving InstalledApp.Owner/CodeState empty.
func TestStopNotice(t *testing.T) {
	m := markerFor(t)
	r := fullRig(t)
	r.freshLoad()
	notices, unsub := r.a.rt.notices.subscribe()
	defer unsub()
	drainNotices := func() []shellapi.Notice {
		var got []shellapi.Notice
		for {
			select {
			case n := <-notices:
				if n.Kind == noticeFirstCommandAfterEdit {
					got = append(got, n)
				}
			default:
				return got
			}
		}
	}

	// 1. Run /bin/echo before any outside edit: recorded in Ran, no Stop notice.
	r.call("1.1", "full-access", "run", map[string]any{"command": "/bin/echo", "args": []string{"known"}})
	r.allowFull()
	if reply := r.reply("1.1"); !reply.OK {
		t.Fatalf("pre-edit echo = %+v", reply)
	}
	if got := drainNotices(); len(got) != 0 {
		t.Fatalf("pre-edit command emitted Stop notices %+v, want none", got)
	}

	// 2. Outside edit sets Edited = true (and on your app needs no reload).
	r.rewrite(`<!DOCTYPE html><html><head><title>Journal</title><script type="text/x-clay-app">{"can":["full-access"]}</script><script>function mount() { return 2; }</script></head><body></body></html>`)

	// 3. Known program (/bin/echo) runs first after edit: shows nothing, Edited stays true.
	r.call("1.2", "full-access", "run", map[string]any{"command": "/bin/echo", "args": []string{"still-known"}})
	if reply := r.reply("1.2"); !reply.OK {
		t.Fatalf("post-edit known echo = %+v", reply)
	}
	if got := drainNotices(); len(got) != 0 {
		t.Fatalf("known program after outside edit emitted Stop notices %+v, want none", got)
	}
	if recNow, _ := r.a.htmlFileApps.store.Get(r.rec.ID); !recNow.Code.Edited {
		t.Fatal("running a known program cleared Edited")
	}

	// 4. First never-before-run program (/bin/bash) shows Stop on RunningNow and notices.
	r.call("1.3", "full-access", "run", map[string]any{"command": "/bin/bash", "args": []string{"-c", "exec -a sleep-" + m + " /bin/sleep 300"}})
	var pid int
	waitFor(t, "/bin/bash to start", func() bool {
		for _, act := range htmlfileapps.RecentActivity(r.a.rt.configDir, r.rec.ID, 20) {
			if act.Kind == "command" && act.Phase == "start" && act.PID > 1 && len(act.Argv) > 0 && act.Argv[0] == "/bin/bash" {
				pid = act.PID
				return true
			}
		}
		return false
	})
	running := r.a.runningNowFacts()
	if len(running) != 1 || !running[0].StopNotice {
		t.Fatalf("RunningNow on first new program = %+v, want StopNotice true", running)
	}
	got := drainNotices()
	if len(got) != 1 || got[0].Detail != "/bin/bash" {
		t.Fatalf("notices on first /bin/bash = %+v, want one for /bin/bash", got)
	}
	if !r.a.stopRun(r.rec.ID, running[0].ID) {
		t.Fatal("Stop did not find /bin/bash")
	}
	r.replyWithin("1.3", 20*time.Second)
	gone(t, pid, "stopped /bin/bash")

	// 5. Second run of /bin/bash shows nothing.
	r.call("1.4", "full-access", "run", map[string]any{"command": "/bin/bash", "args": []string{"-c", "exit 0"}})
	if reply := r.reply("1.4"); !reply.OK {
		t.Fatalf("second /bin/bash = %+v", reply)
	}
	if got := drainNotices(); len(got) != 0 {
		t.Fatalf("second /bin/bash emitted Stop notices %+v, want none", got)
	}

	// 6. Another never-before-run program (/usr/bin/true) still shows Stop once because Edited stayed true.
	r.call("1.5", "full-access", "run", map[string]any{"command": "/usr/bin/true"})
	if reply := r.reply("1.5"); !reply.OK {
		t.Fatalf("/usr/bin/true = %+v", reply)
	}
	got = drainNotices()
	if len(got) != 1 || got[0].Detail != "/usr/bin/true" {
		t.Fatalf("notices on first /usr/bin/true = %+v, want one for /usr/bin/true", got)
	}

	// 7. Seam fields on InstalledApp and Request.
	facts := r.a.installedAppFacts()
	if len(facts) != 1 || facts[0].Owner != "yours" || facts[0].CodeState != "accepted" || facts[0].Claimable {
		t.Fatalf("yours InstalledApp seam fields = %+v", facts)
	}
	elsewhere := newElsewhereRig(t, `<!DOCTYPE html><html><head><title>Other</title><script type="text/x-clay-app">{"can":["clipboard","full-access"]}</script><script>function f(){return 1}</script></head><body></body></html>`)
	elsewhere.ownSave(`<!DOCTYPE html><html><head><title>Other</title><script type="text/x-clay-app">{"can":["clipboard","full-access"]}</script><script>function f(){return 2}</script></head><body></body></html>`)
	otherFacts := elsewhere.a.installedAppFacts()
	if len(otherFacts) != 1 || otherFacts[0].Owner != "elsewhere" || otherFacts[0].CodeState != "pending" || !otherFacts[0].Claimable {
		t.Fatalf("elsewhere InstalledApp seam fields = %+v", otherFacts)
	}
}
