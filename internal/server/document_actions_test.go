package server

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/panphora/htmlclay/internal/htmlutil"
	"github.com/panphora/htmlclay/internal/session"
)

// postActionRoutes names the three actions and the route each advertises, so a
// test cannot drift from the URL the meta answer hands a page.
var postActionRoutes = []string{"/_/reveal/", "/_/versions-folder/", "/_/export/"}

// allDocumentActionHooks wires every file action, recording the path each one was
// called with, and fails the test if the host calls one it was not asked for.
func allDocumentActionHooks(t *testing.T, calls map[string][]string) Hooks {
	t.Helper()
	record := func(name string, err error) func(string) error {
		return func(path string) error {
			calls[name] = append(calls[name], path)
			return err
		}
	}
	return Hooks{
		Reveal:         record("reveal", nil),
		OpenFolder:     record("versions", nil),
		ExportDocument: record("export", nil),
	}
}

func postActionThroughMux(t *testing.T, srv *Server, target string, sameOrigin bool) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest("POST", target, nil)
	req.Host = fmt.Sprintf("127.0.0.1:%d", srv.port)
	if sameOrigin {
		sameOriginHeaders(req)
	} else {
		req.Header.Set("Sec-Fetch-Site", "cross-site")
	}
	w := httptest.NewRecorder()
	srv.httpServer.Handler.ServeHTTP(w, req)
	return w
}

// documentActionsFromMeta reads document.actions out of the token metadata
// answer, the way the page menu does. A nil map means the block is absent, which
// is what a host with no file actions says.
func documentActionsFromMeta(t *testing.T, body []byte) map[string]string {
	t.Helper()
	var out struct {
		Document *struct {
			Actions map[string]struct {
				Post string `json:"post"`
			} `json:"actions"`
		} `json:"document"`
	}
	if err := json.Unmarshal(body, &out); err != nil {
		t.Fatalf("decode meta %q: %v", body, err)
	}
	if out.Document == nil {
		t.Fatalf("meta carries no document block: %q", body)
	}
	actions := make(map[string]string, len(out.Document.Actions))
	for name, action := range out.Document.Actions {
		actions[name] = action.Post
	}
	return actions
}

// The page menu learns where to send each action from the document block, so the
// addresses are checked there rather than assumed, and each one carries THIS
// document's token rather than a bare path.
func TestDocumentActionsNamedInMeta(t *testing.T) {
	srv, f, _ := setupHandlerTest(t)
	srv.SetHooks(allDocumentActionHooks(t, map[string][]string{}))

	meta := getThroughMux(t, srv, "/_/meta/"+f.Token)
	if meta.Code != 200 {
		t.Fatalf("meta: got %d, want 200 (%q)", meta.Code, meta.Body.String())
	}
	actions := documentActionsFromMeta(t, meta.Body.Bytes())

	want := map[string]string{
		"reveal":   "/_/reveal/" + f.Token,
		"versions": "/_/versions-folder/" + f.Token,
		"export":   "/_/export/" + f.Token,
	}
	for name, url := range want {
		if actions[name] != url {
			t.Errorf("actions.%s: got %q, want %q (%q)", name, actions[name], url, meta.Body.String())
		}
	}
	if len(actions) != len(want) {
		t.Errorf("actions names %v, want exactly %v", actions, want)
	}
}

// A host with no file-manager or export hook offers no actions at all: naming
// routes that would only refuse would put three dead entries in a person's menu.
func TestDocumentActionsAbsentWithoutHooks(t *testing.T) {
	srv, f, _ := setupHandlerTest(t)

	meta := getThroughMux(t, srv, "/_/meta/"+f.Token)
	if meta.Code != 200 {
		t.Fatalf("meta: got %d, want 200 (%q)", meta.Code, meta.Body.String())
	}
	if raw := meta.Body.String(); strings.Contains(raw, "\"actions\"") {
		t.Errorf("a host with no file action hooks advertises some: %q", raw)
	}
}

