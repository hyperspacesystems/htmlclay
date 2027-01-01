//go:build !windows

package main

import (
	"context"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/panphora/htmlclay/internal/appcore"
	"github.com/panphora/htmlclay/internal/confirm"
	"github.com/panphora/htmlclay/internal/htmlfileapps"
	"github.com/panphora/htmlclay/internal/pagecall"
	"github.com/panphora/htmlclay/internal/pagegrants"
	"github.com/panphora/htmlclay/internal/platform"
	"github.com/panphora/htmlclay/internal/procsweep"
)

// pageTestApp is a host with page commands and a page file of its own, whose
// commands carry a marker so a sweep can tell them from everyone else's.
func pageTestApp(t *testing.T) (*app, string) {
	t.Helper()
	marker := fmt.Sprintf("pagecmd-%d-%d", os.Getpid(), time.Now().UnixNano())
	t.Setenv(procsweep.TestMarkerEnv, marker)
	home, _ := filepath.EvalSymlinks(t.TempDir())
	a := buildTestApp(t, home, t.TempDir())
	t.Cleanup(a.closePageCommands)
	dir := filepath.Join(home, "site")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	page := filepath.Join(dir, "page.html")
	if err := os.WriteFile(page, []byte("<script>let a = 1</script>"), 0o644); err != nil {
		t.Fatal(err)
	}
	return a, page
}

// pageMarker is the marker the app's commands must carry for this test's
// sweeps, in the command line they sleep.
func pageMarker(t *testing.T) string {
	t.Helper()
	return os.Getenv(procsweep.TestMarkerEnv)
}

// sleepCmd is a long sleep whose command line carries the test's marker.
func sleepCmd(t *testing.T) []string {
	t.Helper()
	return []string{"/bin/sh", "-c", "exec sleep 30 # " + pageMarker(t)}
}

func pageRef(page, root string) pagecall.Ref {
	return pagecall.Ref{Path: page, Root: root, DocumentURL: "http://127.0.0.1:1/" + filepath.Base(page)}
}

// callPage is one page call, decoded.
func callPage(t *testing.T, a *app, ref pagecall.Ref, body string) map[string]any {
	t.Helper()
	// A question no test step answers ends the call as dismissed.
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	status, raw := a.pageCall(ctx, ref, []byte(body))
	if status != 200 {
		t.Fatalf("page call answered %d: %s", status, raw)
	}
	var out map[string]any
	if err := json.Unmarshal(raw, &out); err != nil {
		t.Fatalf("page call answered %q: %v", raw, err)
	}
	return out
}

// runPage starts one command on the page and returns the decoded reply.
func runPage(t *testing.T, a *app, page, root, id string, argv ...string) map[string]any {
	t.Helper()
	body, err := json.Marshal(map[string]any{
		"method": "run",
		"args":   map[string]any{"id": id, "command": argv[0], "args": argv[1:]},
	})
	if err != nil {
		t.Fatal(err)
	}
	return callPage(t, a, pageRef(page, root), string(body))
}

// onlyGrant is the id of the one answer Settings lists.
func onlyGrant(t *testing.T, a *app) string {
	t.Helper()
	grants := a.pageGrantFacts()
	if len(grants) != 1 {
		t.Fatalf("Settings lists %+v, want one answer", grants)
	}
	return grants[0].ID
}

// pageEventsFor listens to the page's events until stop is called, and hands
// back each line once hello has said the stream is up.
func pageEventsFor(t *testing.T, a *app, page string) (<-chan pageEvent, func()) {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	lines := make(chan pageEvent, 256)
	ready := make(chan struct{})
	go func() {
		defer close(lines)
		a.pageEvents(ctx, pageRef(page, ""), func(line []byte) bool {
			var e pageEvent
			if json.Unmarshal(line, &e) != nil {
				return true
			}
			select {
			case <-ready:
			default:
				if e.Type == "hello" {
					close(ready)
				}
			}
			select {
			case lines <- e:
			case <-ctx.Done():
				return false
			}
			return true
		})
	}()
	select {
	case <-ready:
	case <-time.After(5 * time.Second):
		cancel()
		t.Fatal("the page's event stream never said hello")
	}
	return lines, cancel
}

