//go:build darwin || linux

package main

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/panphora/htmlclay/internal/appcore"
	"github.com/panphora/htmlclay/internal/confirm"
	"github.com/panphora/htmlclay/internal/htmlfileapps"
	"github.com/panphora/htmlclay/internal/pagecall"
	"github.com/panphora/htmlclay/internal/svcgrants"
	"github.com/panphora/htmlclay/internal/svcrun"
)

// bridgeServiceDeclaration provides the two ops the bridge tests call: find,
// which answers at once, and slow, which runs until it is cancelled.
const bridgeServiceDeclaration = `{"window":"none","can":["files"],"provides":{"name":"local-search","ops":{"find":{"label":"Find","args":{"q":{"type":"string"}}},"slow":{"label":"Slow"}}}}`

const bridgeServiceCode = `globalThis.clay.provide('find', async (args, api) => {
  api.progress({ step: 1 });
  api.progress({ step: 2 });
  return { found: typeof args.q === 'string' ? args.q : null };
});
globalThis.clay.provide('slow', async (args, api) => {
  api.progress({ step: 1 });
  await new Promise((resolve) => setTimeout(resolve, 30000));
  return 'done';
});`

// poweredServiceDeclaration provides the same service with the one power that
// makes its caller question ask for a file only.
const poweredServiceDeclaration = `{"window":"none","can":["full-access"],"provides":{"name":"powered-search","ops":{"find":{"label":"Find"}}}}`

// installBridgeService installs a headless service whose declaration and code
// are given, and returns its record.
func installBridgeService(t *testing.T, a *app, name, declaration, code string) htmlfileapps.Record {
	t.Helper()
	doc := filepath.Join(a.rt.home, name+".htmlclay")
	if err := os.WriteFile(doc, []byte(serviceDoc(declaration, code)), 0o644); err != nil {
		t.Fatal(err)
	}
	go answerInstallWithText(t, a, installAnswerInstall, "")
	if err := a.installHTMLFileApp(doc); err != nil {
		t.Fatalf("install %s: %v", name, err)
	}
	return installedFor(t, a, doc)
}

// rawServiceCall is one service call from a page's tab, decoded.
func rawServiceCall(a *app, ref pagecall.Ref, call map[string]any) map[string]any {
	body, _ := json.Marshal(call)
	_, raw := a.serviceCall(context.Background(), ref, body)
	var out map[string]any
	_ = json.Unmarshal(raw, &out)
	return out
}

// callService is rawServiceCall with the status checked.
func callService(t *testing.T, a *app, ref pagecall.Ref, call map[string]any) map[string]any {
	t.Helper()
	body, err := json.Marshal(call)
	if err != nil {
		t.Fatal(err)
	}
	status, raw := a.serviceCall(context.Background(), ref, body)
	if status != 200 {
		t.Fatalf("service call answered %d: %s", status, raw)
	}
	var out map[string]any
	if err := json.Unmarshal(raw, &out); err != nil {
		t.Fatalf("service call answered %q: %v", raw, err)
	}
	return out
}

func describeService(t *testing.T, a *app, ref pagecall.Ref, service string) map[string]any {
	t.Helper()
	return callService(t, a, ref, map[string]any{"type": "describe", "service": service})
}

func invokeService(t *testing.T, a *app, ref pagecall.Ref, id, service, op string, args map[string]any) map[string]any {
	t.Helper()
	return callService(t, a, ref, map[string]any{"type": "invoke", "id": id, "service": service, "op": op, "args": args})
}

// waitServiceCalls waits for every call a page started to finish, so a test
// never tears the host down mid-call.
func waitServiceCalls(t *testing.T, a *app, pages ...string) {
	t.Helper()
	waitFor(t, "the service calls to finish", func() bool {
		for _, page := range pages {
			if a.pageServices().hasActiveCallsFor(canonicalPath(page)) {
				return false
			}
		}
		return true
	})
}

// writeCaller writes an HTML file a service call comes from.
func writeCaller(t *testing.T, path string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte("<!DOCTYPE html><html><body>caller</body></html>"), 0o644); err != nil {
		t.Fatal(err)
	}
}