// Each action reaches its hook with a path the server chose, never one the page
// sent, and answers ok. The versions action opens the folder this document's
// versions are really written to.
func TestDocumentActionPOSTsReachTheirHook(t *testing.T) {
	for _, route := range postActionRoutes {
		t.Run(strings.Trim(route, "/_"), func(t *testing.T) {
			srv, f, content := setupHandlerTest(t)
			calls := map[string][]string{}
			srv.SetHooks(allDocumentActionHooks(t, calls))

			// A save is what makes a history folder, so the versions action has a
			// real one to open rather than an empty folder created on demand.
			edited := strings.Replace(content, "Hello", "Goodbye", 1)
			if w := saveThroughMux(t, srv, f, edited, ""); w.Code != 200 {
				t.Fatalf("save: got %d, want 200 (%q)", w.Code, w.Body.String())
			}

			w := postActionThroughMux(t, srv, route+f.Token, true)
			if w.Code != 200 {
				t.Fatalf("%s: got %d, want 200 (%q)", route, w.Code, w.Body.String())
			}
			if body := strings.TrimSpace(w.Body.String()); body != `{"ok":true}` {
				t.Errorf("%s reply: got %q, want {\"ok\":true}", route, body)
			}

			var name string
			switch route {
			case "/_/reveal/":
				name = "reveal"
			case "/_/versions-folder/":
				name = "versions"
			case "/_/export/":
				name = "export"
			}
			got := calls[name]
			if len(got) != 1 {
				t.Fatalf("%s called its hook %d times, want 1 (%v)", route, len(got), calls)
			}
			if name == "versions" {
				d, err := os.Stat(got[0])
				if err != nil || !d.IsDir() {
					t.Fatalf("versions action opened %q, want a directory: %v", got[0], err)
				}
				if !strings.HasPrefix(got[0], srv.versions.BaseDir()+string(os.PathSeparator)) {
					t.Errorf("versions folder %q is not under %q", got[0], srv.versions.BaseDir())
				}
				if filepath.Dir(got[0]) != srv.versions.BaseDir() {
					t.Errorf("versions folder %q is not directly under %q", got[0], srv.versions.BaseDir())
				}
				return
			}
			if got[0] != f.AbsPath {
				t.Errorf("%s: hook got %q, want the document's path %q", route, got[0], f.AbsPath)
			}
		})
	}
}

// The page shows whatever sentence comes back, so a failed action must be a
// refusal the page can read rather than an empty 500.
func TestDocumentActionHookErrorIsRefused(t *testing.T) {
	want := map[string]string{
		"/_/reveal/":          "Couldn't show the file.",
		"/_/versions-folder/": "Couldn't open the versions folder.",
		"/_/export/":          "Couldn't export the document.",
	}
	for _, route := range postActionRoutes {
		t.Run(strings.Trim(route, "/_"), func(t *testing.T) {
			srv, f, _ := setupHandlerTest(t)
			broken := func(string) error { return fmt.Errorf("the OS refused") }
			srv.SetHooks(Hooks{Reveal: broken, OpenFolder: broken, ExportDocument: broken})

			w := postActionThroughMux(t, srv, route+f.Token, true)
			if w.Code != 500 {
				t.Fatalf("%s: got %d, want 500 (%q)", route, w.Code, w.Body.String())
			}
			var reply struct {
				OK      bool   `json:"ok"`
				Message string `json:"message"`
			}
			if err := json.Unmarshal(w.Body.Bytes(), &reply); err != nil {
				t.Fatalf("%s reply is not JSON: %v (%q)", route, err, w.Body.String())
			}
			if reply.OK {
				t.Errorf("%s: reply says ok on a failed action: %q", route, w.Body.String())
			}
			if reply.Message != want[route] {
				t.Errorf("%s message: got %q, want %q", route, reply.Message, want[route])
			}
		})
	}
}