// askStep is one question to answer, with what to answer it.
type askStep struct{ kind, choice, text string }

// answerAsks answers each step's question in turn, once it appears, and reports
// each question it answered.
func answerAsks(t *testing.T, a *app, steps ...askStep) <-chan confirm.Ask {
	t.Helper()
	seen := make(chan confirm.Ask, len(steps))
	go func() {
		for _, step := range steps {
			deadline := time.Now().Add(10 * time.Second)
			answered := false
			for time.Now().Before(deadline) && !answered {
				for _, p := range a.registry().Pending() {
					if p.Ask.Kind != step.kind {
						continue
					}
					if err := a.registry().Answer(p.ID, p.Revision, step.choice, "", step.text); err != nil {
						t.Errorf("answer %s: %v", step.kind, err)
						close(seen)
						return
					}
					seen <- p.Ask
					answered = true
					break
				}
				time.Sleep(5 * time.Millisecond)
			}
			if !answered {
				t.Errorf("no %s question was asked", step.kind)
				close(seen)
				return
			}
		}
	}()
	return seen
}

// nextEvent is the next event of one of the wanted types, skipping pings.
func nextEvent(t *testing.T, lines <-chan pageEvent, types ...string) pageEvent {
	t.Helper()
	deadline := time.After(15 * time.Second)
	for {
		select {
		case e, ok := <-lines:
			if !ok {
				t.Fatalf("the event stream ended while waiting for %v", types)
			}
			for _, want := range types {
				if e.Type == want {
					return e
				}
			}
		case <-deadline:
			t.Fatalf("no %v event arrived", types)
		}
	}
}

// noQuestion waits a moment and fails when a question is pending.
func noQuestion(t *testing.T, a *app) {
	t.Helper()
	time.Sleep(300 * time.Millisecond)
	if pending := a.registry().Pending(); len(pending) > 0 {
		t.Fatalf("a question was asked: %+v", pending[0].Ask)
	}
}

// TestPageRunAsksOnceThenRunsAndStreams keeps the answer and streams output.
// Bug: the answer not kept, or output not reaching the tab.
func TestPageRunAsksOnceThenRunsAndStreams(t *testing.T) {
	a, page := pageTestApp(t)
	lines, stop := pageEventsFor(t, a, page)
	defer stop()

	asked := answerAsks(t, a, askStep{appcore.RequestRunCommand, "allow-file", ""})
	reply := runPage(t, a, page, "", "0000000000000001", "printf", "hi")
	if reply["ok"] != true {
		t.Fatalf("run = %v, want ok", reply)
	}
	value, _ := reply["value"].(map[string]any)
	if value["run"] != "0000000000000001" {
		t.Fatalf("run = %v, want the run id back", reply)
	}
	q := <-asked
	if !filepath.IsAbs(strings.TrimSuffix(q.Action, " hi")) || q.Target != "printf" || q.Typed {
		t.Fatalf("the question is %+v, want the program's full path with its arguments, and no typed phrase", q)
	}

	out := nextEvent(t, lines, "stdout")
	if out.Run != "0000000000000001" || out.Data != "hi" {
		t.Fatalf("stdout event = %+v, want hi", out)
	}
	exit := nextEvent(t, lines, "exit")
	if exit.ExitCode == nil || *exit.ExitCode != 0 || exit.Run != "0000000000000001" {
		t.Fatalf("exit event = %+v, want code 0", exit)
	}

	res := callPage(t, a, pageRef(page, ""), `{"method":"result","args":{"run":"0000000000000001"}}`)
	if res["ok"] != true {
		t.Fatalf("result = %v", res)
	}
	run, _ := res["value"].(map[string]any)
	if run["stdout"] != "hi" {
		t.Fatalf("result = %v, want the stdout it printed", res)
	}

	second := runPage(t, a, page, "", "0000000000000002", "printf", "hi")
	if second["ok"] != true {
		t.Fatalf("the second run = %v, want it to run on the kept answer", second)
	}
	noQuestion(t, a)
}

