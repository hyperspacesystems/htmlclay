//go:build darwin || linux

package main

import (
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/panphora/htmlclay/internal/appcore"
	"github.com/panphora/htmlclay/internal/platform"
	"github.com/panphora/htmlclay/internal/testutil"
	"github.com/panphora/htmlclay/internal/tier"
)

// strangerFolder is a served folder with a downloaded page in it, on an app that answers Allow to every question and
// says what it asked and opened.
type strangerFolder struct {
	*artifactApp
	asked, opened chan string
}

var visited = map[string]string{"Sec-Fetch-Dest": "document", "Sec-Fetch-Mode": "navigate", "Sec-Fetch-Site": "none"}

func openStrangerFolder(t *testing.T) *strangerFolder {
	t.Helper()
	serviceRepoTarget(t)
	home := evalTempHome(t)
	dir := filepath.Join(home, "team")
	path := filepath.Join(dir, "lunch.html")
	writeTestFile(t, path, artifactPage("Lunch"))
	markDownloaded(t, path)
	f := &strangerFolder{artifactApp: openArtifacts(t, home, dir, t.TempDir())}
	f.answers()
	return f
}

func (f *strangerFolder) answers() {
	f.asked, f.opened = make(chan string, 32), make(chan string, 32)
	f.rt.confirmDocument = func(title, _ string, _ platform.ConfirmLabels) (platform.ConfirmChoice, error) {
		f.asked <- title
		return platform.ConfirmAllowOnce, nil
	}
	f.rt.launchBrowser = func(target string) error {
		f.opened <- target
		return nil
	}
}

func (f *strangerFolder) policies(t *testing.T, target string, headers map[string]string) []string {
	t.Helper()
	return servedRequest(t, f.app, http.MethodGet, f.host, target, "", headers).Header().Values("Content-Security-Policy")
}

func (f *strangerFolder) scriptsOff(t *testing.T, name string) bool {
	t.Helper()
	return slices.Contains(f.policies(t, "/"+name, visited), "sandbox")
}

func (f *strangerFolder) quiet(t *testing.T, why string) {
	t.Helper()
	select {
	case title := <-f.asked:
		t.Fatalf("%s: it asked %q", why, title)
	case <-time.After(700 * time.Millisecond):
	}
}

// Catches: a downloaded page in a served folder that nobody asks about when a person opens it, that stays without its
// scripts after the person allowed it, or that has to be allowed again after its first vote.
func TestAllowedStrangerRunsInItsFolder(t *testing.T) {
	f := openStrangerFolder(t)
	if !f.scriptsOff(t, "lunch.html") {
		t.Fatal("a downloaded page ran at the folder's address before anybody allowed it")
	}
	if title := testutil.Receive(t, 10*time.Second, "the question about the page", f.asked); !strings.Contains(title, "lunch.html") {
		t.Fatalf("the question is %q, want one about lunch.html", title)
	}
	if target := testutil.Receive(t, 10*time.Second, "the page opening again", f.opened); target != f.url {
		t.Fatalf("after Allow %q opened, want %q", target, f.url)
	}
	if f.scriptsOff(t, "lunch.html") {
		t.Fatal("the page stays without its scripts after the person allowed it")
	}
	f.voted(t, "ana", "ann")
	if f.scriptsOff(t, "lunch.html") {
		t.Fatal("the page has to be allowed again after its first vote")
	}

	writeTestFile(t, f.path, strings.Replace(f.file(t), "const user", "steal();\nconst user", 1))
	dash := openDashboardOver(t, f.app, f.served.DashboardAPI())
	id := f.rt.cfg.ServedFolderList()[0].ID
	if status, body := dash.api(http.MethodGet, "/api/roots/"+url.PathEscape(id)+"/document?path=lunch.html", nil); status != http.StatusOK {
		t.Fatalf("opening the page in the dashboard = %d %s", status, body)
	}
	testutil.Receive(t, 10*time.Second, "the question about the new code, in the dashboard", f.asked)
}

