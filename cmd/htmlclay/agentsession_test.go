//go:build darwin || linux

package main

import (
	"context"
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/panphora/htmlclay/internal/config"
	"github.com/panphora/htmlclay/internal/pagecall"
	"github.com/panphora/htmlclay/internal/platform"
	"github.com/panphora/htmlclay/internal/sessionbind"
	"github.com/panphora/htmlclay/internal/sessions"
	"github.com/panphora/htmlclay/internal/tier"
)

const (
	agentTestSessionID = "3f2504e0-4f89-41d3-9a0c-0305e82c3301"
	agentOtherSession  = "9c858901-8a57-4791-81fe-4c455b099bc9"
)

// agentSendAnswer is one Send to Agent answer, as the page reads it.
type agentSendAnswer struct {
	OK      bool   `json:"ok"`
	Code    string `json:"code"`
	Message string `json:"message"`
	Via     string `json:"via"`
	Target  string `json:"target"`
	Busy    bool   `json:"busy"`
}

// fakeRelay records what Send to Agent asked it to deliver.
type fakeRelay struct {
	mu     sync.Mutex
	texts  []string
	target []sessions.Session
	err    error
	gate   chan struct{}
	entred chan struct{}
}

func (f *fakeRelay) Deliver(ctx context.Context, s sessions.Session, text string) (sessions.Delivery, error) {
	f.mu.Lock()
	gate, entered := f.gate, f.entred
	f.mu.Unlock()
	if entered != nil {
		select {
		case entered <- struct{}{}:
		default:
		}
	}
	if gate != nil {
		select {
		case <-gate:
		case <-ctx.Done():
			return sessions.Delivery{}, ctx.Err()
		}
	}
	f.mu.Lock()
	f.texts = append(f.texts, text)
	f.target = append(f.target, s)
	err := f.err
	f.mu.Unlock()
	if err != nil {
		return sessions.Delivery{}, err
	}
	return sessions.Delivery{Via: "message", Target: sessions.LabelFor(s.Kind)}, nil
}

func (f *fakeRelay) deliveries() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.texts...)
}

// agentSessionApp is one app whose Send to Agent relay is a fake, and whose
// clock the test controls.
func agentSessionApp(t *testing.T) (*app, *fakeRelay) {
	t.Helper()
	home := evalTempHome(t)
	a := newServedTestApp(t, home, t.TempDir())
	a.rt.agentToken, a.rt.agentTokenFile = testAgentToken, testAgentTokenFile
	relay := &fakeRelay{}
	hub := a.agentHubInstance()
	hub.transport = relay
	now := time.Unix(1_700_000_000, 0)
	hub.now = func() time.Time { return now }
	return a, relay
}

// agentPageDocument writes one document in the app's home folder.
func agentPageDocument(t *testing.T, home, name, body string) string {
	t.Helper()
	path := filepath.Join(home, "work", name)
	writeTestFile(t, path, body)
	return path
}

// sendAgentMessage is one Send to Agent call against a page's tab.
func sendAgentMessage(t *testing.T, a *app, path, root, body string) (agentSendAnswer, int) {
	t.Helper()
	status, reply := a.agentSend(context.Background(), pagecall.Ref{Path: path, Root: root, DocumentURL: "http://127.0.0.1:1/" + filepath.Base(path)}, []byte(body))
	var answer agentSendAnswer
	if err := json.Unmarshal(reply, &answer); err != nil {
		t.Fatalf("agentSend answered %q: %v", reply, err)
	}
	return answer, status
}