// TestNeverRefusesWithoutAsking keeps a never answer, for one command and for
// any. Bug: a Never for one tool turning off the page's other tools, or a page
// told it may ask when the person said never to all of them.
func TestNeverRefusesWithoutAsking(t *testing.T) {
	a, page := pageTestApp(t)

	answerAsks(t, a, askStep{appcore.RequestRunCommand, "never", ""})
	reply := runPage(t, a, page, "", "0000000000000001", "printf", "hi")
	if reply["code"] != "never" {
		t.Fatalf("run = %v, want never", reply)
	}
	if use := callPage(t, a, pageRef(page, ""), `{"method":"use"}`); use["ok"] != true {
		t.Fatalf("use after a Never for one command = %v, want ok", use)
	}
	if again := runPage(t, a, page, "", "0000000000000002", "printf", "hi"); again["code"] != "never" {
		t.Fatalf("the second run = %v, want never", again)
	}
	noQuestion(t, a)

	answerAsks(t, a, askStep{appcore.RequestRunCommand, "any-command", ""}, askStep{appcore.RequestAppFullAccess, "never", ""})
	if reply := runPage(t, a, page, "", "0000000000000003", "printf", "other"); reply["code"] != "never" {
		t.Fatalf("run = %v, want never", reply)
	}
	if use := callPage(t, a, pageRef(page, ""), `{"method":"use"}`); use["code"] != "never" {
		t.Fatalf("use after a Never for any command = %v, want never", use)
	}
	if third := runPage(t, a, page, "", "0000000000000004", "printf", "third"); third["code"] != "never" {
		t.Fatalf("a third command = %v, want never", third)
	}
	if reply := filePage(t, a, page, "", "readText", map[string]any{"path": page}); reply["code"] != "never" {
		t.Fatalf("a file call = %v, want never", reply)
	}
	noQuestion(t, a)
}

// TestASharedFolderSwitchTurnsPageCommandsOff refuses an allowed page while its
// folder's shared switch is on, and runs it on the kept answer once it is off.
// Bug: page commands ignoring the switch, so code someone else changed in a
// shared folder runs under the person's old answer.
func TestASharedFolderSwitchTurnsPageCommandsOff(t *testing.T) {
	a, page := pageTestApp(t)
	answerAsks(t, a, askStep{appcore.RequestRunCommand, "allow-file", ""})
	if reply := runPage(t, a, page, "", "0000000000000001", "printf", "hi"); reply["ok"] != true {
		t.Fatalf("run = %v, want ok", reply)
	}

	dir := filepath.Dir(page)
	if err := a.rt.cfg.SetShared(dir, "Dropbox", true, platform.DirIdentity); err != nil {
		t.Fatal(err)
	}
	if reply := runPage(t, a, page, "", "0000000000000002", "printf", "hi"); reply["code"] != "shared_folder" {
		t.Fatalf("run with the switch on = %v, want shared_folder", reply)
	}
	if use := callPage(t, a, pageRef(page, ""), `{"method":"use"}`); use["code"] != "shared_folder" {
		t.Fatalf("use with the switch on = %v, want shared_folder", use)
	}
	if reply := filePage(t, a, page, "", "readText", map[string]any{"path": page}); reply["code"] != "shared_folder" {
		t.Fatalf("a file call with the switch on = %v, want shared_folder", reply)
	}
	noQuestion(t, a)

	if err := a.rt.cfg.SetShared(dir, "Dropbox", false, platform.DirIdentity); err != nil {
		t.Fatal(err)
	}
	if reply := runPage(t, a, page, "", "0000000000000003", "printf", "hi"); reply["ok"] != true {
		t.Fatalf("run with the switch off = %v, want ok on the kept answer", reply)
	}
	noQuestion(t, a)
}

// TestADownloadedPageAsksTheTypedQuestion types the phrase for a download.
func TestADownloadedPageAsksTheTypedQuestion(t *testing.T) {
	a, page := pageTestApp(t)
	markDownloaded(t, page)

	asked := answerAsks(t, a, askStep{appcore.RequestRunCommand, "allow-file", confirm.TypedPhrase})
	reply := runPage(t, a, page, "", "0000000000000001", "printf", "hi")
	if reply["ok"] != true {
		t.Fatalf("run = %v, want ok", reply)
	}
	if q := <-asked; !q.Typed {
		t.Fatalf("the question for a downloaded page is %+v, want a typed one", q)
	}
}

