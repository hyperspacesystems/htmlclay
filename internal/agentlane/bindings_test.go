package agentlane

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

const (
	bindingTestToken = "cccccccccccccccccccccccccccccccccccccccccccccccccccccccccccccccc"
	bindingTestFile  = "/test/agent-token"
	bindingSession   = "3f2504e0-4f89-41d3-9a0c-0305e82c3301"
)

// bindingHost is an app that keeps its links in memory.
type bindingHost struct {
	*fakeHost
	rows    map[string]SessionBinding
	deleted []string
}

func (h *bindingHost) PutBinding(ctx context.Context, req SessionBinding) (SessionBinding, error) {
	if !strings.HasPrefix(req.Path, "/") {
		return SessionBinding{}, ErrInvalidBinding
	}
	if req.Session != bindingSession {
		return SessionBinding{}, ErrBindingRefused
	}
	req.ID = "binding-1"
	h.rows[req.Path] = req
	return req, nil
}

func (h *bindingHost) GetBinding(ctx context.Context, path string) (SessionBinding, bool, error) {
	b, ok := h.rows[path]
	return b, ok, nil
}

func (h *bindingHost) DeleteBinding(ctx context.Context, id string) (bool, error) {
	h.deleted = append(h.deleted, id)
	for path, row := range h.rows {
		if row.ID == id {
			delete(h.rows, path)
			return true, nil
		}
	}
	return false, nil
}

func newBindingHost() *bindingHost {
	return &bindingHost{fakeHost: agentTestHostWith(), rows: map[string]SessionBinding{}}
}

// bindingRequest drives the lane's handler with a body and headers of its own.
func bindingRequest(t *testing.T, host http.Handler, method, target, body string, headers map[string]string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(method, "http://"+agentTestHost+target, strings.NewReader(body))
	for name, value := range headers {
		req.Header.Set(name, value)
	}
	rec := httptest.NewRecorder()
	host.ServeHTTP(rec, req)
	return rec
}

