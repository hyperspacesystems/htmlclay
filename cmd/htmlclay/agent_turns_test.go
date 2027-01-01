//go:build darwin || linux

package main

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/panphora/htmlclay/internal/agentturns"
	"github.com/panphora/htmlclay/internal/appcore"
	"github.com/panphora/htmlclay/internal/platform"
	"github.com/panphora/htmlclay/internal/sessionbind"
	"github.com/panphora/htmlclay/internal/sessions"
	"github.com/panphora/htmlclay/internal/wire"
)

// fakeSource is one agent program's sessions, as discovery would list them.
type fakeSource struct {
	kind     sessions.Kind
	sessions []sessions.Session
}

func (f *fakeSource) Kind() sessions.Kind { return f.kind }

func (f *fakeSource) List(ctx context.Context) ([]sessions.Session, error) {
	return append([]sessions.Session(nil), f.sessions...), nil
}

func (f *fakeSource) Get(ctx context.Context, id string) (sessions.Session, bool) {
	for _, s := range f.sessions {
		if s.ID == id {
			return s, true
		}
	}
	return sessions.Session{}, false
}

// turnFixture is one app with a document it may send to agent sessions, one
// fake live session, and a relay that records what a turn delivers.
type turnFixture struct {
	app   *app
	relay *fakeRelay
	path  string
	root  string
}

// newTurnFixture builds the fixture on the lane's trusted-folder document: it is
// one this person made, in a folder Hyperclay Desktop serves, so the gate admits it.
func newTurnFixture(t *testing.T) *turnFixture {
	t.Helper()
	base := newAgentLaneFixture(t)
	relay := &fakeRelay{}
	hub := base.app.agentHubInstance()
	hub.transport = relay
	hub.sources[sessions.KindClaude] = &fakeSource{kind: sessions.KindClaude, sessions: []sessions.Session{{
		Kind: sessions.KindClaude,
		ID:   agentTestSessionID,
		Name: "the Q4 page",
		Cwd:  filepath.Join(base.app.rt.home, "somewhere", "deep"),
		Live: true,
	}}}
	base.app.agentTurns().SetSettleWindow(30 * time.Millisecond)
	return &turnFixture{app: base.app, relay: relay, path: base.trusted, root: filepath.Dir(base.trusted)}
}

// listSessions asks the host what a page's Cmd+J bar would show for path.
func (f *turnFixture) listSessions(t *testing.T, path, root string) agentturns.ListResult {
	t.Helper()
	answer, err := f.app.ListAgentSessions(context.Background(), path, root, "http://proj.localhost:24190/page.html")
	if err != nil {
		t.Fatalf("ListAgentSessions: %v", err)
	}
	list, ok := answer.(agentturns.ListResult)
	if !ok {
		t.Fatalf("ListAgentSessions answered %T, want a list", answer)
	}
	return list
}

// startTurn runs one turn in the background and answers the channel its result
// arrives on.
func (f *turnFixture) startTurn(t *testing.T, handle, comment, element string) <-chan turnOutcome {
	t.Helper()
	out := make(chan turnOutcome, 1)
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	go func() {
		res, err := f.app.RunAgentSessionTurn(ctx, wire.SessionTurnRequest{
			Document:      f.path,
			SessionHandle: handle,
			Tag:           "h1",
			ElementHTML:   element,
			Comment:       comment,
		}, nil)
		out <- turnOutcome{res: res, err: err}
	}()
	return out
}

type turnOutcome struct {
	res wire.SessionTurnResult
	err error
}

// waitDelivered waits until the fake relay took at least want messages and
// answers the latest one.
func (f *turnFixture) waitDelivered(t *testing.T) string {
	return f.waitDeliveredCount(t, 1)
}