// TestANewDownloadOverAnAnsweredPageAsksAgain compares the download mark.
// Bug: the mark not compared.
func TestANewDownloadOverAnAnsweredPageAsksAgain(t *testing.T) {
	a, page := pageTestApp(t)

	answerAsks(t, a, askStep{appcore.RequestRunCommand, "allow-file", ""})
	if reply := runPage(t, a, page, "", "0000000000000001", "printf", "hi"); reply["ok"] != true {
		t.Fatalf("run = %v, want ok", reply)
	}
	markDownloaded(t, page)

	asked := answerAsks(t, a, askStep{appcore.RequestRunCommand, "allow-file", confirm.TypedPhrase})
	if reply := runPage(t, a, page, "", "0000000000000002", "printf", "hi"); reply["ok"] != true {
		t.Fatalf("run after a new download = %v, want ok", reply)
	}
	if q := <-asked; !q.Typed {
		t.Fatalf("the question after a new download is %+v, want a typed one", q)
	}
}

// TestARunOutlivesItsTabAndStopsAtQuit keeps a command running when its tab
// goes away and stops it at quit. Bug: commands left running after quit.
func TestARunOutlivesItsTabAndStopsAtQuit(t *testing.T) {
	a, page := pageTestApp(t)
	lines, stop := pageEventsFor(t, a, page)

	answerAsks(t, a, askStep{appcore.RequestRunCommand, "allow-file", ""})
	argv := sleepCmd(t)
	reply := runPage(t, a, page, "", "0000000000000001", argv...)
	if reply["ok"] != true {
		t.Fatalf("run = %v, want ok", reply)
	}
	value, _ := reply["value"].(map[string]any)
	pid, _ := value["pid"].(float64)
	if pid == 0 {
		t.Fatalf("run = %v, want a process id", reply)
	}
	stop()

	running := callPage(t, a, pageRef(page, ""), `{"method":"running"}`)
	list, _ := running["value"].([]any)
	if len(list) != 1 {
		t.Fatalf("running = %v, want the one command", running)
	}
	item, _ := list[0].(map[string]any)
	if !strings.Contains(fmt.Sprint(item["command"]), "sleep 30") {
		t.Fatalf("running = %v, want the command", running)
	}
	found := false
	for _, now := range a.runningNowFacts() {
		if now.AppID == onlyGrant(t, a) && now.ID == "0000000000000001" {
			found = true
		}
	}
	if !found {
		t.Fatalf("Running now = %+v, want the page's run", a.runningNowFacts())
	}

	done := make(chan struct{})
	go func() { a.closePageCommands(); close(done) }()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("quitting took longer than 5 s with a page's command running")
	}

	res := callPage(t, a, pageRef(page, ""), `{"method":"result","args":{"run":"0000000000000001"}}`)
	value, _ = res["value"].(map[string]any)
	if res["ok"] != true || value["end"] != "host-gone" {
		t.Fatalf("result after quit = %v, want end host-gone", res)
	}
	if !appChildGone(int(pid)) {
		t.Fatalf("%d is still running after quit", int(pid))
	}
	select {
	case <-lines:
	default:
	}
}

// TestStopInRunningNowStopsThePageRun stops a page's run from Running now.
// Bug: page ids sent to the app store.
func TestStopInRunningNowStopsThePageRun(t *testing.T) {
	a, page := pageTestApp(t)
	lines, stop := pageEventsFor(t, a, page)
	defer stop()

	answerAsks(t, a, askStep{appcore.RequestRunCommand, "allow-file", ""})
	argv := sleepCmd(t)
	if reply := runPage(t, a, page, "", "0000000000000001", argv...); reply["ok"] != true {
		t.Fatalf("run = %v, want ok", reply)
	}

	if refusal := a.runAppEffect(appcore.Effect{Type: "app.stop", DocumentID: onlyGrant(t, a), Key: "0000000000000001"}); refusal != nil {
		t.Fatalf("app.stop for a page run refused: %+v", refusal)
	}
	exit := nextEvent(t, lines, "exit")
	if exit.End != "stopped" {
		t.Fatalf("exit event = %+v, want end stopped", exit)
	}
}

