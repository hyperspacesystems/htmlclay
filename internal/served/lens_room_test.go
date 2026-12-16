package served

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/panphora/htmlclay/internal/served/assets"
)

// TestAppLensPassesItsRoom proves an installed app's ordered room calls (the
// join, the establishing commit and frames) pass its word address to the
// folder, and that a call naming another document is refused there, as the
// lens treats /_/sync/data.
//
// Bug that fails it: no /sync/room case in AppLens, so every room call from an
// installed app falls to the default refusal and its Sheet never joins a room.
func TestAppLensPassesItsRoom(t *testing.T) {
	const (
		folderHost = "sheets.htmlclay.localhost:1212"
		appHost    = "htmlclay-budget.localhost:1212"
		docName    = "budget.html"
	)
	dir := t.TempDir()
	for _, name := range []string{docName, "other.html"} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte("<!DOCTYPE html><html><body><p>x</p></body></html>"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	host := NewHost(Options{
		Assets:          assets.ProductFS(),
		CompileTailwind: func(string) (string, error) { return "", nil },
	})
	root, err := host.AddRoot(RootSpec{ID: "lens-room", Path: dir, PublicHost: folderHost})
	if err != nil {
		t.Fatalf("AddRoot: %v", err)
	}
	lens := AppLens(root, AppLensOptions{FolderHost: folderHost, AliasHost: appHost, AppRel: docName, SiblingAssets: true})
	send := func(method, target, document string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(method, "http://"+appHost+target, strings.NewReader(`{"frames":[]}`))
		req.Host = appHost
		req.Header.Set("Origin", "http://"+appHost)
		req.Header.Set("Sec-Fetch-Site", "same-origin")
		req.Header.Set("Document-URL", "http://"+appHost+"/"+document)
		w := httptest.NewRecorder()
		lens.ServeHTTP(w, req)
		return w
	}
	for _, call := range []struct{ method, target string }{
		{http.MethodGet, "/_/sync/room?client-id=ana"},
		{http.MethodPost, "/_/sync/room?op=establish"},
		{http.MethodPost, "/_/sync/room?client-id=ana"},
	} {
		if w := send(call.method, call.target, docName); w.Code == http.StatusForbidden {
			t.Fatalf("%s %s from the app = 403 (%s), want it passed to the folder", call.method, call.target, w.Body.String())
		}
		if w := send(call.method, call.target, "other.html"); w.Code != http.StatusForbidden {
			t.Fatalf("%s %s naming another document = %d (%s), want 403", call.method, call.target, w.Code, w.Body.String())
		}
	}
}