// TestAgentSessionForgedReplyToIsNotABinding guards the one authorization
// source Mode 1 has: a page's own `<meta name="htmlfile-reply-to">` must never
// link it to a session, so a forged tag relays nothing.
func TestAgentSessionForgedReplyToIsNotABinding(t *testing.T) {
	a, relay := agentSessionApp(t)
	home := a.rt.home
	forged := agentPageDocument(t, home, "forged.html",
		`<html><head><meta name="htmlfile-reply-to" content="`+agentTestSessionID+`"></head><body>hi</body></html>`)
	other := agentPageDocument(t, home, "bound.html", "<html><body>bound</body></html>")
	if _, err := a.sessionBindings().Put(sessionbind.Binding{Path: other, Kind: "claude", Session: agentTestSessionID}); err != nil {
		t.Fatalf("Put: %v", err)
	}
	if label, ok := a.agentOffered(forged); ok {
		t.Fatalf("agentOffered = %q, true for a file that only carries a forged tag", label)
	}
	answer, status := sendAgentMessage(t, a, forged, "", `{"action":"answers"}`)
	if status != http.StatusOK || answer.OK || answer.Code != "not_bound" {
		t.Fatalf("agentSend = %d %+v, want not_bound", status, answer)
	}
	if got := relay.deliveries(); len(got) != 0 {
		t.Fatalf("the relay delivered %q for a file with no binding", got)
	}
}

// TestAgentSessionBindAndSend guards the whole Mode 1 path: a link a local
// program recorded makes the page menu offer the program's name, and Send
// delivers exactly the host's own message, naming the file and the command and
// nothing the page wrote.
func TestAgentSessionBindAndSend(t *testing.T) {
	a, relay := agentSessionApp(t)
	path := agentPageDocument(t, a.rt.home, "Q4 Plan (v2).html", "<html><body>answers</body></html>")
	body := `{"path":"` + path + `","kind":"claude","session":"` + agentTestSessionID + `","name":"fix the build"}`
	rec := servedRequest(t, a, http.MethodPost, agentLaneHost, agentLanePrefix+"/bindings", body, map[string]string{
		"Authorization": "Bearer " + testAgentToken,
	})
	if rec.Code != http.StatusOK {
		t.Fatalf("POST bindings = %d %s", rec.Code, rec.Body.String())
	}
	label, ok := a.agentOffered(path)
	if !ok || label != "Claude Code" {
		t.Fatalf("agentOffered = %q %v, want Claude Code", label, ok)
	}
	answer, status := sendAgentMessage(t, a, path, "", `{"mode":"notify","action":"answers"}`)
	if status != http.StatusOK || !answer.OK || answer.Via != "message" || answer.Target != "Claude Code" {
		t.Fatalf("agentSend = %d %+v, want a message delivery", status, answer)
	}
	got := relay.deliveries()
	if len(got) != 1 {
		t.Fatalf("the relay delivered %q, want one message", got)
	}
	msg := got[0]
	if !strings.Contains(msg, path) {
		t.Fatalf("message = %q, want the file's path", msg)
	}
	if !strings.Contains(msg, "htmlfile collect "+shellQuote(path)) {
		t.Fatalf("message = %q, want the shell-quoted command naming the file", msg)
	}
	if strings.Contains(msg, "fix the build") {
		t.Fatalf("message = %q, want nothing the binding's name says", msg)
	}
	if _, err := os.Stat(filepath.Join(a.rt.configDir, "agent", "activity.jsonl")); err != nil {
		t.Fatalf("the activity log was not written: %v", err)
	}
}

// TestAgentSessionDownloadAfterBindRefused guards the mark a binding records:
// once the file becomes a download, the link stops offering and relaying.
func TestAgentSessionDownloadAfterBindRefused(t *testing.T) {
	a, relay := agentSessionApp(t)
	path := agentPageDocument(t, a.rt.home, "late.html", "<html><body>late</body></html>")
	if _, err := a.sessionBindings().Put(sessionbind.Binding{Path: path, Kind: "claude", Session: agentTestSessionID}); err != nil {
		t.Fatalf("Put: %v", err)
	}
	if _, ok := a.agentOffered(path); !ok {
		t.Fatal("agentOffered refused a file the person made")
	}
	markDownloaded(t, path)
	if label, ok := a.agentOffered(path); ok {
		t.Fatalf("agentOffered = %q, true after the file became a download", label)
	}
	answer, _ := sendAgentMessage(t, a, path, "", `{}`)
	if answer.OK {
		t.Fatalf("agentSend = %+v, want a refusal after the file became a download", answer)
	}
	if got := relay.deliveries(); len(got) != 0 {
		t.Fatalf("the relay delivered %q for a file that became a download", got)
	}
}

