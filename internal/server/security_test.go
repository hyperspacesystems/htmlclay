package server

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/panphora/htmlclay/internal/session"
)

func TestValidateHostCorrect(t *testing.T) {
	r := &http.Request{Host: "127.0.0.1:49821"}
	if !ValidateHost(r, 49821) {
		t.Error("expected true for 127.0.0.1:49821")
	}
}

func TestValidateHostLocalhost(t *testing.T) {
	r := &http.Request{Host: "localhost:49821"}
	if !ValidateHost(r, 49821) {
		t.Error("expected true for localhost:49821")
	}
}

func TestValidateHostWrongPort(t *testing.T) {
	r := &http.Request{Host: "127.0.0.1:9999"}
	if ValidateHost(r, 49821) {
		t.Error("expected false for wrong port")
	}
}

func TestValidateHostEvil(t *testing.T) {
	r := &http.Request{Host: "evil.com:49821"}
	if ValidateHost(r, 49821) {
		t.Error("expected false for evil.com")
	}
}

func TestValidateHostNoPort(t *testing.T) {
	r := &http.Request{Host: "127.0.0.1"}
	if ValidateHost(r, 49821) {
		t.Error("expected false for missing port")
	}
}

func TestValidateHostEmpty(t *testing.T) {
	r := &http.Request{Host: ""}
	if ValidateHost(r, 49821) {
		t.Error("expected false for empty host")
	}
}

func TestValidatePathSuccess(t *testing.T) {
	home := t.TempDir()
	p, err := ValidatePath("Documents/file.htmlclay", home)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	want := filepath.Join(home, "Documents", "file.htmlclay")
	if p != want {
		t.Errorf("got %q, want %q", p, want)
	}
}

func TestValidatePathSimple(t *testing.T) {
	home := t.TempDir()
	p, err := ValidatePath("file.htmlclay", home)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	want := filepath.Join(home, "file.htmlclay")
	if p != want {
		t.Errorf("got %q, want %q", p, want)
	}
}

func TestValidatePathNested(t *testing.T) {
	home := t.TempDir()
	p, err := ValidatePath("a/b/c/file.htmlclay", home)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	want := filepath.Join(home, "a", "b", "c", "file.htmlclay")
	if p != want {
		t.Errorf("got %q, want %q", p, want)
	}
}

func TestValidatePathTraversal(t *testing.T) {
	_, err := ValidatePath("../../../etc/passwd", "/Users/david")
	if err == nil {
		t.Error("expected error for path traversal")
	}
}

func TestValidatePathTraversalMiddle(t *testing.T) {
	_, err := ValidatePath("Documents/../../etc/passwd", "/Users/david")
	if err == nil {
		t.Error("expected error for mid-path traversal")
	}
}

func TestValidatePathAbsolute(t *testing.T) {
	_, err := ValidatePath("/etc/passwd", "/Users/david")
	if err == nil {
		t.Error("expected error for absolute path")
	}
}

func TestValidatePathNullByte(t *testing.T) {
	_, err := ValidatePath("Documents/file\x00.htmlclay", "/Users/david")
	if err == nil {
		t.Error("expected error for null byte")
	}
}

func TestValidatePathNormalized(t *testing.T) {
	home := t.TempDir()
	p, err := ValidatePath("Documents/../Documents/file.htmlclay", home)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	want := filepath.Join(home, "Documents", "file.htmlclay")
	if p != want {
		t.Errorf("got %q, want %q", p, want)
	}
}

