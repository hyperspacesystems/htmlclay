package wire

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http/httptest"
	"sync"
	"testing"
	"time"

	"github.com/panphora/htmlclay/internal/aiedit"
)

// sessionPolicy is a host that offers Cmd+J sessions: one listed session, one
// turn that finishes on its own, and one undo.
type sessionPolicy struct {
	*fakePolicy
	mu       sync.Mutex
	offered  *bool
	turnErr  error
	listed   int
	turns    []SessionTurnRequest
	undone   []string
	statuses []string
}

func (p *sessionPolicy) AgentSessionsOffered(document string) bool {
	if p.offered != nil {
		return *p.offered
	}
	return true
}

func (p *sessionPolicy) ListAgentSessions(ctx context.Context, document, root, docURL string) (any, error) {
	p.mu.Lock()
	p.listed++
	p.mu.Unlock()
	return map[string]any{"enabled": true, "bound": nil, "sessions": []any{
		map[string]any{"handle": "s_0123456789abcdef", "kind": "claude", "label": "Claude Code", "live": true, "busy": false},
	}}, nil
}

func (p *sessionPolicy) RunAgentSessionTurn(ctx context.Context, req SessionTurnRequest, status func(text string)) (SessionTurnResult, error) {
	p.mu.Lock()
	p.turns = append(p.turns, req)
	err := p.turnErr
	p.mu.Unlock()
	if err != nil {
		return SessionTurnResult{}, err
	}
	if status != nil {
		status("Sent to Claude Code · Waiting for edits")
	}
	return SessionTurnResult{Mode: "session", TurnID: "turn_0123456789abcdef1234", Target: "Claude Code", UndoAvailable: true}, nil
}

func (p *sessionPolicy) UndoAgentSessionTurn(ctx context.Context, document, turnID string) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	if turnID != "turn_0123456789abcdef1234" {
		return errors.New("Previous version is no longer available.")
	}
	p.undone = append(p.undone, document)
	return nil
}