// TestRemovingAPagesAnswerStopsItsRunsAndAsksAgain stops the runs and forgets
// the answer. Bug: a run starting on an answer that is already gone.
func TestRemovingAPagesAnswerStopsItsRunsAndAsksAgain(t *testing.T) {
	a, page := pageTestApp(t)
	lines, stop := pageEventsFor(t, a, page)
	defer stop()

	answerAsks(t, a, askStep{appcore.RequestRunCommand, "allow-file", ""})
	argv := sleepCmd(t)
	if reply := runPage(t, a, page, "", "0000000000000001", argv...); reply["ok"] != true {
		t.Fatalf("run = %v, want ok", reply)
	}
	grant := onlyGrant(t, a)
	if err := a.pageCommands().revoke(grant); err != nil {
		t.Fatalf("revoke: %v", err)
	}
	// A run the gate let through just before Remove starts nothing after it.
	if _, code := a.pageCommands().start(page, "0000000000000009", grant, runCall{}, false); code != "dismissed" {
		t.Fatalf("a run let through before Remove answered %q, want dismissed", code)
	}
	if exit := nextEvent(t, lines, "exit"); exit.End != "revoked" {
		t.Fatalf("exit event = %+v, want end revoked", exit)
	}
	if grants := a.pageGrantFacts(); len(grants) != 0 {
		t.Fatalf("Settings still lists %+v", grants)
	}

	asked := answerAsks(t, a, askStep{appcore.RequestRunCommand, "allow-file", ""})
	if reply := runPage(t, a, page, "", "0000000000000002", "printf", "hi"); reply["ok"] != true {
		t.Fatalf("run after Remove = %v, want ok", reply)
	}
	<-asked
}

// TestQuitEndsEveryEventStream never makes quit wait for a listening tab.
// Bug: quit waiting out the server's shutdown budget while a tab listens.
func TestQuitEndsEveryEventStream(t *testing.T) {
	a, page := pageTestApp(t)
	lines, stop := pageEventsFor(t, a, page)
	defer stop()

	returned := make(chan struct{})
	go func() {
		defer close(returned)
		a.closePageCommands()
	}()
	select {
	case <-returned:
	case <-time.After(time.Second):
		t.Fatal("quit waited for a listening tab")
	}
	deadline := time.After(time.Second)
	for open := true; open; {
		select {
		case _, ok := <-lines:
			open = ok
		case <-deadline:
			t.Fatal("the event stream is still open after quit")
		}
	}
}

// TestAPageWithAnUnpinnableOutsideScriptCannotRunCommands applies the apps'
// outside-script rule to a page. Bug: the D-P2.11 check missing, or counting
// the page's own files.
func TestAPageWithAnUnpinnableOutsideScriptCannotRunCommands(t *testing.T) {
	a, page := pageTestApp(t)
	if err := os.WriteFile(page, []byte(`<script type="module" src="https://example.invalid/x.js"></script>`), 0o644); err != nil {
		t.Fatal(err)
	}
	reply := runPage(t, a, page, "", "0000000000000001", "printf", "hi")
	if reply["code"] != "unpinned_script" {
		t.Fatalf("run = %v, want unpinned_script", reply)
	}
	if msg := fmt.Sprint(reply["message"]); !strings.Contains(msg, "https://example.invalid/x.js") {
		t.Fatalf("message = %q, want it to name the address", msg)
	}
	if reply := filePage(t, a, page, "", "readText", map[string]any{"path": page}); reply["code"] != "unpinned_script" {
		t.Fatalf("a file call = %v, want unpinned_script", reply)
	}
	noQuestion(t, a)

	beside := filepath.Join(filepath.Dir(page), "lib.js")
	if err := os.WriteFile(beside, []byte("let b = 2"), 0o644); err != nil {
		t.Fatal(err)
	}
	// ClayJS's documented tag is served as Hyperclay Desktop's own copy, so it counts
	// as pinned (a Windows VM pass found every such page refused).
	if err := os.WriteFile(page, []byte(`<script src="https://clayjs.com/v1/clay.js?plugins=cms"></script><script src="lib.js"></script>`), 0o644); err != nil {
		t.Fatal(err)
	}
	asked := answerAsks(t, a, askStep{appcore.RequestRunCommand, "allow-file", ""})
	if reply := runPage(t, a, page, "", "0000000000000002", "printf", "hi"); reply["ok"] != true {
		t.Fatalf("a run with ClayJS's tag and the page's own script = %v, want it to ask and run", reply)
	}
	<-asked
}

