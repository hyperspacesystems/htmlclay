package served

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/panphora/htmlclay/internal/pagecall"
	"github.com/panphora/htmlclay/internal/served/assets"
)

var testSaveTokenPattern = regexp.MustCompile(`\bsavetoken="([^"]+)"`)

func extractSaveToken(t *testing.T, body string) string {
	t.Helper()
	m := testSaveTokenPattern.FindStringSubmatch(body)
	if len(m) != 2 || m[1] == "" {
		t.Fatalf("served HTML missing savetoken attribute: %s", body)
	}
	return m[1]
}

// TestGateByName is a served folder's gate: every folder shares one port, so only
// the exact Host and Origin of the folder's own address count as its own, and
// page-only write routes refuse requests carrying neither Origin nor Sec-Fetch-Site
// while POST /_/api/ and ?data= keep admitting programs.
//
// Bug that fails it: dropping the isPageOnlyWriteRoute check in gateFor (so a
// script with no Origin and no Sec-Fetch-Site passes POST /_/save/), or putting
// the check inside originAllowed (so POST /_/api/ and ?data= refuse programs).
func TestGateByName(t *testing.T) {
	const own = "notes.htmlclay.localhost:1212"
	policy := namePolicy(own)
	cases := []struct {
		name    string
		method  string
		path    string
		headers map[string]string
		ok      bool
		body    string
	}{
		{"own origin write", "POST", "/_/save/index.html", map[string]string{"Host": own, "Origin": "http://" + own, "Sec-Fetch-Site": "same-origin"}, true, ""},
		{"another folder's origin write", "POST", "/_/save/index.html", map[string]string{"Host": own, "Origin": "http://journal.htmlclay.localhost:1212"}, false, "cross"},
		{"a loose file's origin write", "POST", "/_/save/index.html", map[string]string{"Host": own, "Origin": "http://htmlclay3.localhost:1212"}, false, "cross"},
		{"the dashboard's origin write", "POST", "/_/save/index.html", map[string]string{"Host": own, "Origin": "http://htmlclay.localhost:1212"}, false, "cross"},
		{"own name on another port", "POST", "/_/save/index.html", map[string]string{"Host": own, "Origin": "http://notes.htmlclay.localhost:4321"}, false, "cross"},
		{"a bare loopback origin", "POST", "/_/save/index.html", map[string]string{"Host": own, "Origin": "http://127.0.0.1:1212"}, false, "cross"},
		{"Origin null", "POST", "/_/save/index.html", map[string]string{"Host": own, "Origin": "null"}, false, "cross"},
		{"a script: no Origin, no Sec-Fetch-Site", "POST", "/_/save/index.html", map[string]string{"Host": own}, false, "cross"},
		{"a script on bare save: no Origin, no Sec-Fetch-Site", "POST", "/save", map[string]string{"Host": own}, false, "cross"},
		{"a script on restore: no Origin, no Sec-Fetch-Site", "POST", "/_/restore/index.html/2026-01-01-00-00-00-000+0000.html", map[string]string{"Host": own}, false, "cross"},
		{"a script on upload: no Origin, no Sec-Fetch-Site", "POST", "/_/upload", map[string]string{"Host": own}, false, "cross"},
		{"a script on data-loss: no Origin, no Sec-Fetch-Site", "POST", "/_/data-loss", map[string]string{"Host": own}, false, "cross"},
		{"a script on install-app: no Origin, no Sec-Fetch-Site", "POST", "/_/install-app", map[string]string{"Host": own}, false, "cross"},
		{"a script on document action: no Origin, no Sec-Fetch-Site", "POST", "/_/reveal", map[string]string{"Host": own}, false, "cross"},
		{"a script on sync data: no Origin, no Sec-Fetch-Site", "POST", "/_/sync/data", map[string]string{"Host": own}, false, "cross-coded"},
		{"a script on the live-sync relay: no Origin, no Sec-Fetch-Site", "POST", "/_/live-sync/save", map[string]string{"Host": own}, false, "cross"},
		{"a script on presence: no Origin, no Sec-Fetch-Site", "POST", "/_/presence", map[string]string{"Host": own}, false, "cross"},
		{"a script on data API: no Origin, no Sec-Fetch-Site", "POST", "/_/api/index.html", map[string]string{"Host": own}, true, ""},
		{"a script on plain ?data=: no Origin, no Sec-Fetch-Site", "POST", "/index.html?data=%7Bt%3A%22title%22%7D", map[string]string{"Host": own}, true, ""},
		{"same-site write with no Origin", "POST", "/_/save/index.html", map[string]string{"Host": own, "Sec-Fetch-Site": "same-site"}, false, "cross"},
		{"same-site GET of meta", "GET", "/_/meta", map[string]string{"Host": own, "Sec-Fetch-Site": "same-site"}, false, "cross"},
		{"same-site GET of the data API", "GET", "/_/api/index.html", map[string]string{"Host": own, "Sec-Fetch-Site": "same-site"}, false, "cross"},
		{"own GET of meta", "GET", "/_/meta", map[string]string{"Host": own, "Sec-Fetch-Site": "same-origin"}, true, ""},
		{"same-site iframe navigation", "GET", "/index.html", map[string]string{"Host": own, "Sec-Fetch-Site": "same-site", "Sec-Fetch-Mode": "navigate", "Sec-Fetch-Dest": "iframe"}, true, ""},
		{"wrong Host", "GET", "/index.html", map[string]string{"Host": "journal.htmlclay.localhost:1212"}, false, "host"},
		{"bare loopback Host", "GET", "/index.html", map[string]string{"Host": "127.0.0.1:1212"}, false, "host"},
		{"rebound Host", "POST", "/_/save/index.html", map[string]string{"Host": "evil.example", "Origin": "http://" + own}, false, "host"},
		{"upper-case Host", "GET", "/index.html", map[string]string{"Host": "Notes.HTMLClay.localhost:1212"}, true, ""},
		{"upper-case Origin", "POST", "/_/save/index.html", map[string]string{"Host": own, "Origin": "http://NOTES.htmlclay.localhost:1212"}, true, ""},
	}
	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			recorder := httptest.NewRecorder()
			_, _, ok := gate(recorder, newGateRequest(testCase.method, testCase.path, testCase.headers), policy)
			if ok != testCase.ok {
				t.Fatalf("gate passed = %v, want %v (status %d, body %q)", ok, testCase.ok, recorder.Code, recorder.Body.String())
			}
			if testCase.ok {
				return
			}
			if recorder.Code != http.StatusForbidden {
				t.Errorf("status = %d, want 403", recorder.Code)
			}
			want := "Invalid Host header"
			switch testCase.body {
			case "cross":
				want = `{"msg":"Cross-origin requests are not allowed.","msgType":"error"}`
			case "cross-coded":
				want = `{"msg":"Cross-origin requests are not allowed.","msgType":"error","code":"forbidden"}`
			}
			if got := recorder.Body.String(); got != want {
				t.Errorf("body = %q, want %q", got, want)
			}
			if got := recorder.Header().Values("Set-Cookie"); len(got) != 0 {
				t.Errorf("a refusal must carry no cookie, got %v", got)
			}
		})
	}
}

