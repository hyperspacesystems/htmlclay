package served

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/panphora/htmlclay/internal/served/assets"
)

// A served document offers New [item name], and its POST hands the host the
// page's blank copy without the page's token. Bug that fails it: the offer
// missing from /_/meta, which made ClayJS download the copy instead.
func TestServedDocumentMakesANewDocument(t *testing.T) {
	var gotPath, gotHTML string
	refusal := ""
	host := NewHost(Options{
		Assets:          assets.ProductFS(),
		CompileTailwind: func(string) (string, error) { return "", nil },
		NewDocument: func(absPath string, html []byte) (string, string, error) {
			gotPath, gotHTML = filepath.Clean(absPath), string(html)
			return "http://" + guardV2Host + "/list-new.htmlclay", refusal, nil
		},
	})
	t.Cleanup(host.Close)
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	root, err := host.AddRoot(RootSpec{ID: "root-new", Path: dir, PublicHost: guardV2Host})
	if err != nil {
		t.Fatal(err)
	}
	docPath := filepath.Join(dir, "list.htmlclay")
	page := "<!DOCTYPE html><html><head><title>List</title></head><body><p>Old</p></body></html>"
	if err := os.WriteFile(docPath, []byte(page), 0o644); err != nil {
		t.Fatal(err)
	}
	send := func(method, target, body string, headers map[string]string) (int, map[string]any, string) {
		t.Helper()
		request := httptest.NewRequest(method, "http://"+guardV2Host+target, strings.NewReader(body))
		for name, value := range headers {
			request.Header.Set(name, value)
		}
		recorder := httptest.NewRecorder()
		root.ServeHTTP(recorder, request)
		var reply map[string]any
		_ = json.Unmarshal(recorder.Body.Bytes(), &reply)
		return recorder.Code, reply, recorder.Body.String()
	}
	_, _, served := send(http.MethodGet, "/list.htmlclay", "", map[string]string{"Sec-Fetch-Site": "none", "Sec-Fetch-Mode": "navigate", "Sec-Fetch-Dest": "document"})
	token := extractSaveToken(t, served)
	fromPage := map[string]string{"Origin": "http://" + guardV2Host, "Sec-Fetch-Site": "same-origin", "Document-URL": "http://" + guardV2Host + "/list.htmlclay", "Content-Type": "text/html;charset=utf-8"}

	_, meta, _ := send(http.MethodGet, "/_/meta/"+token, "", fromPage)
	document, _ := meta["document"].(map[string]any)
	actions, _ := document["actions"].(map[string]any)
	offered, _ := actions["newDocument"].(map[string]any)
	route := "/_/new-document/" + token
	if offered["post"] != route {
		t.Fatalf("actions = %v, want newDocument at %s", actions, route)
	}

	if status, reply, _ := send(http.MethodPost, "/_/new-document/wrong", page, fromPage); status != http.StatusForbidden || gotPath != "" {
		t.Fatalf("a wrong token answered %d %v and reached %q", status, reply, gotPath)
	}
	if status, reply, _ := send(http.MethodPost, "/_/new-document", page, fromPage); status == http.StatusOK || gotPath != "" {
		t.Fatalf("no token answered %d %v and reached %q", status, reply, gotPath)
	}
	if status, reply, _ := send(http.MethodPost, route, page, map[string]string{"Origin": "http://evil.example", "Sec-Fetch-Site": "cross-site", "Document-URL": fromPage["Document-URL"]}); status == http.StatusOK || gotPath != "" {
		t.Fatalf("another site answered %d %v and reached %q", status, reply, gotPath)
	}
	if status, _, _ := send(http.MethodPost, route, "not a page", fromPage); status != http.StatusBadRequest || gotPath != "" {
		t.Fatalf("a body that is no page answered %d", status)
	}

	blank := strings.Replace(served, "Old", "", 1)
	status, reply, _ := send(http.MethodPost, route, blank, fromPage)
	if status != http.StatusOK || reply["ok"] != true || reply["href"] != "http://"+guardV2Host+"/list-new.htmlclay" {
		t.Fatalf("new document = %d %v", status, reply)
	}
	if gotPath != docPath || strings.Contains(gotHTML, "Old") || strings.Contains(gotHTML, token) {
		t.Fatalf("the host got %q for %q", gotHTML, gotPath)
	}
	if status, _, _ := send(http.MethodPost, route, blank, fromPage); status != http.StatusTooManyRequests {
		t.Fatalf("a second one at once = %d, want 429", status)
	}

	root.(*rootServer).newDocumentTurns.last = root.(*rootServer).newDocumentTurns.last.Add(-newDocumentGap)
	refusal = "Allow this page first."
	if status, reply, _ := send(http.MethodPost, route, blank, fromPage); status != http.StatusForbidden || reply["message"] != refusal {
		t.Fatalf("a refused one = %d %v", status, reply)
	}
}