// The same-origin gate admits only a browser-attested request from this site's
// own page: Sec-Fetch-Site must be literally same-origin (same-site means any
// other loopback port), and Origin, when present, must name this origin, port
// included. Origin cannot be REQUIRED: Chrome omits it on same-origin GETs,
// including EventSource's stream GET — the one GET route the gate wraps — so
// requiring it 403'd every live-sync stream while every POST passed (POSTs
// always carry Origin). Verified live against Chrome 147. Absent Sec-Fetch-Site
// is what an old browser's no-cors request and a bare local process send, and
// both are refused.
func TestSameOriginGate(t *testing.T) {
	handled := false
	h := sameOrigin(func(w http.ResponseWriter, r *http.Request) {
		handled = true
		w.WriteHeader(http.StatusOK)
	})

	cases := []struct {
		name   string
		site   string
		origin string
		want   int
	}{
		{"attested same-origin", "same-origin", "http://127.0.0.1:7777", 200},
		{"same-site is another local port", "same-site", "http://127.0.0.1:7777", 403},
		{"cross-site", "cross-site", "http://evil.example", 403},
		{"none (direct navigation)", "none", "http://127.0.0.1:7777", 403},
		{"absent headers", "", "", 403},
		{"origin names a different port", "same-origin", "http://127.0.0.1:9999", 403},
		{"origin absent (Chrome same-origin GET / EventSource)", "same-origin", "", 200},
		{"origin is https", "same-origin", "https://127.0.0.1:7777", 403},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			handled = false
			req := httptest.NewRequest("POST", "/_/save/tok", nil)
			req.Host = "127.0.0.1:7777"
			if tc.site != "" {
				req.Header.Set("Sec-Fetch-Site", tc.site)
			}
			if tc.origin != "" {
				req.Header.Set("Origin", tc.origin)
			}
			w := httptest.NewRecorder()
			h(w, req)
			if w.Code != tc.want {
				t.Fatalf("status = %d, want %d", w.Code, tc.want)
			}
			if handled != (tc.want == 200) {
				t.Fatalf("handler ran = %v with status %d", handled, w.Code)
			}
		})
	}
}

func TestHostGateAllowsOnlyNamedHosts(t *testing.T) {
	ok := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(204) })
	ours := func(h string) bool { return IsSiteHost(h, 24190) || h == "127.0.0.1:51000" }
	gate := HostGate(ok, ours, "w4-3f2a.localhost:24190")
	cases := []struct {
		name, host, site, mode, dest, referer string
		want                                  int
	}{
		{"own host", "w4-3f2a.localhost:24190", "", "", "", "", 204},
		{"other slug", "notes-9c1e.localhost:24190", "", "", "", "", 403},
		{"other port", "w4-3f2a.localhost:24191", "", "", "", "", 403},
		{"bare loopback", "127.0.0.1:24190", "", "", "", "", 403},
		{"uppercase is not canonical", "W4-3F2A.localhost:24190", "", "", "", "", 403},
		{"cross-site fetch", "w4-3f2a.localhost:24190", "cross-site", "cors", "empty", "http://notes-9c1e.localhost:24190/", 403},
		{"cross-site navigation from a sibling", "w4-3f2a.localhost:24190", "cross-site", "navigate", "document", "http://notes-9c1e.localhost:24190/a.htmlclay", 204},
		{"cross-site navigation from a sibling, origin-only referer", "w4-3f2a.localhost:24190", "cross-site", "navigate", "document", "http://notes-9c1e.localhost:24190/", 204},
		{"cross-site navigation from a held legacy port", "w4-3f2a.localhost:24190", "cross-site", "navigate", "document", "http://127.0.0.1:51000/", 204},
		{"cross-site navigation from the web", "w4-3f2a.localhost:24190", "cross-site", "navigate", "document", "https://evil.example/", 403},
		{"cross-site navigation from another port", "w4-3f2a.localhost:24190", "cross-site", "navigate", "document", "http://notes-9c1e.localhost:3000/", 403},
		{"cross-site navigation with no referer", "w4-3f2a.localhost:24190", "cross-site", "navigate", "document", "", 403},
		{"cross-site iframe from a sibling", "w4-3f2a.localhost:24190", "cross-site", "navigate", "iframe", "http://notes-9c1e.localhost:24190/", 403},
		{"same-site fetch stays allowed", "w4-3f2a.localhost:24190", "same-site", "no-cors", "image", "", 204},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodGet, "/x.htmlclay", nil)
			req.Host = tc.host
			for k, v := range map[string]string{"Sec-Fetch-Site": tc.site, "Sec-Fetch-Mode": tc.mode, "Sec-Fetch-Dest": tc.dest, "Referer": tc.referer} {
				if v != "" {
					req.Header.Set(k, v)
				}
			}
			w := httptest.NewRecorder()
			gate.ServeHTTP(w, req)
			if w.Code != tc.want {
				t.Fatalf("got %d, want %d", w.Code, tc.want)
			}
		})
	}
}