func (f *turnFixture) waitDeliveredCount(t *testing.T, want int) string {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if got := f.relay.deliveries(); len(got) >= want {
			return got[len(got)-1]
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatalf("expected %d relayed messages, got %d", want, len(f.relay.deliveries()))
	return ""
}

// runningTurn answers the one turn in flight.
func (f *turnFixture) runningTurn(t *testing.T) agentturns.RunningTurn {
	t.Helper()
	running := f.app.agentTurns().Running()
	if len(running) != 1 {
		t.Fatalf("Running now lists %d turns, want one", len(running))
	}
	return running[0]
}

// outcome waits for a turn to answer.
func outcome(t *testing.T, ch <-chan turnOutcome) turnOutcome {
	t.Helper()
	select {
	case got := <-ch:
		return got
	case <-time.After(5 * time.Second):
		t.Fatal("the turn never finished")
		return turnOutcome{}
	}
}

// TestAgentSessionTurnListKeepsOthersSessionsPrivate guards what a page may learn
// from Cmd+J: handles it can use, and nothing that names a session elsewhere.
func TestAgentSessionTurnListKeepsOthersSessionsPrivate(t *testing.T) {
	fx := newTurnFixture(t)
	list := fx.listSessions(t, fx.path, fx.root)
	if !list.Enabled || len(list.Sessions) != 1 {
		t.Fatalf("list = %+v, want one session", list)
	}
	encoded, err := json.Marshal(list)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	for _, secret := range []string{agentTestSessionID, "somewhere/deep", fx.app.rt.home} {
		if strings.Contains(string(encoded), secret) {
			t.Fatalf("the list a page reads carries %q: %s", secret, encoded)
		}
	}
}

// TestAgentSessionTurnListIsEmptyForADownload guards the file Hyperclay Desktop did not
// make: it is told nothing about any session, and no question is raised.
func TestAgentSessionTurnListIsEmptyForADownload(t *testing.T) {
	fx := newTurnFixture(t)
	downloaded := filepath.Join(fx.root, "arrived.html")
	writeTestFile(t, downloaded, "<!doctype html><html><body>arrived</body></html>")
	markDownloaded(t, downloaded)
	list := fx.listSessions(t, downloaded, fx.root)
	if list.Enabled || list.Bound != nil || list.Sessions == nil || len(list.Sessions) != 0 {
		t.Fatalf("list for a download = %+v, want enabled false and no sessions", list)
	}
}

// TestAgentSessionTurnListIsEmptyInASharedFolder guards the folder someone else
// can change: no session is listed there either.
func TestAgentSessionTurnListIsEmptyInASharedFolder(t *testing.T) {
	fx := newTurnFixture(t)
	if err := fx.app.rt.cfg.SetShared(fx.root, "Dropbox", true, platform.DirIdentity); err != nil {
		t.Fatalf("SetShared: %v", err)
	}
	list := fx.listSessions(t, fx.path, fx.root)
	if list.Enabled || len(list.Sessions) != 0 {
		t.Fatalf("list in a shared folder = %+v, want no sessions", list)
	}
}

// TestAgentSessionTurnNeverTakesARawSessionId guards the one way in: only a
// handle minted for this file names a session.
func TestAgentSessionTurnNeverTakesARawSessionId(t *testing.T) {
	fx := newTurnFixture(t)
	// The handles exist, so a raw id could only be refused by the lookup itself.
	if list := fx.listSessions(t, fx.path, fx.root); len(list.Sessions) != 1 {
		t.Fatalf("the fixture lists %d sessions, want one", len(list.Sessions))
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	_, err := fx.app.RunAgentSessionTurn(ctx, wire.SessionTurnRequest{
		Document:      fx.path,
		SessionHandle: agentTestSessionID,
		Comment:       "make it bigger",
	}, nil)
	if err == nil || !strings.Contains(err.Error(), "no longer available") {
		t.Fatalf("a raw session id answered %v, want the stale-handle refusal", err)
	}
	if got := fx.relay.deliveries(); len(got) != 0 {
		t.Fatalf("the relay delivered %q for a raw session id", got)
	}
}

// TestAgentSessionTurnIsPrivateAndCompletesFromTheLane guards the whole Mode 2
// path: the instruction and the element stay in a 0600 envelope, the relayed
// message names only the paths, the lane's own save ends the watch, and the
// version recorded before the turn puts the file back.
func TestAgentSessionTurnIsPrivateAndCompletesFromTheLane(t *testing.T) {
	fx := newTurnFixture(t)
	before, err := os.ReadFile(fx.path)
	if err != nil {
		t.Fatalf("read: %v", err)
	}
	const secret = "make the heading say zebra"
	const element = "<h1>secret heading</h1>"
	list := fx.listSessions(t, fx.path, fx.root)
	done := fx.startTurn(t, list.Sessions[0].Handle, secret, element)

	msg := fx.waitDelivered(t)
	if strings.Contains(msg, "zebra") || strings.Contains(msg, "secret heading") {
		t.Fatalf("the relayed message carries what the page wrote: %q", msg)
	}
	if !strings.Contains(msg, fx.path) {
		t.Fatalf("the relayed message does not name the file: %q", msg)
	}
	if strings.Contains(msg, "htmlfile collect") {
		t.Fatalf("the relayed message carries a page-chosen command: %q", msg)
	}
	turn := fx.runningTurn(t)

	envelopePath := filepath.Join(fx.app.rt.configDir, "agent", "turns", turn.TurnID+".json")
	info, err := os.Stat(envelopePath)
	if err != nil {
		t.Fatalf("the turn has no envelope: %v", err)
	}
	if perm := info.Mode().Perm(); perm != 0o600 {
		t.Fatalf("the envelope is %o, want 0600", perm)
	}
	raw, err := os.ReadFile(envelopePath)
	if err != nil {
		t.Fatalf("read envelope: %v", err)
	}
	var envelope agentturns.Envelope
	if err := json.Unmarshal(raw, &envelope); err != nil {
		t.Fatalf("the envelope is not JSON: %v", err)
	}
	if envelope.Instruction != secret || envelope.OperationID != "session-turn:"+turn.TurnID {
		t.Fatalf("the envelope = %+v, want this turn's instruction and operation", envelope)
	}
	if _, err := os.Stat(envelope.ElementHTMLPath); err != nil {
		t.Fatalf("the element is not in a file of its own: %v", err)
	}

	// The agent lane writes through Hyperclay Desktop's real DocumentAccess, which
	// triggers NotifyFileUpdated("agent-lane") and settles after the quiet window.
	access, err := fx.app.documentAccess(fx.path)
	if err != nil {
		t.Fatalf("documentAccess: %v", err)
	}
	_, curEtag, err := access.Read(context.Background())
	if err != nil {
		t.Fatalf("Read: %v", err)
	}
	agentHTML := []byte(strings.Replace(string(before), "</body>", "<p>edited by the agent</p></body>", 1))
	agent := agentAccess{access: access, app: fx.app, path: fx.path}
	saveRes, err := agent.Save(context.Background(), agentHTML, curEtag, "session-turn:"+turn.TurnID)
	if err != nil || !saveRes.Changed {
		t.Fatalf("agent.Save: res=%+v err=%v", saveRes, err)
	}
	got := outcome(t, done)
	if got.err != nil {
		t.Fatalf("the turn failed: %v", got.err)
	}
	if got.res.Mode != "session" || got.res.TurnID != turn.TurnID || !got.res.UndoAvailable {
		t.Fatalf("the turn answered %+v", got.res)
	}
	if _, err := os.Stat(envelopePath); !os.IsNotExist(err) {
		t.Fatalf("the envelope outlived the turn: %v", err)
	}

	if err := fx.app.UndoAgentSessionTurn(context.Background(), fx.path, turn.TurnID); err != nil {
		t.Fatalf("undo: %v", err)
	}
	restored, err := os.ReadFile(fx.path)
	if err != nil {
		t.Fatalf("read restored: %v", err)
	}
	if string(restored) != string(before) {
		t.Fatalf("undo left %q, want the version from before the turn", restored)
	}
}

// TestAgentSessionTurnUndoProtectsTabEditsAndRefusesStaleRestore guards B1 and B2:
// typing in the tab while the agent thinks survives Undo, typing after the agent
// writes disables Undo, and a post-completion edit refuses Undo with ErrStale.
func TestAgentSessionTurnUndoProtectsTabEditsAndRefusesStaleRestore(t *testing.T) {
	fx := newTurnFixture(t)
	list := fx.listSessions(t, fx.path, fx.root)
	done := fx.startTurn(t, list.Sessions[0].Handle, "restyle header", "")
	fx.waitDelivered(t)
	turn := fx.runningTurn(t)

	// User fixes a typo while the agent is still thinking.
	before, _ := os.ReadFile(fx.path)
	userTyped := []byte(strings.Replace(string(before), "</body>", "<p>user typo fix</p></body>", 1))
	writeTestFile(t, fx.path, string(userTyped))
	fx.app.documentSaved(fx.path, userTyped)

	// Agent now saves its edit on disk via the lane.
	access, err := fx.app.documentAccess(fx.path)
	if err != nil {
		t.Fatalf("documentAccess: %v", err)
	}
	_, curEtag, err := access.Read(context.Background())
	if err != nil {
		t.Fatalf("Read: %v", err)
	}
	agentEdited := []byte(strings.Replace(string(userTyped), "user typo fix", "agent restyle", 1))
	agent := agentAccess{access: access, app: fx.app, path: fx.path}
	if saveRes, err := agent.Save(context.Background(), agentEdited, curEtag, "session-turn:"+turn.TurnID); err != nil || !saveRes.Changed {
		t.Fatalf("agent.Save: res=%+v err=%v", saveRes, err)
	}
	got := outcome(t, done)
	if got.err != nil || !got.res.UndoAvailable {
		t.Fatalf("turn outcome = %+v, %v, want undoAvailable=true", got.res, got.err)
	}

	// Undo restores the user's typo fix rather than wiping it back to pre-turn bytes.
	if err := fx.app.UndoAgentSessionTurn(context.Background(), fx.path, turn.TurnID); err != nil {
		t.Fatalf("undo: %v", err)
	}
	restored, _ := os.ReadFile(fx.path)
	if string(restored) != string(userTyped) {
		t.Fatalf("undo left %q, want user's in-wait edit %q", restored, userTyped)
	}

	// A second turn where another edit lands after completion: Undo must refuse
	// instead of clobbering the newer write (B1 afterEtag guard).
	list = fx.listSessions(t, fx.path, fx.root)
	done2 := fx.startTurn(t, list.Sessions[0].Handle, "second edit", "")
	fx.waitDeliveredCount(t, 2)
	turn2 := fx.runningTurn(t)
	_, curEtag, _ = access.Read(context.Background())
	secondAgent := []byte(strings.Replace(string(userTyped), "user typo fix", "second agent edit", 1))
	if saveRes, err := agent.Save(context.Background(), secondAgent, curEtag, "session-turn:"+turn2.TurnID); err != nil || !saveRes.Changed {
		t.Fatalf("second agent.Save: res=%+v err=%v", saveRes, err)
	}
	got2 := outcome(t, done2)
	if got2.err != nil || !got2.res.UndoAvailable {
		t.Fatalf("second turn outcome = %+v, %v", got2.res, got2.err)
	}
	laterEdit := strings.Replace(string(secondAgent), "second agent edit", "later manual edit", 1)
	writeTestFile(t, fx.path, laterEdit)
	if err := fx.app.UndoAgentSessionTurn(context.Background(), fx.path, turn2.TurnID); err == nil || !strings.Contains(err.Error(), "changed after the turn finished") {
		t.Fatalf("stale undo answered %v, want stale refusal", err)
	}
	if after, _ := os.ReadFile(fx.path); string(after) != laterEdit {
		t.Fatalf("stale undo overwrote newer bytes: %q", after)
	}
}

// TestAgentSessionTurnUndoWorksOnBothLooseAndServedFolders guards B1 across both
// document owners (loose file + served folder) through real DocumentAccess.
func TestAgentSessionTurnUndoWorksOnBothLooseAndServedFolders(t *testing.T) {
	fx := newDocumentAccessFixture(t)
	relay := &fakeRelay{}
	hub := fx.app.agentHubInstance()
	hub.transport = relay
	hub.sources[sessions.KindClaude] = &fakeSource{kind: sessions.KindClaude, sessions: []sessions.Session{{
		Kind: sessions.KindClaude,
		ID:   agentTestSessionID,
		Name: "both owners",
		Cwd:  fx.app.rt.home,
		Live: true,
	}}}
	fx.app.agentTurns().SetSettleWindow(30 * time.Millisecond)

	for _, target := range fx.targets() {
		t.Run(target.name, func(t *testing.T) {
			before, err := os.ReadFile(target.path)
			if err != nil {
				t.Fatalf("read %s: %v", target.name, err)
			}
			root := fx.app.agentRootFor(target.path)
			answer, err := fx.app.ListAgentSessions(context.Background(), target.path, root, "")
			if err != nil {
				t.Fatalf("ListAgentSessions: %v", err)
			}
			list := answer.(agentturns.ListResult)
			if !list.Enabled || len(list.Sessions) != 1 {
				t.Fatalf("list on %s = %+v", target.name, list)
			}
			out := make(chan turnOutcome, 1)
			ctx, cancel := context.WithCancel(context.Background())
			t.Cleanup(cancel)
			go func() {
				res, err := fx.app.RunAgentSessionTurn(ctx, wire.SessionTurnRequest{
					Document:      target.path,
					SessionHandle: list.Sessions[0].Handle,
					Comment:       "edit on " + target.name,
				}, nil)
				out <- turnOutcome{res: res, err: err}
			}()
			deadline := time.Now().Add(3 * time.Second)
			for len(fx.app.agentTurns().Running()) == 0 && time.Now().Before(deadline) {
				time.Sleep(5 * time.Millisecond)
			}
			running := fx.app.agentTurns().Running()
			if len(running) != 1 {
				t.Fatalf("expected 1 running turn on %s, got %d", target.name, len(running))
			}
			turnID := running[0].TurnID
			access, err := fx.app.documentAccess(target.path)
			if err != nil {
				t.Fatalf("documentAccess(%s): %v", target.name, err)
			}
			_, etag, err := access.Read(context.Background())
			if err != nil {
				t.Fatalf("Read(%s): %v", target.name, err)
			}
			edited := []byte(strings.Replace(string(before), "before", "after-"+target.name, 1))
			if string(edited) == string(before) {
				edited = []byte(strings.Replace(string(before), "</body>", "<p>after-"+target.name+"</p></body>", 1))
			}
			agent := agentAccess{access: access, app: fx.app, path: target.path}
			if _, err := agent.Save(context.Background(), edited, etag, "session-turn:"+turnID); err != nil {
				t.Fatalf("agent.Save(%s): %v", target.name, err)
			}
			got := outcome(t, out)
			if got.err != nil || !got.res.UndoAvailable {
				t.Fatalf("turn on %s = %+v, %v", target.name, got.res, got.err)
			}
			if err := fx.app.UndoAgentSessionTurn(context.Background(), target.path, turnID); err != nil {
				t.Fatalf("UndoAgentSessionTurn(%s): %v", target.name, err)
			}
			restored, err := os.ReadFile(target.path)
			if err != nil {
				t.Fatalf("read restored %s: %v", target.name, err)
			}
			if string(restored) != string(before) {
				t.Fatalf("undo on %s left %q, want %q", target.name, restored, before)
			}
		})
	}
}

// TestAgentSessionTurnCompletesOnAnOutsideWrite guards the second way a turn
// completes: the file changed on disk under Hyperclay Desktop.
func TestAgentSessionTurnCompletesOnAnOutsideWrite(t *testing.T) {
	fx := newTurnFixture(t)
	list := fx.listSessions(t, fx.path, fx.root)
	done := fx.startTurn(t, list.Sessions[0].Handle, "make it green", "")
	fx.waitDelivered(t)
	turn := fx.runningTurn(t)

	fx.app.documentOutsideEdited(fx.path, []byte(documentAccessDocument))
	got := outcome(t, done)
	if got.err != nil || got.res.TurnID != turn.TurnID {
		t.Fatalf("the turn answered %+v, %v", got.res, got.err)
	}
}

// TestAgentSessionTurnCompletesOnTheCLI guards the third way: the agent says it
// is done through `hyperclay agent done`.
func TestAgentSessionTurnCompletesOnTheCLI(t *testing.T) {
	fx := newTurnFixture(t)
	list := fx.listSessions(t, fx.path, fx.root)
	done := fx.startTurn(t, list.Sessions[0].Handle, "make it blue", "")
	fx.waitDelivered(t)
	turn := fx.runningTurn(t)

	if !fx.app.agentTurns().ReportDone(turn.TurnID, "wrote the heading") {
		t.Fatal("the running turn did not take the agent's done")
	}
	got := outcome(t, done)
	if got.err != nil || got.res.Note != "wrote the heading" {
		t.Fatalf("the turn answered %+v, %v", got.res, got.err)
	}
	// A no-op cli-done (nothing changed on disk) hides Undo.
	if got.res.UndoAvailable {
		t.Fatal("a no-op cli-done offered Undo")
	}
}

// TestAgentSessionTurnPreservesOnNotifyAndSkipsBindingOnDeliveryFailure guards
// Carbon B2 (custom OnNotify like redpen survives a Cmd+J turn, and a failed
// delivery never overwrites a working binding or leaves an orphan envelope) and
// Carbon B4 (AgentSessionsOffered admits local loose files and refuses downloads).
func TestAgentSessionTurnPreservesOnNotifyAndSkipsBindingOnDeliveryFailure(t *testing.T) {
	fx := newTurnFixture(t)
	if !fx.app.AgentSessionsOffered(fx.path) {
		t.Fatal("AgentSessionsOffered returned false for user's own file")
	}
	downloaded := filepath.Join(t.TempDir(), "dl.html")
	writeTestFile(t, downloaded, "<!doctype html><html><body>dl</body></html>")
	markDownloaded(t, downloaded)
	if fx.app.AgentSessionsOffered(downloaded) {
		t.Fatal("AgentSessionsOffered returned true for a downloaded file")
	}

	// Pre-bind with custom OnNotify (e.g. /redpen collect).
	const customNotify = "redpen collect {path}"
	if _, err := fx.app.sessionBindings().Put(sessionbind.Binding{
		Path:     fx.path,
		Kind:     string(sessions.KindClaude),
		Session:  agentTestSessionID,
		OnNotify: customNotify,
		Source:   "cli",
	}); err != nil {
		t.Fatalf("Put: %v", err)
	}

	list := fx.listSessions(t, fx.path, fx.root)
	done := fx.startTurn(t, list.Sessions[0].Handle, "tweak heading", "")
	fx.waitDelivered(t)
	turn := fx.runningTurn(t)
	fx.app.agentTurns().ReportDone(turn.TurnID, "done")
	if got := outcome(t, done); got.err != nil {
		t.Fatalf("turn failed: %v", got.err)
	}
	after, ok := fx.app.sessionBindings().ForPath(fx.path)
	if !ok || after.OnNotify != customNotify {
		t.Fatalf("binding after turn = %+v (ok=%v), want OnNotify=%q preserved", after, ok, customNotify)
	}

	// Failed delivery leaves existing binding intact and deletes the envelope.
	fx.relay.err = &sessions.DeliveryError{Code: sessions.CodeRelayFailed, Message: "session offline"}
	otherSession := sessions.Session{Kind: sessions.KindAgy, ID: "99999999-8888-7777-6666-555555555555", Name: "offline", Live: true}
	fx.app.agentHubInstance().sources[sessions.KindAgy] = &fakeSource{kind: sessions.KindAgy, sessions: []sessions.Session{otherSession}}
	list = fx.listSessions(t, fx.path, fx.root)
	var agyHandle string
	for _, s := range list.Sessions {
		if s.Kind == string(sessions.KindAgy) {
			agyHandle = s.Handle
		}
	}
	if agyHandle == "" {
		t.Fatal("expected agy session handle")
	}
	if _, err := fx.app.RunAgentSessionTurn(context.Background(), wire.SessionTurnRequest{
		Document: fx.path, SessionHandle: agyHandle, Comment: "will fail",
	}, nil); err == nil {
		t.Fatal("expected delivery error")
	}
	still, ok := fx.app.sessionBindings().ForPath(fx.path)
	if !ok || still.Session != agentTestSessionID || still.OnNotify != customNotify {
		t.Fatalf("failed delivery overwrote binding: %+v", still)
	}
	entries, _ := os.ReadDir(agentturns.TurnsDir(fx.app.rt.configDir))
	if len(entries) != 0 {
		t.Fatalf("failed delivery left %d envelope files behind", len(entries))
	}
}

// TestAgentSessionTurnUndoStaysWithItsFile guards undo: one file's turn can never
// put its version over another file.
func TestAgentSessionTurnUndoStaysWithItsFile(t *testing.T) {
	fx := newTurnFixture(t)
	list := fx.listSessions(t, fx.path, fx.root)
	done := fx.startTurn(t, list.Sessions[0].Handle, "make it red", "")
	fx.waitDelivered(t)
	turn := fx.runningTurn(t)
	fx.app.documentOutsideEdited(fx.path, []byte(documentAccessDocument))
	if got := outcome(t, done); got.err != nil {
		t.Fatalf("the turn failed: %v", got.err)
	}
	neighbour := filepath.Join(fx.root, "neighbour.html")
	writeTestFile(t, neighbour, documentAccessDocument)
	err := fx.app.UndoAgentSessionTurn(context.Background(), neighbour, turn.TurnID)
	if err == nil || !strings.Contains(err.Error(), "no longer available") {
		t.Fatalf("another file undid with this turn's id: %v", err)
	}
	if after, _ := os.ReadFile(neighbour); string(after) != documentAccessDocument {
		t.Fatalf("another file's bytes changed: %q", after)
	}
}

// TestAgentSessionsOffSwitchesEveryAgentPath guards the Settings switch: it hides
// Send to Agent and refuses both a turn and a listing.
func TestAgentSessionsOffSwitchesEveryAgentPath(t *testing.T) {
	fx := newTurnFixture(t)
	fx.app.rt.cfg.SetAgentSessionsEnabled(false)
	if label, ok := fx.app.agentOffered(fx.path); ok {
		t.Fatalf("agentOffered = %q, true with agent sessions off", label)
	}
	answer, _ := sendAgentMessage(t, fx.app, fx.path, fx.root, `{}`)
	if answer.OK || answer.Code != "sessions_disabled" {
		t.Fatalf("agentSend = %+v, want sessions_disabled", answer)
	}
	list := fx.listSessions(t, fx.path, fx.root)
	if list.Enabled || len(list.Sessions) != 0 {
		t.Fatalf("list with agent sessions off = %+v", list)
	}
	if _, err := fx.app.RunAgentSessionTurn(context.Background(), wire.SessionTurnRequest{
		Document: fx.path, SessionHandle: "s_0123456789abcdef",
	}, nil); err == nil {
		t.Fatal("a turn ran with agent sessions off")
	}
	if got := fx.relay.deliveries(); len(got) != 0 {
		t.Fatalf("the relay delivered %q with agent sessions off", got)
	}
}

// TestAgentSessionTurnRunsNowAndStops guards Running now: an active turn is
// listed, and Stop cancels the watch without an error.
func TestAgentSessionTurnRunsNowAndStops(t *testing.T) {
	fx := newTurnFixture(t)
	list := fx.listSessions(t, fx.path, fx.root)
	done := fx.startTurn(t, list.Sessions[0].Handle, "make it yellow", "")
	fx.waitDelivered(t)
	turn := fx.runningTurn(t)

	var listed []appcore.RunningItem
	for _, item := range fx.app.runningNowFacts() {
		if item.AppID == "agent-turn" {
			listed = append(listed, item)
		}
	}
	if len(listed) != 1 || listed[0].ID != turn.TurnID || listed[0].Kind != "agent-turn" {
		t.Fatalf("Running now lists %+v, want this turn", listed)
	}
	// Plan + execute through appcore.Plan so B8 is verified end to end.
	argsJSON, _ := json.Marshal(map[string]string{"id": "agent-turn", "run": turn.TurnID})
	effects, planRefusal := appcore.Plan(fx.app.facts(), appcore.Action{Type: "app.stop", Args: argsJSON})
	if planRefusal != nil || len(effects) != 1 {
		t.Fatalf("appcore.Plan(app.stop agent-turn) = %+v, %+v", effects, planRefusal)
	}
	if refusal := fx.app.runEffect(context.Background(), effects[0]); refusal != nil {
		t.Fatalf("app.stop refused: %+v", refusal)
	}
	got := outcome(t, done)
	if got.err == nil {
		t.Fatalf("a cancelled turn answered %+v, want the stop to end the watch", got.res)
	}
	if running := fx.app.agentTurns().Running(); len(running) != 0 {
		t.Fatalf("the stopped turn is still running: %+v", running)
	}
	// F2: cancelling the watch keeps the envelope on disk so a busy queued
	// session does not hit ENOENT; the 24h sweep reaps it later.
	envPath := filepath.Join(fx.app.rt.configDir, "agent", "turns", turn.TurnID+".json")
	if _, err := os.Stat(envPath); err != nil {
		t.Fatalf("stopping the watch deleted the envelope: %v", err)
	}
	if got := fx.relay.deliveries(); len(got) != 1 {
		t.Fatalf("the relay delivered %q, want the one message", got)
	}
}

// TestAgentCLIReportsToTheLane guards `hyperclay agent status|done`: the two
// reports a live session sends, with the lane's own address, its token, and no
// header a browser sends.
func TestAgentCLIReportsToTheLane(t *testing.T) {
	type report struct {
		path   string
		host   string
		token  string
		origin bool
		body   map[string]string
	}
	var reports []report
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, browserHeader := r.Header["Origin"]
		var body map[string]string
		_ = json.NewDecoder(r.Body).Decode(&body)
		reports = append(reports, report{path: r.URL.Path, host: r.Host, token: r.Header.Get("Authorization"), origin: browserHeader, body: body})
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"ok":true}`))
	}))
	defer srv.Close()
	port, err := strconv.Atoi(strings.TrimPrefix(srv.URL, "http://127.0.0.1:"))
	if err != nil {
		t.Fatalf("the test server's address %q: %v", srv.URL, err)
	}

	dir := t.TempDir()
	writeTestFile(t, filepath.Join(dir, "config.json"), `{"port":`+strconv.Itoa(port)+`}`)
	writeTestFile(t, filepath.Join(dir, agentTokenName), strings.Repeat("a", 64)+"\n")

	const turnID = "turn_0123456789abcdef1234"
	var out, errOut strings.Builder
	if code := runAgent(dir, []string{"status", turnID, "writing", "the", "heading"}, &out, &errOut); code != agentExitOK {
		t.Fatalf("agent status = %d, stderr %q", code, errOut.String())
	}
	if code := runAgent(dir, []string{"done", turnID, "--note", "wrote it"}, &out, &errOut); code != agentExitOK {
		t.Fatalf("agent done = %d, stderr %q", code, errOut.String())
	}
	if code := runAgent(dir, []string{"done", turnID, "--note=inline note"}, &out, &errOut); code != agentExitOK {
		t.Fatalf("agent done --note=... = %d, stderr %q", code, errOut.String())
	}
	if code := runAgent(dir, []string{"status", turnID, strings.Repeat("z", 500)}, &out, &errOut); code != agentExitOK {
		t.Fatalf("agent status long = %d, stderr %q", code, errOut.String())
	}
	if len(reports) != 4 {
		t.Fatalf("the lane heard %d reports, want four", len(reports))
	}
	if reports[2].body["note"] != "inline note" {
		t.Fatalf("inline --note= reported %+v", reports[2])
	}
	if len([]rune(reports[3].body["text"])) != 200 {
		t.Fatalf("long status sent %d runes, want 200", len([]rune(reports[3].body["text"])))
	}
	if reports[0].path != "/_/agent/v1/turns/"+turnID+"/status" || reports[0].body["text"] != "writing the heading" {
		t.Fatalf("status reported %+v", reports[0])
	}
	if reports[1].path != "/_/agent/v1/turns/"+turnID+"/done" || reports[1].body["note"] != "wrote it" {
		t.Fatalf("done reported %+v", reports[1])
	}
	for _, got := range reports {
		if got.host != "127.0.0.1:"+strconv.Itoa(port) {
			t.Fatalf("a report named the address %q", got.host)
		}
		if got.token != "Bearer "+strings.Repeat("a", 64) {
			t.Fatalf("a report carried the token %q", got.token)
		}
		if got.origin {
			t.Fatal("a report carried a browser's Origin")
		}
	}

	if code := runAgent(dir, []string{"status", "not-a-turn", "writing"}, &out, &errOut); code != agentExitUsage {
		t.Fatalf("agent status with an invented turn id = %d, want usage", code)
	}
}