// TestAGrantedPagesOutsideScriptsAreServedFromHTMLClaysCopy pins a granted
// page's outside script. Bug: granted pages still loading the live CDN copy.
func TestAGrantedPagesOutsideScriptsAreServedFromHTMLClaysCopy(t *testing.T) {
	a, page := pageTestApp(t)
	const cdn = "https://cdn.example/lib.js"
	data := []byte(`<script src="` + cdn + `"></script>`)
	if err := os.WriteFile(page, data, 0o644); err != nil {
		t.Fatal(err)
	}
	key := htmlfileapps.ScriptCacheKey(cdn)
	if _, err := htmlfileapps.WriteCachedScriptOnce(a.rt.configDir, key, cdn, []byte("1")); err != nil {
		t.Fatal(err)
	}
	docURL := "http://127.0.0.1:1/page.html"
	if served := a.projectAppScripts(context.Background(), page, data, docURL); !strings.Contains(string(served), `src="`+cdn+`"`) {
		t.Fatalf("an unanswered page already serves Hyperclay Desktop's copy: %q", served)
	}
	if err := a.pageCommands().grants.Put(pagegrants.Row{Path: page, Name: "page.html", Answer: pagegrants.AnswerAllow, Owner: "yours", At: "2026-01-01T00:00:00Z"}); err != nil {
		t.Fatal(err)
	}
	served := string(a.projectAppScripts(context.Background(), page, data, docURL))
	if !strings.Contains(served, `src="`+htmlfileapps.AppScriptPrefix+key+`.js"`) {
		t.Fatalf("a granted page serves %q, want Hyperclay Desktop's copy in src", served)
	}
}

