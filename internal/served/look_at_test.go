package served

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/panphora/htmlclay/internal/served/assets"
)

// nestedHost serves a folder and a folder inside it, the inner one first. Nothing reports changes in them.
func nestedHost(t *testing.T, heard func(absPath string, data []byte)) (*Host, http.Handler, string) {
	t.Helper()
	outer, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	watcherWrite(t, outer, "apps/calc.htmlclay", "<!DOCTYPE html><html><body><p>one</p></body></html>")
	host := NewHost(Options{
		Assets:          assets.ProductFS(),
		CompileTailwind: func(string) (string, error) { return "", nil },
		OnExternalWrite: heard,
	})
	t.Cleanup(host.Close)
	if _, err := host.AddRoot(RootSpec{ID: "inner", Path: filepath.Join(outer, "apps"), PublicHost: "apps.htmlclay.localhost:1212"}); err != nil {
		t.Fatal(err)
	}
	handler, err := host.AddRoot(RootSpec{ID: "outer", Path: outer, PublicHost: guardV2Host})
	if err != nil {
		t.Fatal(err)
	}
	for _, root := range host.roots {
		root.control.watcher.openSource = func() (treeSource, error) { return &testTreeSource{}, nil }
	}
	return host, handler, outer
}

// An installed app's own watch hears of an edit before the served folder does. Catches: the folder is not looked at, so its
// open tabs and the dashboard show the edit at the next full check; or the app is told of the edit once more for each
// folder that serves the page; or an edit after it is taken for the one that was told.
func TestLookAtHasTheServedFoldersShowAnEdit(t *testing.T) {
	heard := make(chan string, 8)
	host, _, dir := nestedHost(t, func(absPath string, data []byte) { heard <- filepath.Base(absPath) + " " + string(data) })
	path := filepath.Join(dir, "apps", "calc.htmlclay")
	host.Start()

	next := []byte("<!DOCTYPE html><html><body><p>two, and longer</p></body></html>")
	watcherWrite(t, dir, "apps/calc.htmlclay", string(next))
	time.Sleep(2 * watchStability)
	shown := func() (folders int) {
		for _, root := range host.roots {
			for _, rel := range []string{"calc.htmlclay", "apps/calc.htmlclay"} {
				if hostRingHas(t, root.control.events, rel, "change") {
					folders++
				}
			}
		}
		return folders
	}
	if shown() != 0 {
		t.Fatal("the edit was found with nobody asking")
	}
	host.LookAt(path, next)
	for deadline := time.Now().Add(10 * time.Second); shown() < 2; time.Sleep(20 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatalf("%d of the 2 folders that serve the page show the edit", shown())
		}
	}
	select {
	case got := <-heard:
		t.Fatalf("the app was told again: %s", got)
	case <-time.After(2 * watchStability):
	}

	host.LookAt(path, next)
	watcherWrite(t, dir, "apps/calc.htmlclay", "<!DOCTYPE html><html><body><p>three, and longer still</p></body></html>")
	host.LookAt(path, next)
	for range 2 {
		select {
		case got := <-heard:
			if !strings.Contains(got, "three") {
				t.Fatalf("heard %q", got)
			}
		case <-time.After(10 * time.Second):
			t.Fatal("an edit right after the one that was told was not heard from both folders")
		}
	}

	for _, other := range []string{filepath.Join(dir, "notes.txt"), filepath.Join(dir, ".git", "page.html"), filepath.Join(filepath.Dir(dir), "page.html")} {
		host.LookAt(other, next)
	}
}

// Catches: an edit in a served folder does not move what its list says of itself, so the page is not copied for offline use.
func TestListStandsUntilSomethingChanges(t *testing.T) {
	host, _, dir := nestedHost(t, nil)
	host.Start()
	inner := filepath.Join(dir, "apps")
	before := host.ListStands(dir)
	if before == "" || before != host.ListStands(dir) || host.ListStands(inner) == "" {
		t.Fatalf("the list stands at %q, then %q", before, host.ListStands(dir))
	}
	if at := host.ListStands(filepath.Dir(dir)); at != "" {
		t.Fatalf("a folder that is not served stands at %q", at)
	}
	path := filepath.Join(inner, "calc.htmlclay")
	watcherWrite(t, inner, "calc.htmlclay", "<!DOCTYPE html><html><body><p>two, and longer</p></body></html>")
	host.LookAt(path, nil)
	for deadline := time.Now().Add(10 * time.Second); ; time.Sleep(20 * time.Millisecond) {
		if at := host.ListStands(dir); at != "" && at != before {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("the list did not move after an edit")
		}
	}
}

// A program replaces the page of an installed app with one of the same length and time, as cp -p does, while a tab shows it.
// Catches: what the app heard counts as what the tab shows, so the tab keeps the old page and saves over the new one.
func TestLookAtTellsTheTabsOfAPageWithTheSameTime(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("a folder listing on Windows carries no change time")
	}
	heard := make(chan string, 8)
	host, handler, dir := nestedHost(t, func(_ string, data []byte) { heard <- string(data) })
	get := httptest.NewRequest(http.MethodGet, "http://"+guardV2Host+"/apps/calc.htmlclay", nil)
	get.Host = guardV2Host
	handler.ServeHTTP(httptest.NewRecorder(), get)
	told := make(chan string, 8)
	for _, root := range host.roots {
		if observe := root.control.watcher.observe; root.baseDir == dir {
			root.control.watcher.observe = func(event, rel string) {
				observe(event, rel)
				told <- event + " " + rel
			}
		}
	}
	host.Start()

	path := filepath.Join(dir, "apps", "calc.htmlclay")
	before, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	next := []byte("<!DOCTYPE html><html><body><p>two</p></body></html>")
	watcherWrite(t, dir, "apps/calc.htmlclay", string(next))
	if err := os.Chtimes(path, before.ModTime(), before.ModTime()); err != nil {
		t.Fatal(err)
	}
	host.LookAt(path, next)
	select {
	case got := <-told:
		if got != "change apps/calc.htmlclay" {
			t.Fatalf("the tabs were told %q", got)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("the tabs were not told of the edit")
	}
	select {
	case got := <-heard:
		t.Fatalf("the app was told again: %s", got)
	default:
	}
}

// Catches: only the first folder that serves a page is asked, so a save through the other one is an outside edit and the
// installed app asks for its permissions again.
func TestWroteLastAsksEveryFolderThatServesThePage(t *testing.T) {
	host, handler, dir := nestedHost(t, nil)
	get := httptest.NewRequest(http.MethodGet, "http://"+guardV2Host+"/apps/calc.htmlclay", nil)
	get.Host = guardV2Host
	page := httptest.NewRecorder()
	handler.ServeHTTP(page, get)
	save := httptest.NewRequest(http.MethodPost, "http://"+guardV2Host+"/_/save/"+extractSaveToken(t, page.Body.String()), strings.NewReader("<!DOCTYPE html><html><body><p>saved</p></body></html>"))
	save.Host = guardV2Host
	save.Header.Set("Origin", "http://"+guardV2Host)
	save.Header.Set("Sec-Fetch-Site", "same-origin")
	save.Header.Set("Document-URL", "http://"+guardV2Host+"/apps/calc.htmlclay")
	saved := httptest.NewRecorder()
	handler.ServeHTTP(saved, save)
	if saved.Code != http.StatusOK {
		t.Fatalf("save = %d %s", saved.Code, saved.Body.String())
	}
	path := filepath.Join(dir, "apps", "calc.htmlclay")
	stored, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if !host.WroteLast(path, stored) {
		t.Fatal("a page's own save through the outer folder counts as an outside edit")
	}
}
