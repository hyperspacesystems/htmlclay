package served

import (
	"io"
	"net/http"
	"net/http/httptest"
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

	host := NewHost(Options{
		Assets:          assets.ProductFS(),
		CompileTailwind: func(string) (string, error) { return "", nil },
		Stranger:        func(string) bool { return true },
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

	// 1. App page load at its word address -> 200, carries data-clay-app, not sandboxed.
	r := do(lens, appHost, http.MethodGet, "/"+appRel, nav, "")
	if r.Code != http.StatusOK {
		t.Fatalf("1. app page load status = %d, want 200", r.Code)
	}
	if !strings.Contains(r.Body.String(), `data-clay-app="`+appID+`"`) {
		t.Fatalf("1. served app missing data-clay-app: %s", r.Body.String())
	}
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
	r = do(lens, appHost, http.MethodPost, "/_/save", saveFrom(appHost, appRel), savedBody)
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
	r = do(root, folderHost, http.MethodPost, "/_/save", saveFrom(folderHost, appRel), strings.Replace(appHTML, "v1", "v3 saved at folder address", 1))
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
}
