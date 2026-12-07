package main

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/panphora/htmlclay/internal/pageopen"
)

// The page's answer comes from the request's text alone, so a page can never
// learn whether a file exists. Bug that fails it: asking the disk before
// answering.
func TestOpenForPageAnswersFromTheTextAlone(t *testing.T) {
	home, err := resolveSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	a := buildTestApp(t, home, t.TempDir())
	a.rt.openPath = func(string, string) error { return nil }
	page := filepath.Join(home, "site", "page.html")

	cases := []struct{ kind, path, want string }{
		{"document", "~/.ssh/x.pdf", pageopen.ErrHidden.Error()},
		{"document", "/etc/hosts", pageopen.ErrOutside.Error()},
		{"document", "~/a.html", pageopen.ErrNotDocument.Error()},
		{"bogus", "~/a.pdf", pageopen.ErrKind.Error()},
		{"document", "~/gone.pdf", ""},
	}
	for _, c := range cases {
		if got := a.openForPage(page, c.kind, c.path); got != c.want {
			t.Errorf("openForPage(%q, %q) = %q, want %q", c.kind, c.path, got, c.want)
		}
	}
}

// The action runs on the real path the disk confirms, and never at all when the
// disk refuses. Bug that fails it: acting on the page's text instead of the
// resolved path.
func TestOpenNowDoesTheActionOnTheRealPath(t *testing.T) {
	home, err := resolveSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	a := buildTestApp(t, home, t.TempDir())
	calls := make(chan string, 4)
	a.rt.openPath = func(kind, path string) error {
		calls <- kind + "|" + path
		return nil
	}
	docs := filepath.Join(home, "Docs")
	if err := os.MkdirAll(docs, 0o755); err != nil {
		t.Fatal(err)
	}
	doc := filepath.Join(docs, "a.pdf")
	if err := os.WriteFile(doc, []byte("%PDF"), 0o644); err != nil {
		t.Fatal(err)
	}

	if err := a.openNow(pageopen.Document, doc); err != nil {
		t.Fatalf("openNow(document): %v", err)
	}
	if got, want := <-calls, "document|"+doc; got != want {
		t.Errorf("seam got %q, want %q", got, want)
	}
	if err := a.openNow(pageopen.Document, filepath.Join(docs, "missing.pdf")); err == nil {
		t.Error("a missing file must fail")
	}
	select {
	case got := <-calls:
		t.Errorf("a missing file reached the seam: %q", got)
	default:
	}
	if err := a.openNow(pageopen.Folder, docs); err != nil {
		t.Fatalf("openNow(folder): %v", err)
	}
	if got, want := <-calls, "folder|"+docs; got != want {
		t.Errorf("seam got %q, want %q", got, want)
	}
}

// The reply comes first and the action after it, so what the disk says never
// reaches the page. Bug that fails it: doing the action before answering, or
// never doing it at all.
func TestOpenForPageCallsTheSeamAfterReplying(t *testing.T) {
	home, err := resolveSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	a := buildTestApp(t, home, t.TempDir())
	calls := make(chan string, 4)
	a.rt.openPath = func(kind, path string) error {
		calls <- kind + "|" + path
		return nil
	}
	docs := filepath.Join(home, "Docs")
	if err := os.MkdirAll(docs, 0o755); err != nil {
		t.Fatal(err)
	}
	page := filepath.Join(home, "site", "page.html")

	if got := a.openForPage(page, "reveal", "~/Docs"); got != "" {
		t.Fatalf("openForPage = %q, want no refusal", got)
	}
	select {
	case got := <-calls:
		if want := "reveal|" + docs; got != want {
			t.Errorf("seam got %q, want %q", got, want)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("the seam was never called")
	}
}

// One page may ask five times in ten seconds; the window rolls forward and other
// pages are unaffected. Bug that fails it: a limit shared by every page, or one
// that never resets.
func TestOpenLimitAllowsFiveInTenSeconds(t *testing.T) {
	var limit openLimit
	t0 := time.Now()
	for i := 0; i < 5; i++ {
		if !limit.allow("p", t0) {
			t.Fatalf("request %d refused, want allowed", i+1)
		}
	}
	if limit.allow("p", t0) {
		t.Error("the sixth request was allowed, want refused")
	}
	if !limit.allow("q", t0) {
		t.Error("another page was refused, want allowed")
	}
	if !limit.allow("p", t0.Add(11*time.Second)) {
		t.Error("a request after the window was refused, want allowed")
	}
}

// pageOpenReq sends one request through the app's real host router.
func pageOpenReq(t *testing.T, a *app, method, target string, body []byte, edit func(*http.Request)) *httptest.ResponseRecorder {
	t.Helper()
	u, err := url.Parse(target)
	if err != nil {
		t.Fatalf("parse %q: %v", target, err)
	}
	req := httptest.NewRequest(method, target, bytes.NewReader(body))
	req.Host = u.Host
	if edit != nil {
		edit(req)
	}
	w := httptest.NewRecorder()
	a.serveHost(w, req)
	return w
}

// A loose page reaches its safe action through the real router, with the token
// from its own meta answer. Bug that fails it: the route missing from the loose
// site's server, or the hook never wired.
func TestLoosePageReachesOpenThroughTheRouter(t *testing.T) {
	home, err := resolveSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	a := newTestApp(t, home)
	calls := make(chan string, 4)
	a.rt.openPath = func(kind, path string) error {
		calls <- kind + "|" + path
		return nil
	}
	docs := filepath.Join(home, "Docs")
	if err := os.MkdirAll(docs, 0o755); err != nil {
		t.Fatal(err)
	}
	doc := filepath.Join(home, "site", "page.htmlclay")
	writeTestFile(t, doc, "<!DOCTYPE html><html><head><title>Page</title></head><body></body></html>")
	s, _ := a.openForTest(t, doc)
	f, ok := s.sessions.LookupByPath(doc)
	if !ok {
		t.Fatalf("%s is not registered", doc)
	}
	docURL := "http://" + s.host + "/site/page.htmlclay"

	meta := pageOpenReq(t, a, http.MethodGet, "http://"+s.host+"/_/meta/"+f.Token, nil, nil)
	if meta.Code != http.StatusOK {
		t.Fatalf("meta = %d (%s)", meta.Code, meta.Body.String())
	}
	var answer struct {
		Document struct {
			Actions map[string]struct {
				Post string `json:"post"`
			} `json:"actions"`
		} `json:"document"`
	}
	if err := json.Unmarshal(meta.Body.Bytes(), &answer); err != nil {
		t.Fatal(err)
	}
	post := answer.Document.Actions["open"].Post
	if post != "/_/open/"+f.Token {
		t.Fatalf("actions.open.post = %q, want %q (%s)", post, "/_/open/"+f.Token, meta.Body.String())
	}

	mine := func(r *http.Request) {
		r.Header.Set("Origin", "http://"+s.host)
		r.Header.Set("Sec-Fetch-Site", "same-origin")
		r.Header.Set("Document-URL", docURL)
		r.Header.Set("Content-Type", "application/json")
	}
	w := pageOpenReq(t, a, http.MethodPost, "http://"+s.host+post, []byte(`{"action":"folder","path":"~/Docs"}`), mine)
	if w.Code != http.StatusOK {
		t.Fatalf("POST %s = %d (%s)", post, w.Code, w.Body.String())
	}
	select {
	case got := <-calls:
		if want := "folder|" + docs; got != want {
			t.Errorf("seam got %q, want %q", got, want)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("the seam was never called")
	}
}
