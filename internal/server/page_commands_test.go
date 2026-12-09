package server

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/panphora/htmlclay/internal/pagecall"
	"github.com/panphora/htmlclay/internal/session"
)

// pageCallHooks wires both page-command hooks, recording what each is handed.
func pageCallHooks(calls *[]string, status int, reply string, events ...string) Hooks {
	return Hooks{
		PageCall: func(ctx context.Context, page pagecall.Ref, body []byte) (int, []byte) {
			*calls = append(*calls, "call|"+page.Path+"|"+page.Root+"|"+string(body))
			return status, []byte(reply)
		},
		PageEvents: func(ctx context.Context, page pagecall.Ref, send func([]byte) bool) {
			*calls = append(*calls, "events|"+page.Path+"|"+page.Root)
			for _, line := range events {
				if !send([]byte(line)) {
					return
				}
			}
		},
	}
}

// pageCallRequest asks a page route the way a page's tab does: same-origin,
// with the page's own address in Document-URL.
func pageCallRequest(t *testing.T, srv *Server, method, route, token, documentURL, ua string) *http.Request {
	t.Helper()
	req := httptest.NewRequest(method, route+token, strings.NewReader(`{"method":"use"}`))
	req.Host = fmt.Sprintf("127.0.0.1:%d", srv.port)
	sameOriginHeaders(req)
	if documentURL != "" {
		req.Header.Set("Document-URL", documentURL)
	}
	if ua != "" {
		req.Header.Set("User-Agent", ua)
	}
	return req
}

func pageDocumentURL(srv *Server, f *session.File) string {
	return fmt.Sprintf("http://127.0.0.1:%d/%s", srv.port, f.Rel())
}

// TestPageCommandsAreOfferedOnlyWithTheHooks keeps commands off a page with no
// host behind them, and out of an app window.
// Bug: commands offered in an app window or with no host behind them.
func TestPageCommandsAreOfferedOnlyWithTheHooks(t *testing.T) {
	srv, f, _ := setupHandlerTest(t)
	var calls []string
	srv.SetHooks(pageCallHooks(&calls, http.StatusOK, `{"ok":true}`))

	meta := getThroughMux(t, srv, "/_/meta/"+f.Token)
	if got, want := documentActionsFromMeta(t, meta.Body.Bytes())["commands"], "/_/page-call/"+f.Token; got != want {
		t.Fatalf("actions.commands.post = %q, want %q (%q)", got, want, meta.Body.String())
	}

	appWindow := "Mozilla/5.0 AppleWebKit/605.1.15 " + AppWindowUserAgent + "2"
	req := pageCallRequest(t, srv, "POST", "/_/page-call/", f.Token, pageDocumentURL(srv, f), appWindow)
	if w := serveTest(srv, req); w.Code != http.StatusNotFound {
		t.Errorf("page-call in an app window: got %d, want 404 (%q)", w.Code, w.Body.String())
	}
	req = httptest.NewRequest("GET", "/_/meta/"+f.Token, nil)
	req.Host = fmt.Sprintf("127.0.0.1:%d", srv.port)
	req.Header.Set("User-Agent", appWindow)
	if raw := serveTest(srv, req).Body.String(); strings.Contains(raw, `"commands"`) {
		t.Errorf("an app window is offered page commands: %q", raw)
	}
	if len(calls) != 0 {
		t.Fatalf("an app window reached the hooks: %v", calls)
	}

	srv.SetHooks(Hooks{})
	if raw := getThroughMux(t, srv, "/_/meta/"+f.Token).Body.String(); strings.Contains(raw, `"commands"`) {
		t.Errorf("a host with no page commands advertises them: %q", raw)
	}
	for _, c := range []struct{ method, route string }{{"POST", "/_/page-call/"}, {"GET", "/_/page-events/"}} {
		w := serveTest(srv, pageCallRequest(t, srv, c.method, c.route, f.Token, pageDocumentURL(srv, f), ""))
		if w.Code != http.StatusNotFound {
			t.Errorf("%s %s without hooks: got %d, want 404 (%q)", c.method, c.route, w.Code, w.Body.String())
		}
	}
}