// TestAgentLaneBindings guards the route that records a session link: it needs
// the lane's own address, no browser headers and the agent token, and it
// answers one binding, never a list of sessions.
func TestAgentLaneBindings(t *testing.T) {
	authed := map[string]string{"Authorization": "Bearer " + bindingTestToken}
	body := `{"path":"` + agentTrustedPath + `","kind":"claude","session":"` + bindingSession + `","name":"fix the build"}`
	handler := func() (http.Handler, *bindingHost) {
		host := newBindingHost()
		return Handler(host, agentTestPort, RequireToken(bindingTestToken, bindingTestFile)), host
	}

	t.Run("refuses a request with no token", func(t *testing.T) {
		lane, _ := handler()
		rec := bindingRequest(t, lane, http.MethodPost, "/_/agent/v1/bindings", body, nil)
		if rec.Code != http.StatusUnauthorized {
			t.Fatalf("POST bindings = %d %s, want 401 without the agent token", rec.Code, rec.Body.String())
		}
	})

	t.Run("refuses a request a browser made", func(t *testing.T) {
		lane, _ := handler()
		rec := bindingRequest(t, lane, http.MethodPost, "/_/agent/v1/bindings", body, map[string]string{
			"Authorization": "Bearer " + bindingTestToken,
			"Origin":        "http://notes.htmlclay.localhost:24190",
		})
		if rec.Code != http.StatusForbidden {
			t.Fatalf("POST bindings with Origin = %d %s, want 403", rec.Code, rec.Body.String())
		}
	})

	t.Run("records, reads and deletes one binding", func(t *testing.T) {
		lane, host := handler()
		rec := bindingRequest(t, lane, http.MethodPost, "/_/agent/v1/bindings", body, authed)
		if rec.Code != http.StatusOK {
			t.Fatalf("POST bindings = %d %s", rec.Code, rec.Body.String())
		}
		written := decodeAgentBody[SessionBinding](t, rec)
		if written.ID != "binding-1" || written.Session != bindingSession {
			t.Fatalf("binding = %+v, want the host's own binding", written)
		}

		rec = bindingRequest(t, lane, http.MethodGet, "/_/agent/v1/bindings?path="+agentTrustedPath, "", authed)
		if rec.Code != http.StatusOK {
			t.Fatalf("GET bindings = %d %s", rec.Code, rec.Body.String())
		}
		if got := decodeAgentBody[SessionBinding](t, rec); got.Path != agentTrustedPath {
			t.Fatalf("GET bindings = %+v, want the binding for the file", got)
		}

		rec = bindingRequest(t, lane, http.MethodGet, "/_/agent/v1/bindings?path=/Users/x/other.html", "", authed)
		if rec.Code != http.StatusNotFound {
			t.Fatalf("GET a file with no binding = %d %s, want 404", rec.Code, rec.Body.String())
		}
		rec = bindingRequest(t, lane, http.MethodGet, "/_/agent/v1/bindings", "", authed)
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("GET bindings with no path = %d %s, want 400", rec.Code, rec.Body.String())
		}

		rec = bindingRequest(t, lane, http.MethodDelete, "/_/agent/v1/bindings/binding-1", "", authed)
		if rec.Code != http.StatusOK {
			t.Fatalf("DELETE bindings = %d %s", rec.Code, rec.Body.String())
		}
		if len(host.deleted) != 1 || host.deleted[0] != "binding-1" {
			t.Fatalf("the host deleted %v, want binding-1", host.deleted)
		}
		if len(host.rows) != 0 {
			t.Fatalf("rows = %+v, want the binding gone", host.rows)
		}
	})

	t.Run("answers a refused file and a bad body", func(t *testing.T) {
		lane, _ := handler()
		refused := `{"path":"/Users/x/elsewhere.html","kind":"claude","session":"aaaaaaaa-4f89-41d3-9a0c-0305e82c3301"}`
		rec := bindingRequest(t, lane, http.MethodPost, "/_/agent/v1/bindings", refused, authed)
		if rec.Code != http.StatusForbidden || agentRefusal(t, rec) != codeBindingRefused {
			t.Fatalf("POST a refused file = %d %s, want 403 %s", rec.Code, rec.Body.String(), codeBindingRefused)
		}
		rec = bindingRequest(t, lane, http.MethodPost, "/_/agent/v1/bindings", `{"path":"relative.html","kind":"claude","session":"`+bindingSession+`"}`, authed)
		if rec.Code != http.StatusBadRequest || agentRefusal(t, rec) != codeInvalidBinding {
			t.Fatalf("POST an invalid binding = %d %s, want 400 %s", rec.Code, rec.Body.String(), codeInvalidBinding)
		}
		rec = bindingRequest(t, lane, http.MethodPost, "/_/agent/v1/bindings", "not json", authed)
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("POST a body that is not JSON = %d %s, want 400", rec.Code, rec.Body.String())
		}
	})

	t.Run("refuses a method the route does not take", func(t *testing.T) {
		lane, _ := handler()
		rec := bindingRequest(t, lane, http.MethodPut, "/_/agent/v1/bindings", body, authed)
		if rec.Code != http.StatusMethodNotAllowed {
			t.Fatalf("PUT bindings = %d %s, want 405", rec.Code, rec.Body.String())
		}
	})
}

// TestAgentLaneBindingsAbsentHost guards a host that keeps no links: the route
// is there and answers that it is not, rather than pretending a binding exists.
func TestAgentLaneBindingsAbsentHost(t *testing.T) {
	lane := Handler(agentTestHostWith(), agentTestPort)
	rec := bindingRequest(t, lane, http.MethodGet, "/_/agent/v1/bindings?path="+agentTrustedPath, "", nil)
	if rec.Code != http.StatusNotFound {
		t.Fatalf("GET bindings on a host with no links = %d %s, want 404", rec.Code, rec.Body.String())
	}
	body, err := json.Marshal(SessionBinding{Path: agentTrustedPath})
	if err != nil {
		t.Fatal(err)
	}
	rec = bindingRequest(t, lane, http.MethodPost, "/_/agent/v1/bindings", string(body), nil)
	if rec.Code != http.StatusNotFound {
		t.Fatalf("POST bindings on a host with no links = %d %s, want 404", rec.Code, rec.Body.String())
	}
}