// These routes make the host touch the person's computer, so the browser's own
// attestation is the gate: a page from anywhere else never reaches a hook.
func TestDocumentActionRefusesCrossSite(t *testing.T) {
	srv, f, _ := setupHandlerTest(t)
	calls := map[string][]string{}
	srv.SetHooks(allDocumentActionHooks(t, calls))

	for _, route := range postActionRoutes {
		w := postActionThroughMux(t, srv, route+f.Token, false)
		if w.Code != http.StatusForbidden {
			t.Errorf("%s cross-site: got %d, want 403 (%q)", route, w.Code, w.Body.String())
		}
	}
	if len(calls) != 0 {
		t.Errorf("a cross-site POST reached the hooks: %v", calls)
	}
}

func TestDocumentActionRefusesUnknownToken(t *testing.T) {
	srv, _, _ := setupHandlerTest(t)
	calls := map[string][]string{}
	srv.SetHooks(allDocumentActionHooks(t, calls))

	for _, route := range postActionRoutes {
		w := postActionThroughMux(t, srv, route+"not-a-token", true)
		if w.Code != http.StatusUnauthorized {
			t.Errorf("%s with an unknown token: got %d, want 401 (%q)", route, w.Code, w.Body.String())
		}
	}
	if len(calls) != 0 {
		t.Errorf("an unknown token reached the hooks: %v", calls)
	}
}

func postNewDocument(t *testing.T, srv *Server, token, contentType, body string, sameOrigin bool) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest("POST", "/_/new-document/"+token, strings.NewReader(body))
	req.Host = fmt.Sprintf("127.0.0.1:%d", srv.port)
	req.Header.Set("Content-Type", contentType)
	if sameOrigin {
		sameOriginHeaders(req)
	} else {
		// Another Hyperclay Desktop site, such as a stranger's own origin, is another port
		// on the same host: same-site to a browser, never same-origin.
		req.Header.Set("Sec-Fetch-Site", "same-site")
		req.Header.Set("Origin", "http://127.0.0.1:1")
	}
	w := httptest.NewRecorder()
	srv.httpServer.Handler.ServeHTTP(w, req)
	return w
}

