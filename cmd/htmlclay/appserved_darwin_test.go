//go:build darwin

package main

import (
	"os"
	"testing"

	"github.com/panphora/htmlclay/internal/codeset"
)

// appServed names the code of the stored bytes, but only for a file an installed
// app opens. Bug that fails it: minting a nonce for any file.
func TestAppServedRecordsTheStoredCode(t *testing.T) {
	a, doc, _ := docAppsTestApp(t)
	html := []byte(`<!DOCTYPE html><html><head><title>Timer</title><script type="text/x-clay-app">{"can":["files"]}</script></head><body></body></html>`)
	if err := os.WriteFile(doc, html, 0o644); err != nil {
		t.Fatal(err)
	}
	if nonce := a.appServed(doc, html); nonce != "" {
		t.Fatalf("a file with no app got the nonce %q", nonce)
	}
	go answerInstall(t, a, installAnswerInstall)
	if err := a.installDocumentApp(doc); err != nil {
		t.Fatal(err)
	}
	nonce := a.appServed(doc, html)
	if nonce == "" {
		t.Fatal("an installed app's file got no nonce")
	}
	loaded, ok := a.docApps.served.Claim(nonce, canonicalPath(doc))
	if !ok {
		t.Fatal("the nonce did not claim for its own file")
	}
	set, err := codeset.Of(html)
	if err != nil {
		t.Fatal(err)
	}
	if loaded.Hash != set.Hash {
		t.Fatalf("loaded hash %q, want the stored bytes' %q", loaded.Hash, set.Hash)
	}
	if len(loaded.Can) != 1 || loaded.Can[0] != "files" {
		t.Fatalf("loaded powers = %v, want files", loaded.Can)
	}
}