// TestAIEditSessionsRideTheHelper guards the three Cmd+J operations on the
// ai-edit helper: a page lists the sessions it may pick from, sends one turn
// through a handle, and undoes a finished one.
func TestAIEditSessionsRideTheHelper(t *testing.T) {
	core, _, base, file := newFakeCore(t)
	base.aiOffered, base.aiOn = true, true
	policy := &sessionPolicy{fakePolicy: base}
	core.policy = policy
	srv := httptest.NewServer(core.WireMux())
	t.Cleanup(srv.Close)
	handlerResp, handler := subscribeHandler(t, srv, file)
	if handlerResp.StatusCode != 200 {
		t.Fatalf("handler subscription refused: %d", handlerResp.StatusCode)
	}
	waitSubscribers(t, core, file, 1)

	list := fmt.Sprintf(`{"type":"wire/request","id":"l1","helper":%q,"payload":{"op":"list-sessions"}}`, aiedit.HelperName)
	if resp := sendFrame(t, srv, list, "doc.htmlclay"); resp.StatusCode != 200 {
		t.Fatalf("list-sessions refused: %d", resp.StatusCode)
	}
	done := handler.waitFor(t, "wire/done", "l1")
	var listed struct {
		Enabled  bool  `json:"enabled"`
		Sessions []any `json:"sessions"`
	}
	if err := json.Unmarshal(done.Payload, &listed); err != nil {
		t.Fatalf("the list is not JSON: %v", err)
	}
	if !listed.Enabled || len(listed.Sessions) != 1 {
		t.Fatalf("list-sessions answered %s, want one session", done.Payload)
	}

	turn := fmt.Sprintf(`{"type":"wire/request","id":"t1","helper":%q,"payload":{"op":"session-turn","sessionHandle":"s_0123456789abcdef","comment":"make it bigger","elementHTML":"<h1>old</h1>"}}`, aiedit.HelperName)
	if resp := sendFrame(t, srv, turn, "doc.htmlclay"); resp.StatusCode != 200 {
		t.Fatalf("session-turn refused: %d", resp.StatusCode)
	}
	ack := handler.waitFor(t, "wire/ack", "t1")
	var ackPayload struct {
		Mode     string `json:"mode"`
		BudgetMs int64  `json:"budgetMs"`
	}
	if err := json.Unmarshal(ack.Payload, &ackPayload); err != nil {
		t.Fatalf("the ack is not JSON: %v", err)
	}
	if ackPayload.Mode != "session" || ackPayload.BudgetMs != (15*time.Minute).Milliseconds() {
		t.Fatalf("the ack = %+v, want a session run with the fifteen minute budget", ackPayload)
	}
	result := handler.waitFor(t, "wire/done", "t1")
	var turnResult SessionTurnResult
	if err := json.Unmarshal(result.Payload, &turnResult); err != nil {
		t.Fatalf("the result is not JSON: %v", err)
	}
	if turnResult.Mode != "session" || !turnResult.UndoAvailable || turnResult.TurnID != "turn_0123456789abcdef1234" {
		t.Fatalf("the turn answered %s", result.Payload)
	}
	policy.mu.Lock()
	if len(policy.turns) != 1 || policy.turns[0].SessionHandle != "s_0123456789abcdef" || policy.turns[0].Comment != "make it bigger" {
		t.Fatalf("the host ran %+v, want the page's own turn", policy.turns)
	}
	policy.mu.Unlock()

	undo := fmt.Sprintf(`{"type":"wire/request","id":"u1","helper":%q,"payload":{"op":"undo-turn","turnId":"turn_0123456789abcdef1234"}}`, aiedit.HelperName)
	if resp := sendFrame(t, srv, undo, "doc.htmlclay"); resp.StatusCode != 200 {
		t.Fatalf("undo-turn refused: %d", resp.StatusCode)
	}
	undone := handler.waitFor(t, "wire/done", "u1")
	var undoPayload struct {
		OK       bool `json:"ok"`
		Restored bool `json:"restored"`
	}
	if err := json.Unmarshal(undone.Payload, &undoPayload); err != nil {
		t.Fatalf("the undo answer is not JSON: %v", err)
	}
	if !undoPayload.OK || !undoPayload.Restored {
		t.Fatalf("undo-turn answered %s", undone.Payload)
	}
	policy.mu.Lock()
	if len(policy.undone) != 1 || policy.undone[0] != file {
		t.Fatalf("undo ran for %v, want %s", policy.undone, file)
	}
	policy.mu.Unlock()
}

// TestListSessionsNeverAsksOnAnUntrustedFile guards B7: opening Cmd+J on a
// downloaded or changed team file (AgentSessionsOffered false, AIEditFor
// ask-only) never advertises sessions:true and never triggers AskAIEdit.
func TestListSessionsNeverAsksOnAnUntrustedFile(t *testing.T) {
	core, _, base, file := newFakeCore(t)
	base.aiOffered = true
	base.aiOn = false
	base.aiAsk = true
	no := false
	policy := &sessionPolicy{fakePolicy: base, offered: &no}
	core.policy = policy

	_, helpers := core.HelperDiscovery(file)
	for _, h := range helpers {
		if h.Name == aiedit.HelperName && h.Sessions {
			t.Fatalf("HelperDiscovery advertised sessions:true when AgentSessionsOffered is false: %+v", h)
		}
	}

	srv := httptest.NewServer(core.WireMux())
	t.Cleanup(srv.Close)
	handlerResp, handler := subscribeHandler(t, srv, file)
	if handlerResp.StatusCode != 200 {
		t.Fatalf("handler subscription refused: %d", handlerResp.StatusCode)
	}
	waitSubscribers(t, core, file, 1)

	list := fmt.Sprintf(`{"type":"wire/request","id":"l-ask","helper":%q,"payload":{"op":"list-sessions"}}`, aiedit.HelperName)
	if resp := sendFrame(t, srv, list, "doc.htmlclay"); resp.StatusCode != 200 {
		t.Fatalf("list-sessions refused: %d", resp.StatusCode)
	}
	done := handler.waitFor(t, "wire/done", "l-ask")
	var listed struct {
		Enabled  bool  `json:"enabled"`
		Sessions []any `json:"sessions"`
	}
	if err := json.Unmarshal(done.Payload, &listed); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if listed.Enabled || len(listed.Sessions) != 0 {
		t.Fatalf("list-sessions answered %s, want empty disabled list", done.Payload)
	}
	base.mu.Lock()
	asks := len(base.asked)
	base.mu.Unlock()
	if asks != 0 {
		t.Fatalf("list-sessions raised %d AskAIEdit prompts, want 0", asks)
	}
}