// serviceEventsFor listens to a page's service events until stop is called, and
// hands back each line once hello has said the stream is up.
func serviceEventsFor(t *testing.T, a *app, ref pagecall.Ref) (<-chan svcEvent, func()) {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	lines := make(chan svcEvent, 256)
	ready := make(chan struct{})
	go func() {
		defer close(lines)
		a.serviceEvents(ctx, ref, func(line []byte) bool {
			var e svcEvent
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
		t.Fatal("the service event stream never said hello")
	}
	return lines, cancel
}

// nextServiceEvent waits for one event of a type.
func nextServiceEvent(t *testing.T, lines <-chan svcEvent, types ...string) svcEvent {
	t.Helper()
	deadline := time.After(20 * time.Second)
	for {
		select {
		case e, ok := <-lines:
			if !ok {
				t.Fatalf("the service event stream ended while waiting for %v", types)
			}
			if slices.Contains(types, e.Type) {
				return e
			}
		case <-deadline:
			t.Fatalf("no %v event arrived", types)
		}
	}
}

// TestServiceDescribeAnswersWithoutAsking asks what a service offers from a
// plain page and from a downloaded one, and checks nothing was asked either
// time. Bug that fails it: a probe that runs the calling gate, which pops a
// question nobody asked for, or one that trusts a downloaded caller.
func TestServiceDescribeAnswersWithoutAsking(t *testing.T) {
	a, _, _ := htmlFileAppsTestApp(t)
	installBridgeService(t, a, "bridge-search", bridgeServiceDeclaration, bridgeServiceCode)
	page := filepath.Join(a.rt.home, "caller.html")
	writeCaller(t, page)

	reply := describeService(t, a, pageRef(page, ""), "local-search")
	if reply["ok"] != true {
		t.Fatalf("describe = %v, want the service's ops", reply)
	}
	value, _ := reply["value"].(map[string]any)
	if value["name"] != "local-search" || value["summary"] != "" {
		t.Fatalf("describe value = %v, want the service's name", value)
	}
	ops, _ := value["ops"].([]any)
	if len(ops) != 2 || ops[0] != "find" || ops[1] != "slow" {
		t.Fatalf("describe ops = %v, want find and slow", ops)
	}
	noQuestion(t, a)

	markDownloaded(t, page)
	reply = describeService(t, a, pageRef(page, ""), "local-search")
	if reply["ok"] != false || reply["code"] != "caller_untrusted" {
		t.Fatalf("a downloaded caller's describe = %v, want caller_untrusted", reply)
	}
	noQuestion(t, a)

	// A folder holding a downloaded page refuses a probe quietly too: asking
	// there would be a dialog nobody's call asked for.
	site := filepath.Join(a.rt.home, "site")
	inside := filepath.Join(site, "page.html")
	sibling := filepath.Join(site, "downloaded.html")
	writeCaller(t, inside)
	writeCaller(t, sibling)
	markDownloaded(t, sibling)
	done := make(chan map[string]any, 1)
	go func() {
		done <- rawServiceCall(a, pageRef(inside, site), map[string]any{"type": "describe", "service": "local-search"})
	}()
	select {
	case reply := <-done:
		if reply["code"] != "folder_downloads" {
			t.Fatalf("a probe in a folder holding a downloaded page = %v, want folder_downloads", reply)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("a probe asked a question instead of refusing quietly")
	}
	noQuestion(t, a)

	clean := filepath.Join(a.rt.home, "clean.html")
	writeCaller(t, clean)
	reply = describeService(t, a, pageRef(clean, ""), "no-such-service")
	if reply["ok"] != false || reply["code"] != svcrun.CodeNotInstalled {
		t.Fatalf("a describe of a service nobody installed = %v, want %s", reply, svcrun.CodeNotInstalled)
	}
	noQuestion(t, a)
}

// TestServiceInvokeRefusesADownloadedCallerWithoutAsking keeps a page from
// somewhere else away from a service's powers without a dialog.
// Bug that fails it: prompting for, or running, a caller HTML Clay cannot vouch
// for.
func TestServiceInvokeRefusesADownloadedCallerWithoutAsking(t *testing.T) {
	a, _, _ := htmlFileAppsTestApp(t)
	installBridgeService(t, a, "bridge-search", bridgeServiceDeclaration, bridgeServiceCode)
	page := filepath.Join(a.rt.home, "downloaded.html")
	writeCaller(t, page)
	markDownloaded(t, page)

	done := make(chan map[string]any, 1)
	go func() {
		done <- rawServiceCall(a, pageRef(page, ""), map[string]any{"type": "invoke", "id": "0123456789abcdef",
			"service": "local-search", "op": "find", "args": map[string]any{}})
	}()
	select {
	case reply := <-done:
		if reply["ok"] != false || reply["code"] != "caller_untrusted" {
			t.Fatalf("a downloaded caller's invoke = %v, want caller_untrusted", reply)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("a downloaded caller was asked a question instead of refused")
	}
	noQuestion(t, a)
}

// TestServiceCallRefusedInAFolderWithADownloadedSibling keeps a served folder
// with a downloaded HTML file in it from calling a service, and lets it go once
// that file is moved out. Bug that fails it: a call that skips the served
// folder rule.
func TestServiceCallRefusedInAFolderWithADownloadedSibling(t *testing.T) {
	useRealServiceRunner(t)
	a, _, _ := htmlFileAppsTestApp(t)
	installBridgeService(t, a, "bridge-search", bridgeServiceDeclaration, bridgeServiceCode)
	folder := filepath.Join(a.rt.home, "site")
	page := filepath.Join(folder, "page.html")
	sibling := filepath.Join(folder, "downloaded.html")
	writeCaller(t, page)
	writeCaller(t, sibling)
	markDownloaded(t, sibling)

	asked := answerAsks(t, a, askStep{appcore.RequestClaimDocument, "deny", ""})
	reply := invokeService(t, a, pageRef(page, folder), "0123456789abcdef", "local-search", "find", map[string]any{})
	if reply["code"] != "folder_downloads" {
		t.Fatalf("a call in a folder holding a downloaded page = %v, want folder_downloads", reply)
	}
	<-asked
	reply = invokeService(t, a, pageRef(page, folder), "0123456789abcdee", "local-search", "find", map[string]any{})
	if reply["code"] != "folder_downloads" {
		t.Fatalf("a call right after the refusal = %v, want folder_downloads", reply)
	}
	noQuestion(t, a)

	moved := filepath.Join(a.rt.home, "elsewhere")
	if err := os.MkdirAll(moved, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(sibling, filepath.Join(moved, "downloaded.html")); err != nil {
		t.Fatal(err)
	}
	a.pageGate().InvalidateFolders()
	go answerQuestion(t, a, appcore.RequestServiceCaller, "allow-file")
	if reply := invokeService(t, a, pageRef(page, folder), "0123456789abcdff", "local-search", "find", map[string]any{}); reply["ok"] != true {
		t.Fatalf("a call once the downloaded page moved out = %v, want ok", reply)
	}
	waitServiceCalls(t, a, page)
}

// serviceAsks records every caller question a test's answerer saw.
type serviceAsks struct {
	mu   sync.Mutex
	all  []confirm.Ask
	seen map[string]bool
}

func (s *serviceAsks) list() []confirm.Ask {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]confirm.Ask(nil), s.all...)
}

// answerServiceCallers answers each caller question in turn with the next
// choice, and every question after those with deny, so a call that asks when it
// should not answers a refusal instead of waiting forever.
func answerServiceCallers(t *testing.T, a *app, choices ...string) (*serviceAsks, func()) {
	t.Helper()
	log := &serviceAsks{seen: map[string]bool{}}
	stop := make(chan struct{})
	done := make(chan struct{})
	go func() {
		defer close(done)
		for {
			select {
			case <-stop:
				return
			default:
			}
			answered := false
			for _, p := range a.registry().Pending() {
				if p.Ask.Kind != appcore.RequestServiceCaller {
					continue
				}
				log.mu.Lock()
				dup := log.seen[p.ID]
				log.seen[p.ID] = true
				choice := "deny"
				if len(log.all) < len(choices) {
					choice = choices[len(log.all)]
				}
				log.all = append(log.all, p.Ask)
				log.mu.Unlock()
				if dup {
					continue
				}
				if err := a.registry().Answer(p.ID, p.Revision, choice, "", ""); err != nil {
					t.Errorf("answer the caller question: %v", err)
				}
				answered = true
			}
			if !answered {
				select {
				case <-stop:
					return
				case <-time.After(2 * time.Millisecond):
				}
			}
		}
	}()
	return log, func() {
		close(stop)
		<-done
	}
}

// TestServiceCallerQuestionOffersTheFolderAndTheFile asks one page in a folder
// for a service with powers, checks the question offers both answers and warns
// about the powers, and checks the folder answer covers a sibling page.
// Bug that fails it: a question that leaves out Allow for Folder, or one that
// does not point at this file first for a service that holds full access.
func TestServiceCallerQuestionOffersTheFolderAndTheFile(t *testing.T) {
	useRealServiceRunner(t)
	a, _, _ := htmlFileAppsTestApp(t)
	rec := installBridgeService(t, a, "powered-search", poweredServiceDeclaration, bridgeServiceCode)
	folder := filepath.Join(a.rt.home, "notes")
	page := filepath.Join(folder, "page.html")
	sibling := filepath.Join(folder, "sibling.html")
	writeCaller(t, page)
	writeCaller(t, sibling)

	asks, stop := answerServiceCallers(t, a, "allow-folder")
	defer stop()
	if reply := invokeService(t, a, pageRef(page, ""), "0123456789abcdef", "powered-search", "find", map[string]any{}); reply["ok"] != true {
		t.Fatalf("the call = %v, want ok", reply)
	}
	asked := asks.list()
	if len(asked) != 1 {
		t.Fatalf("%d caller questions, want one: %+v", len(asked), asked)
	}
	q := asked[0]
	if !slices.Equal(q.Answers, []string{"deny", "never", "allow-file", "allow-folder"}) {
		t.Fatalf("the question offers %v, want deny, never, allow-file and allow-folder", q.Answers)
	}
	if q.Folder != "notes" || q.ServiceName != "powered-search" || q.Detail == "" {
		t.Fatalf("the question = %+v, want it to name the folder and the service", q)
	}
	if !q.PreferFile || q.ServiceWarning == "" {
		t.Fatalf("the question = %+v, want this file first with the full-access warning", q)
	}
	if row, ok := a.serviceGrants().Get(rec.ID, "folder:"+canonicalPath(folder)); !ok || row.Answer != svcgrants.AnswerAllow {
		t.Fatalf("the folder's answer = %+v, %v; want it kept", row, ok)
	}

	if reply := invokeService(t, a, pageRef(sibling, ""), "0123456789abcdee", "powered-search", "find", map[string]any{}); reply["ok"] != true {
		t.Fatalf("a sibling page's call after Allow for Folder = %v, want ok", reply)
	}
	if n := len(asks.list()); n != 1 {
		t.Fatalf("a sibling page was asked again (%d questions), want the folder's answer to cover it", n)
	}
	waitServiceCalls(t, a, page, sibling)
}

// TestServiceCallerFileAnswerCoversOnlyThatFile checks Allow This HTML File
// leaves a sibling page to ask for itself. Bug that fails it: a file answer
// stored against the folder, so the sibling slips through.
func TestServiceCallerFileAnswerCoversOnlyThatFile(t *testing.T) {
	useRealServiceRunner(t)
	a, _, _ := htmlFileAppsTestApp(t)
	installBridgeService(t, a, "powered-search", poweredServiceDeclaration, bridgeServiceCode)
	folder := filepath.Join(a.rt.home, "notes")
	page := filepath.Join(folder, "page.html")
	sibling := filepath.Join(folder, "sibling.html")
	writeCaller(t, page)
	writeCaller(t, sibling)

	asks, stop := answerServiceCallers(t, a, "allow-file", "deny")
	defer stop()
	if reply := invokeService(t, a, pageRef(page, ""), "0123456789abcdef", "powered-search", "find", map[string]any{}); reply["ok"] != true {
		t.Fatalf("the call = %v, want ok", reply)
	}
	if reply := invokeService(t, a, pageRef(sibling, ""), "0123456789abcdee", "powered-search", "find", map[string]any{}); reply["code"] != "caller_denied" {
		t.Fatalf("a sibling page's call = %v, want it asked and refused for itself", reply)
	}
	asked := asks.list()
	if len(asked) != 2 || canonicalPath(asked[1].Document) != canonicalPath(sibling) {
		t.Fatalf("the questions = %+v, want one for this file and one for the sibling", asked)
	}
	waitServiceCalls(t, a, page)
}

// TestServiceCallerDenyWaitsAndNeverIsForever checks Don't Allow keeps the page
// quiet for a minute and Never refuses it for good. Bug that fails it: a deny
// that asks again at once, or a never that keeps asking.
func TestServiceCallerDenyWaitsAndNeverIsForever(t *testing.T) {
	t.Run("deny waits a minute", func(t *testing.T) {
		a, _, _ := htmlFileAppsTestApp(t)
		installBridgeService(t, a, "powered-search", poweredServiceDeclaration, bridgeServiceCode)
		page := filepath.Join(a.rt.home, "notes", "page.html")
		writeCaller(t, page)

		asks, stop := answerServiceCallers(t, a, "deny")
		defer stop()
		if reply := invokeService(t, a, pageRef(page, ""), "0123456789abcdef", "powered-search", "find", map[string]any{}); reply["code"] != "caller_denied" {
			t.Fatalf("a refused call = %v, want caller_denied", reply)
		}
		if reply := invokeService(t, a, pageRef(page, ""), "0123456789abcdee", "powered-search", "find", map[string]any{}); reply["code"] != "caller_denied" {
			t.Fatalf("a call right after Don't Allow = %v, want caller_denied", reply)
		}
		if n := len(asks.list()); n != 1 {
			t.Fatalf("%d questions, want one: Don't Allow keeps the page quiet", n)
		}
	})

	t.Run("never is forever", func(t *testing.T) {
		a, _, _ := htmlFileAppsTestApp(t)
		installBridgeService(t, a, "powered-search", poweredServiceDeclaration, bridgeServiceCode)
		page := filepath.Join(a.rt.home, "notes", "page.html")
		writeCaller(t, page)

		asks, stop := answerServiceCallers(t, a, "never")
		defer stop()
		if reply := invokeService(t, a, pageRef(page, ""), "0123456789abcdef", "powered-search", "find", map[string]any{}); reply["code"] != "never" {
			t.Fatalf("a Never answer = %v, want never", reply)
		}
		if reply := invokeService(t, a, pageRef(page, ""), "0123456789abcdee", "powered-search", "find", map[string]any{}); reply["code"] != "never" {
			t.Fatalf("a call after Never = %v, want never", reply)
		}
		if n := len(asks.list()); n != 1 {
			t.Fatalf("%d questions, want one: Never is permanent", n)
		}
	})
}

// TestServiceCallStreamsProgressAndKeepsItsResult runs one op through the shared
// stream, reads a finished call's result again, cancels a running one, and finds
// the tab's limit. Bug that fails it: progress that never reaches the tab, a
// result lost after the call ends, a cancel that does not stop the op, or a cap
// that never refuses.
func TestServiceCallStreamsProgressAndKeepsItsResult(t *testing.T) {
	useRealServiceRunner(t)
	a, _, _ := htmlFileAppsTestApp(t)
	installBridgeService(t, a, "bridge-search", bridgeServiceDeclaration, bridgeServiceCode)
	page := filepath.Join(a.rt.home, "caller.html")
	writeCaller(t, page)
	ref := pageRef(page, "")

	if _, stop := answerServiceCallers(t, a, "allow-file"); true {
		defer stop()
	}
	lines, stopEvents := serviceEventsFor(t, a, ref)
	defer stopEvents()

	const first = "0123456789abcdef"
	if reply := invokeService(t, a, ref, first, "local-search", "find", map[string]any{"q": "notes"}); reply["ok"] != true {
		t.Fatalf("invoke = %v, want the call's id", reply)
	}
	progress := nextServiceEvent(t, lines, "progress")
	if progress.ID != first || !strings.Contains(string(progress.Data), `"step"`) {
		t.Fatalf("progress = %+v, want this call's progress", progress)
	}
	result := nextServiceEvent(t, lines, "result")
	if result.ID != first || result.OK == nil || !*result.OK || !strings.Contains(string(result.Value), `"notes"`) {
		t.Fatalf("result = %+v, want the op's answer", result)
	}

	recovered := callService(t, a, ref, map[string]any{"type": "result", "args": map[string]any{"id": first}})
	if recovered["ok"] != true {
		t.Fatalf("a result read after the call ended = %v, want it kept for the tab", recovered)
	}

	const slow = "0123456789abcdee"
	if reply := invokeService(t, a, ref, slow, "local-search", "slow", map[string]any{}); reply["ok"] != true {
		t.Fatalf("the slow call = %v, want ok", reply)
	}
	if reply := callService(t, a, ref, map[string]any{"type": "result", "args": map[string]any{"id": slow}}); reply["code"] != "running" {
		t.Fatalf("a running call's result = %v, want running", reply)
	}
	if reply := callService(t, a, ref, map[string]any{"type": "cancel", "args": map[string]any{"id": slow}}); reply["ok"] != true {
		t.Fatalf("cancel = %v, want ok", reply)
	}
	cancelled := nextServiceEvent(t, lines, "result")
	if cancelled.ID != slow || cancelled.Code != svcrun.CodeCancelled {
		t.Fatalf("the cancelled call's result = %+v, want cancelled", cancelled)
	}
	waitServiceCalls(t, a, page)

	ids := []string{"0000000000000001", "0000000000000002", "0000000000000003", "0000000000000004"}
	for _, id := range ids {
		if reply := invokeService(t, a, ref, id, "local-search", "slow", map[string]any{}); reply["ok"] != true {
			t.Fatalf("call %s = %v, want ok", id, reply)
		}
	}
	if reply := invokeService(t, a, ref, "0000000000000005", "local-search", "find", map[string]any{}); reply["code"] != svcrun.CodeBusy {
		t.Fatalf("a fifth call on one tab = %v, want busy", reply)
	}
	for _, id := range ids {
		callService(t, a, ref, map[string]any{"type": "cancel", "args": map[string]any{"id": id}})
	}
	waitServiceCalls(t, a, page)
}

// TestRelayBlockedWhileAServiceCallerIsActive keeps live sync's snapshots away
// from a page allowed to call a service, and lets them back once the service is
// uninstalled. Bug that fails it: a relay that keeps running on a page that
// reaches a service's powers, or an uninstall that leaves the caller's grant.
func TestRelayBlockedWhileAServiceCallerIsActive(t *testing.T) {
	a, _, _ := htmlFileAppsTestApp(t)
	rec := installBridgeService(t, a, "powered-search", poweredServiceDeclaration, bridgeServiceCode)
	page := filepath.Join(a.rt.home, "notes", "page.html")
	other := filepath.Join(a.rt.home, "other.html")
	writeCaller(t, page)
	writeCaller(t, other)

	if a.relayBlockedDocument(page) {
		t.Fatal("a page nobody answered about blocks the relay")
	}
	_, stop := answerServiceCallers(t, a, "allow-file")
	defer stop()
	if reply := invokeService(t, a, pageRef(page, ""), "0123456789abcdef", "powered-search", "find", map[string]any{}); reply["ok"] != true {
		t.Fatalf("the call = %v, want ok", reply)
	}
	if !a.relayBlockedDocument(page) {
		t.Fatal("a page allowed to call a service is relayed")
	}
	if a.relayBlockedDocument(other) {
		t.Fatal("a page nobody answered about blocks the relay")
	}
	waitServiceCalls(t, a, page)
	if err := a.uninstallHTMLFileAppByID(rec.ID); err != nil {
		t.Fatalf("uninstall: %v", err)
	}
	if a.relayBlockedDocument(page) {
		t.Fatal("uninstalling the service left its caller's grant behind")
	}
}

// serviceAppHTML is a windowed app that declares one installed background
// service, so its window may call it.
const serviceAppHTML = `<!DOCTYPE html><html><head><title>Search UI</title>` +
	`<script type="text/x-clay-app">{"can":["service:local-search"]}</script>` +
	`<script>function mount() { return 1; }</script></head><body></body></html>`

// TestAppWindowServiceBridge lets a windowed app that declares a service call it,
// with progress frames and a result, and refuses one that never declared it.
// Bug that fails it: an app window reaching a service its declaration leaves out.
func TestAppWindowServiceBridge(t *testing.T) {
	useRealServiceRunner(t)
	r := newBridgeRig(t, serviceAppHTML)
	installBridgeService(t, r.a, "bridge-search", bridgeServiceDeclaration, bridgeServiceCode)
	r.freshLoad()

	r.call("1.1", "service:local-search", "describe", nil)
	reply := r.reply("1.1")
	if !reply.OK || !strings.Contains(string(reply.Value), `"local-search"`) || !strings.Contains(string(reply.Value), `"find"`) {
		t.Fatalf("describe in the app window = %+v, want the service's name and ops", reply)
	}

	go answerQuestion(t, r.a, appcore.RequestServiceCaller, "allow-file")
	r.call("1.2", "service:local-search", "invoke", map[string]any{"op": "find", "args": map[string]any{"q": "journal"}})
	reply = r.reply("1.2")
	if !reply.OK || !strings.Contains(string(reply.Value), `"journal"`) {
		t.Fatalf("invoke in the app window = %+v, want the op's answer", reply)
	}
	waitFor(t, "the op's progress to reach the app window", func() bool { return r.count("event", "progress") > 0 })
	waitServiceCalls(t, r.a, r.doc)

	undeclared := newBridgeRig(t, appBridgeHTML)
	undeclared.freshLoad()
	undeclared.call("1.1", "service:local-search", "describe", nil)
	if reply := undeclared.reply("1.1"); reply.OK || reply.Code != "not_declared" {
		t.Fatalf("an app that never declared the service = %+v, want not_declared", reply)
	}
}

// serviceAppUnpinnedHTML declares a service but also loads an outside script
// with no integrity hash, so its window must not reach the service until the
// script is pinned or fixed.
const serviceAppUnpinnedHTML = `<!DOCTYPE html><html><head><title>Search UI</title>` +
	`<script type="text/x-clay-app">{"can":["service:local-search"]}</script>` +
	`<script src="https://cdn.example/x.js"></script></head><body></body></html>`

// TestWindowedAppServiceDeclaresItsScriptPolicy: an app window that declares a
// service gets the same outside-script policy as a full-access window, and its
// invoke refuses an unpinned script before asking the person.
// Bug that fails it: appServed applying ScriptPolicy only for full-access, and
// the app-window service call skipping the unpinned check.
func TestWindowedAppServiceDeclaresItsScriptPolicy(t *testing.T) {
	useRealServiceRunner(t)
	r := newBridgeRig(t, serviceAppUnpinnedHTML)
	installBridgeService(t, r.a, "bridge-search", bridgeServiceDeclaration, bridgeServiceCode)
	r.freshLoad()
	data, err := os.ReadFile(r.doc)
	if err != nil {
		t.Fatal(err)
	}
	_, policy := r.a.appServed(r.doc, data, data, "http://127.0.0.1:1212/"+filepath.Base(r.doc))
	if !strings.Contains(policy, "script-src") {
		t.Fatalf("the service window's script policy = %q, want a script-src policy", policy)
	}
	r.call("1.1", "service:local-search", "invoke", map[string]any{"op": "find", "args": map[string]any{"q": "journal"}})
	reply := r.reply("1.1")
	if reply.Code != "unpinned_script" || reply.URL != "https://cdn.example/x.js" {
		t.Fatalf("invoke = %+v, want unpinned_script naming https://cdn.example/x.js", reply)
	}
	for _, p := range r.a.registry().Pending() {
		if p.Ask.Kind == appcore.RequestServiceCaller {
			t.Fatal("an unpinned window opened the service caller question")
		}
	}
}

func putAppServiceGrant(t *testing.T, a *app, rec htmlfileapps.Record) {
	t.Helper()
	if err := a.serviceGrants().Put(svcgrants.Row{ServiceID: rec.ID, ServiceName: "local-search",
		CallerOrigin: "app:" + rec.ID, CallerLabel: rec.Name, Answer: svcgrants.AnswerAllow, At: time.Now().UTC().Format(time.RFC3339)}); err != nil {
		t.Fatal(err)
	}
}

func hasAppServiceGrant(a *app, rec htmlfileapps.Record) bool {
	_, ok := a.serviceGrants().Get(rec.ID, "app:"+rec.ID)
	return ok
}

// TestWindowedAppServiceGrantsFollowTheApp checks the app's own service answers
// leave with the app: a different file, uninstall, and Revoke All all drop them.
// Bug that fails it: service allow rows keyed to app:<id> outliving the app.
func TestWindowedAppServiceGrantsFollowTheApp(t *testing.T) {
	t.Run("a different file drops the old file's allow", func(t *testing.T) {
		r := newBridgeRig(t, serviceAppHTML)
		other := filepath.Join(r.a.rt.home, "other.htmlclay")
		if err := os.WriteFile(other, []byte(appBridgeHTML), 0o644); err != nil {
			t.Fatal(err)
		}
		madeHere(t, r.a, other)
		putAppServiceGrant(t, r.a, r.rec)
		res, err := r.a.locateFile(r.rec, other)
		if err != nil {
			t.Fatalf("locate: %v", err)
		}
		if hasAppServiceGrant(r.a, r.rec) {
			t.Fatal("the app kept its service allow after pointing at a different file")
		}
		if !slices.Contains(res.Dropped, "service:local-search") {
			t.Fatalf("Dropped = %v, want it to name service:local-search", res.Dropped)
		}
	})

	t.Run("uninstall forgets the app's grants", func(t *testing.T) {
		r := newBridgeRig(t, serviceAppHTML)
		putAppServiceGrant(t, r.a, r.rec)
		r.a.forgetHTMLFileApp(r.rec)
		if hasAppServiceGrant(r.a, r.rec) {
			t.Fatal("the uninstalled app kept its service allow")
		}
	})

	t.Run("revoke all drops the app's grants", func(t *testing.T) {
		r := newBridgeRig(t, serviceAppHTML)
		putAppServiceGrant(t, r.a, r.rec)
		if err := r.a.revokeGrants(r.rec.ID, func(g htmlfileapps.Grant) bool { return g.Answer == htmlfileapps.AnswerAllow }, true); err != nil {
			t.Fatalf("revoke all: %v", err)
		}
		if hasAppServiceGrant(r.a, r.rec) {
			t.Fatal("Revoke All left the app's service allow behind")
		}
	})
}

// TestAnInstalledAppInABrowserTabCannotCallAService: the page routes refuse an
// installed app's file, so its code cannot reach a service as a tab.
// Bug that fails it: ServiceCallNeed and ServiceProbeNeed leaving RefuseApps off.
func TestAnInstalledAppInABrowserTabCannotCallAService(t *testing.T) {
	useRealServiceRunner(t)
	r := newBridgeRig(t, serviceAppHTML)
	installBridgeService(t, r.a, "bridge-search", bridgeServiceDeclaration, bridgeServiceCode)
	reply := describeService(t, r.a, pageRef(r.doc, ""), "local-search")
	if reply["ok"] == true {
		t.Fatalf("describe from a browser tab on the app's own file = %v, want a refusal", reply)
	}
	if code, _ := reply["code"].(string); code != "invalid" {
		t.Fatalf("describe refusal = %v, want invalid", reply)
	}
}

// TestAMainFolderLooseFileIsNotOfferedTheFolder: a page in a main personal
// folder (such as ~/Desktop) offers only its file, never a folder-wide answer.
// Bug that fails it: answerFolder naming a main personal folder as a choice.
func TestAMainFolderLooseFileIsNotOfferedTheFolder(t *testing.T) {
	useRealServiceRunner(t)
	a, _, _ := htmlFileAppsTestApp(t)
	installBridgeService(t, a, "powered-search", poweredServiceDeclaration, bridgeServiceCode)
	page := filepath.Join(a.rt.home, "Desktop", "page.html")
	writeCaller(t, page)

	asks, stop := answerServiceCallers(t, a, "allow-file")
	defer stop()
	if reply := invokeService(t, a, pageRef(page, ""), "0123456789abcdef", "powered-search", "find", map[string]any{}); reply["ok"] != true {
		t.Fatalf("the call = %v, want ok", reply)
	}
	asked := asks.list()
	if len(asked) != 1 {
		t.Fatalf("%d caller questions, want one: %+v", len(asked), asked)
	}
	if !slices.Equal(asked[0].Answers, []string{"deny", "never", "allow-file"}) {
		t.Fatalf("a Desktop page is offered %v, want deny, never and allow-file only", asked[0].Answers)
	}
	if asked[0].Folder != "" {
		t.Fatalf("the question names folder %q, want none", asked[0].Folder)
	}
	waitServiceCalls(t, a, page)
}

// TestAFolderInsideAMainFolderIsOfferedToItsPages: a page in ~/Documents/notes
// may answer for its own folder, since that folder is pinned to the page and
// cannot be widened to Documents itself.
// Bug that fails it: answerFolder using the steered-prompt rule, which refuses
// every folder under a personal folder.
func TestAFolderInsideAMainFolderIsOfferedToItsPages(t *testing.T) {
	useRealServiceRunner(t)
	a, _, _ := htmlFileAppsTestApp(t)
	installBridgeService(t, a, "powered-search", poweredServiceDeclaration, bridgeServiceCode)
	page := filepath.Join(a.rt.home, "Documents", "notes", "page.html")
	writeCaller(t, page)

	asks, stop := answerServiceCallers(t, a, "allow-file")
	defer stop()
	if reply := invokeService(t, a, pageRef(page, ""), "0123456789abcdef", "powered-search", "find", map[string]any{}); reply["ok"] != true {
		t.Fatalf("the call = %v, want ok", reply)
	}
	asked := asks.list()
	if len(asked) != 1 {
		t.Fatalf("%d caller questions, want one: %+v", len(asked), asked)
	}
	if !slices.Equal(asked[0].Answers, []string{"deny", "never", "allow-file", "allow-folder"}) || asked[0].Folder != "notes" {
		t.Fatalf("a page in ~/Documents/notes is offered %v for folder %q, want allow-folder for notes", asked[0].Answers, asked[0].Folder)
	}
	waitServiceCalls(t, a, page)
}

// TestTheCallerQuestionOpensTheDashboard: on Windows and Linux a page's first
// call to a service, or its first command, opens Needs you, as the install
// question does. Bug that fails it: the kind left out of raiseKinds, so the page
// waits with no question on screen.
func TestTheCallerQuestionOpensTheDashboard(t *testing.T) {
	for _, kind := range []string{appcore.RequestServiceCaller, appcore.RequestRunCommand} {
		if !raiseKinds[kind] {
			t.Errorf("the %s question does not open the dashboard", kind)
		}
	}
}

// TestUnreadableServiceGrantsFailClosed: a grants file this build cannot read
// refuses service calls with io_error and asks nothing.
// Bug that fails it: reading through the error and asking the person anyway.
func TestUnreadableServiceGrantsFailClosed(t *testing.T) {
	a, _, _ := htmlFileAppsTestApp(t)
	dir := filepath.Join(a.rt.configDir, "services")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "grants.json"), []byte(`{"version":9,"minReader":9,"grants":[]}`), 0o600); err != nil {
		t.Fatal(err)
	}
	installBridgeService(t, a, "powered-search", poweredServiceDeclaration, bridgeServiceCode)
	page := filepath.Join(a.rt.home, "notes", "page.html")
	writeCaller(t, page)
	reply := invokeService(t, a, pageRef(page, ""), "0123456789abcdef", "powered-search", "find", map[string]any{})
	if code, _ := reply["code"].(string); code != "io_error" {
		t.Fatalf("call with an unreadable grants file = %v, want io_error", reply)
	}
	for _, p := range a.registry().Pending() {
		if p.Ask.Kind == appcore.RequestServiceCaller {
			t.Fatal("an unreadable grants file still opened the caller question")
		}
	}
}

// TestCancellingTheCallerQuestionAnswersStopped: a cancelled app-window call
// waiting for the person answers stopped, not caller_denied.
// Bug that fails it: authorization treating every Ask error as a refusal.
func TestCancellingTheCallerQuestionAnswersStopped(t *testing.T) {
	r := newBridgeRig(t, serviceAppHTML)
	installBridgeService(t, r.a, "bridge-search", bridgeServiceDeclaration, bridgeServiceCode)
	svcRec, ok := r.a.htmlFileApps.store.ByServiceName("local-search")
	if !ok {
		t.Fatal("the service is not installed")
	}
	spec, err := r.a.serviceSpecFor(svcRec)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan bool, 1)
	go func() {
		done <- r.sess.authorizeServiceCaller(ctx, &appCall{id: "ctx-1"}, r.rec, svcRec, spec, "app:"+r.rec.ID)
	}()
	waitFor(t, "the service caller question", func() bool {
		for _, p := range r.a.registry().Pending() {
			if p.Ask.Kind == appcore.RequestServiceCaller {
				return true
			}
		}
		return false
	})
	cancel()
	if allowed := <-done; allowed {
		t.Fatal("a cancelled question allowed the call")
	}
	if reply := r.reply("ctx-1"); reply.Code != "stopped" {
		t.Fatalf("a cancelled caller question answered %+v, want stopped", reply)
	}
}