// TestAgentSessionStaleMarkClearsBinding guards the binding whose recorded
// mark no longer matches the file's: it is cleared, not used.
func TestAgentSessionStaleMarkClearsBinding(t *testing.T) {
	a, relay := agentSessionApp(t)
	path := agentPageDocument(t, a.rt.home, "stale.html", "<html><body>stale</body></html>")
	stored, err := a.sessionBindings().Put(sessionbind.Binding{Path: path, Kind: "claude", Session: agentTestSessionID, Mark: "mark-from-before"})
	if err != nil {
		t.Fatalf("Put: %v", err)
	}
	answer, status := sendAgentMessage(t, a, path, "", `{}`)
	if status != http.StatusOK || answer.OK || answer.Code != "not_bound" {
		t.Fatalf("agentSend = %d %+v, want not_bound", status, answer)
	}
	if _, ok := a.sessionBindings().ForPath(path); ok {
		t.Fatalf("the binding %s survived a mark it no longer matches", stored.ID)
	}
	if got := relay.deliveries(); len(got) != 0 {
		t.Fatalf("the relay delivered %q, want nothing", got)
	}
}

// TestAgentSessionFolderAndSharedRefusals guards the two folders Mode 1 must
// not relay from: a served folder holding a download the person never
// vouched for, and a folder whose shared switch is on.
func TestAgentSessionFolderAndSharedRefusals(t *testing.T) {
	t.Run("a downloaded sibling refuses the folder", func(t *testing.T) {
		a, relay := agentSessionApp(t)
		folder := filepath.Join(a.rt.home, "notes")
		path := filepath.Join(folder, "index.html")
		writeTestFile(t, path, "<html><body>index</body></html>")
		writeTestFile(t, filepath.Join(folder, "arrived.html"), "<html><body>arrived</body></html>")
		markDownloaded(t, filepath.Join(folder, "arrived.html"))
		if _, refusal, err := a.serveFolder(folder, "notes"); err != nil || refusal != nil {
			t.Fatalf("serveFolder: refusal=%+v err=%v", refusal, err)
		}
		if _, err := a.sessionBindings().Put(sessionbind.Binding{Path: path, Kind: "claude", Session: agentTestSessionID}); err != nil {
			t.Fatalf("Put: %v", err)
		}
		answer, _ := sendAgentMessage(t, a, path, folder, `{}`)
		if answer.OK || answer.Code != "folder_downloads" {
			t.Fatalf("agentSend = %+v, want folder_downloads", answer)
		}
		if got := relay.deliveries(); len(got) != 0 {
			t.Fatalf("the relay delivered %q from a folder holding a download", got)
		}
	})

	t.Run("a shared folder refuses the link and the send", func(t *testing.T) {
		a, relay := agentSessionApp(t)
		folder := filepath.Join(a.rt.home, "team")
		path := filepath.Join(folder, "index.html")
		writeTestFile(t, path, "<html><body>team</body></html>")
		if err := a.rt.cfg.SetShared(folder, "Dropbox", true, platform.DirIdentity); err != nil {
			t.Fatalf("SetShared: %v", err)
		}
		body := `{"path":"` + path + `","kind":"claude","session":"` + agentTestSessionID + `"}`
		rec := servedRequest(t, a, http.MethodPost, agentLaneHost, agentLanePrefix+"/bindings", body, map[string]string{
			"Authorization": "Bearer " + testAgentToken,
		})
		if rec.Code != http.StatusForbidden {
			t.Fatalf("POST bindings in a shared folder = %d %s, want 403", rec.Code, rec.Body.String())
		}
		if _, err := a.sessionBindings().Put(sessionbind.Binding{Path: path, Kind: "claude", Session: agentTestSessionID}); err != nil {
			t.Fatalf("Put: %v", err)
		}
		if label, ok := a.agentOffered(path); ok {
			t.Fatalf("agentOffered = %q, true in a shared folder", label)
		}
		answer, _ := sendAgentMessage(t, a, path, folder, `{}`)
		if answer.OK || answer.Code != "shared_folder" {
			t.Fatalf("agentSend = %+v, want shared_folder", answer)
		}
		if got := relay.deliveries(); len(got) != 0 {
			t.Fatalf("the relay delivered %q from a shared folder", got)
		}
	})
}