// TestHostStopPublishesHelperCancelledAndWorksWithOneShotOff guards Opus B1
// (stopping a turn from Running now sends host/helper_cancelled, never raw
// "context canceled") and Carbon B3 (Mode 2 list/turn/undo still run when
// one-shot AI editing is off).
func TestHostStopPublishesHelperCancelledAndWorksWithOneShotOff(t *testing.T) {
	core, _, base, file := newFakeCore(t)
	base.aiOffered = true
	base.aiOn = false
	base.aiAsk = false
	policy := &sessionPolicy{fakePolicy: base, turnErr: context.Canceled}
	core.policy = policy

	_, helpers := core.HelperDiscovery(file)
	var aiMeta HelperMeta
	foundAI := false
	for _, h := range helpers {
		if h.Name == aiedit.HelperName {
			aiMeta = h
			foundAI = true
		}
	}
	if !foundAI || aiMeta.State != "unavailable" || !aiMeta.Sessions {
		t.Fatalf("HelperDiscovery with one-shot off & sessions on = %+v, want ai-edit unavailable + sessions:true", helpers)
	}

	srv := httptest.NewServer(core.WireMux())
	t.Cleanup(srv.Close)
	handlerResp, handler := subscribeHandler(t, srv, file)
	if handlerResp.StatusCode != 200 {
		t.Fatalf("handler subscription refused: %d", handlerResp.StatusCode)
	}
	waitSubscribers(t, core, file, 1)

	turn := fmt.Sprintf(`{"type":"wire/request","id":"t-stop","helper":%q,"payload":{"op":"session-turn","sessionHandle":"s_0123456789abcdef","comment":"hi"}}`, aiedit.HelperName)
	if resp := sendFrame(t, srv, turn, "doc.htmlclay"); resp.StatusCode != 200 {
		t.Fatalf("session-turn refused: %d", resp.StatusCode)
	}
	errEnv := handler.waitFor(t, "wire/error", "t-stop")
	var payload struct {
		Source string `json:"source"`
		Code   string `json:"code"`
	}
	if err := json.Unmarshal(errEnv.Payload, &payload); err != nil {
		t.Fatalf("unmarshal error payload: %v", err)
	}
	if payload.Source != "host" || payload.Code != "helper_cancelled" {
		t.Fatalf("host-stopped turn published %+v (%q), want host/helper_cancelled", payload, errEnv.Text)
	}

	undo := fmt.Sprintf(`{"type":"wire/request","id":"u-off","helper":%q,"payload":{"op":"undo-turn","turnId":"turn_0123456789abcdef1234"}}`, aiedit.HelperName)
	if resp := sendFrame(t, srv, undo, "doc.htmlclay"); resp.StatusCode != 200 {
		t.Fatalf("undo-turn refused: %d", resp.StatusCode)
	}
	handler.waitFor(t, "wire/done", "u-off")
}

// plainPolicy hides every optional policy interface, so a test can stand for a
// host that says nothing about AI tools.
type plainPolicy struct{ Policy }