func TestEligibleNavigation(t *testing.T) {
	ours := func(h string) bool { return h == "a-1111.localhost:24190" }
	nav := func(site, user, referer string) *http.Request {
		r := httptest.NewRequest(http.MethodGet, "/p.htmlclay", nil)
		r.Header.Set("Sec-Fetch-Mode", "navigate")
		r.Header.Set("Sec-Fetch-Dest", "document")
		if site != "" {
			r.Header.Set("Sec-Fetch-Site", site)
		}
		if user != "" {
			r.Header.Set("Sec-Fetch-User", user)
		}
		if referer != "" {
			r.Header.Set("Referer", referer)
		}
		return r
	}
	cases := map[string]struct {
		r    *http.Request
		want bool
	}{
		"typed":                     {nav("none", "", ""), true},
		"same-origin user":          {nav("same-origin", "?1", ""), true},
		"same-origin script":        {nav("same-origin", "", ""), false},
		"cross-site from ours":      {nav("cross-site", "", "http://a-1111.localhost:24190/"), true},
		"cross-site uppercase ours": {nav("cross-site", "", "http://A-1111.localhost:24190/"), true},
		"same-site from ours":       {nav("same-site", "", "http://a-1111.localhost:24190/x"), true},
		"cross-site from the web":   {nav("cross-site", "", "https://evil.example/"), false},
		"cross-site no referer":     {nav("cross-site", "", ""), false},
		"no fetch metadata":         {nav("", "", ""), false},
		"not a navigation (iframe)": {func() *http.Request { r := nav("none", "", ""); r.Header.Set("Sec-Fetch-Dest", "iframe"); return r }(), false},
		"not a navigation (POST)":   {func() *http.Request { r := nav("none", "", ""); r.Method = http.MethodPost; return r }(), false},
	}
	for name, tc := range cases {
		if got := EligibleNavigation(tc.r, ours); got != tc.want {
			t.Errorf("%s: %v, want %v", name, got, tc.want)
		}
	}
}

func TestValidSlug(t *testing.T) {
	for slug, want := range map[string]bool{"w4-3f2a": true, "notes-9c1e": true, "a": true, "9lives": true,
		"-a": false, "a-": false, "A-1": false, "a.b": false, "": false, "a_b": false} {
		if got := ValidSlug(slug); got != want {
			t.Errorf("ValidSlug(%q) = %v, want %v", slug, got, want)
		}
	}
}

func testMultipartBody(t *testing.T, filename, content string) (string, string) {
	t.Helper()
	var buf bytes.Buffer
	mw := multipart.NewWriter(&buf)
	part, err := mw.CreateFormFile("file", filename)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := io.WriteString(part, content); err != nil {
		t.Fatal(err)
	}
	if err := mw.Close(); err != nil {
		t.Fatal(err)
	}
	return mw.FormDataContentType(), buf.String()
}