// TestGateByPortUnchanged keeps the trial binary's gate as it was: any loopback
// host, and a same-site GET of a system route still passes.
func TestGateByPortUnchanged(t *testing.T) {
	recorder := httptest.NewRecorder()
	request := newGateRequest("GET", "/_/meta", map[string]string{"Sec-Fetch-Site": "same-site"})
	if _, _, ok := gate(recorder, request, portPolicy(4321)); !ok {
		t.Fatalf("the port gate refused a same-site GET (status %d)", recorder.Code)
	}
}

// TestDataAPIAdmitsPrograms guards C6.1's program-write lane on served folders:
// a curl-style POST to /_/api/<path> or /<path>?data= with neither Origin nor
// Sec-Fetch-Site still writes to disk, while POST /_/save with neither header is
// refused 403.
//
// Bug that fails it: moving the !admittedAsPage(r) check into originAllowed,
// which refuses program writes on /_/api/ and ?data=.
func TestDataAPIAdmitsPrograms(t *testing.T) {
	const (
		folderHost = "notes.htmlclay.localhost:1212"
		appHost    = "htmlclay-fig.localhost:1212"
		docName    = "notes.html"
	)
	dir := t.TempDir()
	docAbs := filepath.Join(dir, docName)
	initial := `<!DOCTYPE html><html><head><title>Before</title></head><body>` +
		`<h1 id="t">Before</h1>` +
		`<script data-rules-name="api" data-rules-version="1">{"title":"#t"}</script>` +
		`</body></html>`
	if err := os.WriteFile(docAbs, []byte(initial), 0o644); err != nil {
		t.Fatal(err)
	}

	host := NewHost(Options{
		Assets:          assets.ProductFS(),
		CompileTailwind: func(string) (string, error) { return "", nil },
	})
	root, err := host.AddRoot(RootSpec{ID: "c6-prog", Path: dir, PublicHost: folderHost})
	if err != nil {
		t.Fatalf("AddRoot: %v", err)
	}
	lens := AppLens(root, AppLensOptions{FolderHost: folderHost, AliasHost: appHost, AppRel: docName, SiblingAssets: true})

	send := func(h http.Handler, hostName, target, contentType, body string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodPost, "http://"+hostName+target, strings.NewReader(body))
		req.Host = hostName
		if contentType != "" {
			req.Header.Set("Content-Type", contentType)
		}
		w := httptest.NewRecorder()
		h.ServeHTTP(w, req)
		return w
	}

	t.Run("curl POST /_/api/ writes on folder address", func(t *testing.T) {
		w := send(root, folderHost, "/_/api/"+docName, "application/json", `{"title":"FromCurlAPI"}`)
		if w.Code != http.StatusOK {
			t.Fatalf("POST /_/api/%s = %d (%s), want 200", docName, w.Code, w.Body.String())
		}
		disk, _ := os.ReadFile(docAbs)
		if !strings.Contains(string(disk), "FromCurlAPI") {
			t.Fatalf("disk missing FromCurlAPI: %s", disk)
		}
	})

	t.Run("curl POST ?data= writes on folder address", func(t *testing.T) {
		q := url.QueryEscape(`{"title":"#t"}`)
		w := send(root, folderHost, "/"+docName+"?data="+q, "application/json", `{"title":"FromCurlQuery"}`)
		if w.Code != http.StatusOK {
			t.Fatalf("POST ?data= = %d (%s), want 200", w.Code, w.Body.String())
		}
		disk, _ := os.ReadFile(docAbs)
		if !strings.Contains(string(disk), "FromCurlQuery") {
			t.Fatalf("disk missing FromCurlQuery: %s", disk)
		}
	})

	t.Run("curl POST /_/api/ writes on word address", func(t *testing.T) {
		w := send(lens, appHost, "/_/api/"+docName, "application/json", `{"title":"FromLensCurl"}`)
		if w.Code != http.StatusOK {
			t.Fatalf("lens POST /_/api/%s = %d (%s), want 200", docName, w.Code, w.Body.String())
		}
		disk, _ := os.ReadFile(docAbs)
		if !strings.Contains(string(disk), "FromLensCurl") {
			t.Fatalf("disk missing FromLensCurl: %s", disk)
		}
	})

	t.Run("curl POST /_/save without Origin or Sec-Fetch-Site is refused 403", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodPost, "http://"+folderHost+"/_/save", strings.NewReader(`<!DOCTYPE html><html><body>hacked</body></html>`))
		req.Host = folderHost
		req.Header.Set("Document-URL", "http://"+folderHost+"/"+docName)
		w := httptest.NewRecorder()
		root.ServeHTTP(w, req)
		if w.Code != http.StatusForbidden {
			t.Fatalf("POST /_/save without fetch headers = %d (%s), want 403", w.Code, w.Body.String())
		}
	})
}