// New blank document: the page names the action's address from meta, sends the
// blank copy it built as text, and gets back where the new file serves. The
// host is handed THIS document's path, never one the page chose, and one site
// makes at most one new document per gap, so a script cannot fill a folder.
func TestNewDocumentHandsTheCopyToTheHostAndAnswersWhereItServes(t *testing.T) {
	srv, f, _ := setupHandlerTest(t)
	var sources []string
	var bodies []string
	var vias []session.Provenance
	refuse := ""
	srv.SetHooks(Hooks{NewDocument: func(source string, via session.Provenance, html []byte) (string, error) {
		if refuse != "" {
			return "", ActionRefusal{Message: refuse}
		}
		sources = append(sources, source)
		vias = append(vias, via)
		bodies = append(bodies, string(html))
		return "http://127.0.0.1:1/list-new.html", nil
	}})

	meta := getThroughMux(t, srv, "/_/meta/"+f.Token)
	if got := documentActionsFromMeta(t, meta.Body.Bytes())["newDocument"]; got != "/_/new-document/"+f.Token {
		t.Fatalf("actions.newDocument = %q (%q)", got, meta.Body.String())
	}

	if w := postNewDocument(t, srv, f.Token, "text/html;charset=utf-8", "<!doctype html><p></p>", false); w.Code == 200 || len(sources) != 0 {
		t.Fatalf("another site's page made a new document: %d %q", w.Code, w.Body.String())
	}
	if w := postNewDocument(t, srv, f.Token, "application/json", `{"content":"<p></p>"}`, true); w.Code != http.StatusUnsupportedMediaType || len(sources) != 0 {
		t.Fatalf("a JSON body: got %d %q, want 415 and no file", w.Code, w.Body.String())
	}
	if w := postNewDocument(t, srv, f.Token, "text/html", "  \n", true); w.Code != http.StatusBadRequest || len(sources) != 0 {
		t.Fatalf("an empty body: got %d %q, want 400 and no file", w.Code, w.Body.String())
	}
	if w := postNewDocument(t, srv, f.Token, "text/html", "<p>only a fragment</p>", true); w.Code != http.StatusBadRequest || len(sources) != 0 {
		t.Fatalf("a fragment: got %d %q, want 400 and no file", w.Code, w.Body.String())
	}

	// The page's copy is its served DOM, so it carries this tab's save token
	// and the source's document id; neither may reach the new file.
	served := `<!doctype html><html savetoken="` + f.Token + `" documentid="source-id"><p></p></html>`
	w := postNewDocument(t, srv, f.Token, "text/html;charset=utf-8", served, true)
	if w.Code != 200 {
		t.Fatalf("new document: got %d %q", w.Code, w.Body.String())
	}
	var reply struct {
		OK   bool   `json:"ok"`
		Href string `json:"href"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &reply); err != nil || !reply.OK || reply.Href != "http://127.0.0.1:1/list-new.html" {
		t.Fatalf("reply %q (%v)", w.Body.String(), err)
	}
	if len(sources) != 1 || sources[0] != f.AbsPath || !strings.Contains(bodies[0], "<p></p>") {
		t.Fatalf("hook got %q with %q, want %q and the page's copy", sources, bodies, f.AbsPath)
	}
	if strings.Contains(bodies[0], f.Token) || strings.Contains(bodies[0], "source-id") {
		t.Fatalf("the copy kept the save token or the source's id: %q", bodies[0])
	}
	if vias[0] != srv.sessions.Via(f.AbsPath) {
		t.Fatalf("hook got provenance %v, want the source's %v", vias[0], srv.sessions.Via(f.AbsPath))
	}
	if got := redactPath("/_/new-document/" + f.Token); strings.Contains(got, f.Token) {
		t.Fatalf("the log shows the save token: %q", got)
	}

	again := postNewDocument(t, srv, f.Token, "text/html", "<!doctype html><html><p></p></html>", true)
	if again.Code != http.StatusTooManyRequests || len(sources) != 1 {
		t.Fatalf("a second new document at once: got %d %q, %d files", again.Code, again.Body.String(), len(sources))
	}
	srv.newDocumentMu.Lock()
	srv.newDocumentAt = srv.newDocumentAt.Add(-newDocumentGap)
	srv.newDocumentMu.Unlock()
	if w := postNewDocument(t, srv, f.Token, "text/html", "<!doctype html><html><p></p></html>", true); w.Code != 200 || len(sources) != 2 {
		t.Fatalf("after the gap: got %d %q", w.Code, w.Body.String())
	}

	srv.newDocumentMu.Lock()
	srv.newDocumentAt = srv.newDocumentAt.Add(-newDocumentGap)
	srv.newDocumentMu.Unlock()
	refuse = "Allow this document first."
	if w := postNewDocument(t, srv, f.Token, "text/html", "<!doctype html><html><p></p></html>", true); w.Code != http.StatusForbidden || !strings.Contains(w.Body.String(), refuse) {
		t.Fatalf("a refused copy: got %d %q, want 403 with the host's sentence", w.Code, w.Body.String())
	}
}

// The menu offers Install, or Open in app once installed, from the host's hook,
// and nothing inside the app's own window. Bugs that fail it: ignoring the hook's
// answer, offering both, or not passing inApp from the user agent.
func TestHTMLFileAppActionInMeta(t *testing.T) {
	srv, f, _ := setupHandlerTest(t)
	offer := AppOfferInstall
	var sawInApp []bool
	srv.SetHooks(Hooks{
		HTMLFileApp: func(absPath string, inApp bool) AppOffer {
			if absPath != f.AbsPath {
				t.Errorf("HTMLFileApp asked about %s, want %s", absPath, f.AbsPath)
			}
			sawInApp = append(sawInApp, inApp)
			if inApp {
				return AppOfferNone
			}
			return offer
		},
		InstallApp: func(string) error { return nil },
		OpenApp:    func(string) error { return nil },
	})
	actions := documentActionsFromMeta(t, getThroughMux(t, srv, "/_/meta/"+f.Token).Body.Bytes())
	if actions["installApp"] != "/_/install-app/"+f.Token || actions["openApp"] != "" {
		t.Fatalf("not installed: actions %v", actions)
	}
	offer = AppOfferOpen
	actions = documentActionsFromMeta(t, getThroughMux(t, srv, "/_/meta/"+f.Token).Body.Bytes())
	if actions["openApp"] != "/_/open-app/"+f.Token || actions["installApp"] != "" {
		t.Fatalf("installed: actions %v", actions)
	}
	req := httptest.NewRequest("GET", "/_/meta/"+f.Token, nil)
	req.Host = fmt.Sprintf("127.0.0.1:%d", srv.port)
	req.Header.Set("User-Agent", "Mozilla/5.0 AppleWebKit/605.1.15 "+AppWindowUserAgent+"1")
	w := httptest.NewRecorder()
	srv.httpServer.Handler.ServeHTTP(w, req)
	var body struct {
		Document struct {
			Actions json.RawMessage `json:"actions"`
		} `json:"document"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &body); err != nil {
		t.Fatal(err)
	}
	if len(body.Document.Actions) != 0 && string(body.Document.Actions) != "null" {
		t.Fatalf("app window was offered %s", body.Document.Actions)
	}
	if len(sawInApp) != 3 || sawInApp[0] || sawInApp[1] || !sawInApp[2] {
		t.Fatalf("inApp seen as %v, want false, false, true", sawInApp)
	}
}