// A removed caller answer forgets the grant and stops the calls it allowed.
// Bug that fails it: a remove that keeps the row, or one that leaves the
// already-running call going.
func TestRemoveServiceGrantCancelsTheCallItAllowed(t *testing.T) {
	useRealServiceRunner(t)
	a, _, _ := htmlFileAppsTestApp(t)
	rec := installBridgeService(t, a, "bridge-search", bridgeServiceDeclaration, bridgeServiceCode)
	page := filepath.Join(a.rt.home, "caller.html")
	writeCaller(t, page)
	ref := pageRef(page, "")

	asks, stop := answerServiceCallers(t, a, "allow-file")
	defer stop()
	lines, stopEvents := serviceEventsFor(t, a, ref)
	defer stopEvents()
	if reply := invokeService(t, a, ref, "0123456789abcdef", "local-search", "slow", map[string]any{}); reply["ok"] != true {
		t.Fatalf("the slow call = %v, want ok", reply)
	}
	nextServiceEvent(t, lines, "progress")
	var grant svcgrants.Row
	waitFor(t, "the caller grant", func() bool {
		for _, row := range a.serviceGrants().List() {
			if row.ServiceID == rec.ID {
				grant = row
				return true
			}
		}
		return false
	})
	if grant.ID == "" {
		t.Fatal("the allow answer left no grant")
	}
	if n := len(asks.list()); n != 1 {
		t.Fatalf("%d questions, want one", n)
	}

	if refusal := a.runEffect(context.Background(), appcore.Effect{Type: "serviceGrant.remove", DocumentID: grant.ID}); refusal != nil {
		t.Fatalf("serviceGrant.remove refused: %+v", refusal)
	}
	if _, ok := a.serviceGrants().Get(rec.ID, grant.CallerOrigin); ok {
		t.Fatal("the removed grant is still there")
	}
	revoked := false
	for _, act := range htmlfileapps.RecentActivity(a.rt.configDir, rec.ID, 20) {
		if act.Kind == "revoke" && act.Power == "service:local-search" && act.End == grant.CallerOrigin {
			revoked = true
		}
	}
	if !revoked {
		t.Fatal("removing the grant left no revoke record in the service's activity")
	}
	nextServiceEvent(t, lines, "result")
	waitServiceCalls(t, a, page)
}

