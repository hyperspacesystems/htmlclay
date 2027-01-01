//go:build darwin || linux

package main

import (
	"os"
	"slices"
	"testing"

	"github.com/panphora/htmlclay/internal/clayruntime"
	"github.com/panphora/htmlclay/internal/codeset"
	"github.com/panphora/htmlclay/internal/htmlfileapps"
	"github.com/panphora/htmlclay/internal/mirror"
)

// testAppDocumentURL is the address an app window loads a test file from.
const testAppDocumentURL = "http://127.0.0.1:1212/timer.htmlclay"

// appServed names the code of the stored bytes, but only for a file an installed
// app opens. Bug that fails it: minting a nonce for any file.
func TestAppServedRecordsTheStoredCode(t *testing.T) {
	a, doc, _ := htmlFileAppsTestApp(t)
	html := []byte(`<!DOCTYPE html><html><head><title>Timer</title><script type="text/x-clay-app">{"can":["files"]}</script></head><body></body></html>`)
	if err := os.WriteFile(doc, html, 0o644); err != nil {
		t.Fatal(err)
	}
	if nonce, _ := a.appServed(doc, html, html, testAppDocumentURL); nonce != "" {
		t.Fatalf("a file with no app got the nonce %q", nonce)
	}
	go answerInstall(t, a, installAnswerInstall)
	if err := a.installHTMLFileApp(doc); err != nil {
		t.Fatal(err)
	}
	nonce, _ := a.appServed(doc, html, html, testAppDocumentURL)
	if nonce == "" {
		t.Fatal("an installed app's file got no nonce")
	}
	loaded, ok := a.htmlFileApps.served.Claim(nonce, canonicalPath(doc))
	if !ok {
		t.Fatal("the nonce did not claim for its own file")
	}
	set, err := codeset.Of(html)
	if err != nil {
		t.Fatal(err)
	}
	if loaded.Hash != set.HashV2 {
		t.Fatalf("loaded hash %q, want the stored bytes' %q", loaded.Hash, set.HashV2)
	}
	if len(loaded.Can) != 1 || loaded.Can[0] != "files" {
		t.Fatalf("loaded powers = %v, want files", loaded.Can)
	}
}

// projectForTest is what the server serves: the stored bytes rewritten onto
// this host's own copy of ClayJS.
func projectForTest(t *testing.T, html []byte) []byte {
	t.Helper()
	p := clayruntime.ProjectRuntimeHTML(html, clayruntime.Options{
		Releases: clayruntime.Releases, SelectedVersion: clayruntime.Selected, DocumentURL: testAppDocumentURL,
	})
	return []byte(p.HTML)
}

// fullAccessPage is an installed app's file that declares full access and loads
// ClayJS from Hyperclay Desktop's site and a pinned CDN script.
func fullAccessPage(clayjs string) []byte {
	return []byte(`<!DOCTYPE html><html><head><title>Timer</title>
<script type="text/x-clay-app">{"can":["full-access"]}</script>
<script src="` + clayjs + `"></script>
<script src="https://cdn.example/lib@1.2.3/lib.min.js" integrity="sha384-M8gx3J0H0ao8Clg1uKUUs7B6EXNv4PQPWS0lmB0JvX2wLnw6m2uQ0Gm0UYfWrZVf"></script>
</head><body></body></html>`)
}

// TestFullAccessWindowGetsThePolicy: a full-access app window's loaded code is
// judged from the bytes it actually gets, so a ClayJS address the host rewrote
// is not unpinned, and the policy it gets names exactly the pinned CDN script.
// Bug that fails it: appServed reading the stored bytes for the window's code
// set, so the clayjs.com tag counts as unpinned and full access is refused for
// every ClayJS app.
func TestFullAccessWindowGetsThePolicy(t *testing.T) {
	a, doc, _ := htmlFileAppsTestApp(t)
	html := fullAccessPage("https://clayjs.com/v1/clay.js")
	if err := os.WriteFile(doc, html, 0o644); err != nil {
		t.Fatal(err)
	}
	go answerInstall(t, a, installAnswerInstall)
	if err := a.installHTMLFileApp(doc); err != nil {
		t.Fatal(err)
	}
	served := projectForTest(t, html)
	nonce, policy := a.appServed(doc, html, served, testAppDocumentURL)
	if nonce == "" {
		t.Fatal("the app window got no nonce")
	}
	want := htmlfileapps.ScriptPolicy(testAppDocumentURL, []string{"https://cdn.example/lib@1.2.3/lib.min.js"})
	if policy != want {
		t.Fatalf("policy =\n%q\nwant\n%q", policy, want)
	}
	loaded, ok := a.htmlFileApps.served.Claim(nonce, canonicalPath(doc))
	if !ok {
		t.Fatal("the nonce did not claim for its own file")
	}
	if len(loaded.Unpinned) != 0 {
		t.Fatalf("the loaded code is unpinned: %q", loaded.Unpinned)
	}
	if !slices.Contains(loaded.Can, "full-access") {
		t.Fatalf("loaded powers = %v, want full-access", loaded.Can)
	}
}

