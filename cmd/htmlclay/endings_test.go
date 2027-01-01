package main

import (
	"net/http"
	"os"
	"path/filepath"
	"testing"

	"github.com/panphora/htmlclay/internal/tier"
	"github.com/panphora/htmlclay/internal/versions"
)

const endingTestPage = `<!DOCTYPE html><html htmlclayid="3f2504e0-4f89-41d3-9a0c-0305e82c3301"><head><title>Notes</title></head><body><p>x</p></body></html>`

// Sam renames notes.htmlclay to notes.hyperclay in Finder. The open tab reloads the old
// address, the page's versions are still its versions, and it is still Sam's own page.
func TestAPageKeepsEverythingWhenItsEndingChanges(t *testing.T) {
	home := real(t, t.TempDir())
	before, after := filepath.Join(home, "proj", "notes.htmlclay"), filepath.Join(home, "proj", "notes.hyperclay")
	writeTestFile(t, before, endingTestPage)
	a := newTestApp(t, home)
	madeHere(t, a, before)
	if err := a.trustFolderOnlyForTest(filepath.Dir(before)); err != nil {
		t.Fatal(err)
	}
	s, _ := a.openForTest(t, before)
	old := s.url(filepath.Join("proj", "notes.htmlclay"))
	if code, body := fetchNav(t, old); code != http.StatusOK || !tokenAttrRe.MatchString(body) {
		t.Fatalf("before the rename: %d", code)
	}
	key := versions.Key(before, []byte(endingTestPage))

	if err := os.Rename(before, after); err != nil {
		t.Fatal(err)
	}
	if code, body := fetchNav(t, old); code != http.StatusOK || !tokenAttrRe.MatchString(body) {
		t.Errorf("the old address = %d, with a way to save %v", code, tokenAttrRe.MatchString(body))
	}
	if code, _ := fetchAsSubresource(t, old); code != http.StatusNotFound {
		t.Errorf("a page's own read of the old address = %d, want 404", code)
	}
	if got := versions.Key(after, []byte(endingTestPage)); got != key {
		t.Errorf("its versions are under %q, want %q", got, key)
	}
	if v := a.tierOf(after); v.Tier != tier.Mine {
		t.Errorf("it is %s %s, want the person's own", v.Tier, v.Reason)
	}
}

func TestAnOldAddressInAServedFolderGoesToTheNewEnding(t *testing.T) {
	home := real(t, t.TempDir())
	folder := filepath.Join(home, "site")
	writeTestFile(t, filepath.Join(folder, "my notes.hyperclay"), endingTestPage)
	writeTestFile(t, filepath.Join(folder, "old.htmlclay"), endingTestPage)
	a := newServedTestApp(t, home, t.TempDir())
	entry, refusal, err := a.serveFolderNamed(folder, "")
	if err != nil || refusal != nil {
		t.Fatalf("serving: %+v, %v", refusal, err)
	}
	host := a.servedAddress(entry)[len("http://"):]
	for path, want := range map[string]string{
		"/my%20notes.htmlclay?a=1":     "/my%20notes.hyperclay?a=1",
		"/my%20notes.htmlclay/today/x": "/my%20notes.hyperclay/today/x",
		"/old.hyperclay":               "/old.htmlclay",
	} {
		rec := servedRequest(t, a, http.MethodGet, host, path, "", nestedNav)
		if rec.Code != http.StatusFound || rec.Header().Get("Location") != want {
			t.Errorf("GET %s = %d %q, want 302 to %q", path, rec.Code, rec.Header().Get("Location"), want)
		}
	}
	for path, headers := range map[string]map[string]string{
		"/my%20notes.htmlclay": {"Sec-Fetch-Dest": "empty"},
		"/my%20notes.html":     nestedNav,
		"/gone.htmlclay":       nestedNav,
	} {
		if rec := servedRequest(t, a, http.MethodGet, host, path, "", headers); rec.Code != http.StatusNotFound {
			t.Errorf("GET %s = %d, want 404", path, rec.Code)
		}
	}
	if rec := servedRequest(t, a, http.MethodGet, host, "/my%20notes.hyperclay", "", nestedNav); rec.Code != http.StatusOK || rec.Header().Get("Content-Type") != "text/html; charset=utf-8" {
		t.Errorf("the page itself = %d %q", rec.Code, rec.Header().Get("Content-Type"))
	}
}

func TestANewFileTakesNoNameAPageAlreadyHas(t *testing.T) {
	dir := t.TempDir()
	for _, name := range []string{"timer.htmlclay", "timer-2.html"} {
		writeTestFile(t, filepath.Join(dir, name), "x")
	}
	path, err := createFreeDocument(dir, numberedName("timer", "-", ".hyperclay"), []byte("new"))
	if err != nil || filepath.Base(path) != "timer-3.hyperclay" {
		t.Fatalf("made %q, %v, want timer-3.hyperclay", path, err)
	}
}

func TestTheWelcomeExampleKeepsTheNameItHas(t *testing.T) {
	a := newTestApp(t, real(t, t.TempDir()))
	examples := filepath.Join(a.appDataDir(), "examples")
	path, err := a.welcomeExamplePath()
	if err != nil || path != filepath.Join(examples, "welcome.hyperclay") || !fileExists(path) {
		t.Fatalf("a new welcome example is %q, %v", path, err)
	}
	earlier := filepath.Join(examples, "welcome.htmlclay")
	if err := os.Rename(path, earlier); err != nil {
		t.Fatal(err)
	}
	if path, err := a.welcomeExamplePath(); err != nil || path != earlier || fileExists(filepath.Join(examples, "welcome.hyperclay")) {
		t.Fatalf("with an earlier one it is %q, %v", path, err)
	}
}
