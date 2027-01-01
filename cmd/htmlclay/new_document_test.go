package main

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/panphora/htmlclay/internal/server"
	"github.com/panphora/htmlclay/internal/session"
	"github.com/panphora/htmlclay/internal/tier"
)

// A blank copy lands beside its source under a free -new name and keeps the
// source's standing: the person's own document makes another of theirs, a
// download makes another download, and a copy whose code the page changed is
// judged on its own, because the page's script wrote it.
func TestNewDocumentKeepsItsSourcesStanding(t *testing.T) {
	a := newTestApp(t, evalTempHome(t))
	if err := a.tierStore().SetDeveloper(false); err != nil {
		t.Fatal(err)
	}
	folder := filepath.Join(a.rt.home, "notes")
	mine := filepath.Join(folder, "list.html")
	stranger := filepath.Join(folder, "shared.htmlclay")
	writeTestFile(t, mine, tierTestPage)
	writeTestFile(t, stranger, tierTestPage)
	madeHere(t, a, mine)
	downloadedHere(t, a, stranger)
	folder = real(t, folder)

	blank := strings.Replace(tierTestPage, "<p>Old</p>", "<p></p>", 1)
	newDocument := func(source, html, want string) string {
		t.Helper()
		url, err := a.newDocumentForPage(source, session.ViaOsOpen, []byte(html))
		if err != nil {
			t.Fatalf("new document from %s: %v", source, err)
		}
		path := filepath.Join(folder, want)
		got, err := os.ReadFile(path)
		if err != nil || string(got) != html {
			t.Fatalf("%s holds %q (%v), want the page's copy", want, got, err)
		}
		if !strings.HasPrefix(url, "http://") || !strings.HasSuffix(url, "/"+want) {
			t.Fatalf("new document %s serves at %q", want, url)
		}
		return path
	}

	if v := a.tierOf(newDocument(mine, blank, "list-new.html")); v.Tier != tier.Mine {
		t.Fatalf("a blank copy of the person's own document is %s %s", v.Tier, v.Reason)
	}
	newDocument(mine, blank, "list-new-2.html")
	if got, _ := os.ReadFile(mine); string(got) != tierTestPage {
		t.Fatalf("the source changed: %q", got)
	}

	changed := strings.Replace(blank, "</body>", "<script>fetch('/x')</script></body>", 1)
	if v := a.tierOf(newDocument(mine, changed, "list-new-3.html")); v.Tier == tier.Mine {
		t.Fatal("a copy whose code the page changed is recorded as the person's own")
	}

	// A narrowed loose download outside any trusted folder cannot make sibling
	// files even after Allow or TrustPath(..., HowCommand) (Carbon 4).
	if _, err := a.newDocumentForPage(stranger, session.ViaOsOpen, []byte(blank)); !errors.As(err, new(server.ActionRefusal)) {
		t.Fatalf("a stranger nobody allowed made a copy: %v", err)
	}
	v := a.tierOf(stranger)
	if err := a.allowDocument(real(t, stranger), v.Code, ""); err != nil {
		t.Fatal(err)
	}
	if _, err := a.newDocumentForPage(stranger, session.ViaOsOpen, []byte(blank)); !errors.As(err, new(server.ActionRefusal)) {
		t.Fatalf("a narrowed loose download after Allow made a copy: %v", err)
	}
	if err := a.tierStore().TrustPath(real(t, stranger), true, tier.HowCommand); err != nil {
		t.Fatal(err)
	}
	if _, err := a.newDocumentForPage(stranger, session.ViaOsOpen, []byte(blank)); !errors.As(err, new(server.ActionRefusal)) {
		t.Fatalf("a narrowed loose download after HowCommand made a copy: %v", err)
	}
	if _, err := os.Stat(filepath.Join(folder, "shared-new.htmlclay")); err == nil {
		t.Fatal("the refused copy was written")
	}

	// Inside a live trusted folder, a downloaded document still waits for Allow,
	// and once allowed its blank copy stays unknown and downloaded (never minted HowNewDocument).
	trustedDir := filepath.Join(a.rt.home, "trusted")
	if err := os.MkdirAll(trustedDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := a.trustFolderOnlyForTest(trustedDir); err != nil {
		t.Fatal(err)
	}
	trustedStranger := filepath.Join(trustedDir, "shared.htmlclay")
	writeTestFile(t, trustedStranger, tierTestPage)
	downloadedHere(t, a, trustedStranger)
	if _, err := a.newDocumentForPage(trustedStranger, session.ViaOsOpen, []byte(blank)); !errors.As(err, new(server.ActionRefusal)) {
		t.Fatalf("an unallowed download in a trusted folder made a copy: %v", err)
	}
	trustedStrangerReal := real(t, trustedStranger)
	waitFor(t, "the unallowed download question to settle", func() bool {
		a.helperStateMu.Lock()
		defer a.helperStateMu.Unlock()
		return a.documentAsking[trustedStrangerReal] == nil
	})
	tv := a.tierOf(trustedStranger)
	if err := a.allowDocument(trustedStrangerReal, tv.Code, ""); err != nil {
		t.Fatal(err)
	}
	copyURL, err := a.newDocumentForPage(trustedStranger, session.ViaOsOpen, []byte(blank))
	if err != nil {
		t.Fatalf("new document from allowed download in trusted folder: %v", err)
	}
	if !strings.HasSuffix(copyURL, "/shared-new.htmlclay") {
		t.Fatalf("trusted copy url = %q", copyURL)
	}
	trustedCopy := filepath.Join(real(t, trustedDir), "shared-new.htmlclay")
	if cv := a.tierOf(trustedCopy); cv.Tier != tier.Unknown || cv.Reason != tier.ReasonDownloaded {
		t.Fatalf("a blank copy of a download is %s %s, want unknown and downloaded", cv.Tier, cv.Reason)
	}
}