// Catches: a website that brings up the question with a hidden frame, and one that comes up although nobody opened the
// page: a program that fetches it, a read of its source, a page the browser loads ahead of time.
func TestStrangerAsksOnlyWhenAPersonOpensIt(t *testing.T) {
	f := openStrangerFolder(t)
	frame := func(site string) map[string]string {
		return map[string]string{"Sec-Fetch-Dest": "iframe", "Sec-Fetch-Mode": "navigate", "Sec-Fetch-Site": site}
	}
	for name, headers := range map[string]map[string]string{
		"a frame on a website": frame("cross-site"),
		"a frame beside it":    frame("same-site"),
	} {
		if !slices.Contains(f.policies(t, "/lunch.html?workspace-frame=1", headers), "sandbox") {
			t.Fatalf("%s runs the page", name)
		}
		f.quiet(t, name)
	}
	for name, headers := range map[string]map[string]string{
		"curl":           {"Accept": "*/*"},
		"its source":     {"Clay-Source": "1", "Accept": "text/html"},
		"loaded ahead":   {"Sec-Fetch-Dest": "document", "Sec-Fetch-Mode": "navigate", "Sec-Fetch-Site": "none", "Sec-Purpose": "prefetch;prerender"},
		"another page's": {"Sec-Fetch-Dest": "empty", "Sec-Fetch-Mode": "cors", "Sec-Fetch-Site": "same-origin"},
	} {
		if !slices.Contains(f.policies(t, "/lunch.html", headers), "sandbox") {
			t.Fatalf("%s gets the page without its sandbox", name)
		}
		f.quiet(t, name)
	}
}

// Catches: an answer that named a small folder and counts for a bigger one that is served later.
func TestAllowHoldsForTheFolderItNamed(t *testing.T) {
	serviceRepoTarget(t)
	home := evalTempHome(t)
	path := filepath.Join(home, "work", "from-anna", "lunch.html")
	writeTestFile(t, path, artifactPage("Lunch"))
	markDownloaded(t, path)
	a := newServiceTestApp(t, home, t.TempDir())
	f := &strangerFolder{artifactApp: &artifactApp{app: a, host: servedHostName("work", servedTestPort), path: path}}
	f.answers()
	a.askDocument(path, strangerReadProgram)
	testutil.Receive(t, 10*time.Second, "the question about from-anna", f.asked)
	testutil.Eventually(t, 5*time.Second, "the answer", func() bool { return a.tierOf(path).Allowed })
	if got := a.tierOf(path).Folder; filepath.Base(got) != "from-anna" {
		t.Fatalf("the answer is kept for %q, want the folder the question named", got)
	}
	serveThroughDo(t, a, "serve-1", filepath.Join(home, "work"), "work")
	waitForServiceState(t, a, appcore.ServiceRunning, 20*time.Second)
	if !f.scriptsOff(t, "from-anna/lunch.html") {
		t.Fatal("a page allowed for from-anna reads the bigger folder around it")
	}
	testutil.Receive(t, 10*time.Second, "the question about the bigger folder", f.asked)
	testutil.Receive(t, 10*time.Second, "the page opening again", f.opened)
	if f.scriptsOff(t, "from-anna/lunch.html") {
		t.Fatal("the page stays without its scripts after the person allowed it for the bigger folder")
	}
	if err := a.allowDocument(path, a.tierOf(path).Code, ""); err != nil {
		t.Fatal(err)
	}
	if !a.servedStranger(path) {
		t.Fatal("an answer from before the question kept its folder counts for every folder")
	}
}