// TestAgentSessionRelayBlocked guards live sync: a bound file must refuse a
// relayed snapshot while the link stands, and allow it again once the link is
// cleared.
func TestAgentSessionRelayBlocked(t *testing.T) {
	a, _ := agentSessionApp(t)
	folder := filepath.Join(a.rt.home, "notes")
	path := filepath.Join(folder, "index.html")
	writeTestFile(t, path, "<html><body>index</body></html>")
	served, refusal, err := a.serveFolder(folder, "notes")
	if err != nil || refusal != nil {
		t.Fatalf("serveFolder: refusal=%+v err=%v", refusal, err)
	}
	core, ok := a.served.Wire(served.ID)
	if !ok {
		t.Fatal("the served folder has no wire")
	}
	if core.RelayBlocked(path) {
		t.Fatal("an unbound document is blocked")
	}
	if _, err := a.sessionBindings().Put(sessionbind.Binding{Path: path, Kind: "claude", Session: agentTestSessionID}); err != nil {
		t.Fatalf("Put: %v", err)
	}
	if !core.RelayBlocked(path) {
		t.Fatal("a bound document is not RelayBlocked, so another tab could push a snapshot into it")
	}
	if !core.RelayBlockedFor(path, []byte("<html></html>")) {
		t.Fatal("a bound document is not RelayBlockedFor its new bytes")
	}
	ran := false
	if core.WhileRelayAllowed(path, func() { ran = true }) {
		t.Fatal("WhileRelayAllowed ran for a bound document")
	}
	if ran {
		t.Fatal("WhileRelayAllowed ran fn for a bound document")
	}
	if _, err := a.sessionBindings().DeletePath(path); err != nil {
		t.Fatalf("DeletePath: %v", err)
	}
	if core.RelayBlocked(path) {
		t.Fatal("the document stayed blocked after its link was cleared")
	}
	if !core.WhileRelayAllowed(path, func() { ran = true }) || !ran {
		t.Fatal("WhileRelayAllowed refused an unbound document")
	}
}

// TestAgentSessionSingleFlight guards the dedupe: two sends of the same file at
// once reach the agent once, and both tabs are told it worked.
func TestAgentSessionSingleFlight(t *testing.T) {
	a, relay := agentSessionApp(t)
	path := agentPageDocument(t, a.rt.home, "dbl.html", "<html><body>dbl</body></html>")
	if _, err := a.sessionBindings().Put(sessionbind.Binding{Path: path, Kind: "claude", Session: agentTestSessionID}); err != nil {
		t.Fatalf("Put: %v", err)
	}
	relay.mu.Lock()
	relay.gate = make(chan struct{})
	relay.entred = make(chan struct{}, 4)
	relay.mu.Unlock()

	var wg sync.WaitGroup
	answers := make([]agentSendAnswer, 4)
	for i := range answers {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			answers[i], _ = sendAgentMessage(t, a, path, "", `{}`)
		}(i)
	}
	select {
	case <-relay.entred:
	case <-time.After(5 * time.Second):
		t.Fatal("the first send never reached the relay")
	}
	// Let the other 3 concurrent waiters join the in-flight relay before opening the gate.
	time.Sleep(30 * time.Millisecond)
	close(relay.gate)
	wg.Wait()
	for i, answer := range answers {
		if !answer.OK {
			t.Fatalf("send %d = %+v, want all 4 coalesced tabs told it worked (burning 1 burst slot, not 4)", i, answer)
		}
	}
	if got := relay.deliveries(); len(got) != 1 {
		t.Fatalf("the relay delivered %d messages, want exactly 1", len(got))
	}
}

