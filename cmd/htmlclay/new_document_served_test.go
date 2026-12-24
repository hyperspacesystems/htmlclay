package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/panphora/htmlclay/internal/platform"
	"github.com/panphora/htmlclay/internal/tier"
)

// In a served folder the blank copy lands beside its source and opens at the
// folder's own address, and a download nobody allowed still makes none. Bug
// that fails it: giving the copy a site of its own, which a served file refuses.
func TestNewDocumentInAServedFolder(t *testing.T) {
	a := newTestApp(t, evalTempHome(t))
	if err := a.tierStore().SetDeveloper(false); err != nil {
		t.Fatal(err)
	}
	folder := filepath.Join(a.rt.home, "docs")
	mine, stranger := filepath.Join(folder, "list.html"), filepath.Join(folder, "shared.htmlclay")
	writeTestFile(t, mine, tierTestPage)
	writeTestFile(t, stranger, tierTestPage)
	madeHere(t, a, mine)
	downloadedHere(t, a, stranger)
	folder = real(t, folder)
	entry, err := a.rt.cfg.AddServedFolder(folder, platform.DirIdentity(folder), "docs")
	if err != nil {
		t.Fatal(err)
	}

	blank := strings.Replace(tierTestPage, "<p>Old</p>", "<p></p>", 1)
	href, refusal, err := a.servedNewDocument(filepath.Join(folder, "list.html"), []byte(blank))
	if err != nil || refusal != "" {
		t.Fatalf("new document in a served folder: refusal %q, %v", refusal, err)
	}
	if want := a.servedAddress(entry) + "/list-new.html"; href != want {
		t.Fatalf("it opens at %q, want %q", href, want)
	}
	made := filepath.Join(folder, "list-new.html")
	if got, err := os.ReadFile(made); err != nil || string(got) != blank {
		t.Fatalf("list-new.html holds %q (%v)", got, err)
	}
	if v := a.tierOf(made); v.Tier != tier.Mine {
		t.Fatalf("a blank copy of the person's own document is %s %s", v.Tier, v.Reason)
	}

	if _, refusal, err := a.servedNewDocument(filepath.Join(folder, "shared.htmlclay"), []byte(blank)); err != nil || refusal != newDocumentAllowFirst {
		t.Fatalf("a download nobody allowed: refusal %q, %v", refusal, err)
	}
	if _, err := os.Stat(filepath.Join(folder, "shared-new.htmlclay")); err == nil {
		t.Fatal("the refused copy was written")
	}
}