func multipartUploadBody(t *testing.T, fieldName, filename, content string) (string, string) {
	t.Helper()
	var buf bytes.Buffer
	mw := multipart.NewWriter(&buf)
	part, err := mw.CreateFormFile(fieldName, filename)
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

// TestWriteNamesAnotherPage guards C6.2 across all five write lanes (save,
// restore, data API, ?data= posts, and document routes) on both the folder
// address and the word address (AppLens), plus token isolation (fetch/iframe/
// Clay-Source omit savetoken, rename rebinds, dashboard service authenticates).
//
// Bug that fails it: dropping authorizePageTarget / authorizeAPIWrite in any of
// the five lanes, or omitting sameAppToken in AppLens, or injecting savetoken on
// non-document GETs.
func TestWriteNamesAnotherPage(t *testing.T) {
	const (
		folderHost = "projects.htmlclay.localhost:1212"
		appHost    = "htmlclay-oak.localhost:1212"
		aRel       = "app.html"
		bRel       = "other.html"
	)
	dir := t.TempDir()
	aAbs := filepath.Join(dir, aRel)
	bAbs := filepath.Join(dir, bRel)
	makeDoc := func(title string) string {
		return `<!DOCTYPE html><html><head><title>` + title + `</title></head><body>` +
			`<h1 id="t">` + title + `</h1>` +
			`<script data-rules-name="api" data-rules-version="1">{"title":"#t"}</script>` +
			`</body></html>`
	}
	strangerRel := "stranger.html"
	strangerAbs := filepath.Join(dir, strangerRel)
	if err := os.WriteFile(aAbs, []byte(makeDoc("AppV1")), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(bAbs, []byte(makeDoc("OtherV1")), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(strangerAbs, []byte(makeDoc("StrangerV1")), 0o644); err != nil {
		t.Fatal(err)
	}

	var actionTargets []string
	host := NewHost(Options{
		Assets:          assets.ProductFS(),
		CompileTailwind: func(string) (string, error) { return "", nil },
		Stranger:        func(absPath string, _ bool) bool { return filepath.Base(absPath) == strangerRel },
		InstallApp: func(absPath string) (string, error) {
			actionTargets = append(actionTargets, absPath)
			return "", nil
		},
		HTMLFileApp: func(absPath string, inApp bool) string { return "install" },
	})
	root, err := host.AddRoot(RootSpec{ID: "c6-lanes", Path: dir, PublicHost: folderHost})
	if err != nil {
		t.Fatalf("AddRoot: %v", err)
	}
	rs := root.(*rootServer)
	lens := AppLens(root, AppLensOptions{
		FolderHost:    folderHost,
		AliasHost:     appHost,
		AppRel:        aRel,
		SiblingAssets: true,
	})

	do := func(h http.Handler, hostName, method, target string, headers map[string]string, body string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(method, "http://"+hostName+target, strings.NewReader(body))
		req.Host = hostName
		for k, v := range headers {
			req.Header.Set(k, v)
		}
		w := httptest.NewRecorder()
		h.ServeHTTP(w, req)
		return w
	}

	nav := map[string]string{"Sec-Fetch-Site": "none", "Sec-Fetch-Mode": "navigate", "Sec-Fetch-Dest": "document"}

	// Top-level document GETs mint distinct save tokens per page.
	getA := do(root, folderHost, http.MethodGet, "/"+aRel, nav, "")
	if getA.Code != http.StatusOK {
		t.Fatalf("GET %s = %d", aRel, getA.Code)
	}
	tokA := extractSaveToken(t, getA.Body.String())

	getB := do(root, folderHost, http.MethodGet, "/"+bRel, nav, "")
	if getB.Code != http.StatusOK {
		t.Fatalf("GET %s = %d", bRel, getB.Code)
	}
	tokB := extractSaveToken(t, getB.Body.String())
	if tokA == tokB {
		t.Fatalf("distinct pages got the same save token %q", tokA)
	}

	// Stranger page on the shared folder host is sandboxed and never gets a save token.
	strangerW := do(root, folderHost, http.MethodGet, "/"+strangerRel, nav, "")
	if strangerW.Code != http.StatusOK {
		t.Fatalf("GET %s = %d, want 200", strangerRel, strangerW.Code)
	}
	if strings.Contains(strangerW.Body.String(), "savetoken") {
		t.Fatalf("stranger page on folder host leaked savetoken: %s", strangerW.Body.String())
	}

	// Non-document loads (fetch, iframe, Clay-Source: 1) never receive savetoken.
	for _, tc := range []struct {
		name    string
		headers map[string]string
	}{
		{"fetch() Sec-Fetch-Dest: empty", map[string]string{"Sec-Fetch-Site": "same-origin", "Sec-Fetch-Dest": "empty"}},
		{"iframe Sec-Fetch-Dest: iframe", map[string]string{"Sec-Fetch-Site": "same-origin", "Sec-Fetch-Dest": "iframe"}},
		{"Clay-Source: 1", map[string]string{"Sec-Fetch-Dest": "document", "Clay-Source": "1"}},
	} {
		w := do(root, folderHost, http.MethodGet, "/"+bRel, tc.headers, "")
		if w.Code != http.StatusOK {
			t.Fatalf("%s: status = %d, want 200", tc.name, w.Code)
		}
		if strings.Contains(w.Body.String(), "savetoken") || strings.Contains(w.Body.String(), tokB) {
			t.Fatalf("%s leaked savetoken: %s", tc.name, w.Body.String())
		}
	}
	// A sibling page's form POST to a page's address is a document load too,
	// and the app redirect only sends GETs to the word address: it gets no token.
	formPost := do(root, folderHost, http.MethodPost, "/"+bRel, map[string]string{
		"Origin": "http://" + folderHost, "Sec-Fetch-Site": "same-origin",
		"Sec-Fetch-Mode": "navigate", "Sec-Fetch-Dest": "document",
		"Content-Type": "application/x-www-form-urlencoded",
	}, "x=1")
	if strings.Contains(formPost.Body.String(), "savetoken") || strings.Contains(formPost.Body.String(), tokB) {
		t.Fatalf("a form POST to a page got its savetoken (%d): %s", formPost.Code, formPost.Body.String())
	}

	// Seed a kept version for both app.html and other.html via valid own saves so
	// restore targets real versions on disk.
	seedSave := func(rel, tok, title string) string {
		w := do(root, folderHost, http.MethodPost, "/_/save/"+tok, map[string]string{
			"Origin":         "http://" + folderHost,
			"Sec-Fetch-Site": "same-origin",
			"Document-URL":   "http://" + folderHost + "/" + rel,
			"Content-Type":   "text/html",
		}, makeDoc(title))
		if w.Code != http.StatusOK {
			t.Fatalf("seed save %s = %d (%s)", rel, w.Code, w.Body.String())
		}
		vw := do(root, folderHost, http.MethodGet, "/_/versions/"+rel, map[string]string{"Sec-Fetch-Site": "same-origin"}, "")
		if vw.Code != http.StatusOK {
			t.Fatalf("GET versions %s = %d (%s)", rel, vw.Code, vw.Body.String())
		}
		var list struct {
			Versions []struct {
				Name string `json:"name"`
			} `json:"versions"`
		}
		if err := json.Unmarshal(vw.Body.Bytes(), &list); err != nil || len(list.Versions) == 0 || list.Versions[0].Name == "" {
			t.Fatalf("versions %s: err=%v body=%s", rel, err, vw.Body.String())
		}
		return list.Versions[0].Name
	}
	verA := seedSave(aRel, tokA, "AppV2")
	verB := seedSave(bRel, tokB, "OtherV2")

	// Check GET /_/meta/<tokA> advertises tokenized routes and refuses mismatched Document-URL.
	metaOwn := do(lens, appHost, http.MethodGet, "/_/meta/"+tokA, map[string]string{
		"Sec-Fetch-Site": "same-origin",
		"Document-URL":   "http://" + appHost + "/" + aRel,
	}, "")
	if metaOwn.Code != http.StatusOK || !strings.Contains(metaOwn.Body.String(), "/_/install-app/"+tokA) || !strings.Contains(metaOwn.Body.String(), "/_/data-loss/"+tokA) {
		t.Fatalf("GET /_/meta/%s on lens = %d (%s)", tokA, metaOwn.Code, metaOwn.Body.String())
	}
	metaOther := do(root, folderHost, http.MethodGet, "/_/meta/"+tokA, map[string]string{
		"Sec-Fetch-Site": "same-origin",
		"Document-URL":   "http://" + folderHost + "/" + bRel,
	}, "")
	if metaOther.Code != http.StatusForbidden {
		t.Fatalf("GET /_/meta/<tokA> naming other.html = %d, want 403", metaOther.Code)
	}

	q := url.QueryEscape(`{"title":"#t"}`)
	uploadCT, uploadBody := multipartUploadBody(t, "file", "note.png", "pngbytes")

	// Five lanes × two addresses (folder address and word address):
	// a page holding tokA (app.html) attempting to write other.html is refused 403
	// with other.html untouched on disk, while writing its own page succeeds 200.
	type addrTarget struct {
		name    string
		handler http.Handler
		host    string
	}
	addresses := []addrTarget{
		{"folder address", root, folderHost},
		{"word address", lens, appHost},
	}

	for _, addr := range addresses {
		t.Run(addr.name, func(t *testing.T) {
			origin := "http://" + addr.host
			baseHeaders := func(docRel string, extra map[string]string) map[string]string {
				h := map[string]string{
					"Origin":         origin,
					"Sec-Fetch-Site": "same-origin",
				}
				if docRel != "" {
					h["Document-URL"] = origin + "/" + docRel
				}
				for k, v := range extra {
					h[k] = v
				}
				return h
			}

			beforeB, _ := os.ReadFile(bAbs)
			actionTargets = nil

			cases := []struct {
				lane    string
				path    string
				headers map[string]string
				body    string
			}{
				{
					lane:    "save with tokA naming other.html",
					path:    "/_/save/" + tokA,
					headers: baseHeaders(bRel, map[string]string{"Content-Type": "text/html"}),
					body:    makeDoc("HackedSave"),
				},
				{
					lane:    "save with tokA matching Document-URL but mismatched Page-URL",
					path:    "/_/save/" + tokA,
					headers: baseHeaders(aRel, map[string]string{"Content-Type": "text/html", "Page-URL": origin + "/" + bRel}),
					body:    makeDoc("HackedPageURL"),
				},
				{
					lane:    "save with tokA and dot-dot Document-URL naming other.html",
					path:    "/_/save/" + tokA,
					headers: baseHeaders("", map[string]string{"Content-Type": "text/html", "Document-URL": "/" + aRel + "/../" + bRel}),
					body:    makeDoc("HackedDotDot"),
				},
				{
					lane:    "bare save without token naming other.html",
					path:    "/_/save",
					headers: baseHeaders(bRel, map[string]string{"Content-Type": "text/html"}),
					body:    makeDoc("HackedBareSave"),
				},
				{
					lane:    "restore naming other.html with tokA",
					path:    "/_/restore/" + bRel + "/" + verB,
					headers: baseHeaders(bRel, map[string]string{"Save-Token": tokA}),
					body:    "",
				},
				{
					lane:    "restore naming other.html without token",
					path:    "/_/restore/" + bRel + "/" + verB,
					headers: baseHeaders(bRel, nil),
					body:    "",
				},
				{
					lane:    "data API naming other.html with tokA",
					path:    "/_/api/" + bRel,
					headers: baseHeaders("", map[string]string{"Content-Type": "application/json", "Save-Token": tokA}),
					body:    `{"title":"HackedAPI"}`,
				},
				{
					lane:    "data API naming other.html without token",
					path:    "/_/api/" + bRel,
					headers: baseHeaders("", map[string]string{"Content-Type": "application/json"}),
					body:    `{"title":"HackedAPINoTok"}`,
				},
				{
					lane:    "?data= post naming other.html with tokA",
					path:    "/" + bRel + "?data=" + q,
					headers: baseHeaders("", map[string]string{"Content-Type": "application/json", "Save-Token": tokA}),
					body:    `{"title":"HackedQuery"}`,
				},
				{
					lane:    "document route install-app with tokA naming other.html",
					path:    "/_/install-app/" + tokA,
					headers: baseHeaders(bRel, nil),
					body:    "",
				},
				{
					lane:    "document route upload with tokA naming other.html",
					path:    "/_/upload/" + tokA,
					headers: baseHeaders(bRel, map[string]string{"Content-Type": uploadCT}),
					body:    uploadBody,
				},
				{
					lane:    "document route data-loss with tokA naming other.html",
					path:    "/_/data-loss/" + tokA,
					headers: baseHeaders(bRel, map[string]string{"Content-Type": "application/json"}),
					body:    `{"id":"ev-1","choice":"dismiss","file":"other.html"}`,
				},
			}

			for _, tc := range cases {
				t.Run("refuse "+tc.lane, func(t *testing.T) {
					w := do(addr.handler, addr.host, http.MethodPost, tc.path, tc.headers, tc.body)
					if w.Code != http.StatusForbidden {
						t.Fatalf("%s: status = %d (%s), want 403", tc.lane, w.Code, w.Body.String())
					}
					afterB, _ := os.ReadFile(bAbs)
					if string(afterB) != string(beforeB) {
						t.Fatalf("%s modified other.html on disk", tc.lane)
					}
					if len(actionTargets) != 0 {
						t.Fatalf("%s invoked InstallApp hook: %v", tc.lane, actionTargets)
					}
				})
			}

			// Own-page writes across all five lanes succeed with tokA.
			ownCases := []struct {
				lane    string
				path    string
				headers map[string]string
				body    string
			}{
				{"own save", "/_/save/" + tokA, baseHeaders(aRel, map[string]string{"Content-Type": "text/html"}), makeDoc("OwnSave-" + addr.name)},
				{"own restore", "/_/restore/" + tokA + "/" + verA, baseHeaders(aRel, nil), ""},
				{"own data API", "/_/api/" + aRel, baseHeaders("", map[string]string{"Content-Type": "application/json", "Save-Token": tokA}), `{"title":"OwnAPI"}`},
				{"own ?data= post", "/" + aRel + "?data=" + q, baseHeaders("", map[string]string{"Content-Type": "application/json", "Save-Token": tokA}), `{"title":"OwnQuery"}`},
				{"own document action install-app", "/_/install-app/" + tokA, baseHeaders(aRel, nil), ""},
			}
			for _, tc := range ownCases {
				t.Run("allow "+tc.lane, func(t *testing.T) {
					w := do(addr.handler, addr.host, http.MethodPost, tc.path, tc.headers, tc.body)
					if w.Code != http.StatusOK {
						t.Fatalf("%s: status = %d (%s), want 200", tc.lane, w.Code, w.Body.String())
					}
				})
			}
		})
	}

	// Word address also refuses other.html's real token (tokB), even without Document-URL.
	if w := do(lens, appHost, http.MethodPost, "/_/save/"+tokB, map[string]string{
		"Origin": "http://" + appHost, "Sec-Fetch-Site": "same-origin", "Content-Type": "text/html",
	}, makeDoc("WrongAppTok")); w.Code != http.StatusForbidden {
		t.Fatalf("word address accepted other page's token: %d (%s), want 403", w.Code, w.Body.String())
	}

	// Rename rebinds tokB to the moved file: an in-flight save with stale
	// pre-rename Document-URL succeeds into moved.html while other.html is absent
	// (never recreating other.html), and refuses once a new file takes other.html.
	movedRel := "moved.html"
	if err := os.Rename(bAbs, filepath.Join(dir, movedRel)); err != nil {
		t.Fatal(err)
	}
	rs.tokens.move(bRel, movedRel, false)
	if w := do(root, folderHost, http.MethodPost, "/_/save/"+tokB, map[string]string{
		"Origin": "http://" + folderHost, "Sec-Fetch-Site": "same-origin",
		"Document-URL": "http://" + folderHost + "/" + bRel, "Content-Type": "text/html",
	}, makeDoc("InFlightMoved")); w.Code != http.StatusOK {
		t.Fatalf("in-flight save with stale pre-rename Document-URL = %d (%s), want 200", w.Code, w.Body.String())
	}
	if _, err := os.Stat(bAbs); !os.IsNotExist(err) {
		t.Fatalf("in-flight save recreated old path %s", bAbs)
	}
	if err := os.WriteFile(bAbs, []byte(makeDoc("FreshOther")), 0o644); err != nil {
		t.Fatal(err)
	}
	if w := do(root, folderHost, http.MethodPost, "/_/save/"+tokB, map[string]string{
		"Origin": "http://" + folderHost, "Sec-Fetch-Site": "same-origin",
		"Document-URL": "http://" + folderHost + "/" + bRel, "Content-Type": "text/html",
	}, makeDoc("StaleOldPath")); w.Code != http.StatusForbidden {
		t.Fatalf("save to old path after rename = %d (%s), want 403", w.Code, w.Body.String())
	}
	if w := do(root, folderHost, http.MethodPost, "/_/save/"+tokB, map[string]string{
		"Origin": "http://" + folderHost, "Sec-Fetch-Site": "same-origin",
		"Document-URL": "http://" + folderHost + "/" + movedRel, "Content-Type": "text/html",
	}, makeDoc("SavedMoved")); w.Code != http.StatusOK {
		t.Fatalf("save to moved path after rename = %d (%s), want 200", w.Code, w.Body.String())
	}

	// Two dashboard renames while a tab stays open, each through the commit
	// host's structure step: the tab still sends the address it was opened at,
	// and its save lands in the renamed file. A trash then ends the token, so a
	// new file at the trashed name never takes the tab's save.
	if err := os.WriteFile(filepath.Join(dir, "c.html"), []byte(makeDoc("CV1")), 0o644); err != nil {
		t.Fatal(err)
	}
	tokC := extractSaveToken(t, do(root, folderHost, http.MethodGet, "/c.html", nav, "").Body.String())
	structure := func(kind, from, to string) {
		t.Helper()
		result, err := rs.commit.restructure(kind, []structureEntry{{
			FromPath: filepath.Join(dir, filepath.FromSlash(from)),
			ToPath:   filepath.Join(dir, filepath.FromSlash(to)),
			FromName: from,
			ToName:   to,
		}})
		if err != nil || result.Outcome != "committed" {
			t.Fatalf("%s %s to %s = %+v / %v, want committed", kind, from, to, result, err)
		}
	}
	structure("move", "c.html", "c2.html")
	structure("move", "c2.html", "c3.html")
	if w := do(root, folderHost, http.MethodPost, "/_/save/"+tokC, map[string]string{
		"Origin": "http://" + folderHost, "Sec-Fetch-Site": "same-origin",
		"Document-URL": "http://" + folderHost + "/c.html", "Content-Type": "text/html",
	}, makeDoc("AfterTwoRenames")); w.Code != http.StatusOK {
		t.Fatalf("the open tab's save after two renames = %d (%s), want 200", w.Code, w.Body.String())
	}
	if got, err := os.ReadFile(filepath.Join(dir, "c3.html")); err != nil || !strings.Contains(string(got), "AfterTwoRenames") {
		t.Fatalf("the save after two renames left c3.html %q (%v)", got, err)
	}
	// The same tab's reads after each save follow it too: its data-loss notices
	// and the host facts its Quit warning depends on.
	for _, route := range []string{"/_/meta/", "/_/data-loss/", "/_/blockeditor-state/"} {
		w := do(root, folderHost, http.MethodGet, route+tokC, map[string]string{
			"Origin": "http://" + folderHost, "Sec-Fetch-Site": "same-origin",
			"Document-URL": "http://" + folderHost + "/c.html",
		}, "")
		if w.Code == http.StatusForbidden || w.Code == http.StatusUnauthorized {
			t.Fatalf("GET %s from the tab open across two renames = %d (%s), want answered", route, w.Code, w.Body.String())
		}
	}
	structure("trash", "c3.html", ".trash/c3.html")
	if err := os.WriteFile(filepath.Join(dir, "c3.html"), []byte(makeDoc("NewC3")), 0o644); err != nil {
		t.Fatal(err)
	}
	if w := do(root, folderHost, http.MethodPost, "/_/save/"+tokC, map[string]string{
		"Origin": "http://" + folderHost, "Sec-Fetch-Site": "same-origin",
		"Document-URL": "http://" + folderHost + "/c3.html", "Content-Type": "text/html",
	}, makeDoc("AfterTrash")); w.Code != http.StatusForbidden {
		t.Fatalf("a trashed page's token saved into a new file at its name = %d (%s), want 403", w.Code, w.Body.String())
	}

	// Dashboard service bearer authenticates folder-host writes without a browser
	// token or Origin/Sec-Fetch-Site, and is never honoured on the word address.
	svcSecret := strings.Repeat("ab", 32)
	rs.service = newServiceLink(newEventRing(), servicePeer{URL: "http://127.0.0.1:9", Secret: svcSecret, Epoch: "0123456789abcdef"})
	if w := do(root, folderHost, http.MethodPost, "/_/save", map[string]string{
		"Authorization": "Bearer " + svcSecret,
		"Document-URL":  "http://" + folderHost + "/" + aRel,
		"Content-Type":  "text/html",
	}, makeDoc("FromDashboard")); w.Code != http.StatusOK {
		t.Fatalf("dashboard service save = %d (%s), want 200", w.Code, w.Body.String())
	}
	if w := do(lens, appHost, http.MethodPost, "/_/save", map[string]string{
		"Authorization": "Bearer " + svcSecret,
		"Document-URL":  "http://" + appHost + "/" + aRel,
		"Content-Type":  "text/html",
	}, makeDoc("BadLensService")); w.Code != http.StatusForbidden {
		t.Fatalf("word address honoured service bearer = %d (%s), want 403", w.Code, w.Body.String())
	}
}

// A page's own token opens its own page and never a neighbour's, through the
// word address as through the folder address. Bug that fails it: the lens
// forwarding /_/open/ without checking the token against the page it names.
func TestWordAddressRefusesANeighboursTokenForOpen(t *testing.T) {
	const (
		folderHost = "open-folder.htmlclay.localhost:1212"
		appHost    = "open-word.htmlclay.localhost:1212"
		aRel       = "app.html"
		bRel       = "other.html"
	)
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	for _, rel := range []string{aRel, bRel} {
		doc := `<!DOCTYPE html><html><head><title>` + rel + `</title></head><body></body></html>`
		if err := os.WriteFile(filepath.Join(dir, rel), []byte(doc), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	var opened []string
	host := NewHost(Options{
		Assets:          assets.ProductFS(),
		CompileTailwind: func(string) (string, error) { return "", nil },
		OpenPath: func(pageFile, kind, path string) string {
			opened = append(opened, filepath.Clean(pageFile)+"|"+kind+"|"+path)
			return ""
		},
	})
	root, err := host.AddRoot(RootSpec{ID: "open-lanes", Path: dir, PublicHost: folderHost})
	if err != nil {
		t.Fatalf("AddRoot: %v", err)
	}
	lens := AppLens(root, AppLensOptions{FolderHost: folderHost, AliasHost: appHost, AppRel: aRel, SiblingAssets: true})

	do := func(h http.Handler, hostName, method, target string, headers map[string]string, body string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(method, "http://"+hostName+target, strings.NewReader(body))
		req.Host = hostName
		for k, v := range headers {
			req.Header.Set(k, v)
		}
		w := httptest.NewRecorder()
		h.ServeHTTP(w, req)
		return w
	}
	nav := map[string]string{"Sec-Fetch-Site": "none", "Sec-Fetch-Mode": "navigate", "Sec-Fetch-Dest": "document"}
	getA := do(root, folderHost, http.MethodGet, "/"+aRel, nav, "")
	if getA.Code != http.StatusOK {
		t.Fatalf("GET %s = %d", aRel, getA.Code)
	}
	tokA := extractSaveToken(t, getA.Body.String())
	getB := do(root, folderHost, http.MethodGet, "/"+bRel, nav, "")
	if getB.Code != http.StatusOK {
		t.Fatalf("GET %s = %d", bRel, getB.Code)
	}
	tokB := extractSaveToken(t, getB.Body.String())

	body := `{"action":"folder","path":"~/Docs"}`
	if w := do(lens, appHost, http.MethodPost, "/_/open/"+tokB, map[string]string{
		"Origin": "http://" + appHost, "Sec-Fetch-Site": "same-origin",
		"Document-URL": "http://" + appHost + "/" + aRel,
	}, body); w.Code != http.StatusForbidden {
		t.Fatalf("word address accepted a neighbour's token for open: %d (%s)", w.Code, w.Body.String())
	}
	if len(opened) != 0 {
		t.Fatalf("a refused open reached the hook: %v", opened)
	}
	if w := do(lens, appHost, http.MethodPost, "/_/open/"+tokA, map[string]string{
		"Origin": "http://" + appHost, "Sec-Fetch-Site": "same-origin",
		"Document-URL": "http://" + appHost + "/" + aRel,
	}, body); w.Code != http.StatusOK {
		t.Fatalf("word address refused the page's own token for open: %d (%s)", w.Code, w.Body.String())
	}
	if want := filepath.Join(dir, aRel) + "|folder|~/Docs"; len(opened) != 1 || opened[0] != want {
		t.Fatalf("hook calls = %v, want [%s]", opened, want)
	}
}

// An installed app's word address never answers a page's command routes, so a
// tab there cannot run commands beside the app window's own grants. Bug that
// fails it: the lens forwarding page commands to the folder host.
func TestPageCommandsNeverReachAnAppThroughTheLens(t *testing.T) {
	const (
		folderHost = "call-folder.htmlclay.localhost:1212"
		appHost    = "call-word.htmlclay.localhost:1212"
		aRel       = "app.html"
	)
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	doc := `<!DOCTYPE html><html><head><title>app</title></head><body></body></html>`
	if err := os.WriteFile(filepath.Join(dir, aRel), []byte(doc), 0o644); err != nil {
		t.Fatal(err)
	}
	var calls []string
	host := NewHost(Options{
		Assets:          assets.ProductFS(),
		CompileTailwind: func(string) (string, error) { return "", nil },
		PageCall: func(ctx context.Context, page pagecall.Ref, body []byte) (int, []byte) {
			calls = append(calls, "call|"+page.Path)
			return http.StatusOK, []byte(`{"ok":true}`)
		},
		PageEvents: func(ctx context.Context, page pagecall.Ref, send func([]byte) bool) {
			calls = append(calls, "events|"+page.Path)
		},
	})
	t.Cleanup(host.Close)
	root, err := host.AddRoot(RootSpec{ID: "page-call-lanes", Path: dir, PublicHost: folderHost})
	if err != nil {
		t.Fatalf("AddRoot: %v", err)
	}
	lens := AppLens(root, AppLensOptions{FolderHost: folderHost, AliasHost: appHost, AppRel: aRel, SiblingAssets: true})

	do := func(h http.Handler, hostName, method, target string, headers map[string]string, body string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(method, "http://"+hostName+target, strings.NewReader(body))
		req.Host = hostName
		for k, v := range headers {
			req.Header.Set(k, v)
		}
		w := httptest.NewRecorder()
		h.ServeHTTP(w, req)
		return w
	}
	nav := map[string]string{"Sec-Fetch-Site": "none", "Sec-Fetch-Mode": "navigate", "Sec-Fetch-Dest": "document"}
	getA := do(root, folderHost, http.MethodGet, "/"+aRel, nav, "")
	if getA.Code != http.StatusOK {
		t.Fatalf("GET %s = %d", aRel, getA.Code)
	}
	tok := extractSaveToken(t, getA.Body.String())

	pageHeaders := map[string]string{
		"Origin": "http://" + appHost, "Sec-Fetch-Site": "same-origin",
		"Document-URL": "http://" + appHost + "/" + aRel,
	}
	if w := do(lens, appHost, http.MethodPost, "/_/page-call/"+tok, pageHeaders, `{"method":"use"}`); w.Code != http.StatusForbidden {
		t.Errorf("POST /_/page-call/<tok> at the word address = %d (%s), want 403", w.Code, w.Body.String())
	}
	if w := do(lens, appHost, http.MethodGet, "/_/page-events/"+tok, pageHeaders, ""); w.Code != http.StatusForbidden {
		t.Errorf("GET /_/page-events/<tok> at the word address = %d (%s), want 403", w.Code, w.Body.String())
	}
	if len(calls) != 0 {
		t.Fatalf("an app's tab reached the page command hooks: %v", calls)
	}
	meta := do(lens, appHost, http.MethodGet, "/_/meta/"+tok, pageHeaders, "")
	if meta.Code != http.StatusOK || !strings.Contains(meta.Body.String(), `"document"`) || strings.Contains(meta.Body.String(), `"commands"`) {
		t.Fatalf("GET /_/meta/<tok> at the word address = %d %s, want the page's meta without commands", meta.Code, meta.Body.String())
	}
}