// Stop and Restart run the service worker through the same manager the panel
// reads its status from. Bugs that fail it: effects that report success without
// touching the manager, or an installed app fact with no status.
func TestServiceEffectsStopAndRestartTheWorker(t *testing.T) {
	useRealServiceRunner(t)
	a, _, _ := htmlFileAppsTestApp(t)
	const keepRunning = `{"window":"none","can":["files"],"provides":{"name":"local-search","keepRunning":true,"ops":{"find":{"label":"Find","args":{"q":{"type":"string"}}},"slow":{"label":"Slow"}}}}`
	rec := installBridgeService(t, a, "bridge-search", keepRunning, bridgeServiceCode)
	page := filepath.Join(a.rt.home, "caller.html")
	writeCaller(t, page)
	ref := pageRef(page, "")

	_, stop := answerServiceCallers(t, a, "allow-file")
	defer stop()
	lines, stopEvents := serviceEventsFor(t, a, ref)
	defer stopEvents()
	if reply := invokeService(t, a, ref, "0123456789abcdef", "local-search", "slow", map[string]any{}); reply["ok"] != true {
		t.Fatalf("the slow call = %v, want ok", reply)
	}
	nextServiceEvent(t, lines, "progress")
	waitFor(t, "the service to run", func() bool {
		status, _ := a.serviceRunnerState(rec.ID)
		return status == string(svcrun.StatusRunning)
	})
	facts := a.installedAppFacts()
	if len(facts) != 1 || facts[0].ServiceStatus != string(svcrun.StatusRunning) {
		t.Fatalf("facts = %+v, want the running service's status", facts)
	}
	runs := a.runningNowFacts()
	if len(runs) != 1 || runs[0].Kind != "service" || runs[0].AppName != rec.Name {
		t.Fatalf("runningNowFacts = %+v, want one service run named %q (not raw slug)", runs, rec.Name)
	}
	firstStarted := runs[0].Started
	if again := a.runningNowFacts(); len(again) != 1 || again[0].Started != firstStarted {
		t.Fatalf("runningNowFacts after second call = %+v, want Started %q preserved", again, firstStarted)
	}

	if refusal := a.runEffect(context.Background(), appcore.Effect{Type: "app.stopService", DocumentID: rec.ID}); refusal != nil {
		t.Fatalf("app.stopService refused: %+v", refusal)
	}
	waitFor(t, "the service to stop", func() bool {
		status, _ := a.serviceRunnerState(rec.ID)
		return status == string(svcrun.StatusStopped)
	})
	nextServiceEvent(t, lines, "result")
	waitServiceCalls(t, a, page)

	// One completed call writes one clean service-call activity entry, not a
	// second Phase:"end" record.
	var serviceCallEntries int
	for _, entry := range htmlfileapps.RecentActivity(a.rt.configDir, rec.ID, 20) {
		if entry.Kind == "service-call" {
			serviceCallEntries++
		}
	}
	if serviceCallEntries != 1 {
		t.Fatalf("service-call activity count = %d, want 1", serviceCallEntries)
	}

	if refusal := a.runEffect(context.Background(), appcore.Effect{Type: "app.restartService", DocumentID: rec.ID}); refusal != nil {
		t.Fatalf("app.restartService refused: %+v", refusal)
	}
	waitFor(t, "the service to run again", func() bool {
		status, _ := a.serviceRunnerState(rec.ID)
		return status == string(svcrun.StatusRunning)
	})
}