// TestSaveNeedsFetchHeaders guards C6.1 on internal/server: page-only write
// routes (save, restore, upload, data-loss, and document actions) refuse any
// request carrying neither Origin nor Sec-Fetch-Site with 403 and leave disk
// untouched, while same-origin requests pass.
//
// Bug that fails it: removing sameOrigin from /_/save, /_/restore, /_/upload,
// /_/data-loss, or a document action route in server.go, or letting absent
// Sec-Fetch-Site pass sameOrigin in security.go.
func TestSaveNeedsFetchHeaders(t *testing.T) {
	srv, f, _ := setupHandlerTest(t)
	host := fmt.Sprintf("127.0.0.1:%d", srv.port)
	var revealed []string
	srv.hooks.Reveal = func(p string) error { revealed = append(revealed, p); return nil }

	// Seed a version so restore targets a real version file.
	get(t, srv, "/test.htmlclay", "test.htmlclay")
	seedSave := `<!DOCTYPE html><html><head><title>Seed</title></head><body><p>v2</p></body></html>`
	req := httptest.NewRequest(http.MethodPost, "http://"+host+"/_/save/"+f.Token, strings.NewReader(seedSave))
	req.Host = host
	req.Header.Set("Origin", "http://"+host)
	req.Header.Set("Sec-Fetch-Site", "same-origin")
	w := httptest.NewRecorder()
	srv.httpServer.Handler.ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("seed save = %d (%s), want 200", w.Code, w.Body.String())
	}
	vw := serve(t, srv, "/_/versions/"+f.Token, map[string]string{"Sec-Fetch-Site": "same-origin"})
	var versionsResp struct {
		Versions []struct {
			Name string `json:"name"`
		} `json:"versions"`
	}
	if vw.Code != http.StatusOK || json.Unmarshal(vw.Body.Bytes(), &versionsResp) != nil || len(versionsResp.Versions) == 0 {
		t.Fatalf("versions = %d (%s)", vw.Code, vw.Body.String())
	}
	verName := versionsResp.Versions[0].Name
	beforeDisk, _ := os.ReadFile(f.AbsPath)
	uploadCT, uploadBody := testMultipartBody(t, "pic.png", "pngbytes")

	routes := []struct {
		name        string
		path        string
		contentType string
		body        string
	}{
		{"save", "/_/save/" + f.Token, "text/html", `<!DOCTYPE html><html><body>no-headers</body></html>`},
		{"restore", "/_/restore/" + f.Token + "/" + verName, "", ""},
		{"upload", "/_/upload/" + f.Token, uploadCT, uploadBody},
		{"data-loss", "/_/data-loss/" + f.Token, "application/json", `{"id":"ev","choice":"dismiss"}`},
		{"reveal document action", "/_/reveal/" + f.Token, "", ""},
	}
	for _, tc := range routes {
		t.Run("no headers refused on "+tc.name, func(t *testing.T) {
			r := httptest.NewRequest(http.MethodPost, "http://"+host+tc.path, strings.NewReader(tc.body))
			r.Host = host
			if tc.contentType != "" {
				r.Header.Set("Content-Type", tc.contentType)
			}
			rec := httptest.NewRecorder()
			srv.httpServer.Handler.ServeHTTP(rec, r)
			if rec.Code != http.StatusForbidden {
				t.Fatalf("%s without Origin/Sec-Fetch-Site = %d (%s), want 403", tc.name, rec.Code, rec.Body.String())
			}
			afterDisk, _ := os.ReadFile(f.AbsPath)
			if string(afterDisk) != string(beforeDisk) {
				t.Fatalf("%s modified disk despite 403", tc.name)
			}
			if len(revealed) != 0 {
				t.Fatalf("%s invoked Reveal hook despite 403", tc.name)
			}
		})
	}

	// Same-origin document action passes.
	okReq := httptest.NewRequest(http.MethodPost, "http://"+host+"/_/reveal/"+f.Token, nil)
	okReq.Host = host
	okReq.Header.Set("Origin", "http://"+host)
	okReq.Header.Set("Sec-Fetch-Site", "same-origin")
	okRec := httptest.NewRecorder()
	srv.httpServer.Handler.ServeHTTP(okRec, okReq)
	if okRec.Code != http.StatusOK || len(revealed) != 1 {
		t.Fatalf("same-origin reveal = %d revealed=%v, want 200 and 1 call", okRec.Code, revealed)
	}
}

// TestDataAPIAdmitsPrograms guards C6.1's program-write lane on internal/server:
// curl-style POST /_/api/<path> and POST /<path>?data= carrying neither Origin
// nor Sec-Fetch-Site still write to disk.
//
// Bug that fails it: wrapping POST /_/api or POST /{path...} in sameOrigin, or
// refusing absent Origin+Sec-Fetch-Site in wireCaller.
func TestDataAPIAdmitsPrograms(t *testing.T) {
	srv, f, _ := setupHandlerTest(t)
	host := fmt.Sprintf("127.0.0.1:%d", srv.port)
	initial := `<!DOCTYPE html><html><head><title>Before</title></head><body>` +
		`<h1 id="t">Before</h1>` +
		`<script data-rules-name="api" data-rules-version="1">{"title":"#t"}</script>` +
		`</body></html>`
	if err := os.WriteFile(f.AbsPath, []byte(initial), 0o644); err != nil {
		t.Fatal(err)
	}

	post := func(target, body string) *httptest.ResponseRecorder {
		r := httptest.NewRequest(http.MethodPost, "http://"+host+target, strings.NewReader(body))
		r.Host = host
		r.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		srv.httpServer.Handler.ServeHTTP(w, r)
		return w
	}

	t.Run("curl POST /_/api/ writes", func(t *testing.T) {
		w := post("/_/api/test.htmlclay", `{"title":"FromCurlAPI"}`)
		if w.Code != http.StatusOK {
			t.Fatalf("POST /_/api/test.htmlclay = %d (%s), want 200", w.Code, w.Body.String())
		}
		disk, _ := os.ReadFile(f.AbsPath)
		if !strings.Contains(string(disk), "FromCurlAPI") {
			t.Fatalf("disk missing FromCurlAPI: %s", disk)
		}
	})

	t.Run("curl POST ?data= writes", func(t *testing.T) {
		q := url.QueryEscape(`{"title":"#t"}`)
		w := post("/test.htmlclay?data="+q, `{"title":"FromCurlQuery"}`)
		if w.Code != http.StatusOK {
			t.Fatalf("POST ?data= = %d (%s), want 200", w.Code, w.Body.String())
		}
		disk, _ := os.ReadFile(f.AbsPath)
		if !strings.Contains(string(disk), "FromCurlQuery") {
			t.Fatalf("disk missing FromCurlQuery: %s", disk)
		}
	})
}