// TestADownloadedPageInAServedFolderAsksToClaimItFirst runs David's
// served-folder rule: while a downloaded page in the folder is not the
// person's, every page there asks to claim it. Bug: the folder rule skipped,
// counting a downloaded image, asking again on every poll, or asking about the
// page itself.
func TestADownloadedPageInAServedFolderAsksToClaimItFirst(t *testing.T) {
	a, _ := pageTestApp(t)
	a.shell = true
	folder := filepath.Join(a.rt.home, "folder")
	if err := os.MkdirAll(folder, 0o755); err != nil {
		t.Fatal(err)
	}
	page := filepath.Join(folder, "page.html")
	other := filepath.Join(folder, "other.html")
	photo := filepath.Join(folder, "a-photo.png")
	for path, body := range map[string]string{
		page:  "<script>let a = 1</script>",
		other: "<script>let b = 2</script>",
		photo: "not a page",
	} {
		if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	markDownloaded(t, other)
	markDownloaded(t, photo)

	asked := answerAsks(t, a, askStep{appcore.RequestClaimDocument, "deny", ""})
	reply := runPage(t, a, page, folder, "0000000000000001", "printf", "hi")
	if reply["code"] != "folder_downloads" {
		t.Fatalf("run = %v, want folder_downloads", reply)
	}
	q := <-asked
	if !strings.Contains(q.Document, "other.html") || !strings.Contains(q.Action, "other.html") {
		t.Fatalf("the claim question is %+v, want it to name other.html above the question", q)
	}

	refused := runPage(t, a, page, folder, "0000000000000002", "printf", "hi")
	if refused["code"] != "folder_downloads" {
		t.Fatalf("a run right after = %v, want folder_downloads", refused)
	}
	noQuestion(t, a)
	a.pageGate().ClearQuiet()
	asked = answerAsks(t, a, askStep{appcore.RequestClaimDocument, "deny", ""})
	if reply := filePage(t, a, page, folder, "readText", map[string]any{"path": other}); reply["code"] != "folder_downloads" {
		t.Fatalf("a file call = %v, want folder_downloads", reply)
	}
	if q := <-asked; q.Action != fmt.Sprintf(pageFolderWhyFilesText, "other.html") {
		t.Fatalf("the claim question for a file call says %q, want it to say the page wants a file", q.Action)
	}

	p := a.pageCommands()
	p.mu.Lock()
	p.quiet = map[string]time.Time{}
	p.mu.Unlock()
	a.pageGate().ClearQuiet()
	asked = answerAsks(t, a,
		askStep{appcore.RequestClaimDocument, "allow", confirm.TypedPhrase},
		askStep{appcore.RequestRunCommand, "allow-file", ""},
	)
	if reply := runPage(t, a, page, folder, "0000000000000003", "printf", "hi"); reply["ok"] != true {
		t.Fatalf("run after claiming other.html = %v, want ok", reply)
	}
	for i := 0; i < 2; i++ {
		<-asked
	}

	markDownloaded(t, page)
	if err := a.pageCommands().revoke(onlyGrant(t, a)); err != nil {
		t.Fatal(err)
	}
	a.pageGate().InvalidateFolders()
	done := make(chan map[string]any, 1)
	go func() { done <- runPage(t, a, page, folder, "0000000000000004", "printf", "hi") }()
	pageAsk := answerAsks(t, a, askStep{appcore.RequestRunCommand, "allow-file", confirm.TypedPhrase})
	select {
	case reply := <-done:
		if reply["ok"] != true {
			t.Fatalf("run of a downloaded page = %v, want ok", reply)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("the run waited on a question about the page itself")
	}
	if q := <-pageAsk; !q.Typed {
		t.Fatalf("the page's own question is %+v, want the typed one", q)
	}
	for _, pending := range a.registry().Pending() {
		t.Fatalf("a question was left pending: %+v", pending.Ask)
	}

	// A downloaded page Hyperclay Desktop cannot read still runs in a browser: it is
	// sandboxed, it counts, and as it cannot be asked about, the refusal names it.
	wide := filepath.Join(folder, "wide.html")
	if err := os.WriteFile(wide, append([]byte{0xff, 0xfe}, "<\x00s\x00>\x00"...), 0o644); err != nil {
		t.Fatal(err)
	}
	markDownloaded(t, wide)
	if !a.stranger(wide) {
		t.Fatal("a downloaded page Hyperclay Desktop cannot read is served with its scripts on")
	}
	a.pageGate().InvalidateFolders()
	refused = runPage(t, a, page, folder, "0000000000000005", "printf", "hi")
	if refused["code"] != "folder_downloads" || !strings.Contains(fmt.Sprint(refused["message"]), "wide.html") {
		t.Fatalf("a run beside a downloaded page Hyperclay Desktop cannot read = %v, want folder_downloads naming it", refused)
	}
	noQuestion(t, a)
}

// Guards: a page nobody allowed makes Hyperclay Desktop fetch nothing, so a slow or
// unreachable script site never holds up its question and an unanswered page
// cannot make Hyperclay Desktop request addresses. Fails when the script check fetches
// before the answer.
func TestAnUnansweredPageFetchesNothing(t *testing.T) {
	a, page := pageTestApp(t)
	var conns atomic.Int32
	site := httptest.NewUnstartedServer(http.NotFoundHandler())
	site.Config.ConnState = func(_ net.Conn, state http.ConnState) {
		if state == http.StateNew {
			conns.Add(1)
		}
	}
	site.StartTLS()
	defer site.Close()
	if err := os.WriteFile(page, []byte(`<script src="`+site.URL+`/lib.js"></script>`), 0o644); err != nil {
		t.Fatal(err)
	}
	asked := answerAsks(t, a, askStep{appcore.RequestRunCommand, "deny", ""})
	if reply := runPage(t, a, page, "", "0000000000000001", "printf", "hi"); reply["code"] != "dismissed" {
		t.Fatalf("run = %v, want dismissed", reply)
	}
	<-asked
	if n := conns.Load(); n != 0 {
		t.Fatalf("Hyperclay Desktop opened %d connections to the page's script site before the person answered", n)
	}
}

// Guards: a tab listening when Hyperclay Desktop quits hears how its command ended,
// before its stream closes, so the page shows the end at once instead of after
// its reconnect tries run out. Fails when quit ends the streams before the runs
// report their end.
func TestQuitSendsEachRunsExitBeforeTheStreamEnds(t *testing.T) {
	a, page := pageTestApp(t)
	lines, stop := pageEventsFor(t, a, page)
	defer stop()

	answerAsks(t, a, askStep{appcore.RequestRunCommand, "allow-file", ""})
	if reply := runPage(t, a, page, "", "0000000000000001", sleepCmd(t)...); reply["ok"] != true {
		t.Fatalf("run = %v, want ok", reply)
	}
	go a.closePageCommands()

	exit := nextEvent(t, lines, "exit")
	if exit.Run != "0000000000000001" || exit.End != "host-gone" {
		t.Fatalf("exit = %+v, want the run ending as host-gone", exit)
	}
	deadline := time.After(5 * time.Second)
	for open := true; open; {
		select {
		case _, ok := <-lines:
			open = ok
		case <-deadline:
			t.Fatal("the event stream is still open after quit")
		}
	}
}

// Guards D10 and the served-folder rule beside an installed app from elsewhere:
// a page in the folder is refused with a reason naming the app, and no This
// File Is Mine question can make the app yours and drop its network limit; the
// app's own page gets no tab commands. Fails when the folder rule asks about
// the app, or the gate lets an installed app's page through.
func TestAnInstalledAppFromElsewhereNeverGetsTabCommands(t *testing.T) {
	a, _, _ := htmlFileAppsTestApp(t)
	t.Cleanup(a.closePageCommands)
	a.shell = true
	folder := filepath.Join(a.rt.home, "studio")
	if err := os.MkdirAll(folder, 0o755); err != nil {
		t.Fatal(err)
	}
	page := filepath.Join(folder, "page.html")
	writeTestFile(t, page, "<script>let a = 1</script>")
	kanban := filepath.Join(folder, "kanban.htmlclay")
	writeTestFile(t, kanban, c7ElsewhereHTML)
	markDownloaded(t, kanban)
	downloadedHere(t, a, kanban)
	go answerInstall(t, a, installAnswerInstall)
	if err := a.installHTMLFileApp(kanban); err != nil {
		t.Fatalf("install: %v", err)
	}
	if rec, _ := a.htmlFileApps.store.ForDocument(kanban); rec.Owner != htmlfileapps.OwnerElsewhere || len(rec.Code.Reach) == 0 {
		t.Fatalf("installed %+v, want an app from elsewhere with a network limit", rec)
	}

	refused := func(path, id string) map[string]any {
		t.Helper()
		done := make(chan map[string]any, 1)
		go func() { done <- runPage(t, a, path, folder, id, "printf", "hi") }()
		select {
		case reply := <-done:
			return reply
		case <-time.After(10 * time.Second):
			for _, pending := range a.registry().Pending() {
				t.Fatalf("the run asked %s about %s instead of refusing", pending.Ask.Kind, pending.Ask.Document)
			}
			t.Fatal("the run never answered")
		}
		return nil
	}
	reply := refused(page, "0000000000000001")
	if reply["code"] != "folder_downloads" || reply["message"] != fmt.Sprintf(pageFolderAppText, "kanban.htmlclay") {
		t.Fatalf("a run beside an app from elsewhere = %v, want folder_downloads naming the app", reply)
	}
	noQuestion(t, a)
	if rec, _ := a.htmlFileApps.store.ForDocument(kanban); rec.Owner != htmlfileapps.OwnerElsewhere || len(rec.Code.Reach) == 0 {
		t.Fatalf("the app became %+v, want it still from elsewhere with its network limit", rec)
	}

	reply = refused(kanban, "0000000000000002")
	if reply["code"] != "invalid" || reply["message"] != pageInstalledAppText {
		t.Fatalf("a run from the installed app's own page = %v, want it refused", reply)
	}
	if reply := filePage(t, a, kanban, folder, "readText", map[string]any{"path": page}); reply["code"] != "invalid" || reply["message"] != pageInstalledAppText {
		t.Fatalf("a file call from the installed app's own page = %v, want it refused", reply)
	}
	noQuestion(t, a)
}
