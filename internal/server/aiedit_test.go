package server

import (
	"context"
	"encoding/json"
	"fmt"
	"github.com/panphora/htmlclay/internal/wire"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/panphora/htmlclay/internal/aiedit"
)

func helperObserver(t *testing.T, srv *Server, file string) *wire.Sub {
	t.Helper()
	sub := &wire.Sub{Key: file, Ch: make(chan []byte, 64), Done: make(chan struct{})}
	if _, _, err := srv.Hub.Add(sub, 0); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { srv.Hub.Remove(sub) })
	return sub
}

func receiveHelperEnvelope(t *testing.T, sub *wire.Sub) wire.Envelope {
	t.Helper()
	select {
	case raw := <-sub.Ch:
		env, err := wire.DecodeEnvelope(raw)
		if err != nil {
			t.Fatal(err)
		}
		return env
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for helper frame")
		return wire.Envelope{}
	}
}

func receiveHelperType(t *testing.T, sub *wire.Sub, typ, id string) wire.Envelope {
	t.Helper()
	for i := 0; i < 8; i++ {
		env := receiveHelperEnvelope(t, sub)
		if env.Type == typ && env.ID == id {
			return env
		}
	}
	t.Fatalf("did not receive %s for %s", typ, id)
	return wire.Envelope{}
}

func helperErrorCode(t *testing.T, env wire.Envelope) string {
	t.Helper()
	var payload struct {
		Code string `json:"code"`
	}
	if err := json.Unmarshal(env.Payload, &payload); err != nil {
		t.Fatal(err)
	}
	return payload.Code
}

func aiEditSend(t *testing.T, srv *Server, token, body string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest("POST", "/_/wire/send", strings.NewReader(body))
	req.Host = fmt.Sprintf("127.0.0.1:%d", srv.port)
	req.Header.Set("Content-Type", "application/json")
	req = sameOriginHeaders(req)
	req.Header.Set("Document-URL", helperPageURL(srv))
	if token != "" {
		req.Header.Set(wire.TokenHeader, token)
	}
	w := httptest.NewRecorder()
	srv.WireMux().ServeHTTP(w, req)
	return w
}

func aiEditBody(id, comment string) string {
	return fmt.Sprintf(`{"type":"wire/request","id":%q,"helper":"ai-edit","payload":{"elementHTML":"<p>Old</p>","tag":"p","comment":%q,"editId":"p"}}`, id, comment)
}