// TestWriteNamesAnotherPage guards C6.2 on internal/server across all five
// lanes (save, restore, data API, ?data= posts, and document routes): a page
// holding token A cannot write or act on page B by naming page B in the path
// or Document-URL, Clay-Source: 1 and fetch()/iframe GETs omit savetoken, and
// a save after MoveRegistration still works with the open tab's token.
//
// Bug that fails it: dropping tokenMatchesDocumentURL in lookupSession,
// dropping the Save-Token check in handleDataWrite, or injecting savetoken on
// Clay-Source: 1 / fetch() loads.
func TestWriteNamesAnotherPage(t *testing.T) {
	srv, fA, _ := setupHandlerTest(t)
	host := fmt.Sprintf("127.0.0.1:%d", srv.port)
	makeDoc := func(title string) string {
		return `<!DOCTYPE html><html><head><title>` + title + `</title></head><body>` +
			`<h1 id="t">` + title + `</h1>` +
			`<script data-rules-name="api" data-rules-version="1">{"title":"#t"}</script>` +
			`</body></html>`
	}
	if err := os.WriteFile(fA.AbsPath, []byte(makeDoc("PageA")), 0o644); err != nil {
		t.Fatal(err)
	}
	bAbs := filepath.Join(srv.sessions.HomeDir(), "other.htmlclay")
	if err := os.WriteFile(bAbs, []byte(makeDoc("PageB")), 0o644); err != nil {
		t.Fatal(err)
	}
	fB, err := srv.sessions.Register(bAbs, session.ViaOsOpen)
	if err != nil {
		t.Fatalf("register other.htmlclay: %v", err)
	}

	var revealed []string
	srv.hooks.Reveal = func(p string) error { revealed = append(revealed, p); return nil }

	// Non-document GETs (fetch, iframe, Clay-Source: 1) omit savetoken.
	for _, tc := range []struct {
		name    string
		headers map[string]string
	}{
		{"fetch", map[string]string{"Sec-Fetch-Dest": "empty"}},
		{"iframe", map[string]string{"Sec-Fetch-Dest": "iframe"}},
		{"Clay-Source: 1", map[string]string{"Sec-Fetch-Dest": "document", "Clay-Source": "1"}},
	} {
		w := serve(t, srv, "/other.htmlclay", tc.headers)
		if w.Code != http.StatusOK {
			t.Fatalf("%s GET = %d, want 200", tc.name, w.Code)
		}
		if strings.Contains(w.Body.String(), fB.Token) || strings.Contains(w.Body.String(), "savetoken") {
			t.Fatalf("%s leaked savetoken: %s", tc.name, w.Body.String())
		}
	}

	// Seed a kept version on page A and page B.
	get(t, srv, "/test.htmlclay", "test.htmlclay")
	get(t, srv, "/other.htmlclay", "other.htmlclay")
	doPost := func(path, contentType, body string, extra map[string]string) *httptest.ResponseRecorder {
		r := httptest.NewRequest(http.MethodPost, "http://"+host+path, strings.NewReader(body))
		r.Host = host
		r.Header.Set("Origin", "http://"+host)
		r.Header.Set("Sec-Fetch-Site", "same-origin")
		if contentType != "" {
			r.Header.Set("Content-Type", contentType)
		}
		for k, v := range extra {
			r.Header.Set(k, v)
		}
		w := httptest.NewRecorder()
		srv.httpServer.Handler.ServeHTTP(w, r)
		return w
	}
	if w := doPost("/_/save/"+fA.Token, "text/html", makeDoc("PageAV2"), nil); w.Code != http.StatusOK {
		t.Fatalf("seed save A = %d (%s)", w.Code, w.Body.String())
	}
	if w := doPost("/_/save/"+fB.Token, "text/html", makeDoc("PageBV2"), nil); w.Code != http.StatusOK {
		t.Fatalf("seed save B = %d (%s)", w.Code, w.Body.String())
	}
	vw := serve(t, srv, "/_/versions/"+fA.Token, map[string]string{"Sec-Fetch-Site": "same-origin"})
	var versionsResp struct {
		Versions []struct {
			Name string `json:"name"`
		} `json:"versions"`
	}
	if vw.Code != http.StatusOK || json.Unmarshal(vw.Body.Bytes(), &versionsResp) != nil || len(versionsResp.Versions) == 0 {
		t.Fatalf("versions A = %d (%s)", vw.Code, vw.Body.String())
	}
	verA := versionsResp.Versions[0].Name

	beforeA, _ := os.ReadFile(fA.AbsPath)
	beforeB, _ := os.ReadFile(fB.AbsPath)
	q := url.QueryEscape(`{"title":"#t"}`)
	uploadCT, uploadBody := testMultipartBody(t, "pic.png", "pngbytes")

	refusedCases := []struct {
		name        string
		path        string
		contentType string
		body        string
		headers     map[string]string
	}{
		{
			name:        "save with token A naming other.htmlclay",
			path:        "/_/save/" + fA.Token,
			contentType: "text/html",
			body:        makeDoc("HackedSave"),
			headers:     map[string]string{"Document-URL": "http://" + host + "/other.htmlclay"},
		},
		{
			name:        "save with token A matching Document-URL but mismatched Page-URL",
			path:        "/_/save/" + fA.Token,
			contentType: "text/html",
			body:        makeDoc("HackedPageURL"),
			headers: map[string]string{
				"Document-URL": "http://" + host + "/test.htmlclay",
				"Page-URL":     "http://" + host + "/other.htmlclay",
			},
		},
		{
			name:        "save with token A and dot-dot Document-URL",
			path:        "/_/save/" + fA.Token,
			contentType: "text/html",
			body:        makeDoc("HackedDotDot"),
			headers:     map[string]string{"Document-URL": "http://" + host + "/test.htmlclay/../other.htmlclay"},
		},
		{
			name:        "data API to own path with token A but mismatched Document-URL",
			path:        "/_/api/test.htmlclay",
			contentType: "application/json",
			body:        `{"title":"HackedAPIDocURL"}`,
			headers: map[string]string{
				"Save-Token":   fA.Token,
				"Document-URL": "http://" + host + "/other.htmlclay",
			},
		},
		{
			name:    "restore with token A naming other.htmlclay",
			path:    "/_/restore/" + fA.Token + "/" + verA,
			headers: map[string]string{"Document-URL": "http://" + host + "/other.htmlclay"},
		},
		{
			name:        "data API naming other.htmlclay with token A",
			path:        "/_/api/other.htmlclay",
			contentType: "application/json",
			body:        `{"title":"HackedAPI"}`,
			headers:     map[string]string{"Save-Token": fA.Token},
		},
		{
			name:        "?data= post naming other.htmlclay with token A",
			path:        "/other.htmlclay?data=" + q,
			contentType: "application/json",
			body:        `{"title":"HackedQuery"}`,
			headers:     map[string]string{"Save-Token": fA.Token},
		},
		{
			name:        "document route upload with token A naming other.htmlclay",
			path:        "/_/upload/" + fA.Token,
			contentType: uploadCT,
			body:        uploadBody,
			headers:     map[string]string{"Document-URL": "http://" + host + "/other.htmlclay"},
		},
		{
			name:    "document route reveal with token A naming other.htmlclay",
			path:    "/_/reveal/" + fA.Token,
			headers: map[string]string{"Document-URL": "http://" + host + "/other.htmlclay"},
		},
	}

	for _, tc := range refusedCases {
		t.Run("refuse "+tc.name, func(t *testing.T) {
			w := doPost(tc.path, tc.contentType, tc.body, tc.headers)
			if w.Code != http.StatusForbidden {
				t.Fatalf("%s = %d (%s), want 403", tc.name, w.Code, w.Body.String())
			}
			afterA, _ := os.ReadFile(fA.AbsPath)
			afterB, _ := os.ReadFile(fB.AbsPath)
			if string(afterA) != string(beforeA) || string(afterB) != string(beforeB) {
				t.Fatalf("%s modified disk despite 403", tc.name)
			}
			if len(revealed) != 0 {
				t.Fatalf("%s invoked Reveal despite 403", tc.name)
			}
		})
	}

	// Own-page writes across all five lanes succeed with token A.
	if w := doPost("/_/save/"+fA.Token, "text/html", makeDoc("OwnSaveA"), map[string]string{"Document-URL": "http://" + host + "/test.htmlclay"}); w.Code != http.StatusOK {
		t.Fatalf("own save = %d (%s), want 200", w.Code, w.Body.String())
	}
	if w := doPost("/_/restore/"+fA.Token+"/"+verA, "", "", map[string]string{"Document-URL": "http://" + host + "/test.htmlclay"}); w.Code != http.StatusOK {
		t.Fatalf("own restore = %d (%s), want 200", w.Code, w.Body.String())
	}
	if w := doPost("/_/api/test.htmlclay", "application/json", `{"title":"OwnAPIA"}`, map[string]string{"Save-Token": fA.Token}); w.Code != http.StatusOK {
		t.Fatalf("own data API = %d (%s), want 200", w.Code, w.Body.String())
	}
	if w := doPost("/test.htmlclay?data="+q, "application/json", `{"title":"OwnQueryA"}`, map[string]string{"Save-Token": fA.Token}); w.Code != http.StatusOK {
		t.Fatalf("own ?data= = %d (%s), want 200", w.Code, w.Body.String())
	}
	if w := doPost("/_/reveal/"+fA.Token, "", "", map[string]string{"Document-URL": "http://" + host + "/test.htmlclay"}); w.Code != http.StatusOK || len(revealed) != 1 {
		t.Fatalf("own reveal = %d revealed=%v, want 200", w.Code, revealed)
	}

	// Rename (MoveRegistration): open tab with pre-rename Document-URL still saves
	// while the old path does not exist, and refuses once another file takes the old path.
	renamedAbs := filepath.Join(srv.sessions.HomeDir(), "renamed.htmlclay")
	if err := os.Rename(fA.AbsPath, renamedAbs); err != nil {
		t.Fatal(err)
	}
	if _, err := srv.sessions.MoveRegistration(fA.AbsPath, renamedAbs); err != nil {
		t.Fatalf("MoveRegistration: %v", err)
	}
	if w := doPost("/_/save/"+fA.Token, "text/html", makeDoc("SavedAfterRename"), map[string]string{"Document-URL": "http://" + host + "/test.htmlclay"}); w.Code != http.StatusOK {
		t.Fatalf("save after rename with stale Document-URL = %d (%s), want 200", w.Code, w.Body.String())
	}
	// A second rename: the tab still open at the first name keeps saving.
	renamedTwiceAbs := filepath.Join(srv.sessions.HomeDir(), "renamed-twice.htmlclay")
	if err := os.Rename(renamedAbs, renamedTwiceAbs); err != nil {
		t.Fatal(err)
	}
	if _, err := srv.sessions.MoveRegistration(renamedAbs, renamedTwiceAbs); err != nil {
		t.Fatalf("second MoveRegistration: %v", err)
	}
	if w := doPost("/_/save/"+fA.Token, "text/html", makeDoc("SavedAfterTwoRenames"), map[string]string{"Document-URL": "http://" + host + "/test.htmlclay"}); w.Code != http.StatusOK {
		t.Fatalf("save after two renames with the first Document-URL = %d (%s), want 200", w.Code, w.Body.String())
	}
	oldPath := filepath.Join(srv.sessions.HomeDir(), "test.htmlclay")
	if err := os.WriteFile(oldPath, []byte(makeDoc("NewOccupant")), 0o644); err != nil {
		t.Fatal(err)
	}
	if w := doPost("/_/save/"+fA.Token, "text/html", makeDoc("ShouldRefuseOldPath"), map[string]string{"Document-URL": "http://" + host + "/test.htmlclay"}); w.Code != http.StatusForbidden {
		t.Fatalf("save after new file took old path = %d (%s), want 403", w.Code, w.Body.String())
	}
}
