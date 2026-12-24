package served

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/panphora/htmlclay/internal/served/assets"
)

// Guards: an installed app in a served folder answers at its permanent word
// address through the folder's single writer (Spike 4's eleven checks), stamps
// data-clay-app on document GET and strips it on POST /_/save, refuses sibling
// writes across save/restore/data-API/?data= lanes, redirects neighbour HTML
// page loads while refusing fetch() reads, and blocks sibling assets when
// SiblingAssets is false (OwnerElsewhere).
// Fails with bug: policy(r) ignoring WithAliasHost, AppLens omitting a write or
// sibling asset check, or stripSaveToken leaving data-clay-app on disk.
func TestAliasHost(t *testing.T) {
	const (
		folderHost = "projects.htmlclay.localhost:1212"
		appHost    = "htmlclay-fig.localhost:1212"
		appRel     = "timer/app.html"
		appID      = "app-id-fig-01"
	)

	dir := t.TempDir()
	write := func(rel, body string) string {
		p := filepath.Join(dir, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
		return p
	}
	appHTML := `<!doctype html><html><head><title>Timer</title><link rel="stylesheet" href="style.css"><script src="lib/helper.js"></script></head><body><img src="img/logo.svg"><p>v1</p></body></html>`
	appAbs := realOrSame(write(appRel, appHTML))
	write("timer/style.css", "body{color:#222}")
	write("timer/lib/helper.js", "window.helper=1")
	write("timer/img/logo.svg", `<svg xmlns="http://www.w3.org/2000/svg"/>`)
	notesAbs := write("notes.html", `<!doctype html><html><head><script type="application/json" data-rules-name="api">{"title":"h1"}</script></head><body><h1>Secret Note</h1></body></html>`)
	write("spoof.html", `<!doctype html><html data-clay-app="victim-app-id"><head><title>Spoof</title></head><body><p>spoof</p></body></html>`)

	host := NewHost(Options{
		Assets:          assets.ProductFS(),
		CompileTailwind: func(string) (string, error) { return "", nil },
		Stranger:        func(string, bool) bool { return true },
		AppID: func(absPath string) string {
			if absPath == appAbs {
				return appID
			}
			return ""
		},
	})
	t.Cleanup(host.Close)

	root, err := host.AddRoot(RootSpec{ID: "projects", Path: dir, PublicHost: folderHost})
	if err != nil {
		t.Fatal(err)
	}
	lens := AppLens(root, AppLensOptions{
		FolderHost:    folderHost,
		AliasHost:     appHost,
		AppRel:        appRel,
		SiblingAssets: true,
	})

	do := func(h http.Handler, reqHost, method, target string, headers map[string]string, body string) *httptest.ResponseRecorder {
		var rd io.Reader
		if body != "" {
			rd = strings.NewReader(body)
		}
		r := httptest.NewRequest(method, "http://"+reqHost+target, rd)
		r.Host = reqHost
		for k, v := range headers {
			r.Header.Set(k, v)
		}
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		return w
	}
	nav := map[string]string{"Sec-Fetch-Site": "none", "Sec-Fetch-Mode": "navigate", "Sec-Fetch-Dest": "document"}
	sub := map[string]string{"Sec-Fetch-Site": "same-origin", "Sec-Fetch-Dest": "image"}
	saveFrom := func(origin, doc string) map[string]string {
		return map[string]string{
			"Origin":         "http://" + origin,
			"Sec-Fetch-Site": "same-origin",
			"Content-Type":   "text/html; charset=utf-8",
			"Document-URL":   "http://" + origin + "/" + doc,
		}
	}

	// 1. App page load at its word address -> 200, carries data-clay-app and savetoken, not sandboxed.
	r := do(lens, appHost, http.MethodGet, "/"+appRel, nav, "")
	if r.Code != http.StatusOK {
		t.Fatalf("1. app page load status = %d, want 200", r.Code)
	}
	if !strings.Contains(r.Body.String(), `data-clay-app="`+appID+`"`) {
		t.Fatalf("1. served app missing data-clay-app: %s", r.Body.String())
	}
	appTok := extractSaveToken(t, r.Body.String())
	if strings.Contains(r.Header().Get("Content-Security-Policy"), "sandbox") {
		t.Fatalf("1. app word address must not apply folder stranger sandbox: %q", r.Header().Get("Content-Security-Policy"))
	}

	// 2–4. Relative stylesheet, script in subfolder, image in subfolder -> 200.
	if got := do(lens, appHost, http.MethodGet, "/timer/style.css", sub, "").Code; got != http.StatusOK {
		t.Fatalf("2. sibling stylesheet = %d, want 200", got)
	}
	if got := do(lens, appHost, http.MethodGet, "/timer/lib/helper.js", sub, "").Code; got != http.StatusOK {
		t.Fatalf("3. subfolder script = %d, want 200", got)
	}
	if got := do(lens, appHost, http.MethodGet, "/timer/img/logo.svg", sub, "").Code; got != http.StatusOK {
		t.Fatalf("4. subfolder image = %d, want 200", got)
	}

	// 5. Neighbour HTML navigation redirects 302 to folderHost; script fetch() is refused 403.
	r = do(lens, appHost, http.MethodGet, "/notes.html", nav, "")
	if r.Code != http.StatusFound || r.Header().Get("Location") != "http://"+folderHost+"/notes.html" {
		t.Fatalf("5. neighbour navigation = %d Location=%q, want 302 to folderHost", r.Code, r.Header().Get("Location"))
	}
	if got := do(lens, appHost, http.MethodGet, "/notes.html", map[string]string{"Sec-Fetch-Site": "same-origin", "Sec-Fetch-Dest": "empty"}, "").Code; got != http.StatusForbidden {
		t.Fatalf("5b. neighbour fetch() = %d, want 403", got)
	}

	// 6. App saves itself from its word address, and data-clay-app is stripped before disk write.
	savedBody := `<html data-clay-app="` + appID + `"><head><title>Timer</title></head><body><p>v2 saved at word address</p></body></html>`
	r = do(lens, appHost, http.MethodPost, "/_/save/"+appTok, saveFrom(appHost, appRel), savedBody)
	if r.Code != http.StatusOK {
		t.Fatalf("6. own save = %d (%s), want 200", r.Code, r.Body.String())
	}
	disk, err := os.ReadFile(appAbs)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(disk), "v2 saved at word address") {
		t.Fatalf("6. disk missing saved text: %s", disk)
	}
	if strings.Contains(string(disk), "data-clay-app") {
		t.Fatalf("6. data-clay-app leaked onto disk: %s", disk)
	}

	// 7. Writes and API reads from the word address naming a sibling page are refused 403.
	if got := do(lens, appHost, http.MethodPost, "/_/save", saveFrom(appHost, "notes.html"), `<!doctype html><html><body>x</body></html>`).Code; got != http.StatusForbidden {
		t.Fatalf("7a. sibling /_/save = %d, want 403", got)
	}
	jsonHeaders := map[string]string{
		"Origin":         "http://" + appHost,
		"Sec-Fetch-Site": "same-origin",
		"Content-Type":   "application/json",
	}
	if got := do(lens, appHost, http.MethodPost, "/_/api/notes.html", jsonHeaders, `{"title":"hacked"}`).Code; got != http.StatusForbidden {
		t.Fatalf("7b. sibling /_/api write = %d, want 403", got)
	}
	if got := do(lens, appHost, http.MethodPost, "/notes.html?data=%7B%22title%22%3A%22h1%22%7D", jsonHeaders, `{"title":"hacked"}`).Code; got != http.StatusForbidden {
		t.Fatalf("7c. sibling ?data= write = %d, want 403", got)
	}
	if got := do(lens, appHost, http.MethodPost, "/_/restore/notes.html/2026-01-01T00-00-00-000Z.html", jsonHeaders, "").Code; got != http.StatusForbidden {
		t.Fatalf("7d. sibling /_/restore = %d, want 403", got)
	}
	if got := do(lens, appHost, http.MethodGet, "/notes.html?data=%7B%22title%22%3A%22h1%22%7D", map[string]string{"Sec-Fetch-Site": "same-origin"}, "").Code; got != http.StatusForbidden {
		t.Fatalf("7e. sibling ?data= read = %d, want 403", got)
	}
	notesDisk, _ := os.ReadFile(notesAbs)
	if !strings.Contains(string(notesDisk), "Secret Note") {
		t.Fatalf("7f. sibling notes.html was modified: %s", notesDisk)
	}

	// 8–9. Origin isolation in both directions.
	if got := do(root, folderHost, http.MethodPost, "/_/save", saveFrom(appHost, appRel), appHTML).Code; got != http.StatusForbidden {
		t.Fatalf("8. folderHost accepted appHost Origin: %d, want 403", got)
	}
	if got := do(lens, appHost, http.MethodPost, "/_/save", saveFrom(folderHost, appRel), appHTML).Code; got != http.StatusForbidden {
		t.Fatalf("9. appHost accepted folderHost Origin: %d, want 403", got)
	}

	// 10. Folder address still saves the same file (one writer, one lock).
	r = do(root, folderHost, http.MethodPost, "/_/save/"+appTok, saveFrom(folderHost, appRel), strings.Replace(appHTML, "v1", "v3 saved at folder address", 1))
	if r.Code != http.StatusOK {
		t.Fatalf("10. folderHost save = %d (%s), want 200", r.Code, r.Body.String())
	}

	// 11. /_/meta at the word address -> 200 for the app, 403 for a sibling Document-URL.
	if got := do(lens, appHost, http.MethodGet, "/_/meta", map[string]string{"Sec-Fetch-Site": "same-origin", "Referer": "http://" + appHost + "/" + appRel}, "").Code; got != http.StatusOK {
		t.Fatalf("11a. /_/meta = %d, want 200", got)
	}
	if got := do(lens, appHost, http.MethodGet, "/_/meta", map[string]string{"Sec-Fetch-Site": "same-origin", "Document-URL": "http://" + appHost + "/notes.html"}, "").Code; got != http.StatusForbidden {
		t.Fatalf("11b. /_/meta for sibling = %d, want 403", got)
	}

	// 12. OwnerElsewhere lens (SiblingAssets: false) serves own page and saves own file,
	// but refuses sibling stylesheets and scripts.
	elsewhereLens := AppLens(root, AppLensOptions{
		FolderHost:    folderHost,
		AliasHost:     appHost,
		AppRel:        appRel,
		SiblingAssets: false,
	})
	if got := do(elsewhereLens, appHost, http.MethodGet, "/"+appRel, nav, "").Code; got != http.StatusOK {
		t.Fatalf("12a. elsewhere own page = %d, want 200", got)
	}
	if got := do(elsewhereLens, appHost, http.MethodGet, "/timer/style.css", sub, "").Code; got != http.StatusForbidden {
		t.Fatalf("12b. elsewhere sibling stylesheet = %d, want 403", got)
	}

	// 13. Uninstalled document strips on-disk data-clay-app (Carbon 10).
	spoofW := do(root, folderHost, http.MethodGet, "/spoof.html", nav, "")
	if spoofW.Code != http.StatusOK || strings.Contains(spoofW.Body.String(), "data-clay-app") {
		t.Fatalf("13. uninstalled served page leaked data-clay-app: code=%d body=%s", spoofW.Code, spoofW.Body.String())
	}

	// 14. Eligible top-level GET / or nonexistent HTML path on the app's word address
	// redirects 302 (Cache-Control: no-store) to the app's current URL, while cross-site gets 403 (Carbon 8).
	wantSelf := "http://" + appHost + "/" + appRel
	for _, target := range []string{"/", "/timer/old.html"} {
		rw := do(lens, appHost, http.MethodGet, target, nav, "")
		if rw.Code != http.StatusFound || rw.Header().Get("Location") != wantSelf || rw.Header().Get("Cache-Control") != "no-store" {
			t.Fatalf("14. GET %s on appHost = %d Location=%q Cache-Control=%q, want 302 %q no-store",
				target, rw.Code, rw.Header().Get("Location"), rw.Header().Get("Cache-Control"), wantSelf)
		}
		cross := do(lens, appHost, http.MethodGet, target, map[string]string{
			"Sec-Fetch-Site": "cross-site", "Sec-Fetch-Mode": "navigate", "Sec-Fetch-Dest": "document",
		}, "")
		if cross.Code != http.StatusForbidden {
			t.Fatalf("14b. cross-site GET %s on appHost = %d, want 403", target, cross.Code)
		}
	}

	// 15. Case-variant app path on case-insensitive FS redirects to canonical casing (no loop) and accepts save (Carbon 5).
	upperAbs := filepath.Join(dir, "timer", "APP.html")
	if fi1, err1 := os.Stat(appAbs); err1 == nil {
		if fi2, err2 := os.Stat(upperAbs); err2 == nil && os.SameFile(fi1, fi2) {
			cw := do(lens, appHost, http.MethodGet, "/timer/APP.html", nav, "")
			if cw.Code != http.StatusFound || cw.Header().Get("Location") != wantSelf {
				t.Fatalf("15a. case-variant GET /timer/APP.html = %d Location=%q, want 302 %q", cw.Code, cw.Header().Get("Location"), wantSelf)
			}
			cSave := do(lens, appHost, http.MethodPost, "/_/save/"+appTok, saveFrom(appHost, "timer/APP.html"), strings.Replace(appHTML, "v1", "v4 case save", 1))
			if cSave.Code != http.StatusOK {
				t.Fatalf("15b. case-variant POST /_/save = %d %s, want 200", cSave.Code, cSave.Body.String())
			}
		}
	}
}