// Install and Open in app run the host's hook for THIS document, refuse a
// cross-site page, and show a refusal as written. Bugs that fail it: a route
// without sameOrigin, or the wrong path passed to the hook.
func TestInstallAndOpenAppPosts(t *testing.T) {
	srv, f, _ := setupHandlerTest(t)
	var installed, opened []string
	srv.SetHooks(Hooks{
		HTMLFileApp: func(string, bool) AppOffer { return AppOfferInstall },
		InstallApp: func(p string) error {
			installed = append(installed, p)
			if len(installed) == 2 {
				return ActionRefusal{Message: "You chose not to install it."}
			}
			return nil
		},
		OpenApp: func(p string) error { opened = append(opened, p); return nil },
	})
	if w := postActionThroughMux(t, srv, "/_/install-app/"+f.Token, false); w.Code != 403 || len(installed) != 0 {
		t.Fatalf("cross-site install: %d, hook ran %d times", w.Code, len(installed))
	}
	if w := postActionThroughMux(t, srv, "/_/install-app/"+f.Token, true); w.Code != 200 || !strings.Contains(w.Body.String(), `"ok":true`) {
		t.Fatalf("install: %d %s", w.Code, w.Body.String())
	}
	w := postActionThroughMux(t, srv, "/_/install-app/"+f.Token, true)
	if w.Code != 403 || !strings.Contains(w.Body.String(), "You chose not to install it.") {
		t.Fatalf("refused install: %d %s", w.Code, w.Body.String())
	}
	if w := postActionThroughMux(t, srv, "/_/open-app/"+f.Token, true); w.Code != 200 {
		t.Fatalf("open: %d %s", w.Code, w.Body.String())
	}
	if len(installed) != 2 || installed[0] != f.AbsPath || len(opened) != 1 || opened[0] != f.AbsPath {
		t.Fatalf("installed %v opened %v, want %s", installed, opened, f.AbsPath)
	}
}