func serveTest(srv *Server, req *http.Request) *httptest.ResponseRecorder {
	w := httptest.NewRecorder()
	srv.httpServer.Handler.ServeHTTP(w, req)
	return w
}

// TestPageCallReachesTheHookWithThePagesOwnFile gives the hook the token's own
// document, and refuses another page or site.
// Bug: the hook reached by another page or site.
func TestPageCallReachesTheHookWithThePagesOwnFile(t *testing.T) {
	srv, f, _ := setupHandlerTest(t)
	otherPath := filepath.Join(filepath.Dir(f.Path()), "other.htmlclay")
	if err := os.WriteFile(otherPath, []byte("<!DOCTYPE html><p>other</p>"), 0o644); err != nil {
		t.Fatal(err)
	}
	other, err := srv.sessions.Register(otherPath, session.ViaOsOpen)
	if err != nil {
		t.Fatal(err)
	}
	var calls []string
	srv.SetHooks(pageCallHooks(&calls, http.StatusOK, `{"ok":true,"value":null}`))

	url := pageDocumentURL(srv, f)
	w := serveTest(srv, pageCallRequest(t, srv, "POST", "/_/page-call/", f.Token, url, ""))
	if w.Code != http.StatusOK {
		t.Fatalf("page-call: got %d, want 200 (%q)", w.Code, w.Body.String())
	}
	if got := strings.TrimSpace(w.Body.String()); got != `{"ok":true,"value":null}` {
		t.Errorf("reply = %q, want the hook's body as written", got)
	}
	want := "call|" + f.AbsPath + "||" + `{"method":"use"}`
	if len(calls) != 1 || calls[0] != want {
		t.Fatalf("hook calls = %v, want %v", calls, want)
	}

	cases := []struct {
		name        string
		token       string
		documentURL string
		sameOrigin  bool
		want        int
	}{
		{"no Sec-Fetch-Site", f.Token, url, false, http.StatusForbidden},
		{"another token", "not-a-token", url, true, http.StatusUnauthorized},
		{"no Document-URL", f.Token, "", true, http.StatusForbidden},
		{"another page's address", f.Token, fmt.Sprintf("http://127.0.0.1:%d/%s", srv.port, other.Rel()), true, http.StatusForbidden},
	}
	for _, c := range cases {
		req := pageCallRequest(t, srv, "POST", "/_/page-call/", c.token, c.documentURL, "")
		if !c.sameOrigin {
			req.Header.Set("Sec-Fetch-Site", "cross-site")
		}
		if w := serveTest(srv, req); w.Code != c.want {
			t.Errorf("%s: got %d, want %d (%q)", c.name, w.Code, c.want, w.Body.String())
		}
	}
	if len(calls) != 1 {
		t.Fatalf("a refused request reached the hook: %v", calls)
	}
}

// TestPageEventsStreamsTheHooksLines writes each line as it comes, flushed.
// Bug: lines held in a buffer or run together.
func TestPageEventsStreamsTheHooksLines(t *testing.T) {
	srv, f, _ := setupHandlerTest(t)
	var calls []string
	srv.SetHooks(pageCallHooks(&calls, http.StatusOK, "", `{"type":"hello"}`, `{"type":"stdout","data":"hi"}`))
	url := pageDocumentURL(srv, f)

	ts := httptest.NewServer(srv.httpServer.Handler)
	defer ts.Close()
	req, err := http.NewRequest("GET", ts.URL+"/_/page-events/"+f.Token, nil)
	if err != nil {
		t.Fatal(err)
	}
	req.Host = fmt.Sprintf("127.0.0.1:%d", srv.port)
	req.Header.Set("Sec-Fetch-Site", "same-origin")
	req.Header.Set("Document-URL", url)
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		t.Fatalf("events: got %d, want 200", res.StatusCode)
	}
	if got := res.Header.Get("Content-Type"); got != "application/x-ndjson" {
		t.Errorf("Content-Type = %q, want application/x-ndjson", got)
	}
	body, err := io.ReadAll(res.Body)
	if err != nil {
		t.Fatal(err)
	}
	want := "{\"type\":\"hello\"}\n{\"type\":\"stdout\",\"data\":\"hi\"}\n"
	if string(body) != want {
		t.Fatalf("body = %q, want %q", body, want)
	}
}

