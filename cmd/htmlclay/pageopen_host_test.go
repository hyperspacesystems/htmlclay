package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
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
	outside := "/etc/hosts"
	if runtime.GOOS == "windows" {
		outside = `C:\Windows\win.ini`
	}

	cases := []struct{ kind, path, want string }{
		{"document", "~/.ssh/x.pdf", pageopen.ErrHidden.Error()},
		{"document", outside, pageopen.ErrOutside.Error()},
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
// pages are unaffected. Bug that fails it: a page limit that never resets, or one
// page's requests counted against another's.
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

// The per-page limit also caps long use, and all pages together are capped, so
// neither one page nor a pack of sibling pages opens windows forever. Bug that
// fails it: only the short per-page limit (one page or a pack of sibling pages
// keeps opening windows forever).
func TestOpenLimitCapsLongUseAndAllPagesTogether(t *testing.T) {
	t0 := time.Now()

	var one openLimit
	for i := 0; i < 6; i++ {
		at := t0.Add(time.Duration(i) * 11 * time.Second)
		for j := 0; j < 5; j++ {
			if err := one.take("p", at); err != nil {
				t.Fatalf("request %d at %v: %v, want taken", i*5+j+1, at.Sub(t0), err)
			}
		}
	}
	if err := one.take("p", t0.Add(66*time.Second)); !errors.Is(err, pageopen.ErrBusyLong) {
		t.Errorf("the 31st request inside ten minutes = %v, want ErrBusyLong", err)
	}
	if err := one.take("p", t0.Add(11*time.Minute)); err != nil {
		t.Errorf("a request after ten minutes = %v, want taken", err)
	}

	var pack openLimit
	for i := 0; i < 15; i++ {
		if err := pack.take(fmt.Sprintf("page%d", i), t0); err != nil {
			t.Fatalf("page %d at t0: %v, want taken", i, err)
		}
	}
	if err := pack.take("page15", t0); !errors.Is(err, pageopen.ErrBusy) {
		t.Errorf("the 16th page inside ten seconds = %v, want ErrBusy", err)
	}
	if err := pack.take("page15", t0.Add(11*time.Second)); err != nil {
		t.Errorf("the 16th page after ten seconds = %v, want taken", err)
	}

	var spread openLimit
	for batch := 0; batch < 5; batch++ {
		at := t0.Add(time.Duration(batch) * 11 * time.Second)
		for i := 0; i < 12; i++ {
			if err := spread.take(fmt.Sprintf("p%d-%d", batch, i), at); err != nil {
				t.Fatalf("batch %d page %d: %v, want taken", batch, i, err)
			}
		}
	}
	if err := spread.take("sixtyfirst", t0.Add(55*time.Second)); !errors.Is(err, pageopen.ErrBusyLong) {
		t.Errorf("the 61st page inside ten minutes = %v, want ErrBusyLong", err)
	}
}

// A double-click on a page's list is one action, not two taken and run twice.
// Bug that fails it: a double-click run twice and counted twice.
func TestOpenForPageCountsADoubleClickOnce(t *testing.T) {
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
	for _, name := range []string{"a.pdf", "b.pdf"} {
		if err := os.WriteFile(filepath.Join(home, name), []byte("%PDF"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	page := filepath.Join(home, "site", "page.html")

	if got := a.openForPage(page, "document", "~/a.pdf"); got != "" {
		t.Fatalf("the first click = %q, want no refusal", got)
	}
	if got := a.openForPage(page, "document", "~/a.pdf"); got != "" {
		t.Fatalf("the second click = %q, want no refusal", got)
	}
	select {
	case got := <-calls:
		if want := "document|" + filepath.Join(home, "a.pdf"); got != want {
			t.Errorf("the double-click's one call = %q, want %q", got, want)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("the first click never reached the seam")
	}
	select {
	case got := <-calls:
		t.Errorf("the double-click ran twice; second call %q", got)
	case <-time.After(200 * time.Millisecond):
	}
	if got := a.openForPage(page, "document", "~/b.pdf"); got != "" {
		t.Fatalf("a different path = %q, want no refusal", got)
	}
	select {
	case got := <-calls:
		if want := "document|" + filepath.Join(home, "b.pdf"); got != want {
			t.Errorf("seam got %q, want %q", got, want)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("a different path never reached the seam")
	}
}

// Where the file manager call splits at commas, a reveal of a path holding one
// opens its folder instead. Bug that fails it: Explorer handed a comma path.
func TestOpenNowRevealsACommaPathByOpeningItsFolder(t *testing.T) {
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
	folder := filepath.Join(home, "Smith, John")
	if err := os.MkdirAll(folder, 0o755); err != nil {
		t.Fatal(err)
	}
	doc := filepath.Join(folder, "cv.pdf")
	if err := os.WriteFile(doc, []byte("%PDF"), 0o644); err != nil {
		t.Fatal(err)
	}

	old := revealSplitsCommas
	revealSplitsCommas = true
	t.Cleanup(func() { revealSplitsCommas = old })
	if err := a.openNow(pageopen.Reveal, doc); err != nil {
		t.Fatalf("openNow(reveal): %v", err)
	}
	if got, want := <-calls, "folder|"+folder; got != want {
		t.Errorf("seam got %q, want %q", got, want)
	}

	revealSplitsCommas = false
	if err := a.openNow(pageopen.Reveal, doc); err != nil {
		t.Fatalf("openNow(reveal) without comma splitting: %v", err)
	}
	if got, want := <-calls, "reveal|"+doc; got != want {
		t.Errorf("seam got %q, want %q", got, want)
	}
}

// A page must not open a file it uploaded into a served folder either. Bug that
// fails it: the uploads rule applied only to the uploads library.
func TestOpenNowRefusesAFileAPageUploadedInAServedFolder(t *testing.T) {
	home, err := resolveSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	a := buildTestApp(t, home, t.TempDir())
	called := make(chan string, 1)
	a.rt.openPath = func(kind, path string) error {
		called <- kind + "|" + path
		return nil
	}
	dir := filepath.Join(home, "Site", "uploads", "assets-page")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	doc := filepath.Join(dir, "invoice.pdf")
	if err := os.WriteFile(doc, []byte("%PDF"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := a.openNow(pageopen.Document, doc); err == nil {
		t.Error("a file a page uploaded into a served folder was opened")
	}
	select {
	case got := <-called:
		t.Errorf("an uploaded file reached the seam: %q", got)
	default:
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