type testRoundTripFunc func(*http.Request) (*http.Response, error)

func (f testRoundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

// TestAliasHostWorkspaceFrameRunsAppPolicy guards Carbon 2: ?workspace-frame on
// an app's alias word address never proxies directly to the Node service, so
// AppServed script CSP, X-Clay-Served, AppScripts, and data-clay-app still run.
// Bug that fails it: forwardsToService omitting aliasHost(r) == "" on workspaceFramed(r).
func TestAliasHostWorkspaceFrameRunsAppPolicy(t *testing.T) {
	const (
		folderHost = "projects.htmlclay.localhost:1212"
		appHost    = "htmlclay-fig.localhost:1212"
		appRel     = "timer/app.html"
		appID      = "app-id-fig-wf"
	)
	dir := t.TempDir()
	p := filepath.Join(dir, filepath.FromSlash(appRel))
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	appHTML := `<!doctype html><html><head><title>Timer</title></head><body><p>v1</p></body></html>`
	if err := os.WriteFile(p, []byte(appHTML), 0o644); err != nil {
		t.Fatal(err)
	}
	appAbs := realOrSame(p)

	appServedCalls, appScriptsCalls, proxyCalls := 0, 0, 0
	host := NewHost(Options{
		Assets:          assets.ProductFS(),
		CompileTailwind: func(string) (string, error) { return "", nil },
		Service:         true,
		Dashboard:       "http://htmlclay.localhost:1212",
		AppID: func(absPath string) string {
			if absPath == appAbs {
				return appID
			}
			return ""
		},
		AppScripts: func(ctx context.Context, absPath string, served []byte, documentURL string) []byte {
			if absPath == appAbs {
				appScriptsCalls++
			}
			return served
		},
		AppServed: func(absPath string, stored, served []byte, documentURL string) (nonce, policy string) {
			if absPath == appAbs {
				appServedCalls++
				return "nonce-wf", "script-src 'self'"
			}
			return "", ""
		},
	})
	t.Cleanup(host.Close)
	if err := host.SetServicePeer("http://127.0.0.1:19999", strings.Repeat("a", 64), strings.Repeat("b", 16)); err != nil {
		t.Fatalf("SetServicePeer: %v", err)
	}
	root, err := host.AddRoot(RootSpec{ID: "projects", Path: dir, PublicHost: folderHost})
	if err != nil {
		t.Fatal(err)
	}
	root.(*rootServer).serviceProxy.Transport = testRoundTripFunc(func(r *http.Request) (*http.Response, error) {
		proxyCalls++
		hdr := make(http.Header)
		hdr.Set("Content-Type", "text/html; charset=utf-8")
		return &http.Response{StatusCode: http.StatusOK, Header: hdr, Body: io.NopCloser(strings.NewReader(appHTML)), Request: r}, nil
	})
	lens := AppLens(root, AppLensOptions{
		FolderHost:    folderHost,
		AliasHost:     appHost,
		AppRel:        appRel,
		SiblingAssets: true,
	})

	req := httptest.NewRequest(http.MethodGet, "http://"+appHost+"/"+appRel+"?workspace-frame=0", nil)
	req.Host = appHost
	req.Header.Set("User-Agent", "HTMLClayApp/2.0")
	req.Header.Set("Sec-Fetch-Dest", "document")
	w := httptest.NewRecorder()
	lens.ServeHTTP(w, req)

	if w.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", w.Code)
	}
	if proxyCalls != 0 {
		t.Fatalf("workspace-frame on alias host proxied to service (%d calls)", proxyCalls)
	}
	if appServedCalls != 1 || appScriptsCalls != 1 {
		t.Fatalf("appServedCalls=%d appScriptsCalls=%d, want 1 and 1", appServedCalls, appScriptsCalls)
	}
	if w.Header().Get("X-Clay-Served") != "nonce-wf" {
		t.Fatalf("X-Clay-Served = %q, want nonce-wf", w.Header().Get("X-Clay-Served"))
	}
	if !strings.Contains(w.Body.String(), `data-clay-app="`+appID+`"`) {
		t.Fatalf("missing data-clay-app in body: %s", w.Body.String())
	}
	hasCSP := false
	for _, v := range w.Header().Values("Content-Security-Policy") {
		if v == "script-src 'self'" {
			hasCSP = true
		}
	}
	if !hasCSP {
		t.Fatalf("missing script-src CSP: %v", w.Header().Values("Content-Security-Policy"))
	}
}