// serviceCallHooks wires both service hooks, recording what each is handed.
func serviceCallHooks(calls *[]string, status int, reply string, events ...string) Hooks {
	return Hooks{
		ServiceCall: func(ctx context.Context, page pagecall.Ref, body []byte) (int, []byte) {
			*calls = append(*calls, "call|"+page.Path+"|"+page.Root+"|"+string(body))
			return status, []byte(reply)
		},
		ServiceEvents: func(ctx context.Context, page pagecall.Ref, send func([]byte) bool) {
			*calls = append(*calls, "events|"+page.Path+"|"+page.Root)
			for _, line := range events {
				if !send([]byte(line)) {
					return
				}
			}
		},
	}
}

// serviceCallRequest asks a service route the way a page's tab does: same
// origin, the page's own address in Document-URL, and body as the call.
func serviceCallRequest(t *testing.T, srv *Server, method, route, token, documentURL, body string) *http.Request {
	t.Helper()
	req := httptest.NewRequest(method, route+token, strings.NewReader(body))
	req.Host = fmt.Sprintf("127.0.0.1:%d", srv.port)
	sameOriginHeaders(req)
	if documentURL != "" {
		req.Header.Set("Document-URL", documentURL)
	}
	return req
}

// TestServiceRoutesAreOfferedOnlyToBrowserTabs advertises where a page sends
// its service calls and answers both routes, but never for an app window or a
// host with no hook behind them.
// Bug: advertising actions.services to an app window, or serving a call without
// the same-origin and Document-URL checks.
func TestServiceRoutesAreOfferedOnlyToBrowserTabs(t *testing.T) {
	srv, f, _ := setupHandlerTest(t)
	var calls []string
	srv.SetHooks(serviceCallHooks(&calls, http.StatusOK, `{"ok":true}`))

	meta := getThroughMux(t, srv, "/_/meta/"+f.Token)
	if got, want := documentActionsFromMeta(t, meta.Body.Bytes())["services"], "/_/service-call/"+f.Token; got != want {
		t.Fatalf("actions.services.post = %q, want %q (%q)", got, want, meta.Body.String())
	}

	appWindow := "Mozilla/5.0 AppleWebKit/605.1.15 " + AppWindowUserAgent + "2"
	req := pageCallRequest(t, srv, "POST", "/_/service-call/", f.Token, pageDocumentURL(srv, f), appWindow)
	if w := serveTest(srv, req); w.Code != http.StatusNotFound {
		t.Errorf("service-call in an app window: got %d, want 404 (%q)", w.Code, w.Body.String())
	}
	req = httptest.NewRequest("GET", "/_/meta/"+f.Token, nil)
	req.Host = fmt.Sprintf("127.0.0.1:%d", srv.port)
	req.Header.Set("User-Agent", appWindow)
	if raw := serveTest(srv, req).Body.String(); strings.Contains(raw, `"services"`) {
		t.Errorf("an app window is offered service calls: %q", raw)
	}
	if len(calls) != 0 {
		t.Fatalf("an app window reached the service hooks: %v", calls)
	}

	url := pageDocumentURL(srv, f)
	body := `{"type":"describe","service":"local-search"}`
	req = httptest.NewRequest("POST", "/_/service-call/"+f.Token, strings.NewReader(body))
	req.Host = fmt.Sprintf("127.0.0.1:%d", srv.port)
	req.Header.Set("Document-URL", url)
	req.Header.Set("Origin", "http://elsewhere.example")
	req.Header.Set("Sec-Fetch-Site", "cross-site")
	if w := serveTest(srv, req); w.Code != http.StatusForbidden {
		t.Errorf("a cross-site service-call: got %d, want 403 (%q)", w.Code, w.Body.String())
	}
	req = pageCallRequest(t, srv, "POST", "/_/service-call/", f.Token, "", "")
	if w := serveTest(srv, req); w.Code != http.StatusForbidden {
		t.Errorf("a service-call with no Document-URL: got %d, want 403 (%q)", w.Code, w.Body.String())
	}
	if n := len(calls); n != 0 {
		t.Fatalf("a refused request reached the service hooks: %v", calls)
	}

	w := serveTest(srv, serviceCallRequest(t, srv, "POST", "/_/service-call/", f.Token, url, body))
	if w.Code != http.StatusOK || w.Body.String() != `{"ok":true}` {
		t.Fatalf("POST /_/service-call/<tok> = %d %q, want the hook's answer", w.Code, w.Body.String())
	}
	if len(calls) != 1 || !strings.HasPrefix(calls[0], "call|"+f.Path()+"||") || !strings.HasSuffix(calls[0], body) {
		t.Fatalf("the hook was handed %v, want this page and the call's body", calls)
	}

	srv.SetHooks(Hooks{})
	meta = getThroughMux(t, srv, "/_/meta/"+f.Token)
	if _, offered := documentActionsFromMeta(t, meta.Body.Bytes())["services"]; offered {
		t.Errorf("a host with no service hook advertises one: %q", meta.Body.String())
	}
	for _, c := range []struct{ method, route string }{{"POST", "/_/service-call/"}, {"GET", "/_/service-events/"}} {
		w := serveTest(srv, pageCallRequest(t, srv, c.method, c.route, f.Token, url, ""))
		if w.Code != http.StatusNotFound {
			t.Errorf("%s %s without hooks: got %d, want 404 (%q)", c.method, c.route, w.Code, w.Body.String())
		}
	}
}