// Open on a windowless background service opens its HTML file in the browser
// (rather than refusing because there is no app window), and refuses cleanly
// when the HTML file is missing.
func TestWindowlessServiceAppOpenOpensTheHTMLFile(t *testing.T) {
	a, _, _ := htmlFileAppsTestApp(t)
	var openedURL string
	a.rt.launchBrowser = func(u string) error { openedURL = u; return nil }
	const declaration = `{"window":"none","can":["files"],"provides":{"name":"local-search","summary":"Find your notes.","ops":{"find":{"label":"Find"}}}}`
	rec := installBridgeService(t, a, "local-search", declaration, bridgeServiceCode)

	if refusal := a.runEffect(context.Background(), appcore.Effect{Type: "app.open", DocumentID: rec.ID}); refusal != nil {
		t.Fatalf("app.open on windowless service refused: %+v", refusal)
	}
	if openedURL == "" {
		t.Fatal("app.open on windowless service did not open the HTML file in the browser")
	}

	if err := os.Remove(rec.DocumentPath); err != nil {
		t.Fatal(err)
	}
	refusal := a.runEffect(context.Background(), appcore.Effect{Type: "app.open", DocumentID: rec.ID})
	if refusal == nil || refusal.Code != appcore.RefuseFileMissing {
		t.Fatalf("app.open with missing HTML file = %+v, want %q", refusal, appcore.RefuseFileMissing)
	}
}