// TestAliasHostNamedToService guards an installed app's live sync inside a
// served folder: the service checks Host and Origin against the folder's own
// origin unless Go names the app's word address, so the app's forwarded stream
// carries X-Trial-Alias-Host and a folder tab's never does, even when forged.
// Bug that fails it: newServiceProxy not setting the header from aliasHost(r).
func TestAliasHostNamedToService(t *testing.T) {
	const (
		folderHost = "projects.htmlclay.localhost:1212"
		appHost    = "htmlclay-fig.localhost:1212"
		appRel     = "timer/app.html"
	)
	dir := t.TempDir()
	p := filepath.Join(dir, filepath.FromSlash(appRel))
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(`<!doctype html><html><body><p>v1</p></body></html>`), 0o644); err != nil {
		t.Fatal(err)
	}
	host := NewHost(Options{
		Assets:          assets.ProductFS(),
		CompileTailwind: func(string) (string, error) { return "", nil },
		Service:         true,
	})
	t.Cleanup(host.Close)
	if err := host.SetServicePeer("http://127.0.0.1:19999", strings.Repeat("a", 64), strings.Repeat("b", 16)); err != nil {
		t.Fatalf("SetServicePeer: %v", err)
	}
	root, err := host.AddRoot(RootSpec{ID: "projects", Path: dir, PublicHost: folderHost})
	if err != nil {
		t.Fatal(err)
	}
	var seen []http.Header
	root.(*rootServer).serviceProxy.Transport = testRoundTripFunc(func(r *http.Request) (*http.Response, error) {
		seen = append(seen, r.Header.Clone())
		hdr := make(http.Header)
		hdr.Set("Content-Type", "text/event-stream")
		return &http.Response{StatusCode: http.StatusOK, Header: hdr, Body: io.NopCloser(strings.NewReader("")), Request: r}, nil
	})
	lens := AppLens(root, AppLensOptions{FolderHost: folderHost, AliasHost: appHost, AppRel: appRel})

	stream := func(h http.Handler, at string) {
		t.Helper()
		target := "http://" + at + "/_/live-sync/stream?lane=saved&document-url=" + url.QueryEscape("http://"+at+"/"+appRel)
		req := httptest.NewRequest(http.MethodGet, target, nil)
		req.Host = at
		req.Header.Set("Sec-Fetch-Site", "same-origin")
		req.Header.Set("X-Trial-Alias-Host", "forged.localhost:1212")
		w := httptest.NewRecorder()
		h.ServeHTTP(w, req)
		if w.Code != http.StatusOK {
			t.Fatalf("stream at %s: status = %d, want 200: %s", at, w.Code, w.Body.String())
		}
	}
	stream(lens, appHost)
	stream(root, folderHost)

	if len(seen) != 2 {
		t.Fatalf("the service saw %d requests, want 2", len(seen))
	}
	if got := seen[0].Get("X-Trial-Alias-Host"); got != appHost {
		t.Fatalf("app stream X-Trial-Alias-Host = %q, want %q", got, appHost)
	}
	if got := seen[1].Get("X-Trial-Alias-Host"); got != "" {
		t.Fatalf("folder stream X-Trial-Alias-Host = %q, want none", got)
	}
}
