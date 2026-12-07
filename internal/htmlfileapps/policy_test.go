package htmlfileapps

import (
	"slices"
	"testing"

	"github.com/panphora/htmlclay/internal/codeset"
)

const testDocumentURL = "http://notes.htmlclay.localhost:1212/folder/app.html"

func TestAppUnpinned(t *testing.T) {
	set := codeset.Set{
		Unpinned: []string{
			"/_/clayjs/v1/clay.js",
			"../_/clayjs/x.js",
			"/_/clayjs/../evil.js",
			"/_/clayjs/%2e%2e/evil.js",
			"http://other.htmlclay.localhost:1212/_/clayjs/x.js",
			"./helper.js",
		},
		Excused: []string{"https://clayjs.com/v1/clay.js", "https://hyperclay.com/x.js"},
	}
	want := []string{
		"/_/clayjs/../evil.js",
		"/_/clayjs/%2e%2e/evil.js",
		"http://other.htmlclay.localhost:1212/_/clayjs/x.js",
		"./helper.js",
		"https://clayjs.com/v1/clay.js",
		"https://hyperclay.com/x.js",
	}
	if got := AppUnpinned(set, testDocumentURL); !slices.Equal(got, want) {
		t.Fatalf("AppUnpinned = %q, want %q", got, want)
	}

	offline := codeset.Set{Unpinned: []string{"/_/offline/boot.js"}}
	if got := AppUnpinned(offline, testDocumentURL); len(got) != 0 {
		t.Fatalf("the offline boot script counts as unpinned: %q", got)
	}
	notBoot := codeset.Set{Unpinned: []string{
		"/_/offline/boot.js?x=1",
		"/_/offline/other.js",
		"https://elsewhere.example/_/offline/boot.js",
	}}
	if got := AppUnpinned(notBoot, testDocumentURL); !slices.Equal(got, notBoot.Unpinned) {
		t.Fatalf("AppUnpinned = %q, want %q", got, notBoot.Unpinned)
	}
}

func TestScriptPolicy(t *testing.T) {
	origin := "http://notes.htmlclay.localhost:1212"
	pinned := []string{
		"https://cdn.example/lib@1.2.3/lib.min.js?x=1#y",
		"https://cdn.example/lib@1.2.3/lib.min.js",
		"https://cdn.example/dir/",
		"javascript:alert(1)",
		"https://a.example/x.js;script-src *",
		"https://u:p@a.example/x.js",
	}
	want := "script-src 'unsafe-inline' 'unsafe-eval' 'wasm-unsafe-eval' " + origin + "/_/clayjs/ " +
		origin + "/_/offline/boot.js https://cdn.example/lib@1.2.3/lib.min.js" +
		"; worker-src " + origin + "/_/sync/worker.js " + origin + "/_/sync/data-worker.js " + origin + "/_/offline/sw.js" +
		"; object-src 'none'; base-uri 'self'"
	if got := ScriptPolicy(testDocumentURL, pinned); got != want {
		t.Fatalf("ScriptPolicy =\n%q\nwant\n%q", got, want)
	}
	if got := ScriptPolicy("not a url", pinned); got != "script-src 'none'; object-src 'none'; base-uri 'none'" {
		t.Fatalf("a bad document URL got %q", got)
	}
}