// TestAgentSessionTabCloseDoesNotKillRelay guards tab close after pressing Send:
// cancelling the caller's request context must not abort the in-flight relay.
func TestAgentSessionTabCloseDoesNotKillRelay(t *testing.T) {
	a, relay := agentSessionApp(t)
	path := agentPageDocument(t, a.rt.home, "close.html", "<html><body>close</body></html>")
	if _, err := a.sessionBindings().Put(sessionbind.Binding{Path: path, Kind: "claude", Session: agentTestSessionID}); err != nil {
		t.Fatalf("Put: %v", err)
	}
	relay.mu.Lock()
	relay.gate = make(chan struct{})
	relay.entred = make(chan struct{}, 2)
	relay.mu.Unlock()

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		a.agentSend(ctx, pagecall.Ref{Path: path, DocumentURL: "http://127.0.0.1:1/close.html"}, []byte(`{}`))
		close(done)
	}()
	select {
	case <-relay.entred:
	case <-time.After(5 * time.Second):
		t.Fatal("relay never started")
	}
	cancel()
	<-done
	close(relay.gate)
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if len(relay.deliveries()) == 1 {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("relay deliveries = %d after tab close, want 1 completed delivery", len(relay.deliveries()))
}

// TestAgentSessionClaimedDownloadCanBind guards "This File Is Mine": a downloaded
// file explicitly claimed by the user becomes bindable while storing its mark.
func TestAgentSessionClaimedDownloadCanBind(t *testing.T) {
	a, relay := agentSessionApp(t)
	path := agentPageDocument(t, a.rt.home, "claimed.html", "<html><body>claimed</body></html>")
	markDownloaded(t, path)
	if err := a.claimDocument(path); err != nil {
		t.Fatalf("claimDocument: %v", err)
	}
	body := `{"path":"` + path + `","kind":"claude","session":"` + agentTestSessionID + `"}`
	rec := servedRequest(t, a, http.MethodPost, agentLaneHost, agentLanePrefix+"/bindings", body, map[string]string{
		"Authorization": "Bearer " + testAgentToken,
	})
	if rec.Code != http.StatusOK {
		t.Fatalf("POST bindings for claimed file = %d %s, want 200", rec.Code, rec.Body.String())
	}
	stored, ok := a.sessionBindings().ForPath(path)
	if !ok || stored.Mark == "" {
		t.Fatalf("binding = %+v %v, want non-empty Mark for claimed download", stored, ok)
	}
	answer, _ := sendAgentMessage(t, a, path, "", `{}`)
	if !answer.OK || len(relay.deliveries()) != 1 {
		t.Fatalf("agentSend for claimed file = %+v deliveries=%d, want ok and 1 delivery", answer, len(relay.deliveries()))
	}
}

// TestAgentSessionRateLimit guards the send limit: a page cannot flood an agent
// session, and the refusal names the reason.
func TestAgentSessionRateLimit(t *testing.T) {
	a, relay := agentSessionApp(t)
	path := agentPageDocument(t, a.rt.home, "rapid.html", "<html><body>rapid</body></html>")
	if _, err := a.sessionBindings().Put(sessionbind.Binding{Path: path, Kind: "claude", Session: agentTestSessionID}); err != nil {
		t.Fatalf("Put: %v", err)
	}
	for i := 0; i < 3; i++ {
		if answer, _ := sendAgentMessage(t, a, path, "", `{}`); !answer.OK {
			t.Fatalf("send %d = %+v, want it taken", i, answer)
		}
	}
	answer, _ := sendAgentMessage(t, a, path, "", `{}`)
	if answer.OK || answer.Code != "rate_limited" {
		t.Fatalf("the fourth send = %+v, want rate_limited", answer)
	}
	if got := relay.deliveries(); len(got) != 3 {
		t.Fatalf("the relay delivered %d messages, want 3", len(got))
	}
}

