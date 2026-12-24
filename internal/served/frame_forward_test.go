package served

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/panphora/htmlclay/internal/served/assets"
)

// TestFrameForward is the workspace frame's route: a document load carrying
// workspace-frame goes to the service, whose answer may be framed by the
// dashboard alone; a load with no id stays Go's own and gains no frame header.
func TestFrameForward(t *testing.T) {
	var mu sync.Mutex
	var forwarded []string
	stub := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		forwarded = append(forwarded, r.URL.RequestURI())
		mu.Unlock()
		w.Header().Set("Content-Type", "text/html")
		w.Header().Set("X-Frame-Options", "SAMEORIGIN")
		w.Write([]byte("<!doctype html><p>bridged</p>"))
	}))
	t.Cleanup(stub.Close)

	host := NewHost(Options{
		Assets:          assets.ProductFS(),
		CompileTailwind: func(string) (string, error) { return "", nil },
		Service:         true,
		Dashboard:       "http://htmlclay.localhost:1212",
	})
	t.Cleanup(host.Close)
	server, _ := switchTestServer(t, host, "framed")
	if err := host.SetServicePeer(stub.URL, strings.Repeat("ab", 32), "0123456789abcdef"); err != nil {
		t.Fatal(err)
	}
	get := func(target string) (*http.Response, string) {
		t.Helper()
		res, err := http.Get(server.URL + target)
		if err != nil {
			t.Fatal(err)
		}
		defer res.Body.Close()
		body, _ := io.ReadAll(res.Body)
		return res, string(body)
	}

	res, body := get("/page.html?workspace-frame=3")
	if res.StatusCode != http.StatusOK || body != "<!doctype html><p>bridged</p>" {
		t.Fatalf("a framed load = %d %q", res.StatusCode, body)
	}
	if csp := res.Header.Values("Content-Security-Policy"); len(csp) != 2 ||
		csp[0] != "frame-ancestors 'self' http://htmlclay.localhost:1212 http://*.localhost:1212" ||
		csp[1] != "frame-ancestors http://htmlclay.localhost:1212" {
		t.Fatalf("a framed load's frame headers = %q", csp)
	}
	if res.Header.Get("X-Frame-Options") != "" {
		t.Fatal("a framed load kept X-Frame-Options, which would refuse the dashboard")
	}
	mu.Lock()
	if len(forwarded) != 1 || forwarded[0] != "/v1/route/page.html?workspace-frame=3" {
		t.Fatalf("the service saw %v", forwarded)
	}
	mu.Unlock()

	res, body = get("/page.html")
	if res.StatusCode != http.StatusOK || !strings.Contains(body, "Saved") || res.Header.Get("Content-Security-Policy") != "frame-ancestors 'self' http://htmlclay.localhost:1212 http://*.localhost:1212" {
		t.Fatalf("a load with no id = %d, CSP %q, body %q", res.StatusCode, res.Header.Get("Content-Security-Policy"), body)
	}
	if res, _ := get("/style.css?workspace-frame=3"); res.StatusCode == http.StatusOK && res.Header.Get("Content-Security-Policy") != "" {
		t.Fatal("a file that is not a document was sent to the frame route")
	}
	mu.Lock()
	if len(forwarded) != 1 {
		t.Fatalf("a load with no id, or not of a document, reached the service: %v", forwarded)
	}
	mu.Unlock()

	// In a served folder the framed page carries the save token of the document
	// it shows, so its own save lands; the answer is never kept by the browser,
	// and the service is never asked for a 304 that would bring back an old token.
	const folderHost = "projects.htmlclay.localhost:1212"
	dir := t.TempDir()
	doc := filepath.Join(dir, "page.html")
	if err := os.WriteFile(doc, []byte("<!doctype html><html><body><p>v1</p></body></html>"), 0o644); err != nil {
		t.Fatal(err)
	}
	var conditional []string
	folderStub := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !strings.HasPrefix(r.URL.Path, "/v1/route/") {
			// The save's consults: admit what the page sent, confirm the rest.
			var consult struct {
				Incoming any `json:"incoming"`
			}
			_ = json.NewDecoder(r.Body).Decode(&consult)
			answer := map[string]any{"ok": true}
			if r.URL.Path == "/v1/admit" {
				answer = map[string]any{"decision": "proceed", "logical": consult.Incoming, "file": consult.Incoming}
			}
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(answer)
			return
		}
		mu.Lock()
		conditional = append(conditional, r.Header.Get("If-None-Match")+r.Header.Get("If-Modified-Since"))
		mu.Unlock()
		w.Header().Set("Content-Type", "text/html")
		w.Header().Set("ETag", `W/"framed-1"`)
		w.Header().Set("Last-Modified", "Wed, 02 Dec 2026 10:00:00 GMT")
		w.Write([]byte("<!doctype html><html><body><p>bridged</p></body></html>"))
	}))
	t.Cleanup(folderStub.Close)
	folders := NewHost(Options{
		Assets:          assets.ProductFS(),
		CompileTailwind: func(string) (string, error) { return "", nil },
		Service:         true,
		Dashboard:       "http://htmlclay.localhost:1212",
		Stranger:        func(path string, _ bool) bool { return filepath.Base(path) == "downloaded.html" },
		DocumentPolicy: func(path, _ string) string {
			if filepath.Base(path) == "app.html" {
				return "connect-src 'none'"
			}
			return ""
		},
		AppScripts: func(_ context.Context, _ string, served []byte, _ string) []byte {
			return bytes.Replace(served, []byte("bridged"), []byte("bridged, pinned"), 1)
		},
	})
	t.Cleanup(folders.Close)
	root, err := folders.AddRoot(RootSpec{ID: "framed-folder", Path: dir, PublicHost: folderHost})
	if err != nil {
		t.Fatal(err)
	}
	if err := folders.SetServicePeer(folderStub.URL, strings.Repeat("ab", 32), "0123456789abcdef"); err != nil {
		t.Fatal(err)
	}
	load := httptest.NewRequest(http.MethodGet, "http://"+folderHost+"/page.html?workspace-frame=3", nil)
	load.Header.Set("Sec-Fetch-Dest", "iframe")
	load.Header.Set("Sec-Fetch-Site", "same-site")
	load.Header.Set("Sec-Fetch-Mode", "navigate")
	load.Header.Set("If-None-Match", `W/"framed-1"`)
	load.Header.Set("If-Modified-Since", "Wed, 02 Dec 2026 10:00:00 GMT")
	framed := httptest.NewRecorder()
	root.ServeHTTP(framed, load)
	token := testSaveTokenPattern.FindStringSubmatch(framed.Body.String())
	if framed.Code != http.StatusOK || token == nil {
		t.Fatalf("a served folder's framed load = %d %q, want 200 with a save token", framed.Code, framed.Body.String())
	}
	if framed.Header().Get("ETag") != "" || framed.Header().Get("Last-Modified") != "" || framed.Header().Get("Cache-Control") != "no-store" {
		t.Fatalf("a framed answer with a save token can be cached: ETag %q, Last-Modified %q, Cache-Control %q",
			framed.Header().Get("ETag"), framed.Header().Get("Last-Modified"), framed.Header().Get("Cache-Control"))
	}
	mu.Lock()
	if len(conditional) != 1 || conditional[0] != "" {
		t.Fatalf("the service was asked for a conditional answer: %q", conditional)
	}
	mu.Unlock()
	save := httptest.NewRequest(http.MethodPost, "http://"+folderHost+"/_/save/"+token[1],
		strings.NewReader("<!doctype html><html><body><p>v2 from the frame</p></body></html>"))
	save.Header.Set("Origin", "http://"+folderHost)
	save.Header.Set("Sec-Fetch-Site", "same-origin")
	save.Header.Set("Document-URL", "http://"+folderHost+"/page.html?workspace-frame=3")
	save.Header.Set("Content-Type", "text/html")
	saved := httptest.NewRecorder()
	root.ServeHTTP(saved, save)
	if saved.Code != http.StatusOK {
		t.Fatalf("the framed page's own save = %d %s, want 200", saved.Code, saved.Body.String())
	}
	if got, err := os.ReadFile(doc); err != nil || !strings.Contains(string(got), "v2 from the frame") {
		t.Fatalf("the framed page's save left %q (%v)", got, err)
	}
	// Safari calls the dashboard's load cross-site; it needs the token as much.
	// A same-origin frame is a sibling page reading this one, so it never gets one.
	for site, want := range map[string]bool{"cross-site": true, "same-origin": false} {
		r := httptest.NewRequest(http.MethodGet, "http://"+folderHost+"/page.html?workspace-frame=4", nil)
		r.Header.Set("Sec-Fetch-Dest", "iframe")
		r.Header.Set("Sec-Fetch-Site", site)
		r.Header.Set("Sec-Fetch-Mode", "navigate")
		w := httptest.NewRecorder()
		root.ServeHTTP(w, r)
		if got := testSaveTokenPattern.MatchString(w.Body.String()); got != want {
			t.Fatalf("a %s framed load = %d, token %v, want token %v", site, w.Code, got, want)
		}
	}
	if !strings.Contains(framed.Body.String(), "bridged, pinned") {
		t.Fatalf("the framed page's outside scripts were not pinned: %q", framed.Body.String())
	}

	// The service reads the file and knows nothing of downloads or installed
	// apps, so Go adds the sandbox and the network limit its own route sends,
	// to any load the query sends to the service, framed or not.
	for _, name := range []string{"downloaded.html", "app.html"} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte("<!doctype html><p>file</p>"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	send := func(name, dest string) *httptest.ResponseRecorder {
		t.Helper()
		r := httptest.NewRequest(http.MethodGet, "http://"+folderHost+"/"+name+"?workspace-frame=1", nil)
		if dest != "" {
			r.Header.Set("Sec-Fetch-Dest", dest)
			r.Header.Set("Sec-Fetch-Site", "same-site")
		}
		w := httptest.NewRecorder()
		root.ServeHTTP(w, r)
		return w
	}
	for _, dest := range []string{"", "iframe"} {
		w := send("downloaded.html", dest)
		if !slices.Contains(w.Header().Values("Content-Security-Policy"), "sandbox") || testSaveTokenPattern.MatchString(w.Body.String()) {
			t.Fatalf("a downloaded page sent to the service (dest %q) = CSP %q, body %q, want the sandbox and no token", dest, w.Header().Values("Content-Security-Policy"), w.Body.String())
		}
	}
	w := send("app.html", "iframe")
	if !slices.Contains(w.Header().Values("Content-Security-Policy"), "connect-src 'none'") || !testSaveTokenPattern.MatchString(w.Body.String()) {
		t.Fatalf("an installed app in the frame = CSP %q, body %q, want its network limit and its save token", w.Header().Values("Content-Security-Policy"), w.Body.String())
	}
}