func aiEditDelivered(t *testing.T, w *httptest.ResponseRecorder) {
	t.Helper()
	if w.Code != http.StatusOK {
		t.Fatalf("status %d, want 200: %s", w.Code, w.Body.String())
	}
	var reply struct {
		Delivered int `json:"delivered"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &reply); err != nil {
		t.Fatal(err)
	}
	if reply.Delivered != 1 {
		t.Fatalf("delivered = %d, want 1: %s", reply.Delivered, w.Body.String())
	}
}

func aiEditEnvelopeType(t *testing.T, sub *wire.Sub, id string, frames int) wire.Envelope {
	t.Helper()
	for i := 0; i < frames; i++ {
		env := receiveHelperEnvelope(t, sub)
		if env.Type == "wire/done" || env.Type == "wire/error" {
			if env.ID != id {
				t.Fatalf("terminal frame for %q, want %q", env.ID, id)
			}
			return env
		}
	}
	t.Fatalf("no terminal frame for %s", id)
	return wire.Envelope{}
}

func aiEditSwitch(on *atomic.Bool) Hooks {
	return Hooks{AIEditFor: func(string) (bool, bool) { return on.Load(), false }}
}

func aiEditDiscoveryMeta(t *testing.T, srv *Server, file string) []wire.HelperMeta {
	t.Helper()
	_, meta := srv.HelperDiscovery(file)
	return meta
}

func TestAIEditDiscovery(t *testing.T) {
	withoutPageToolPrompts(t)
	srv, f := setupLiveSyncTest(t)
	t.Cleanup(func() { srv.Hub.Shutdown() })
	t.Cleanup(srv.CancelAIEdits)

	for _, entry := range aiEditDiscoveryMeta(t, srv, f.AbsPath) {
		if entry.Name == "ai-edit" {
			t.Fatal("a server with no AI editing hooks offered ai-edit")
		}
	}

	var on atomic.Bool
	on.Store(true)
	srv.SetHooks(aiEditSwitch(&on))

	meta := aiEditDiscoveryMeta(t, srv, f.AbsPath)
	if want := []wire.HelperMeta{{Name: "ai-edit", State: "ready"}}; !reflect.DeepEqual(meta, want) {
		t.Fatalf("enabled discovery = %+v, want %+v", meta, want)
	}

	on.Store(false)
	meta = aiEditDiscoveryMeta(t, srv, f.AbsPath)
	if want := []wire.HelperMeta{{Name: "ai-edit", State: "unavailable"}}; !reflect.DeepEqual(meta, want) {
		t.Fatalf("disabled discovery = %+v, want %+v", meta, want)
	}
}

func TestAIEditAnswersWithTheMock(t *testing.T) {
	t.Setenv("MOCK_MODEL", "1")
	srv, f := setupLiveSyncTest(t)
	t.Cleanup(func() { srv.Hub.Shutdown() })
	t.Cleanup(srv.CancelAIEdits)
	var on atomic.Bool
	on.Store(true)
	srv.SetHooks(aiEditSwitch(&on))

	sub := helperObserver(t, srv, f.AbsPath)
	aiEditDelivered(t, aiEditSend(t, srv, f.Token, aiEditBody("e1", "make it [mock:end_turn]")))

	ack := receiveHelperType(t, sub, "wire/ack", "e1")
	var ackPayload struct {
		Mode     string `json:"mode"`
		BudgetMs int64  `json:"budgetMs"`
	}
	if err := json.Unmarshal(ack.Payload, &ackPayload); err != nil {
		t.Fatal(err)
	}
	if ackPayload.Mode != "jsonl" || ackPayload.BudgetMs != 300000 {
		t.Fatalf("ack payload = %+v", ackPayload)
	}

	status := receiveHelperEnvelope(t, sub)
	if status.Type != "wire/status" || status.Text != "Editing with Claude Code" {
		t.Fatalf("first frame after the ack = %s %q", status.Type, status.Text)
	}
	if status.ID != "e1" || len(status.Payload) != 0 {
		t.Fatalf("status frame = %+v", status)
	}

	done := receiveHelperType(t, sub, "wire/done", "e1")
	var result struct {
		HTML       string `json:"html"`
		Model      string `json:"model"`
		StopReason string `json:"stopReason"`
	}
	if err := json.Unmarshal(done.Payload, &result); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(result.HTML, "mock edit: make it") {
		t.Fatalf("done html = %q", result.HTML)
	}
	if result.Model != "mock(claude-opus-5-5)" {
		t.Fatalf("model = %q, want mock(claude-opus-5-5)", result.Model)
	}
}

func TestAIEditRequiresTheSaveToken(t *testing.T) {
	t.Setenv("MOCK_MODEL", "1")
	srv, f := setupLiveSyncTest(t)
	t.Cleanup(func() { srv.Hub.Shutdown() })
	t.Cleanup(srv.CancelAIEdits)
	var on atomic.Bool
	on.Store(true)
	srv.SetHooks(aiEditSwitch(&on))

	sub := helperObserver(t, srv, f.AbsPath)
	if w := aiEditSend(t, srv, "", aiEditBody("e1", "make it")); w.Code != http.StatusForbidden {
		t.Fatalf("tokenless status %d, want 403: %s", w.Code, w.Body.String())
	}
	select {
	case raw := <-sub.Ch:
		t.Fatalf("tokenless send published a frame: %s", raw)
	case <-time.After(300 * time.Millisecond):
	}
}

func TestAIEditOffIsRefused(t *testing.T) {
	t.Setenv("MOCK_MODEL", "1")
	srv, f := setupLiveSyncTest(t)
	t.Cleanup(func() { srv.Hub.Shutdown() })
	t.Cleanup(srv.CancelAIEdits)
	var on atomic.Bool
	srv.SetHooks(aiEditSwitch(&on))

	sub := helperObserver(t, srv, f.AbsPath)
	aiEditDelivered(t, aiEditSend(t, srv, f.Token, aiEditBody("e1", "make it")))

	env := receiveHelperType(t, sub, "wire/error", "e1")
	if code := helperErrorCode(t, env); code != "helper_not_granted" {
		t.Fatalf("error code = %q, want helper_not_granted", code)
	}
}

func TestAIEditOneAtATime(t *testing.T) {
	t.Setenv("MOCK_MODEL", "1")
	srv, f := setupLiveSyncTest(t)
	t.Cleanup(func() { srv.Hub.Shutdown() })
	t.Cleanup(srv.CancelAIEdits)
	var on atomic.Bool
	on.Store(true)
	srv.SetHooks(aiEditSwitch(&on))

	sub := helperObserver(t, srv, f.AbsPath)
	long := "make it " + strings.Repeat("x", 3000)
	aiEditDelivered(t, aiEditSend(t, srv, f.Token, aiEditBody("e1", long)))
	receiveHelperType(t, sub, "wire/ack", "e1")

	aiEditDelivered(t, aiEditSend(t, srv, f.Token, aiEditBody("e2", long)))
	if env := aiEditEnvelopeType(t, sub, "e2", 8); helperErrorCode(t, env) != "helper_busy" {
		t.Fatalf("busy error = %s", env.Payload)
	}

	aiEditDelivered(t, aiEditSend(t, srv, f.Token, aiEditBody("e1", long)))
	if env := aiEditEnvelopeType(t, sub, "e1", 8); helperErrorCode(t, env) != "duplicate_request" {
		t.Fatalf("duplicate error = %s", env.Payload)
	}

	aiEditDelivered(t, aiEditSend(t, srv, f.Token, `{"type":"wire/cancel","id":"e1"}`))
	if env := aiEditEnvelopeType(t, sub, "e1", 8); env.Type != "wire/error" || helperErrorCode(t, env) != "helper_cancelled" {
		t.Fatalf("cancel answer = %s %s", env.Type, env.Payload)
	}

	aiEditDelivered(t, aiEditSend(t, srv, f.Token, aiEditBody("e3", "short [mock:end_turn]")))
	if env := aiEditEnvelopeType(t, sub, "e3", 8); env.Type != "wire/done" {
		t.Fatalf("next request = %s %s", env.Type, env.Payload)
	}
}

func TestCancelAIEditsStopsRunningEdits(t *testing.T) {
	t.Setenv("MOCK_MODEL", "1")
	srv, f := setupLiveSyncTest(t)
	t.Cleanup(func() { srv.Hub.Shutdown() })
	t.Cleanup(srv.CancelAIEdits)
	var on atomic.Bool
	on.Store(true)
	srv.SetHooks(aiEditSwitch(&on))

	sub := helperObserver(t, srv, f.AbsPath)
	aiEditDelivered(t, aiEditSend(t, srv, f.Token, aiEditBody("e1", "make it "+strings.Repeat("x", 3000))))
	receiveHelperType(t, sub, "wire/ack", "e1")

	srv.CancelAIEdits()
	if env := aiEditEnvelopeType(t, sub, "e1", 8); env.Type != "wire/error" || helperErrorCode(t, env) != "helper_cancelled" {
		t.Fatalf("cancel answer = %s %s", env.Type, env.Payload)
	}
}

func TestAIEditReleasesSlotBeforeTerminalFrame(t *testing.T) {
	srv, f := setupLiveSyncTest(t)
	var on atomic.Bool
	on.Store(true)
	srv.SetHooks(aiEditSwitch(&on))
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	srv.AIEdit.Mu.Lock()
	srv.AIEdit.Running = map[string]wire.AIEditRun{f.AbsPath: {ID: "order", Cancel: cancel}}
	srv.AIEdit.Mu.Unlock()
	request := wire.Envelope{Type: "wire/request", ID: "order", File: f.AbsPath, Helper: "ai-edit", Payload: json.RawMessage(`{}`)}
	// Block the terminal frame's publication. The empty payload fails at once, so
	// the slot must already be free while the frame waits.
	srv.Hub.Mu.Lock()
	done := make(chan struct{})
	go func() { defer close(done); srv.RunAIEdit(ctx, cancel, f.AbsPath, request, aiedit.Payload{}) }()
	released := false
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		srv.AIEdit.Mu.Lock()
		_, busy := srv.AIEdit.Running[f.AbsPath]
		srv.AIEdit.Mu.Unlock()
		if !busy {
			released = true
			break
		}
		time.Sleep(time.Millisecond)
	}
	srv.Hub.Mu.Unlock()
	<-done
	if !released {
		t.Fatal("the terminal frame is waiting to publish and the AI edit slot is still held")
	}
}

func TestAIEditDuplicateRefusalIsNotRetained(t *testing.T) {
	t.Setenv("MOCK_MODEL", "1")
	srv, f := setupLiveSyncTest(t)
	t.Cleanup(func() { srv.Hub.Shutdown() })
	t.Cleanup(srv.CancelAIEdits)
	var on atomic.Bool
	on.Store(true)
	srv.SetHooks(aiEditSwitch(&on))
	sub := helperObserver(t, srv, f.AbsPath)
	long := "make it " + strings.Repeat("x", 3000)

	aiEditDelivered(t, aiEditSend(t, srv, f.Token, aiEditBody("e1", long)))
	receiveHelperType(t, sub, "wire/ack", "e1")
	aiEditDelivered(t, aiEditSend(t, srv, f.Token, aiEditBody("e1", long)))
	if env := aiEditEnvelopeType(t, sub, "e1", 8); helperErrorCode(t, env) != "duplicate_request" {
		t.Fatalf("duplicate error = %s", env.Payload)
	}
	aiEditDelivered(t, aiEditSend(t, srv, f.Token, `{"type":"wire/cancel","id":"e1"}`))
	if env := aiEditEnvelopeType(t, sub, "e1", 8); env.Type != "wire/error" || helperErrorCode(t, env) != "helper_cancelled" {
		t.Fatalf("cancel answer = %s %s", env.Type, env.Payload)
	}
	srv.Hub.Mu.Lock()
	retained := string(srv.Hub.Chans[f.AbsPath].Terminal["e1"].Frame)
	srv.Hub.Mu.Unlock()
	if !strings.Contains(retained, "helper_cancelled") {
		t.Fatalf("retained outcome = %s", retained)
	}
}

func TestAIEditDescribeIsRefused(t *testing.T) {
	t.Setenv("MOCK_MODEL", "1")
	srv, f := setupLiveSyncTest(t)
	t.Cleanup(srv.CancelAIEdits)
	t.Cleanup(func() { srv.Hub.Shutdown() })
	var on atomic.Bool
	on.Store(true)
	srv.SetHooks(aiEditSwitch(&on))
	sub := helperObserver(t, srv, f.AbsPath)
	body := strings.Replace(aiEditBody("describe", "rewrite"), "wire/request", "wire/describe", 1)
	aiEditDelivered(t, aiEditSend(t, srv, f.Token, body))
	env := aiEditEnvelopeType(t, sub, "describe", 8)
	if env.Type != "wire/error" || helperErrorCode(t, env) != "invalid_type" {
		t.Fatalf("describe answer = %s %s", env.Type, env.Payload)
	}
}
