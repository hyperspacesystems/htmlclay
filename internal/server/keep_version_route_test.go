package server

import (
	"encoding/json"
	"fmt"
	"net/http/httptest"
	"os"
	"strings"
	"testing"

	"github.com/panphora/htmlclay/internal/session"
)

func keepThroughMux(t *testing.T, srv *Server, f *session.File, body any, sameOrigin bool) *httptest.ResponseRecorder {
	t.Helper()
	data, err := json.Marshal(body)
	if err != nil {
		t.Fatal(err)
	}
	req := httptest.NewRequest("POST", "/_/versions/"+f.Token+"/keep", strings.NewReader(string(data)))
	req.Host = fmt.Sprintf("127.0.0.1:%d", srv.port)
	req.Header.Set("Content-Type", "application/json")
	if sameOrigin {
		sameOriginHeaders(req)
	} else {
		req.Header.Set("Sec-Fetch-Site", "same-site")
		req.Header.Set("Origin", fmt.Sprintf("http://127.0.0.1:%d", srv.port+1))
	}
	w := httptest.NewRecorder()
	srv.httpServer.Handler.ServeHTTP(w, req)
	return w
}

func labelledVersions(t *testing.T, srv *Server, f *session.File) map[string]string {
	t.Helper()
	w := getThroughMux(t, srv, "/_/versions/"+f.Token)
	var out struct {
		Versions []struct {
			Name  string `json:"name"`
			Label string `json:"label"`
		} `json:"versions"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &out); err != nil {
		t.Fatalf("version listing is not JSON: %v (%q)", err, w.Body.String())
	}
	labels := map[string]string{}
	for _, v := range out.Versions {
		labels[v.Name] = v.Label
	}
	return labels
}

// A page keeps typing it could not place as a version of its own history: the
// answer names the version only once it is listed, the file on disk is not
// touched, and a retry of the same request answers the same version.
func TestKeepVersionRouteKeepsOneLabelledVersion(t *testing.T) {
	srv, f, _ := setupHandlerTest(t)
	before, err := os.ReadFile(f.AbsPath)
	if err != nil {
		t.Fatal(err)
	}
	request := map[string]string{
		"html":  "<!doctype html><html><body><p>typed before the crash</p></body></html>",
		"label": "Unsaved typing from 14:02",
		"key":   "capsule:w-1:0",
	}

	w := keepThroughMux(t, srv, f, request, true)
	if w.Code != 200 {
		t.Fatalf("keep: got %d (%q)", w.Code, w.Body.String())
	}
	var answer struct {
		OK      bool   `json:"ok"`
		Version string `json:"version"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &answer); err != nil || !answer.OK || answer.Version == "" {
		t.Fatalf("keep answer = %q, %v", w.Body.String(), err)
	}
	if label := labelledVersions(t, srv, f)[answer.Version]; label != "Unsaved typing from 14:02" {
		t.Fatalf("listed label = %q", label)
	}
	after, _ := os.ReadFile(f.AbsPath)
	if string(after) != string(before) {
		t.Fatal("keeping a version changed the file")
	}

	// Another tab rebuilds the same capsule into a slightly different file.
	request["html"] = "<!doctype html><html><body><p>typed before the crash</p> </body></html>"
	retry := keepThroughMux(t, srv, f, request, true)
	if !strings.Contains(retry.Body.String(), answer.Version) {
		t.Fatalf("retry answered %q, want %q", retry.Body.String(), answer.Version)
	}
	if n := len(labelledVersions(t, srv, f)); n != 1 {
		t.Fatalf("versions after a retry = %d, want 1", n)
	}
}

func TestKeepVersionRouteRefusals(t *testing.T) {
	srv, f, _ := setupHandlerTest(t)
	good := map[string]string{"html": "<!doctype html><html><body>x</body></html>", "label": "Unsaved typing from 14:02", "key": "k"}

	// Another project's page on a sibling loopback port is same-site, not same-origin.
	if w := keepThroughMux(t, srv, f, good, false); w.Code == 200 {
		t.Fatalf("a keep from another origin was accepted: %q", w.Body.String())
	}
	for name, body := range map[string]map[string]string{
		"no html":        {"html": "just text", "label": "l", "key": "k"},
		"no key":         {"html": good["html"], "label": "l", "key": ""},
		"two-line label": {"html": good["html"], "label": "a\nb", "key": "k"},
	} {
		if w := keepThroughMux(t, srv, f, body, true); w.Code != 400 {
			t.Errorf("%s: got %d, want 400 (%q)", name, w.Code, w.Body.String())
		}
	}
	if n := len(labelledVersions(t, srv, f)); n != 0 {
		t.Fatalf("a refused keep stored %d versions", n)
	}
}

// Discovery names the route, so a page never builds it.
func TestKeepVersionRouteIsNamedInDiscovery(t *testing.T) {
	srv, f, _ := setupHandlerTest(t)
	w := getThroughMux(t, srv, "/_/meta/"+f.Token)
	var out struct {
		Document struct {
			KeepVersion *struct {
				Href string `json:"href"`
			} `json:"keepVersion"`
		} `json:"document"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &out); err != nil {
		t.Fatal(err)
	}
	if out.Document.KeepVersion == nil || out.Document.KeepVersion.Href != "/_/versions/"+f.Token+"/keep" {
		t.Fatalf("keepVersion = %+v in %q", out.Document.KeepVersion, w.Body.String())
	}
}
