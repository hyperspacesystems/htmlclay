package served

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/panphora/htmlclay/internal/htmlfileapps"
	"github.com/panphora/htmlclay/internal/pagecall"
	"github.com/panphora/htmlclay/internal/served/assets"
)

const uploadGoldenBoundary = "----htmlclay-upload-golden"

func TestUploadGolden(t *testing.T) {
	localSource := os.Getenv("MANAGED_TRIAL_LOCAL_SOURCE")
	if localSource == "" {
		t.Skip("MANAGED_TRIAL_LOCAL_SOURCE is unset: the golden answers were recorded from a real Hyperclay Local checkout, and the handler reads that checkout's bundled runtime release")
	}
	caseDir := filepath.Join("testdata", "upload-golden")
	runGoldenCasesWith(t, caseDir, localSource, goldenOptions{ownStatCases: uploadStampedCases(t, caseDir)})
}

// uploadStampedCases names the two answers that serve the file an upload wrote:
// the name comes from the recording, and the folder from the document it was
// uploaded to, so a re-recorded golden needs no edit here.
func uploadStampedCases(t *testing.T, caseDir string) map[string]string {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join(caseDir, "golden.json"))
	if err != nil {
		t.Fatal(err)
	}
	var golden serveGolden
	if err := json.Unmarshal(raw, &golden); err != nil {
		t.Fatal(err)
	}
	var upload struct {
		Uploads []struct {
			Name string `json:"name"`
		} `json:"uploads"`
	}
	found := false
	for _, answer := range golden.Cases {
		if answer.Name != "upload-png-apps" {
			continue
		}
		if err := json.Unmarshal(serveDecodeBody(t, answer.Body), &upload); err != nil {
			t.Fatal(err)
		}
		found = len(upload.Uploads) == 1
	}
	if !found {
		t.Fatal("the golden records no upload from apps/x.html")
	}
	stored := "uploads/" + assetsFolderName("apps/x.html") + "/" + upload.Uploads[0].Name
	return map[string]string{"upload-png-get": stored, "upload-png-head": stored}
}

// TestUploadReaderLimit is Local's limit: a file at the cap is stored, one byte
// over it is refused with Local's 413 and Local's message, and never truncated.
func TestUploadReaderLimit(t *testing.T) {
	contentType := "multipart/form-data; boundary=" + uploadGoldenBoundary

	exact := uploadReaderBody(uploadGoldenBoundary, "big.png", uploadMaxBytes)
	part, err := readUploadPart(bytes.NewReader(exact), contentType, uploadMaxBytes)
	if err != nil {
		t.Fatalf("a file at the limit: %v", err)
	}
	if part == nil || len(part.content) != uploadMaxBytes {
		t.Fatalf("a file at the limit was not read whole: %v", part)
	}

	over := uploadReaderBody(uploadGoldenBoundary, "big.png", uploadMaxBytes+1)
	part, err = readUploadPart(bytes.NewReader(over), contentType, uploadMaxBytes)
	if part != nil {
		t.Errorf("a file over the limit was read: %d bytes", len(part.content))
	}
	var pathErr *PathError
	if !errors.As(err, &pathErr) {
		t.Fatalf("a file over the limit answered %v, want a status error", err)
	}
	if pathErr.Status != http.StatusRequestEntityTooLarge {
		t.Errorf("status = %d, want %d", pathErr.Status, http.StatusRequestEntityTooLarge)
	}
	if pathErr.Message != "Files are limited to 26214400 bytes." {
		t.Errorf("message = %q, want Local's limit message", pathErr.Message)
	}
}

// TestUploadReaderAnswers pins the rest of the reader's answers: the three a body
// Local refuses answers with, and the one it answers with no part at all.
func TestUploadReaderAnswers(t *testing.T) {
	contentType := "multipart/form-data; boundary=" + uploadGoldenBoundary
	cases := []struct {
		name        string
		body        []byte
		contentType string
		status      int
		message     string
	}{
		{
			name:        "not-multipart",
			body:        []byte("not a form"),
			contentType: "text/plain",
			status:      http.StatusBadRequest,
			message:     "Expected a multipart form upload.",
		},
		{
			name:        "no-boundary",
			body:        []byte("not a form"),
			contentType: "multipart/form-data",
			status:      http.StatusBadRequest,
			message:     "Expected a multipart form upload.",
		},
		{
			name:        "malformed",
			body:        []byte("not a multipart body, and no boundary in it\r\n"),
			contentType: contentType,
			status:      http.StatusBadRequest,
			message:     "Could not read the upload.",
		},
	}
	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			part, err := readUploadPart(bytes.NewReader(testCase.body), testCase.contentType, uploadMaxBytes)
			var pathErr *PathError
			if !errors.As(err, &pathErr) {
				t.Fatalf("answer = %v (part %v), want a status error", err, part)
			}
			if pathErr.Status != testCase.status || pathErr.Message != testCase.message {
				t.Errorf("answer = %d %q, want %d %q", pathErr.Status, pathErr.Message, testCase.status, testCase.message)
			}
		})
	}

	// A form with no file part is not an error: the route answers "No file to
	// upload." for the absent part.
	part, err := readUploadPart(bytes.NewReader(uploadReaderFieldBody(uploadGoldenBoundary, "note", "no file here")), contentType, uploadMaxBytes)
	if err != nil || part != nil {
		t.Errorf("a form with no file part = %v, %v, want no part and no error", part, err)
	}
}