// TestHelperDiscoverySaysWhenNoAIToolIsSetUp guards that a person with no AI
// tool installed reads why AI editing cannot run, instead of a helper that
// looks ready and then fails.
func TestHelperDiscoverySaysWhenNoAIToolIsSetUp(t *testing.T) {
	helper := func(helpers []HelperMeta, name string) (HelperMeta, bool) {
		for _, h := range helpers {
			if h.Name == name {
				return h, true
			}
		}
		return HelperMeta{}, false
	}

	t.Run("a tool found reads ready", func(t *testing.T) {
		core, _, policy, file := newFakeCore(t)
		policy.aiOffered, policy.aiOn, policy.toolReady = true, true, true
		_, helpers := core.HelperDiscovery(file)
		meta, ok := helper(helpers, aiedit.HelperName)
		if !ok || meta.State != "ready" || meta.Note != "" {
			t.Fatalf("discovery = %+v, want ai-edit ready with no note", helpers)
		}
	})

	t.Run("no tool reads unavailable with the one message", func(t *testing.T) {
		core, _, policy, file := newFakeCore(t)
		policy.aiOffered, policy.aiOn = true, true
		_, helpers := core.HelperDiscovery(file)
		meta, ok := helper(helpers, aiedit.HelperName)
		if !ok || meta.State != "unavailable" || meta.Note != aiedit.NoToolText {
			t.Fatalf("discovery = %+v, want ai-edit unavailable with the no tool text", helpers)
		}
	})

	t.Run("no tool but a bound session reads ready", func(t *testing.T) {
		core, _, base, file := newFakeCore(t)
		base.aiOffered, base.aiOn, base.bound = true, true, true
		core.policy = &sessionPolicy{fakePolicy: base}
		_, helpers := core.HelperDiscovery(file)
		meta, ok := helper(helpers, aiedit.HelperName)
		if !ok || meta.State != "ready" || !meta.Sessions || meta.Note != "" {
			t.Fatalf("discovery = %+v, want ai-edit ready with sessions", helpers)
		}
	})

	t.Run("no tool, a bound session and no sessions offered reads unavailable", func(t *testing.T) {
		core, _, base, file := newFakeCore(t)
		base.aiOffered, base.aiOn, base.bound = true, true, true
		no := false
		core.policy = &sessionPolicy{fakePolicy: base, offered: &no}
		_, helpers := core.HelperDiscovery(file)
		meta, ok := helper(helpers, aiedit.HelperName)
		if !ok || meta.State != "unavailable" || meta.Note != aiedit.NoToolText {
			t.Fatalf("discovery = %+v, want ai-edit unavailable with the no tool text", helpers)
		}
	})

	t.Run("a policy that says nothing about tools reads ready", func(t *testing.T) {
		core, _, policy, file := newFakeCore(t)
		policy.aiOffered, policy.aiOn = true, true
		core.policy = plainPolicy{Policy: policy}
		_, helpers := core.HelperDiscovery(file)
		meta, ok := helper(helpers, aiedit.HelperName)
		if !ok || meta.State != "ready" || meta.Note != "" {
			t.Fatalf("discovery = %+v, want ai-edit ready with no note", helpers)
		}
	})

	t.Run("the page tool needs a tool", func(t *testing.T) {
		core, _, policy, file := newFakeCore(t)
		policy.aiOffered, policy.aiOn = true, true
		_, helpers := core.HelperDiscovery(file)
		meta, ok := helper(helpers, aiedit.PageToolHelperName)
		if !ok {
			t.Fatalf("discovery = %+v, want a %s helper", helpers, aiedit.PageToolHelperName)
		}
		if meta.State != "unavailable" || meta.Note != aiedit.NoToolText {
			t.Fatalf("%s = %+v, want unavailable with the no tool text", aiedit.PageToolHelperName, meta)
		}
	})
}