// Settings words a service's summary and ops from its declaration, whether or
// not its runner has started.
func TestInstalledServiceFactsCarrySummaryAndOps(t *testing.T) {
	a, _, _ := htmlFileAppsTestApp(t)
	const declaration = `{"window":"none","can":["files"],"provides":{"name":"local-search","summary":"Find your notes.","ops":{"slow":{"label":"Slow"},"find":{"label":"Find","args":{"q":{"type":"string"}}}}}}`
	rec := installBridgeService(t, a, "local-search", declaration, bridgeServiceCode)

	facts := a.installedAppFacts()
	if len(facts) != 1 {
		t.Fatalf("facts = %+v, want one app", facts)
	}
	got := facts[0]
	if got.ID != rec.ID || !got.Windowless {
		t.Fatalf("fact = %+v, want the windowless service", got)
	}
	if got.ServiceSummary != "Find your notes." || !slices.Equal(got.ServiceOps, []string{"Find", "Slow"}) {
		t.Fatalf("service summary/ops = %q/%v, want the declaration's", got.ServiceSummary, got.ServiceOps)
	}
	if got.ServiceStatus != string(svcrun.StatusStopped) {
		t.Fatalf("service status = %q, want stopped with no runner", got.ServiceStatus)
	}
}

// TestServiceCallsAreRefusedQuietlyWhileAppsAreOff: with "Allow HTML file
// apps" off, a browser tab's describe and invoke of an installed service both
// fail with unavailable before any question or grant. Bug that fails it: a
// describe that still answers, or an invoke that asks about a caller and saves
// a grant before failing later.
func TestServiceCallsAreRefusedQuietlyWhileAppsAreOff(t *testing.T) {
	a, _, _ := htmlFileAppsTestApp(t)
	installBridgeService(t, a, "bridge-search", bridgeServiceDeclaration, bridgeServiceCode)
	page := filepath.Join(a.rt.home, "caller.html")
	writeCaller(t, page)
	value, _ := json.Marshal(false)
	if refusal := a.setPreference(appcore.Effect{Key: "htmlFileApps", Value: value}); refusal != nil {
		t.Fatalf("turning apps off: %+v", refusal)
	}

	reply := describeService(t, a, pageRef(page, ""), "local-search")
	if reply["ok"] != false || reply["code"] != "unavailable" {
		t.Fatalf("describe with apps off = %v, want unavailable", reply)
	}
	done := make(chan map[string]any, 1)
	go func() {
		done <- rawServiceCall(a, pageRef(page, ""), map[string]any{"type": "invoke", "id": "0123456789abcdef",
			"service": "local-search", "op": "find", "args": map[string]any{}})
	}()
	select {
	case reply := <-done:
		if reply["ok"] != false || reply["code"] != "unavailable" {
			t.Fatalf("invoke with apps off = %v, want unavailable", reply)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("invoke with apps off asked a question instead of refusing")
	}
	noQuestion(t, a)
}