// Only a top-level load in an app window names the code it is about to run, and
// it names the STORED bytes, whose hash the app's grants are keyed on. Bugs that
// fail it: passing the injected bytes, or minting for an iframe or a plain tab.
func TestAppWindowDocumentCarriesTheServedNonce(t *testing.T) {
	srv, f, content := setupHandlerTest(t)
	type ask struct {
		path   string
		stored []byte
	}
	var asked []ask
	srv.SetHooks(Hooks{
		AppServed: func(absPath string, stored, served []byte, documentURL string) (string, string) {
			asked = append(asked, ask{absPath, stored})
			return "n1", ""
		},
	})
	get := func(dest, ua string) *httptest.ResponseRecorder {
		req := httptest.NewRequest("GET", "/"+f.RelPath, nil)
		req.Host = fmt.Sprintf("127.0.0.1:%d", srv.port)
		req.Header.Set("User-Agent", ua)
		if dest != "" {
			req.Header.Set("Sec-Fetch-Dest", dest)
		}
		w := httptest.NewRecorder()
		srv.httpServer.Handler.ServeHTTP(w, req)
		return w
	}
	appWindow := "Mozilla/5.0 AppleWebKit/605.1.15 " + AppWindowUserAgent + "2"
	if w := get("document", appWindow); w.Code != 200 || w.Header().Get(AppServedHeader) != "n1" {
		t.Fatalf("app window document: %d, header %q", w.Code, w.Header().Get(AppServedHeader))
	}
	if len(asked) != 1 || asked[0].path != f.AbsPath || string(asked[0].stored) != content {
		t.Fatalf("AppServed got %+v, want the stored bytes of %s", asked, f.AbsPath)
	}
	if w := get("iframe", appWindow); w.Header().Get(AppServedHeader) != "" {
		t.Fatalf("an iframe got the nonce %q", w.Header().Get(AppServedHeader))
	}
	if w := get("document", "Mozilla/5.0 AppleWebKit/605.1.15 Safari/605.1.15"); w.Header().Get(AppServedHeader) != "" {
		t.Fatalf("a browser tab got the nonce %q", w.Header().Get(AppServedHeader))
	}
	if len(asked) != 1 {
		t.Fatalf("AppServed ran %d times, want once", len(asked))
	}
}

// TestTheAppWindowPolicyLandsAndComesFromTheServedBytes: the hook is handed the
// bytes the window gets, offline copies' boot tag included, and a policy it
// returns rides on the app window's response only. Bug that fails it: passing
// the stored bytes as served, so the hook never sees the boot tag.
func TestTheAppWindowPolicyLandsAndComesFromTheServedBytes(t *testing.T) {
	srv, f, _ := setupHandlerTest(t)
	var served []byte
	srv.SetHooks(Hooks{
		OfflineBoot: func(html []byte) []byte {
			return append(append([]byte{}, htmlutil.OfflineBootTag...), html...)
		},
		AppServed: func(absPath string, stored, got []byte, documentURL string) (string, string) {
			served = got
			return "n1", "script-src 'none'"
		},
	})
	get := func(ua string) *httptest.ResponseRecorder {
		req := httptest.NewRequest("GET", "/"+f.RelPath, nil)
		req.Host = fmt.Sprintf("127.0.0.1:%d", srv.port)
		req.Header.Set("User-Agent", ua)
		req.Header.Set("Sec-Fetch-Dest", "document")
		w := httptest.NewRecorder()
		srv.httpServer.Handler.ServeHTTP(w, req)
		return w
	}
	appWindow := "Mozilla/5.0 AppleWebKit/605.1.15 " + AppWindowUserAgent + "2"
	w := get(appWindow)
	if got := w.Header().Get("Content-Security-Policy"); got != "script-src 'none'" {
		t.Fatalf("policy header = %q", got)
	}
	if !bytes.Contains(served, htmlutil.OfflineBootTag) {
		t.Fatalf("the hook got bytes without the offline boot tag")
	}
	if tab := get("Mozilla/5.0 AppleWebKit/605.1.15 Safari/605.1.15"); tab.Header().Get("Content-Security-Policy") != "" || tab.Header().Get(AppServedHeader) != "" {
		t.Fatalf("a browser tab got the app window's headers: %v", tab.Header())
	}
}

// openPathHook wires only the safe-action hook, recording every call.
func openPathHook(t *testing.T, calls *[]string, refusal string) Hooks {
	t.Helper()
	return Hooks{OpenPath: func(pageFile, kind, path string) string {
		*calls = append(*calls, pageFile+"|"+kind+"|"+path)
		return refusal
	}}
}

func postOpenPathThroughMux(t *testing.T, srv *Server, token, body string, sameOrigin bool) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest("POST", "/_/open/"+token, strings.NewReader(body))
	req.Host = fmt.Sprintf("127.0.0.1:%d", srv.port)
	if sameOrigin {
		sameOriginHeaders(req)
	} else {
		req.Header.Set("Sec-Fetch-Site", "cross-site")
	}
	w := httptest.NewRecorder()
	srv.httpServer.Handler.ServeHTTP(w, req)
	return w
}