// TestUploadNameSplitting pins the stored name's parts: the cleanup a
// client-supplied filename gets, and the hash-suffixed name it becomes.
func TestUploadNameSplitting(t *testing.T) {
	cases := []struct {
		filename string
		stem     string
		ext      string
	}{
		{"photo.png", "photo", ".png"},
		{"../../etc/passwd", "passwd", ""},
		{".avatar.png", "avatar", ".png"},
		{"My Board.v2.JPG", "My Board.v2", ".JPG"},
		{"a<b>c:\"d|e?f*g.png", "abcdefg", ".png"},
		{"", "file", ""},
		{"...", "file", ""},
	}
	for _, testCase := range cases {
		stem, ext := splitUploadName(testCase.filename)
		if stem != testCase.stem || ext != testCase.ext {
			t.Errorf("splitUploadName(%q) = %q, %q, want %q, %q", testCase.filename, stem, ext, testCase.stem, testCase.ext)
		}
	}
	if got := assetsFolderName("My Board.v2.html"); got != "assets-my-board-v2" {
		t.Errorf("assetsFolderName = %q, want assets-my-board-v2", got)
	}
	if got := assetsFolderName("apps/index.html"); got != "assets-index" {
		t.Errorf("assetsFolderName = %q, want assets-index", got)
	}
	if got := strictSegment("My Board (1).png"); got != "My%20Board%20%281%29.png" {
		t.Errorf("strictSegment = %q", got)
	}
}

func uploadReaderBody(boundary, filename string, size int) []byte {
	var body bytes.Buffer
	fmt.Fprintf(&body, "--%s\r\nContent-Disposition: form-data; name=\"file\"; filename=\"%s\"\r\nContent-Type: image/png\r\n\r\n", boundary, filename)
	body.Write(bytes.Repeat([]byte("x"), size))
	fmt.Fprintf(&body, "\r\n--%s--\r\n", boundary)
	return body.Bytes()
}

func uploadReaderFieldBody(boundary, name, value string) []byte {
	var body bytes.Buffer
	fmt.Fprintf(&body, "--%s\r\nContent-Disposition: form-data; name=\"%s\"\r\n\r\n%s\r\n--%s--\r\n", boundary, name, value, boundary)
	return body.Bytes()
}

// A served document offers its app in the page menu, and the menu's POST reaches
// the host's install and open hooks. Bug that fails it: serveMeta leaving the
// actions out.
func TestServedDocumentOffersItsApp(t *testing.T) {
	var gotPath string
	var gotInApp bool
	var installed, opened string
	installRefusal := ""
	offer := "install"
	host := NewHost(Options{
		Assets:          assets.ProductFS(),
		CompileTailwind: func(string) (string, error) { return "", nil },
		HTMLFileApp: func(absPath string, inApp bool) string {
			gotPath, gotInApp = filepath.Clean(absPath), inApp
			return offer
		},
		InstallApp: func(absPath string) (string, error) {
			installed = filepath.Clean(absPath)
			return installRefusal, nil
		},
		OpenApp: func(absPath string) (string, error) {
			opened = filepath.Clean(absPath)
			return "", nil
		},
	})
	t.Cleanup(host.Close)
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	handler, err := host.AddRoot(RootSpec{ID: "root-apps", Path: dir, PublicHost: guardV2Host})
	if err != nil {
		t.Fatal(err)
	}
	server := httptest.NewServer(handler)
	t.Cleanup(server.Close)
	docPath := filepath.Join(dir, "app.htmlclay")
	if err := os.WriteFile(docPath, []byte("<!DOCTYPE html><html><head><title>App</title></head><body></body></html>"), 0o644); err != nil {
		t.Fatal(err)
	}
	send := func(path string, headers map[string]string) (int, map[string]any) {
		t.Helper()
		request, err := http.NewRequest(http.MethodPost, server.URL+path, strings.NewReader(""))
		if err != nil {
			t.Fatal(err)
		}
		if strings.HasPrefix(path, "/_/meta") {
			request.Method = http.MethodGet
		}
		request.Host = guardV2Host
		request.Header.Set("Origin", "http://"+guardV2Host)
		request.Header.Set("Sec-Fetch-Site", "same-origin")
		for name, value := range headers {
			request.Header.Set(name, value)
		}
		response, err := http.DefaultClient.Do(request)
		if err != nil {
			t.Fatal(err)
		}
		defer response.Body.Close()
		raw, err := io.ReadAll(response.Body)
		if err != nil {
			t.Fatal(err)
		}
		var body map[string]any
		_ = json.Unmarshal(raw, &body)
		return response.StatusCode, body
	}

	docReq, err := http.NewRequest(http.MethodGet, server.URL+"/app.htmlclay", nil)
	if err != nil {
		t.Fatal(err)
	}
	docReq.Host = guardV2Host
	docResp, err := http.DefaultClient.Do(docReq)
	if err != nil {
		t.Fatal(err)
	}
	docRaw, _ := io.ReadAll(docResp.Body)
	docResp.Body.Close()
	tok := extractSaveToken(t, string(docRaw))

	status, body := send("/_/meta/"+tok, map[string]string{"Document-URL": "http://" + guardV2Host + "/app.htmlclay"})
	if status != http.StatusOK {
		t.Fatalf("GET /_/meta/<tok> = %d", status)
	}
	document, _ := body["document"].(map[string]any)
	actions, _ := document["actions"].(map[string]any)
	install, _ := actions["installApp"].(map[string]any)
	if install["post"] != "/_/install-app/"+tok {
		t.Fatalf("actions = %v", actions)
	}
	if gotPath != docPath || gotInApp {
		t.Fatalf("HTMLFileApp got %q inApp %v", gotPath, gotInApp)
	}

	offer = ""
	send("/_/meta/"+tok, map[string]string{"Document-URL": "http://" + guardV2Host + "/app.htmlclay", "User-Agent": "HTMLClayApp/1"})
	if !gotInApp {
		t.Fatal("the app window's user agent was not reported")
	}
	_, body = send("/_/meta/"+tok, map[string]string{"Document-URL": "http://" + guardV2Host + "/app.htmlclay", "User-Agent": "HTMLClayApp/1"})
	document, _ = body["document"].(map[string]any)
	if _, ok := document["actions"]; ok {
		t.Fatalf("the app window got actions: %v", document)
	}

	offer = "install"
	status, body = send("/_/install-app/"+tok, map[string]string{"Document-URL": "http://" + guardV2Host + "/app.htmlclay"})
	if status != http.StatusOK || body["ok"] != true || installed != docPath {
		t.Fatalf("POST /_/install-app/<tok> = %d %v, installed %q", status, body, installed)
	}

	installRefusal = "Not installed."
	status, body = send("/_/install-app/"+tok, map[string]string{"Document-URL": "http://" + guardV2Host + "/app.htmlclay"})
	if status != http.StatusForbidden || body["message"] != "Not installed." {
		t.Fatalf("refused POST /_/install-app/<tok> = %d %v", status, body)
	}
	installRefusal = ""

	offer = "open"
	status, body = send("/_/open-app/"+tok, map[string]string{"Document-URL": "http://" + guardV2Host + "/app.htmlclay"})
	if status != http.StatusOK || body["ok"] != true || opened != docPath {
		t.Fatalf("POST /_/open-app/<tok> = %d %v, opened %q", status, body, opened)
	}

	status, body = send("/_/open-app", nil)
	if status != http.StatusForbidden {
		t.Fatalf("POST /_/open-app with no token = %d %v", status, body)
	}
}

