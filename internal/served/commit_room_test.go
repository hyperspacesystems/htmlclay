package served

import (
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/panphora/htmlclay/internal/specwire"
)

// TestCommitRoomKinds proves the two writes an ordered room makes through the
// control API: both keep the bytes they replace as a version, as a save does,
// and both are refused, with nothing written, when the file is not the version
// the room names as If-Match.
func TestCommitRoomKinds(t *testing.T) {
	first := "<!doctype html>\n<html><body><h1>One</h1></body></html>\n"
	next := "<!doctype html>\n<html><body><h1>Two</h1></body></html>\n"
	versions := func(t *testing.T, baseDir string) int {
		t.Helper()
		entries, err := os.ReadDir(filepath.Join(baseDir, filepath.FromSlash(versionsDirName), "a"))
		if os.IsNotExist(err) {
			return 0
		}
		if err != nil {
			t.Fatal(err)
		}
		return len(entries)
	}
	cases := []struct {
		name    string
		kind    string
		ifMatch string
		kept    bool
	}{
		{"establish", "room-establish", specwire.Etag([]byte(first)), true},
		{"final", "room-final", specwire.Etag([]byte(first)), true},
		{"establish over a moved file", "room-establish", specwire.Etag([]byte("moved")), false},
		{"final over a moved file", "room-final", specwire.Etag([]byte("moved")), false},
		{"establish naming no version", "room-establish", "", false},
		{"final naming no version", "room-final", "", false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			root := controlTestRoot(t, "root-room")
			server := controlTestServer(t, root)
			if err := os.WriteFile(filepath.Join(root.baseDir, "a.html"), []byte(first), 0o644); err != nil {
				t.Fatal(err)
			}
			status, answer := controlJSON(t, server, controlSecret, http.MethodPost, "/v1/commit", map[string]any{
				"opId":    "3333333333333333",
				"root":    "root-room",
				"name":    "a.html",
				"kind":    tc.kind,
				"ifMatch": tc.ifMatch,
				"bytes":   map[string]any{"encoding": "utf8", "data": next},
			})
			if status != http.StatusOK {
				t.Fatalf("status = %d (%v)", status, answer)
			}
			got, err := os.ReadFile(filepath.Join(root.baseDir, "a.html"))
			if err != nil {
				t.Fatal(err)
			}
			if tc.ifMatch != specwire.Etag([]byte(first)) {
				if answer["outcome"] != "refused" || answer["reason"] != "changed" {
					t.Fatalf("answer = %v, want refused/changed", answer)
				}
				if string(got) != first {
					t.Fatalf("a refused room write changed the file to %q", got)
				}
				if n := versions(t, root.baseDir); n != 0 {
					t.Fatalf("a refused room write kept %d versions", n)
				}
				return
			}
			if answer["outcome"] != "committed" {
				t.Fatalf("answer = %v, want committed", answer)
			}
			if !strings.Contains(string(got), "<h1>Two</h1>") {
				t.Fatalf("the file holds %q, not the room's bytes", got)
			}
			if answer["etag"] != specwire.Etag(got) {
				t.Fatalf("etag = %v, want the written bytes' %s", answer["etag"], specwire.Etag(got))
			}
			if n := versions(t, root.baseDir); (n > 0) != tc.kept {
				t.Fatalf("%s kept %d versions, want a version kept: %v", tc.kind, n, tc.kept)
			}
		})
	}
}

// TestCommitEstablishKeepsAnOutsideWrite proves the establishing commit keeps,
// as a version, bytes another program wrote after the room's If-Match was
// judged and before the rename (in a served folder, while the service admits
// the write), as a save does.
//
// Bug that fails it: commitEstablish renames with no read before it, so a text
// editor's save that lands during the admit is replaced and no version holds it.
func TestCommitEstablishKeepsAnOutsideWrite(t *testing.T) {
	first := "<!doctype html>\n<html><body><h1>One</h1></body></html>\n"
	next := "<!doctype html>\n<html><body><h1>Two</h1></body></html>\n"
	outside := "<!doctype html>\n<html><body><h1>Ben's edit</h1></body></html>\n"
	root := controlTestRoot(t, "root-room")
	docPath := filepath.Join(root.baseDir, "a.html")
	if err := os.WriteFile(docPath, []byte(first), 0o644); err != nil {
		t.Fatal(err)
	}
	result, err := root.commit.commit(&commitRequest{
		Kind: "room-establish", Name: "a.html", Bytes: []byte(next), Text: true, IfMatch: specwire.Etag([]byte(first)),
		BeforeRename: func() error { return os.WriteFile(docPath, []byte(outside), 0o644) },
	})
	if err != nil || result.Outcome != "committed" {
		t.Fatalf("establish = %+v, %v, want committed", result, err)
	}
	versions := raceVersions(t, root.baseDir)
	for _, version := range versions {
		if version.body == outside {
			return
		}
	}
	t.Fatalf("the outside write landed before the establishing rename and none of %d versions holds it", len(versions))
}