// Catches: a page whose code HTML Clay cannot read whole, which changes it and runs with the old answer, or which asks a
// question whose Allow does nothing.
func TestPagesAnAllowCannotCover(t *testing.T) {
	f := openStrangerFolder(t)
	wide := []byte{0xff, 0xfe}
	for _, c := range []byte(artifactPage("Wide")) {
		wide = append(wide, c, 0)
	}
	pages := map[string]string{
		"card.xhtml":   `<html xmlns="http://www.w3.org/1999/xhtml"><head><title>x</title></head><body><noscript><script>fine()</script></noscript></body></html>`,
		"card.xml":     `<h:html xmlns:h="http://www.w3.org/1999/xhtml"><h:body><h:script>fine()</h:script></h:body></h:html>`,
		"card.html.gz": "\x1f\x8bfine()",
		"wide.html":    string(wide),
	}
	for name, page := range pages {
		path := filepath.Join(filepath.Dir(f.path), name)
		writeTestFile(t, path, page)
		markDownloaded(t, path)
		if v := f.tierOf(path); v.Code != "" {
			if err := f.allowDocument(path, v.Code, filepath.Dir(path)); err != nil {
				t.Fatal(err)
			}
		}
		if !f.scriptsOff(t, name) {
			t.Errorf("%s runs at the folder's address with an answer that does not end when its code changes", name)
		}
		f.quiet(t, name)
	}
}

// Catches: a browser that brings back its tabs and puts as many questions on top of each other.
func TestStrangersAskInTurn(t *testing.T) {
	f := openStrangerFolder(t)
	var open, most, all atomic.Int32
	f.rt.confirmDocument = func(string, string, platform.ConfirmLabels) (platform.ConfirmChoice, error) {
		most.Store(max(most.Load(), open.Add(1)))
		time.Sleep(50 * time.Millisecond)
		open.Add(-1)
		all.Add(1)
		return platform.ConfirmDeny, nil
	}
	for _, name := range []string{"a.html", "b.html", "c.html", "d.html"} {
		path := filepath.Join(filepath.Dir(f.path), name)
		writeTestFile(t, path, strings.Replace(artifactPage(name), "const user", "// "+name+"\nconst user", 1))
		markDownloaded(t, path)
		f.scriptsOff(t, name)
	}
	testutil.Eventually(t, 10*time.Second, "all four questions", func() bool { return all.Load() == 4 })
	if most.Load() != 1 {
		t.Fatalf("%d questions were open together, want one after the other", most.Load())
	}
}

// Catches: an allowed page without a download mark that stands beside a page with commands while the folder rule, which
// would turn those off, does not see it.
func TestFolderRuleSeesAllowedStrangers(t *testing.T) {
	a, page := pageTestApp(t)
	root := filepath.Dir(page)
	code := func(head string) string {
		return "<!doctype html><html><head>" + head + "</head><body><script>go(" + strings.Repeat("1", len(head)) + ")</script></body></html>"
	}
	broken, unmarked, plain := filepath.Join(root, "broken.html"), filepath.Join(root, "unmarked.html"), filepath.Join(root, "plain.html")
	writeTestFile(t, broken, code(`<meta name="clay-signature" content="v1 key=k1 app=notes version=1.0.0 sig=AAAA">`))
	writeTestFile(t, unmarked, code("<title>u</title>"))
	writeTestFile(t, plain, code(""))
	if err := a.tierStore().SetDeveloper(false); err != nil {
		t.Fatal(err)
	}
	if _, err := a.tierStore().NoteSeen(closedPath(unmarked), true); err != nil {
		t.Fatal(err)
	}
	if v := a.tierOf(plain); v.Tier != tier.Unknown {
		t.Fatalf("%s is %s, want a page nobody vouches for and nobody downloaded", plain, v.Tier)
	}
	for _, path := range []string{broken, unmarked, plain} {
		if err := a.allowDocument(closedPath(path), a.tierOf(path).Code, root); err != nil {
			t.Fatal(err)
		}
	}
	files, complete := a.downloadedPages(root)
	if want := []string{broken, unmarked}; !complete || !slices.Equal(files, want) {
		t.Fatalf("the folder rule counts %v, want %v", files, want)
	}
	if err := a.trustDocument(broken, "answer"); err != nil {
		t.Fatal(err)
	}
	if files, _ := a.downloadedPages(root); !slices.Equal(files, []string{unmarked}) {
		t.Fatalf("after This File Is Mine the folder rule counts %v, want only %s", files, unmarked)
	}
	_ = os.Remove(unmarked)
}
