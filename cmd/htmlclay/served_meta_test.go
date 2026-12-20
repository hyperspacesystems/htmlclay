package main

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/panphora/htmlclay/internal/appcore"
)

// servedMetaExtensions is the extensions array of one /_/meta answer.
func servedMetaExtensions(t *testing.T, request *http.Request) []string {
	t.Helper()
	response, err := http.DefaultClient.Do(request)
	if err != nil {
		t.Fatalf("GET %s: %v", request.URL, err)
	}
	defer response.Body.Close()
	raw, _ := io.ReadAll(response.Body)
	var body struct {
		Extensions []string `json:"extensions"`
	}
	if response.StatusCode != http.StatusOK || json.Unmarshal(raw, &body) != nil {
		t.Fatalf("GET %s = %d %q, want the meta answer", request.URL, response.StatusCode, raw)
	}
	return body.Extensions
}

// answeredByGo names the extensions Go serves itself on a served folder, whatever the service
// announces: the people block of /_/meta, and on a public host the second data-loss guard and the
// unsaved report.
func answeredByGo(name string) bool {
	return name == "people" || name == "data-guard-v2" || name == "unsaved-report-v1"
}

// TestServedMetaMatchesService proves a served folder's /_/meta, which Go answers itself, names
// exactly what the service it forwards the folder's rooms to announces for that folder: a name
// only one of them carries is a feature a page uses that half the host does not run.
func TestServedMetaMatchesService(t *testing.T) {
	serviceRepoTarget(t)
	home := evalTempHome(t)
	dir := filepath.Join(home, "notes")
	writeTestFile(t, filepath.Join(dir, "index.html"), "<!DOCTYPE html><title>notes</title>")
	a := newServiceTestApp(t, home, t.TempDir())
	serveThroughDo(t, a, "serve-1", dir, "notes")
	waitForServiceState(t, a, appcore.ServiceRunning, 20*time.Second)
	server := httptest.NewServer(http.HandlerFunc(a.serveHost))
	t.Cleanup(server.Close)
	host := servedHostName("notes", servedTestPort)

	fromGo, err := http.NewRequest(http.MethodGet, server.URL+"/_/meta", nil)
	if err != nil {
		t.Fatal(err)
	}
	fromGo.Host = host

	a.servedMu.RLock()
	root := a.servedByName["notes"].folder.ID
	a.servedMu.RUnlock()
	a.service.mu.Lock()
	peer := a.service.peer
	a.service.mu.Unlock()
	fromService, err := http.NewRequest(http.MethodGet, peer.URL+"/v1/route/_/meta", nil)
	if err != nil {
		t.Fatal(err)
	}
	fromService.Header.Set("Authorization", "Bearer "+peer.Secret)
	fromService.Header.Set("X-Trial-Epoch", a.served.Epoch())
	fromService.Header.Set("X-Trial-Peer-Epoch", peer.Epoch)
	fromService.Header.Set("X-Trial-Root", root)
	fromService.Header.Set("X-Trial-Public-Origin", "http://"+host)
	fromService.Header.Set("X-Trial-Public-Host", host)

	served := slices.DeleteFunc(servedMetaExtensions(t, fromGo), answeredByGo)
	own := slices.DeleteFunc(servedMetaExtensions(t, fromService), answeredByGo)
	if !slices.Equal(served, own) {
		t.Fatalf("the served folder announces %v and its service announces %v", served, own)
	}
}
