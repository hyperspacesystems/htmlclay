package agentlane

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// turnHost is an app that keeps one live turn.
type turnHost struct {
	*fakeHost
	status string
	note   string
	seen   []string
}

func (h *turnHost) ReportTurnStatus(ctx context.Context, turnID, text string) (bool, error) {
	if turnID != "turn_1234567890abcdef1234" {
		return false, nil
	}
	h.status = text
	h.seen = append(h.seen, "status")
	return true, nil
}

func (h *turnHost) ReportTurnDone(ctx context.Context, turnID, note string) (bool, error) {
	if turnID != "turn_1234567890abcdef1234" {
		return false, nil
	}
	h.note = note
	h.seen = append(h.seen, "done")
	return true, nil
}

// TestAgentLaneTurns guards the two routes a live session reports its own
// progress on: the lane's own address, no browser headers, and the agent token.
func TestAgentLaneTurns(t *testing.T) {
	authed := map[string]string{"Authorization": "Bearer " + bindingTestToken}
	const liveTurn = "/_/agent/v1/turns/turn_1234567890abcdef1234"
	handler := func() (http.Handler, *turnHost) {
		host := &turnHost{fakeHost: agentTestHostWith()}
		return Handler(host, agentTestPort, RequireToken(bindingTestToken, bindingTestFile)), host
	}

	t.Run("refuses a request with no token", func(t *testing.T) {
		lane, _ := handler()
		rec := bindingRequest(t, lane, http.MethodPost, liveTurn+"/status", `{"text":"halfway"}`, nil)
		if rec.Code != http.StatusUnauthorized {
			t.Fatalf("POST status = %d %s, want 401 without the agent token", rec.Code, rec.Body.String())
		}
	})

	t.Run("refuses a request a browser made", func(t *testing.T) {
		lane, _ := handler()
		headers := map[string]string{"Authorization": "Bearer " + bindingTestToken, "Origin": "http://127.0.0.1"}
		rec := bindingRequest(t, lane, http.MethodPost, liveTurn+"/done", `{"note":"done"}`, headers)
		if rec.Code != http.StatusForbidden {
			t.Fatalf("a browser's POST done = %d %s, want 403", rec.Code, rec.Body.String())
		}
	})

	t.Run("refuses a request that named another address", func(t *testing.T) {
		lane, _ := handler()
		req := httptest.NewRequest(http.MethodPost, "http://"+agentTestHost+liveTurn+"/status", strings.NewReader(`{"text":"halfway"}`))
		req.Header.Set("Authorization", "Bearer "+bindingTestToken)
		req.Host = "example.test:24190"
		rec := httptest.NewRecorder()
		lane.ServeHTTP(rec, req)
		if rec.Code != http.StatusForbidden {
			t.Fatalf("a foreign Host's POST status = %d %s, want 403", rec.Code, rec.Body.String())
		}
	})

	t.Run("answers a live turn", func(t *testing.T) {
		lane, host := handler()
		rec := bindingRequest(t, lane, http.MethodPost, liveTurn+"/status", `{"text":"  halfway  "}`, authed)
		if rec.Code != http.StatusOK {
			t.Fatalf("POST status = %d %s, want 200", rec.Code, rec.Body.String())
		}
		if host.status != "halfway" {
			t.Fatalf("the turn was told %q, want the trimmed line", host.status)
		}
		rec = bindingRequest(t, lane, http.MethodPost, liveTurn+"/done", `{"note":"wrote the header"}`, authed)
		if rec.Code != http.StatusOK {
			t.Fatalf("POST done = %d %s, want 200", rec.Code, rec.Body.String())
		}
		if host.note != "wrote the header" {
			t.Fatalf("done carried %q", host.note)
		}
	})

	t.Run("answers 404 for a turn nobody is running", func(t *testing.T) {
		lane, _ := handler()
		rec := bindingRequest(t, lane, http.MethodPost, "/_/agent/v1/turns/turn_ffffffffffffffffffff/status", `{"text":"halfway"}`, authed)
		if rec.Code != http.StatusNotFound {
			t.Fatalf("POST status on a finished turn = %d %s, want 404", rec.Code, rec.Body.String())
		}
	})

	t.Run("refuses a GET", func(t *testing.T) {
		lane, _ := handler()
		rec := bindingRequest(t, lane, http.MethodGet, liveTurn+"/status", "", authed)
		if rec.Code != http.StatusMethodNotAllowed {
			t.Fatalf("GET status = %d %s, want 405", rec.Code, rec.Body.String())
		}
	})
}