// TestFullAccessWindowWithOfflineCopiesKeepsTheBootTagOutOfUnpinned: offline
// copies put the host's boot script into the window's bytes, and that address
// is not an unpinned script. Guards A2. Bug that fails it: the boot tag counted
// as unpinned, so full access is refused for every file with offline copies on.
func TestFullAccessWindowWithOfflineCopiesKeepsTheBootTagOutOfUnpinned(t *testing.T) {
	a, doc, _ := htmlFileAppsTestApp(t)
	html := fullAccessPage("https://clayjs.com/v1/clay.js")
	if err := os.WriteFile(doc, html, 0o644); err != nil {
		t.Fatal(err)
	}
	go answerInstall(t, a, installAnswerInstall)
	if err := a.installHTMLFileApp(doc); err != nil {
		t.Fatal(err)
	}
	served := mirror.Inject(projectForTest(t, html))
	nonce, policy := a.appServed(doc, html, served, testAppDocumentURL)
	if nonce == "" || policy == "" {
		t.Fatalf("the app window got nonce %q and policy %q", nonce, policy)
	}
	loaded, ok := a.htmlFileApps.served.Claim(nonce, canonicalPath(doc))
	if !ok {
		t.Fatal("the nonce did not claim for its own file")
	}
	if !slices.Contains(loaded.Can, "full-access") {
		t.Fatalf("loaded powers = %v, want full-access", loaded.Can)
	}
	if len(loaded.Unpinned) != 0 {
		t.Fatalf("the boot tag counts as unpinned: %q", loaded.Unpinned)
	}
}

// TestFullAccessUnpinnedWhenTheHostCannotServeThatClayJS: a ClayJS version this
// build does not carry is left as clayjs.com, and the policy does not list that
// site, so full access is refused. Guards D8. Bug that fails it: AppUnpinned
// reading only the code set's unpinned list, never its excused one.
func TestFullAccessUnpinnedWhenTheHostCannotServeThatClayJS(t *testing.T) {
	a, doc, _ := htmlFileAppsTestApp(t)
	html := fullAccessPage("https://clayjs.com/9.99.999/clay.js")
	if err := os.WriteFile(doc, html, 0o644); err != nil {
		t.Fatal(err)
	}
	go answerInstall(t, a, installAnswerInstall)
	if err := a.installHTMLFileApp(doc); err != nil {
		t.Fatal(err)
	}
	served := projectForTest(t, html)
	nonce, _ := a.appServed(doc, html, served, testAppDocumentURL)
	loaded, ok := a.htmlFileApps.served.Claim(nonce, canonicalPath(doc))
	if !ok {
		t.Fatal("the nonce did not claim for its own file")
	}
	if !slices.Contains(loaded.Unpinned, "https://clayjs.com/9.99.999/clay.js") {
		t.Fatalf("loaded code is not unpinned: %q", loaded.Unpinned)
	}
}

func TestAppsNeedAndInstalledAppDocument(t *testing.T) {
	if got := appsNeedFor(true, true, false, "linux"); got == "" {
		t.Fatal("appsNeedFor returned empty on Linux without WebKitGTK")
	}
	if got := appsNeedFor(true, true, false, "windows"); got == "" {
		t.Fatal("appsNeedFor returned empty on Windows without WebView2")
	}
	if got := appsNeedFor(true, true, true, "linux"); got != "" {
		t.Fatalf("appsNeedFor = %q when WebKitGTK is present, want empty", got)
	}
	if got := appsNeedFor(false, true, false, "darwin"); got != "" {
		t.Fatalf("appsNeedFor = %q on macOS, want empty", got)
	}

	a, doc, _ := htmlFileAppsTestApp(t)
	html := []byte(`<!DOCTYPE html><html><head><title>Plain</title></head><body></body></html>`)
	if err := os.WriteFile(doc, html, 0o644); err != nil {
		t.Fatal(err)
	}
	if a.isInstalledAppDocument(doc) {
		t.Fatal("uninstalled HTML file reported as installed app")
	}
	go answerInstall(t, a, installAnswerInstall)
	if err := a.installHTMLFileApp(doc); err != nil {
		t.Fatal(err)
	}
	if !a.isInstalledAppDocument(doc) {
		t.Fatal("installed HTML file app was not reported by isInstalledAppDocument")
	}
}
