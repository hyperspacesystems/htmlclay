package htmlfileapps

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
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
	want := "script-src 'unsafe-inline' 'unsafe-eval' 'wasm-unsafe-eval' data: " + origin + "/_/clayjs/ " +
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

// TestFilterAppScriptsAndScriptCache guards C4.4's script filtering and copy
// projection: sibling scripts under the app's reachable folder and Hyperclay Desktop's
// /_/appscript/<key>.js copies leave UnpinnedV2 and join ScriptPolicy, while
// paths above reachPrefix, /_/ routes, module scripts, and saved disk bytes
// stay protected. Bug that fails it: leaving sibling scripts in UnpinnedV2 or
// rewriting <script type="module">.
func TestFilterAppScriptsAndScriptCache(t *testing.T) {
	key := ScriptCacheKey("https://cdn.example/chart.js")
	copyPath := AppScriptPrefix + key + ".js"
	set := codeset.Set{
		UnpinnedV2: []string{
			"./helper.js",
			"sub/util.js?v=1",
			"../outside.js",
			"/_/other/evil.js",
			copyPath,
			"/_/appscript/not-a-valid-key.js",
			"https://cdn.example/mod.mjs",
		},
	}
	unpinned, allowed := FilterAppScripts(set, testDocumentURL, "/folder/")
	wantUnpinned := []string{
		"../outside.js",
		"/_/other/evil.js",
		"/_/appscript/not-a-valid-key.js",
		"https://cdn.example/mod.mjs",
	}
	if !slices.Equal(unpinned, wantUnpinned) {
		t.Fatalf("unpinned = %q, want %q", unpinned, wantUnpinned)
	}
	wantAllowed := []string{"./helper.js", "sub/util.js?v=1", copyPath}
	if !slices.Equal(allowed, wantAllowed) {
		t.Fatalf("allowed = %q, want %q", allowed, wantAllowed)
	}
	pol := ScriptPolicy(testDocumentURL, allowed, "/folder/")
	polTokens := strings.Fields(strings.Split(pol, ";")[0])
	for _, must := range []string{
		"http://notes.htmlclay.localhost:1212/folder/",
		"http://notes.htmlclay.localhost:1212/folder/helper.js",
		"http://notes.htmlclay.localhost:1212/folder/sub/util.js",
		"http://notes.htmlclay.localhost:1212" + copyPath,
	} {
		if !slices.Contains(polTokens, must) {
			t.Fatalf("ScriptPolicy %q missing token %q", pol, must)
		}
	}
	if bad := ScriptPolicy(testDocumentURL, nil, "/_/", "/folder/../other/"); strings.Contains(bad, "/_/ ") || strings.Contains(bad, "other") {
		t.Fatalf("ScriptPolicy allowed unsafe reach prefix: %q", bad)
	}

	cfgDir := t.TempDir()
	meta1, err := WriteCachedScriptOnce(cfgDir, key, "https://cdn.example/chart.js", []byte("window.V = 1;\n"))
	if err != nil {
		t.Fatal(err)
	}
	meta2, err := WriteCachedScriptOnce(cfgDir, key, "https://cdn.example/chart.js", []byte("window.V = 2;\n"))
	if err != nil {
		t.Fatal(err)
	}
	if meta2.SHA256 != meta1.SHA256 {
		t.Fatalf("second write changed SHA256 from %s to %s", meta1.SHA256, meta2.SHA256)
	}
	gotBody, _, ok := ReadCachedScript(cfgDir, key)
	if !ok || string(gotBody) != "window.V = 1;\n" {
		t.Fatalf("cached body = %q (ok=%v), want original V=1", gotBody, ok)
	}

	srcHTML := []byte("<!DOCTYPE html><html><head>\n" +
		`<script defer src="https://cdn.example/chart.js"></script>` + "\n" +
		`<script src="http://insecure.example/plain.js"></script>` + "\n" +
		`<script type="module" src="https://cdn.example/app.mjs"></script>` + "\n" +
		`<script src="https://cdn.example/pinned.js" integrity="sha384-abc"></script>` + "\n" +
		"</head><body><p>Keep exact bytes</p></body></html>")
	projected := ProjectOutsideScripts(srcHTML, func(rawURL string) (string, bool) {
		if rawURL == "https://cdn.example/chart.js" {
			return copyPath, true
		}
		t.Fatalf("unexpected resolve(%q)", rawURL)
		return "", false
	})
	if !strings.Contains(string(projected), copyPath) {
		t.Fatalf("projected HTML missing %s:\n%s", copyPath, projected)
	}
	if !strings.Contains(string(projected), `src="http://insecure.example/plain.js"`) {
		t.Fatalf("cleartext http script was modified:\n%s", projected)
	}
	if !strings.Contains(string(projected), `type="module" src="https://cdn.example/app.mjs"`) {
		t.Fatalf("module script was modified:\n%s", projected)
	}
	restored := RestoreOutsideScripts(projected, "")
	if string(restored) != string(srcHTML) {
		t.Fatalf("restored HTML =\n%s\nwant exact\n%s", restored, srcHTML)
	}

	// Browser-serialized absolute URL with relative runtime-url restores authored URL.
	absProjected := strings.Replace(string(projected), `src="`+copyPath+`"`, `src="http://app.localhost:1212`+copyPath+`"`, 1)
	if got := string(RestoreOutsideScripts([]byte(absProjected), "")); got != string(srcHTML) {
		t.Fatalf("restored absolute projected HTML =\n%s\nwant exact\n%s", got, srcHTML)
	}
	// Cache fallback restores when data-clay-* attributes were stripped.
	bare := []byte(`<script src="` + copyPath + `"></script>`)
	if got := string(RestoreOutsideScripts(bare, cfgDir)); got != `<script src="https://cdn.example/chart.js"></script>` {
		t.Fatalf("cache-fallback restore = %q", got)
	}

	// ServeCachedScript refuses cross-origin / same-site fetches.
	for _, sfs := range []string{"same-site", "cross-site"} {
		req := httptest.NewRequest(http.MethodGet, "http://app.localhost:1212"+copyPath, nil)
		req.Host = "app.localhost:1212"
		req.Header.Set("Sec-Fetch-Site", sfs)
		rec := httptest.NewRecorder()
		ServeCachedScript(rec, req, cfgDir)
		if rec.Code != http.StatusForbidden {
			t.Fatalf("ServeCachedScript with Sec-Fetch-Site=%s returned %d, want 403", sfs, rec.Code)
		}
	}
	sameReq := httptest.NewRequest(http.MethodGet, "http://app.localhost:1212"+copyPath, nil)
	sameReq.Host = "app.localhost:1212"
	sameReq.Header.Set("Sec-Fetch-Site", "same-origin")
	sameRec := httptest.NewRecorder()
	ServeCachedScript(sameRec, sameReq, cfgDir)
	if sameRec.Code != http.StatusOK || sameRec.Body.String() != "window.V = 1;\n" {
		t.Fatalf("ServeCachedScript same-origin = %d %q", sameRec.Code, sameRec.Body.String())
	}

	// Tampered cached script file fails SHA-256 verification on read.
	if err := os.WriteFile(filepath.Join(scriptsDir(cfgDir), key+".js"), []byte("window.TAMPERED = 1;"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, _, ok := ReadCachedScript(cfgDir, key); ok {
		t.Fatal("ReadCachedScript accepted a tampered script file whose SHA-256 did not match metadata")
	}
}