// A served folder's document answered to an app window says no cache may keep it,
// names the code it runs, and adds its script policy without dropping the root's
// frame-ancestors or stranger sandbox headers; an iframe and a plain tab get no
// nonce. Bug that fails it: keeping validators, or Header().Set overwriting
// sandbox and frame-ancestors.
func TestServedFolderAppWindowGetsNoStoreAndANonce(t *testing.T) {
	var asked []string
	var strangerPath string
	host := NewHost(Options{
		Assets:          assets.ProductFS(),
		CompileTailwind: func(string) (string, error) { return "", nil },
		Stranger:        func(absPath string, _ bool) bool { return absPath == strangerPath },
		AppServed: func(absPath string, stored, served []byte, documentURL string) (string, string) {
			asked = append(asked, absPath)
			return "n1", "script-src 'unsafe-inline'"
		},
	})
	t.Cleanup(host.Close)
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	handler, err := host.AddRoot(RootSpec{ID: "root-served-app", Path: dir, PublicHost: guardV2Host})
	if err != nil {
		t.Fatal(err)
	}
	server := httptest.NewServer(handler)
	t.Cleanup(server.Close)
	docPath := filepath.Join(dir, "app.htmlclay")
	strangerPath = filepath.Join(dir, "stranger.htmlclay")
	if err := os.WriteFile(docPath, []byte("<title>App</title>"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(strangerPath, []byte("<title>Stranger</title>"), 0o644); err != nil {
		t.Fatal(err)
	}
	getPath := func(urlPath string, headers map[string]string) *http.Response {
		t.Helper()
		request, err := http.NewRequest(http.MethodGet, server.URL+urlPath, nil)
		if err != nil {
			t.Fatal(err)
		}
		request.Host = guardV2Host
		for name, value := range headers {
			request.Header.Set(name, value)
		}
		response, err := http.DefaultClient.Do(request)
		if err != nil {
			t.Fatal(err)
		}
		io.Copy(io.Discard, response.Body)
		response.Body.Close()
		return response
	}
	get := func(headers map[string]string) *http.Response {
		return getPath("/app.htmlclay", headers)
	}
	appWindow := map[string]string{"User-Agent": "HTMLClayApp/2", "Sec-Fetch-Dest": "document"}
	stamp := get(appWindow).Header.Get("Etag")
	appWindow["If-None-Match"] = stamp
	response := get(appWindow)
	if response.StatusCode != http.StatusOK {
		t.Fatalf("app window with its own stamp = %d, want 200", response.StatusCode)
	}
	if response.Header.Get("Cache-Control") != "no-store" || response.Header.Get("X-Clay-Served") != "n1" {
		t.Fatalf("app window headers = %v", response.Header)
	}
	csp := response.Header.Values("Content-Security-Policy")
	if len(csp) != 2 || !strings.Contains(csp[0], "frame-ancestors") || csp[1] != "script-src 'unsafe-inline'" {
		t.Fatalf("app window CSP headers = %q, want frame-ancestors followed by script-src", csp)
	}
	if len(asked) != 2 || asked[0] != docPath {
		t.Fatalf("AppServed got %v, want %s", asked, docPath)
	}
	strangerResp := getPath("/stranger.htmlclay", map[string]string{"User-Agent": "HTMLClayApp/2", "Sec-Fetch-Dest": "document"})
	if strangerResp.Header.Get("Content-Security-Policy") != "sandbox" {
		t.Fatalf("stranger app window first CSP = %q, want sandbox", strangerResp.Header.Get("Content-Security-Policy"))
	}
	if got := strangerResp.Header.Values("Content-Security-Policy"); len(got) != 2 || got[1] != "script-src 'unsafe-inline'" {
		t.Fatalf("stranger app window CSP headers = %q, want [sandbox script-src 'unsafe-inline']", got)
	}
	response = get(map[string]string{"User-Agent": "HTMLClayApp/2", "Sec-Fetch-Dest": "iframe"})
	if response.Header.Get("X-Clay-Served") != "" {
		t.Fatalf("an iframe got the nonce %q", response.Header.Get("X-Clay-Served"))
	}
	response = get(map[string]string{"User-Agent": "Mozilla/5.0 Safari/605.1.15"})
	if response.Header.Get("X-Clay-Served") != "" {
		t.Fatalf("a browser tab got the nonce %q", response.Header.Get("X-Clay-Served"))
	}
	if len(asked) != 3 {
		t.Fatalf("AppServed ran %d times, want 3", len(asked))
	}
}

// TestServedUnheardOutsideEditAndPageDataMerge guards C4's two served-folder
// outside-edit fixes (C3 review Opus 3 and C3 fix-round unheard observe):
//  1. When no JS service room is attached (observeOutside returns empty), an
//     unheard disk edit observed by the watcher still calls OnExternalWrite once.
//  2. When a browser page posts a data merge (?data=...) onto unheard disk
//     bytes before any watcher fires, OnExternalWrite runs on the unheard disk
//     bytes before the own-save commit records the merged result.
//
// Bugs that fail it: observeOutside returning without calling onExternalWrite,
// or writeSiteData omitting the unheardPrior check.
func TestServedUnheardOutsideEditAndPageDataMerge(t *testing.T) {
	internalDir := t.TempDir()
	var external []string
	host := NewHost(Options{
		Assets:          assets.ProductFS(),
		InternalDir:     internalDir,
		CompileTailwind: func(string) (string, error) { return "", nil },
		OnExternalWrite: func(_ string, data []byte) {
			external = append(external, string(data))
		},
	})
	t.Cleanup(host.Close)
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	handler, err := host.AddRoot(RootSpec{ID: "root-c4", Path: dir, PublicHost: guardV2Host})
	if err != nil {
		t.Fatal(err)
	}
	docPath := filepath.Join(dir, "app.htmlclay")
	v1 := "<!DOCTYPE html><html><head><script>var v = 1;</script></head><body><p id=\"note\">one</p></body></html>"
	if err := os.WriteFile(docPath, []byte(v1), 0o644); err != nil {
		t.Fatal(err)
	}

	req := httptest.NewRequest(http.MethodGet, "http://"+guardV2Host+"/app.htmlclay", nil)
	req.Host = guardV2Host
	w := httptest.NewRecorder()
	handler.ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("GET = %d, want 200", w.Code)
	}

	// 1. Watcher observes an unheard disk edit when no JS service is running.
	v2 := "<!DOCTYPE html><html><head><script>var v = 2;</script></head><body><p id=\"note\">one</p></body></html>"
	if err := os.WriteFile(docPath, []byte(v2), 0o644); err != nil {
		t.Fatal(err)
	}
	host.byID["root-c4"].control.observeOutside("change", "app.htmlclay")
	if len(external) != 1 || external[0] != v2 {
		t.Fatalf("after observeOutside, external = %q, want [%q]", external, v2)
	}
	host.byID["root-c4"].control.observeOutside("change", "app.htmlclay")
	if len(external) != 1 {
		t.Fatalf("duplicate observeOutside reported %d times, want 1", len(external))
	}

	// 2. Unheard disk edit followed immediately by a page ?data= merge reports
	// the unheard disk bytes to OnExternalWrite before merging.
	getDoc := httptest.NewRequest(http.MethodGet, "http://"+guardV2Host+"/app.htmlclay", nil)
	getDoc.Host = guardV2Host
	getW := httptest.NewRecorder()
	handler.ServeHTTP(getW, getDoc)
	docTok := extractSaveToken(t, getW.Body.String())

	v3 := "<!DOCTYPE html><html><head><script>var v = 3;</script></head><body><p id=\"note\">one</p></body></html>"
	if err := os.WriteFile(docPath, []byte(v3), 0o644); err != nil {
		t.Fatal(err)
	}
	q := url.QueryEscape(`{"note":"#note"}`)
	post := httptest.NewRequest(http.MethodPost, "http://"+guardV2Host+"/app.htmlclay?data="+q, strings.NewReader(`{"note":"merged"}`))
	post.Host = guardV2Host
	post.Header.Set("Content-Type", "application/json")
	post.Header.Set("Origin", "http://"+guardV2Host)
	post.Header.Set("Sec-Fetch-Site", "same-origin")
	post.Header.Set("Save-Token", docTok)
	pw := httptest.NewRecorder()
	handler.ServeHTTP(pw, post)
	if pw.Code != http.StatusOK {
		t.Fatalf("POST ?data= = %d (%s), want 200", pw.Code, pw.Body.String())
	}
	if len(external) != 2 || external[1] != v3 {
		t.Fatalf("after page ?data= merge, external = %q, want v3 reported second", external)
	}

	// 3. Regular page save (POST /_/save) over an unheard outside edit reports
	// the unheard disk bytes to OnExternalWrite before saving.
	v4 := "<!DOCTYPE html><html><head><script>var v = 4;</script></head><body><p id=\"note\">four</p></body></html>"
	if err := os.WriteFile(docPath, []byte(v4), 0o644); err != nil {
		t.Fatal(err)
	}
	v5 := "<!DOCTYPE html><html><head><script>var v = 5;</script></head><body><p id=\"note\">five</p></body></html>"
	saveReq := httptest.NewRequest(http.MethodPost, "http://"+guardV2Host+"/_/save/"+docTok, strings.NewReader(v5))
	saveReq.Host = guardV2Host
	saveReq.Header.Set("Origin", "http://"+guardV2Host)
	saveReq.Header.Set("Sec-Fetch-Site", "same-origin")
	saveReq.Header.Set("Document-URL", "http://"+guardV2Host+"/app.htmlclay")
	sw := httptest.NewRecorder()
	handler.ServeHTTP(sw, saveReq)
	if sw.Code != http.StatusOK {
		t.Fatalf("POST /_/save = %d (%s), want 200", sw.Code, sw.Body.String())
	}
	if len(external) != 3 || external[2] != v4 {
		t.Fatalf("after page save over unheard edit, external = %q, want v4 reported third", external)
	}

	// 4. PublishExternalChange updates observed state so observeOutside does not double-fire.
	v6 := "<!DOCTYPE html><html><head><script>var v = 6;</script></head><body><p id=\"note\">six</p></body></html>"
	if err := os.WriteFile(docPath, []byte(v6), 0o644); err != nil {
		t.Fatal(err)
	}
	if !host.PublishExternalChange(docPath, []byte(v6)) {
		t.Fatal("PublishExternalChange returned false for a served document")
	}
	host.byID["root-c4"].control.observeOutside("change", "app.htmlclay")
	if len(external) != 3 {
		t.Fatalf("observeOutside double-fired after PublishExternalChange: %d calls", len(external))
	}

	// 5. /_/appscript/<key>.js passes systemRoutes gate and serves cached JS in served folders.
	key := htmlfileapps.ScriptCacheKey("https://cdn.example/served-widget.js")
	if _, err := htmlfileapps.WriteCachedScriptOnce(internalDir, key, "https://cdn.example/served-widget.js", []byte("window.SERVED_WIDGET = 1;")); err != nil {
		t.Fatal(err)
	}
	scriptReq := httptest.NewRequest(http.MethodGet, "http://"+guardV2Host+htmlfileapps.AppScriptPrefix+key+".js", nil)
	scriptReq.Host = guardV2Host
	scriptReq.Header.Set("Sec-Fetch-Site", "same-origin")
	scriptW := httptest.NewRecorder()
	handler.ServeHTTP(scriptW, scriptReq)
	if scriptW.Code != http.StatusOK || scriptW.Body.String() != "window.SERVED_WIDGET = 1;" {
		t.Fatalf("GET /_/appscript in served folder = %d %q, want 200 cached JS", scriptW.Code, scriptW.Body.String())
	}
}

// openPathRig is a served folder whose page menu offers safe actions, with the
// host hook recording each call it receives.
type openPathRig struct {
	server  *httptest.Server
	dir     string
	docPath string
	tok     string
	tok2    string
	calls   []string
	refusal string
}

func newOpenPathRig(t *testing.T, publicHost string) *openPathRig {
	t.Helper()
	rig := &openPathRig{}
	host := NewHost(Options{
		Assets:          assets.ProductFS(),
		CompileTailwind: func(string) (string, error) { return "", nil },
		OpenPath: func(pageFile, kind, path string) string {
			rig.calls = append(rig.calls, filepath.Clean(pageFile)+"|"+kind+"|"+path)
			return rig.refusal
		},
	})
	t.Cleanup(host.Close)
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	rig.dir = dir
	spec := RootSpec{ID: "root-open", Path: dir}
	if publicHost != "" {
		spec.PublicHost = publicHost
	}
	handler, err := host.AddRoot(spec)
	if err != nil {
		t.Fatal(err)
	}
	rig.server = httptest.NewServer(handler)
	t.Cleanup(rig.server.Close)
	rig.docPath = filepath.Join(dir, "notes.htmlclay")
	if err := os.WriteFile(rig.docPath, []byte("<!DOCTYPE html><html><head><title>Notes</title></head><body></body></html>"), 0o644); err != nil {
		t.Fatal(err)
	}
	other := filepath.Join(dir, "other.htmlclay")
	if err := os.WriteFile(other, []byte("<!DOCTYPE html><html><head><title>Other</title></head><body></body></html>"), 0o644); err != nil {
		t.Fatal(err)
	}
	if publicHost != "" {
		rig.tok = rig.token(t, publicHost, "notes.htmlclay")
		rig.tok2 = rig.token(t, publicHost, "other.htmlclay")
	}
	return rig
}

func (r *openPathRig) token(t *testing.T, host, name string) string {
	t.Helper()
	req, err := http.NewRequest(http.MethodGet, r.server.URL+"/"+name, nil)
	if err != nil {
		t.Fatal(err)
	}
	if host != "" {
		req.Host = host
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	raw, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	return extractSaveToken(t, string(raw))
}

func (r *openPathRig) send(t *testing.T, host, path, documentURL, body string, headers map[string]string) (int, map[string]any) {
	t.Helper()
	method := http.MethodPost
	if strings.HasPrefix(path, "/_/meta") {
		method = http.MethodGet
	}
	req, err := http.NewRequest(method, r.server.URL+path, strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	if host != "" {
		req.Host = host
		req.Header.Set("Origin", "http://"+host)
		req.Header.Set("Sec-Fetch-Site", "same-origin")
	}
	if documentURL != "" {
		req.Header.Set("Document-URL", documentURL)
	}
	for name, value := range headers {
		req.Header.Set(name, value)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatal(err)
	}
	var out map[string]any
	_ = json.Unmarshal(raw, &out)
	return resp.StatusCode, out
}

// A page's safe action reaches the host with the page's own file, never a path
// the page chose. Bug that fails it: serveOpenPath handing the hook a name from
// the request instead of the token's document.
func TestServedOpenPathReachesTheHookWithThePagesFile(t *testing.T) {
	rig := newOpenPathRig(t, guardV2Host)
	docURL := "http://" + guardV2Host + "/notes.htmlclay"

	status, body := rig.send(t, guardV2Host, "/_/open/"+rig.tok, docURL, `{"action":"folder","path":"~/Docs"}`, nil)
	if status != http.StatusOK || body["ok"] != true {
		t.Fatalf("POST /_/open/<tok> = %d %v", status, body)
	}
	want := rig.docPath + "|folder|~/Docs"
	if len(rig.calls) != 1 || rig.calls[0] != want {
		t.Fatalf("hook calls = %v, want [%s]", rig.calls, want)
	}
}

// Another document's token never reaches the hook, and a trial host with no
// public address has no such route at all.
func TestServedOpenPathRefusesWrongTokenAndTrialHost(t *testing.T) {
	rig := newOpenPathRig(t, guardV2Host)
	status, _ := rig.send(t, guardV2Host, "/_/open/"+rig.tok2, "http://"+guardV2Host+"/notes.htmlclay", `{"action":"folder","path":"~/Docs"}`, nil)
	if status != http.StatusForbidden {
		t.Errorf("a neighbour's token = %d, want 403", status)
	}
	trial := newOpenPathRig(t, "")
	status, _ = trial.send(t, "", "/_/open/tok", "", `{"action":"folder","path":"~/Docs"}`, nil)
	if status != http.StatusNotFound {
		t.Errorf("the trial host = %d, want 404", status)
	}
	if len(rig.calls) != 0 || len(trial.calls) != 0 {
		t.Errorf("a refused request reached the hook: %v %v", rig.calls, trial.calls)
	}
}

// The page menu learns where to send the action, with this page's own token.
func TestServedMetaOffersOpenWithTheToken(t *testing.T) {
	rig := newOpenPathRig(t, guardV2Host)

	status, body := rig.send(t, guardV2Host, "/_/meta/"+rig.tok, "http://"+guardV2Host+"/notes.htmlclay", "", nil)
	if status != http.StatusOK {
		t.Fatalf("GET /_/meta/<tok> = %d", status)
	}
	document, _ := body["document"].(map[string]any)
	actions, _ := document["actions"].(map[string]any)
	open, _ := actions["open"].(map[string]any)
	if open["post"] != "/_/open/"+rig.tok {
		t.Fatalf("actions = %v", actions)
	}
}

// pageCommandRig is a served folder whose pages offer commands, with the host
// hooks recording each call they receive.
type pageCommandRig struct {
	server *httptest.Server
	root   *rootServer
	dir    string
	doc    string
	tok    string
	tok2   string
	calls  []string
}

func newPageCommandRig(t *testing.T, publicHost string) *pageCommandRig {
	t.Helper()
	rig := &pageCommandRig{}
	host := NewHost(Options{
		Assets:          assets.ProductFS(),
		CompileTailwind: func(string) (string, error) { return "", nil },
		PageCall: func(ctx context.Context, page pagecall.Ref, body []byte) (int, []byte) {
			rig.calls = append(rig.calls, "call|"+filepath.Clean(page.Path)+"|"+filepath.Clean(page.Root)+"|"+string(body))
			return http.StatusOK, []byte(`{"ok":true,"value":null}`)
		},
		PageEvents: func(ctx context.Context, page pagecall.Ref, send func([]byte) bool) {
			rig.calls = append(rig.calls, "events|"+filepath.Clean(page.Path)+"|"+filepath.Clean(page.Root))
		},
		ServiceCall: func(ctx context.Context, page pagecall.Ref, body []byte) (int, []byte) {
			rig.calls = append(rig.calls, "service-call|"+filepath.Clean(page.Path)+"|"+filepath.Clean(page.Root)+"|"+string(body))
			return http.StatusOK, []byte(`{"ok":true,"value":{"id":"0123456789abcdef"}}`)
		},
		ServiceEvents: func(ctx context.Context, page pagecall.Ref, send func([]byte) bool) {
			rig.calls = append(rig.calls, "service-events|"+filepath.Clean(page.Path)+"|"+filepath.Clean(page.Root))
			send([]byte(`{"type":"hello"}`))
		},
	})
	t.Cleanup(host.Close)
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	rig.dir = dir
	spec := RootSpec{ID: "root-page-call", Path: dir}
	if publicHost != "" {
		spec.PublicHost = publicHost
	}
	handler, err := host.AddRoot(spec)
	if err != nil {
		t.Fatal(err)
	}
	rig.root, _ = handler.(*rootServer)
	rig.server = httptest.NewServer(handler)
	t.Cleanup(rig.server.Close)
	rig.doc = filepath.Join(dir, "notes.htmlclay")
	if err := os.WriteFile(rig.doc, []byte("<!DOCTYPE html><html><head><title>Notes</title></head><body></body></html>"), 0o644); err != nil {
		t.Fatal(err)
	}
	other := filepath.Join(dir, "other.htmlclay")
	if err := os.WriteFile(other, []byte("<!DOCTYPE html><html><head><title>Other</title></head><body></body></html>"), 0o644); err != nil {
		t.Fatal(err)
	}
	if publicHost != "" {
		rig.tok = rig.token(t, publicHost, "notes.htmlclay")
		rig.tok2 = rig.token(t, publicHost, "other.htmlclay")
	}
	return rig
}

func (r *pageCommandRig) token(t *testing.T, host, name string) string {
	t.Helper()
	req, err := http.NewRequest(http.MethodGet, r.server.URL+"/"+name, nil)
	if err != nil {
		t.Fatal(err)
	}
	if host != "" {
		req.Host = host
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	raw, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	return extractSaveToken(t, string(raw))
}

func (r *pageCommandRig) send(t *testing.T, host, path, documentURL, body string, headers map[string]string) (int, map[string]any) {
	t.Helper()
	method := http.MethodPost
	if strings.HasPrefix(path, "/_/meta") || strings.HasPrefix(path, "/_/page-events") || strings.HasPrefix(path, "/_/service-events") {
		method = http.MethodGet
	}
	req, err := http.NewRequest(method, r.server.URL+path, strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	if host != "" {
		req.Host = host
		req.Header.Set("Origin", "http://"+host)
		req.Header.Set("Sec-Fetch-Site", "same-origin")
	}
	if documentURL != "" {
		req.Header.Set("Document-URL", documentURL)
	}
	for name, value := range headers {
		req.Header.Set(name, value)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatal(err)
	}
	var out map[string]any
	_ = json.Unmarshal(raw, &out)
	return resp.StatusCode, out
}

// A served folder's page reaches its commands with the folder as the Ref's
// Root, and only with its own token. Bug that fails it: commands reachable
// without the page's own token.
func TestServedPageCallReachesTheHookWithTheFolderAsRoot(t *testing.T) {
	rig := newPageCommandRig(t, guardV2Host)
	docURL := "http://" + guardV2Host + "/notes.htmlclay"

	status, body := rig.send(t, guardV2Host, "/_/page-call/"+rig.tok, docURL, `{"method":"use"}`, nil)
	if status != http.StatusOK || body["ok"] != true {
		t.Fatalf("POST /_/page-call/<tok> = %d %v", status, body)
	}
	want := "call|" + rig.doc + "|" + rig.dir + "|" + `{"method":"use"}`
	if len(rig.calls) != 1 || rig.calls[0] != want {
		t.Fatalf("hook calls = %v, want [%s]", rig.calls, want)
	}

	status, body = rig.send(t, guardV2Host, "/_/meta/"+rig.tok, docURL, "", nil)
	if status != http.StatusOK {
		t.Fatalf("GET /_/meta/<tok> = %d", status)
	}
	document, _ := body["document"].(map[string]any)
	actions, _ := document["actions"].(map[string]any)
	commands, _ := actions["commands"].(map[string]any)
	if commands["post"] != "/_/page-call/"+rig.tok {
		t.Fatalf("actions = %v, want commands to the page's own token", actions)
	}

	if status, _ := rig.send(t, guardV2Host, "/_/page-call/"+rig.tok, docURL, `{"method":"use"}`, map[string]string{"Sec-Fetch-Site": "cross-site"}); status != http.StatusForbidden {
		t.Errorf("a cross-site call = %d, want 403", status)
	}
	if status, _ := rig.send(t, guardV2Host, "/_/page-call/"+rig.tok2, docURL, `{"method":"use"}`, nil); status != http.StatusForbidden {
		t.Errorf("a neighbour's token = %d, want 403", status)
	}
	if status, _ := rig.send(t, guardV2Host, "/_/page-call/"+rig.tok, docURL, `{"method":"use"}`, map[string]string{"User-Agent": "Mozilla/5.0 " + appWindowUserAgent + "2"}); status != http.StatusNotFound {
		t.Errorf("an app window = %d, want 404", status)
	}
	if len(rig.calls) != 1 {
		t.Fatalf("a refused request reached the hook: %v", rig.calls)
	}
}

// The trial host mints no page tokens, so it has no command routes at all.
func TestTrialHostHasNoPageCommands(t *testing.T) {
	rig := newPageCommandRig(t, "")

	for _, c := range []struct{ method, path string }{
		{http.MethodPost, "/_/page-call/x"},
		{http.MethodGet, "/_/page-events/x"},
	} {
		req, err := http.NewRequest(c.method, rig.server.URL+c.path, strings.NewReader(`{"method":"use"}`))
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set("Sec-Fetch-Site", "same-origin")
		req.Header.Set("Document-URL", rig.server.URL+"/notes.htmlclay")
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		if resp.StatusCode != http.StatusNotFound {
			t.Errorf("%s %s on the trial host = %d, want 404", c.method, c.path, resp.StatusCode)
		}
	}
	if len(rig.calls) != 0 {
		t.Fatalf("the trial host reached the hooks: %v", rig.calls)
	}

	req, err := http.NewRequest(http.MethodGet, rig.server.URL+"/_/meta", nil)
	if err != nil {
		t.Fatal(err)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	raw, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if strings.Contains(string(raw), `"commands"`) {
		t.Errorf("the trial host offers page commands: %q", raw)
	}
}

// A served folder\u0027s page reaches its service calls with the folder as the
// Ref\u0027s Root, and only with its own token. Bug that fails it: advertising
// services to a folder with no hook behind it, or serving a call from a
// neighbour\u0027s token or another site.
func TestServedServiceCallReachesTheHookWithTheFolderAsRoot(t *testing.T) {
	rig := newPageCommandRig(t, guardV2Host)
	docURL := "http://" + guardV2Host + "/notes.htmlclay"
	body := `{"type":"invoke","id":"0123456789abcdef","service":"local-search","op":"find"}`

	status, out := rig.send(t, guardV2Host, "/_/service-call/"+rig.tok, docURL, body, nil)
	if status != http.StatusOK || out["ok"] != true {
		t.Fatalf("POST /_/service-call/<tok> = %d %v", status, out)
	}
	want := "service-call|" + rig.doc + "|" + rig.dir + "|" + body
	if len(rig.calls) != 1 || rig.calls[0] != want {
		t.Fatalf("hook calls = %v, want [%s]", rig.calls, want)
	}

	status, meta := rig.send(t, guardV2Host, "/_/meta/"+rig.tok, docURL, "", nil)
	if status != http.StatusOK {
		t.Fatalf("GET /_/meta/<tok> = %d", status)
	}
	document, _ := meta["document"].(map[string]any)
	actions, _ := document["actions"].(map[string]any)
	services, _ := actions["services"].(map[string]any)
	if services["post"] != "/_/service-call/"+rig.tok {
		t.Fatalf("actions = %v, want services to the page's own token", actions)
	}

	if status, _ := rig.send(t, guardV2Host, "/_/service-call/"+rig.tok, docURL, body, map[string]string{"Sec-Fetch-Site": "cross-site"}); status != http.StatusForbidden {
		t.Errorf("a cross-site call = %d, want 403", status)
	}
	if status, _ := rig.send(t, guardV2Host, "/_/service-call/"+rig.tok2, docURL, body, nil); status != http.StatusForbidden {
		t.Errorf("a neighbour's token = %d, want 403", status)
	}
	if status, _ := rig.send(t, guardV2Host, "/_/service-call/"+rig.tok, docURL, body, map[string]string{"User-Agent": "Mozilla/5.0 " + appWindowUserAgent + "2"}); status != http.StatusNotFound {
		t.Errorf("an app window = %d, want 404", status)
	}
	if len(rig.calls) != 1 {
		t.Fatalf("a refused request reached the hook: %v", rig.calls)
	}

	status, out = rig.send(t, guardV2Host, "/_/service-events/"+rig.tok, docURL, "", nil)
	if status != http.StatusOK {
		t.Fatalf("GET /_/service-events/<tok> = %d %v", status, out)
	}
	if len(rig.calls) != 2 || rig.calls[1] != "service-events|"+rig.doc+"|"+rig.dir {
		t.Fatalf("hook calls = %v, want the stream to reach this page's hook", rig.calls)
	}
}

// An installed app's word address hides the service routes, just as it hides
// actions.services in /_/meta. Bug that fails it: serving a service call or
// event stream under an alias host, where the page never saw the routes.
func TestAliasHostHasNoServiceRoutes(t *testing.T) {
	rig := newPageCommandRig(t, guardV2Host)
	if rig.root == nil {
		t.Fatal("the served root is not a rootServer")
	}
	for _, c := range []struct {
		name string
		call func(w http.ResponseWriter, r *http.Request, token string) error
	}{
		{"service-call", rig.root.serveServiceCall},
		{"service-events", rig.root.serveServiceEvents},
	} {
		req := httptest.NewRequest(http.MethodPost, "/_/"+c.name+"/"+rig.tok, strings.NewReader(`{"type":"describe"}`))
		req = WithAliasHost(req, "htmlclay-fig.localhost:1212")
		rec := httptest.NewRecorder()
		if err := c.call(rec, req, rig.tok); err != nil {
			t.Fatalf("%s: %v", c.name, err)
		}
		if rec.Code != http.StatusNotFound {
			t.Errorf("%s on an alias host = %d, want 404", c.name, rec.Code)
		}
	}
	if len(rig.calls) != 0 {
		t.Fatalf("an alias host reached a service hook: %v", rig.calls)
	}
}

// The trial host mints no page tokens, so it has no service routes at all.
func TestTrialHostHasNoServiceRoutes(t *testing.T) {
	rig := newPageCommandRig(t, "")
	for _, c := range []struct{ method, path string }{
		{http.MethodPost, "/_/service-call/x"},
		{http.MethodGet, "/_/service-events/x"},
	} {
		req, err := http.NewRequest(c.method, rig.server.URL+c.path, strings.NewReader(`{"type":"describe"}`))
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set("Sec-Fetch-Site", "same-origin")
		req.Header.Set("Document-URL", rig.server.URL+"/notes.htmlclay")
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		if resp.StatusCode != http.StatusNotFound {
			t.Errorf("%s %s on the trial host = %d, want 404", c.method, c.path, resp.StatusCode)
		}
	}
	if len(rig.calls) != 0 {
		t.Fatalf("the trial host reached the service hooks: %v", rig.calls)
	}
}