// TestServiceRoutesRedactTheirTokens keeps a service token out of the log.
// Bug: logging the token a page's service call named.
func TestServiceRoutesRedactTheirTokens(t *testing.T) {
	for _, path := range []string{"/_/service-call/deadbeefdeadbeef", "/_/service-events/deadbeefdeadbeef"} {
		if got := redactPath(path); strings.Contains(got, "deadbeef") {
			t.Errorf("redactPath(%q) = %q, want the token hidden", path, got)
		}
	}
}

// TestServiceEventsStreamThroughTheMux sends the shared service stream to a
// tab, and refuses one from another page's token.
// Bug: a service event stream reaching another document's tab.
func TestServiceEventsStreamThroughTheMux(t *testing.T) {
	srv, f, _ := setupHandlerTest(t)
	var calls []string
	srv.SetHooks(serviceCallHooks(&calls, http.StatusOK, `{"ok":true}`, `{"type":"hello"}`, `{"type":"progress","id":"0123456789abcdef"}`))
	w := serveTest(srv, pageCallRequest(t, srv, "GET", "/_/service-events/", f.Token, pageDocumentURL(srv, f), ""))
	if w.Code != http.StatusOK {
		t.Fatalf("GET /_/service-events/<tok> = %d (%q)", w.Code, w.Body.String())
	}
	if got := w.Body.String(); got != "{\"type\":\"hello\"}\n{\"type\":\"progress\",\"id\":\"0123456789abcdef\"}\n" {
		t.Fatalf("the stream = %q, want the hook's two lines", got)
	}
	otherPath := filepath.Join(filepath.Dir(f.Path()), "other2.htmlclay")
	if err := os.WriteFile(otherPath, []byte("<!DOCTYPE html><p>other</p>"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := srv.sessions.Register(otherPath, session.ViaOsOpen); err != nil {
		t.Fatal(err)
	}
	w = serveTest(srv, pageCallRequest(t, srv, "GET", "/_/service-events/", "000000000000000", pageDocumentURL(srv, f), ""))
	if w.Code == http.StatusOK {
		t.Fatalf("a stream asked with an unknown token: got %d, want it refused (%q)", w.Code, w.Body.String())
	}
}
