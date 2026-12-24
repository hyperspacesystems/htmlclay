//go:build darwin || linux

package main

import (
	"net/http"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/panphora/htmlclay/internal/platform"
	"github.com/panphora/htmlclay/internal/testutil"
)

// Catches: a page out of the browser's downloads that keeps nothing, or one that counts as the person's own after a vote.
func TestArtifactOutOfTheDownloads(t *testing.T) {
	serviceRepoTarget(t)
	home := evalTempHome(t)
	path := filepath.Join(home, "Downloads", "lunch.html")
	writeTestFile(t, path, artifactPage("Lunch"))
	markDownloaded(t, path)
	a := openArtifactByItself(t, home, nil)
	if !a.stranger(path) {
		t.Fatal("a downloaded page counts as the person's own")
	}
	a.shown(t)
	_, closeAna := a.listen(t, "ana")
	a.vote(t, "ana", "ann")
	closeAna()
	within(t, 3*time.Second, "the vote never reached the file", func() bool { return holds(a.file(t), "ann") })
	if !a.stranger(path) || !platform.Downloaded(path) {
		t.Fatal("a downloaded page counts as the person's own after a vote")
	}
}

// Catches: a downloaded page in a served folder that nobody asks about when it is opened from the file list, that stays
// without its scripts after the person allowed it, or that has to be allowed again after its first vote.
func TestArtifactAllowedInItsFolder(t *testing.T) {
	serviceRepoTarget(t)
	home := evalTempHome(t)
	dir := filepath.Join(home, "team")
	path := filepath.Join(dir, "lunch.html")
	writeTestFile(t, path, artifactPage("Lunch"))
	markDownloaded(t, path)
	a := openArtifacts(t, home, dir, t.TempDir())
	asked, opened := make(chan string, 8), make(chan string, 8)
	a.rt.confirmDocument = func(title, _ string, _ platform.ConfirmLabels) (platform.ConfirmChoice, error) {
		asked <- title
		return platform.ConfirmAllowOnce, nil
	}
	a.rt.launchBrowser = func(target string) error {
		opened <- target
		return nil
	}
	scriptsOff := func() bool {
		rec := servedRequest(t, a.app, http.MethodGet, a.host, "/lunch.html", "", map[string]string{"Sec-Fetch-Dest": "document", "Sec-Fetch-Mode": "navigate"})
		return rec.Header().Get("Content-Security-Policy") == "sandbox"
	}
	if !scriptsOff() {
		t.Fatal("a downloaded page ran at the folder's address before anybody allowed it")
	}
	if title := testutil.Receive(t, 10*time.Second, "the question about the page", asked); !strings.Contains(title, "lunch.html") {
		t.Fatalf("the question is %q, want one about lunch.html", title)
	}
	if target := testutil.Receive(t, 10*time.Second, "the page opening again", opened); target != a.url {
		t.Fatalf("after Allow %q opened, want %q", target, a.url)
	}
	if scriptsOff() {
		t.Fatal("the page stays without its scripts after the person allowed it")
	}
	a.voted(t, "ana", "ann")
	if scriptsOff() {
		t.Fatal("the page has to be allowed again after its first vote")
	}
	writeTestFile(t, path, strings.Replace(a.file(t), "const user", "steal();\nconst user", 1))
	framed := servedRequest(t, a.app, http.MethodGet, a.host, "/lunch.html?workspace-frame=1", "", map[string]string{"Sec-Fetch-Dest": "iframe", "Sec-Fetch-Mode": "navigate", "Sec-Fetch-Site": "same-site"})
	if policies := framed.Header().Values("Content-Security-Policy"); !slices.Contains(policies, "sandbox") {
		t.Fatalf("a page whose code changed runs in the dashboard without a new question: %d %q", framed.Code, policies)
	}
	testutil.Receive(t, 10*time.Second, "the question about the new code, in the dashboard", asked)
}