// The page learns the action's address from meta and gets the token's own
// document as the page file, never a path it sent.
func TestOpenPathIsOfferedAndReachesTheHookWithThePagesOwnFile(t *testing.T) {
	srv, f, _ := setupHandlerTest(t)
	var calls []string
	srv.SetHooks(openPathHook(t, &calls, ""))

	meta := getThroughMux(t, srv, "/_/meta/"+f.Token)
	if meta.Code != 200 {
		t.Fatalf("meta: got %d, want 200 (%q)", meta.Code, meta.Body.String())
	}
	if got, want := documentActionsFromMeta(t, meta.Body.Bytes())["open"], "/_/open/"+f.Token; got != want {
		t.Fatalf("actions.open.post = %q, want %q (%q)", got, want, meta.Body.String())
	}

	w := postOpenPathThroughMux(t, srv, f.Token, `{"action":"document","path":"~/a.pdf"}`, true)
	if w.Code != 200 {
		t.Fatalf("open: got %d, want 200 (%q)", w.Code, w.Body.String())
	}
	if got := strings.TrimSpace(w.Body.String()); got != `{"ok":true}` {
		t.Errorf("reply = %q, want {\"ok\":true}", got)
	}
	want := []string{f.AbsPath + "|document|~/a.pdf"}
	if len(calls) != 1 || calls[0] != want[0] {
		t.Errorf("hook calls = %v, want %v", calls, want)
	}
}

// A refusal is the hook's own sentence, shown to the person as written.
func TestOpenPathRefusalIsTheHooksSentence(t *testing.T) {
	srv, f, _ := setupHandlerTest(t)
	var calls []string
	srv.SetHooks(openPathHook(t, &calls, "Paths in hidden folders cannot be opened."))

	w := postOpenPathThroughMux(t, srv, f.Token, `{"action":"document","path":"~/.ssh/a.pdf"}`, true)
	if w.Code != http.StatusForbidden {
		t.Fatalf("open refusal: got %d, want 403 (%q)", w.Code, w.Body.String())
	}
	var reply struct {
		OK      bool   `json:"ok"`
		Message string `json:"message"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &reply); err != nil {
		t.Fatalf("reply is not JSON: %v (%q)", err, w.Body.String())
	}
	if reply.OK || reply.Message != "Paths in hidden folders cannot be opened." {
		t.Errorf("reply = %+v, want the hook's sentence", reply)
	}
}

func TestOpenPathRefusesCrossSiteWrongTokenAndBadBody(t *testing.T) {
	srv, f, _ := setupHandlerTest(t)
	var calls []string
	srv.SetHooks(openPathHook(t, &calls, ""))

	if w := postOpenPathThroughMux(t, srv, f.Token, `{"action":"reveal","path":"~/a.pdf"}`, false); w.Code != http.StatusForbidden {
		t.Errorf("cross-site: got %d, want 403 (%q)", w.Code, w.Body.String())
	}
	if w := postOpenPathThroughMux(t, srv, "not-a-token", `{"action":"reveal","path":"~/a.pdf"}`, true); w.Code != http.StatusUnauthorized {
		t.Errorf("unknown token: got %d, want 401 (%q)", w.Code, w.Body.String())
	}
	if w := postOpenPathThroughMux(t, srv, f.Token, "not json", true); w.Code != http.StatusBadRequest {
		t.Errorf("bad body: got %d, want 400 (%q)", w.Code, w.Body.String())
	}
	if len(calls) != 0 {
		t.Errorf("a refused request reached the hook: %v", calls)
	}
}

func TestOpenPathHiddenWithoutHook(t *testing.T) {
	srv, f, _ := setupHandlerTest(t)

	meta := getThroughMux(t, srv, "/_/meta/"+f.Token)
	if meta.Code != 200 {
		t.Fatalf("meta: got %d, want 200 (%q)", meta.Code, meta.Body.String())
	}
	if raw := meta.Body.String(); strings.Contains(raw, "\"open\"") {
		t.Errorf("a host with no safe-action hook advertises one: %q", raw)
	}
}