// TestSessionCLIBindsAndUnbinds guards `hyperclay session bind`: it trusts the
// file and writes the link the running app reads, and `unbind` clears it.
func TestSessionCLIBindsAndUnbinds(t *testing.T) {
	a, _ := agentSessionApp(t)
	path := agentPageDocument(t, a.rt.home, "cli.html", "<html><body><script>console.log('cli')</script></body></html>")
	var stdout, stderr strings.Builder
	code := runSession(a.rt.configDir, []string{"bind", path,
		"--kind", "claude", "--session", agentTestSessionID, "--name", "cli link",
	}, &stdout, &stderr)
	if code != trustExitOK {
		t.Fatalf("session bind = %d, stderr %s", code, stderr.String())
	}
	if !strings.Contains(stdout.String(), path+" -> claude:"+agentTestSessionID) {
		t.Fatalf("session bind printed %q, want the file and its session", stdout.String())
	}
	store, _, err := tier.Open(filepath.Join(a.rt.configDir, "trust"))
	if err != nil {
		t.Fatalf("open the trust record: %v", err)
	}
	if _, trusted := store.PathTrust(path); !trusted {
		t.Fatal("session bind did not trust the file it linked")
	}
	if _, code, parts, err := trustTarget(path); err == nil && parts > 0 && store.CodeTrusted(code) {
		t.Fatal("session bind wrote global CodeTrusted instead of path-only trust")
	}
	if _, ok := a.sessionBindings().ForPath(path); !ok {
		t.Fatal("the running app does not see the link the command line wrote")
	}
	stdout.Reset()
	if code := runSession(a.rt.configDir, []string{"unbind", path}, &stdout, &stderr); code != trustExitOK {
		t.Fatalf("session unbind = %d, stderr %s", code, stderr.String())
	}
	if _, ok := a.sessionBindings().ForPath(path); ok {
		t.Fatal("the link survived session unbind")
	}

	// session bind must refuse shared folders (written to configDir/config.json).
	sharedDir := filepath.Join(a.rt.home, "shared-cli")
	sharedPath := filepath.Join(sharedDir, "q.html")
	writeTestFile(t, sharedPath, "<html><body><script>1</script></body></html>")
	cliCfg, _, err := config.LoadFrom(filepath.Dir(a.rt.configDir), platform.DirIdentity)
	if err != nil {
		t.Fatalf("LoadFrom: %v", err)
	}
	if err := cliCfg.SetShared(sharedDir, "Dropbox", true, platform.DirIdentity); err != nil {
		t.Fatalf("SetShared: %v", err)
	}
	if err := cliCfg.Save(); err != nil {
		t.Fatalf("cfg.Save: %v", err)
	}
	stdout.Reset()
	stderr.Reset()
	if code := runSession(a.rt.configDir, []string{"bind", sharedPath, "--kind", "claude", "--session", agentTestSessionID}, &stdout, &stderr); code == trustExitOK {
		t.Fatalf("session bind accepted a file in a shared folder; stdout=%s", stdout.String())
	}

	dl := agentPageDocument(t, a.rt.home, "dl.html", "<html><body><script>console.log(1)</script></body></html>")
	markDownloaded(t, dl)
	stdout.Reset()
	stderr.Reset()
	if code := runSession(a.rt.configDir, []string{"bind", dl, "--kind", "claude", "--session", agentTestSessionID}, &stdout, &stderr); code == trustExitOK {
		t.Fatalf("session bind accepted a downloaded file; stdout=%s", stdout.String())
	}
	store, _, err = tier.Open(filepath.Join(a.rt.configDir, "trust"))
	if err != nil {
		t.Fatalf("reopen trust record: %v", err)
	}
	if _, trusted := store.PathTrust(dl); trusted {
		t.Fatal("session bind trusted a downloaded file before refusing it")
	}
}
