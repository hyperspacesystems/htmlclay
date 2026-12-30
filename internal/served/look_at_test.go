package served

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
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

// An installed app's own watch hears of an edit before the served folder does. Catches: the folder is not looked at, so
// the app's new code is not asked about until the next full check, or the edit is told once more for each time it is heard.
func TestLookAtHasTheServedFolderJudgeAnEdit(t *testing.T) {
	heard := make(chan string, 8)
	host, _, dir := nestedHost(t, func(absPath string, data []byte) { heard <- filepath.Base(absPath) + " " + string(data) })
	path := filepath.Join(dir, "apps", "calc.htmlclay")
	if host.LookAt(path) {
		t.Fatal("a host that watches nothing yet took over an edit")
	}
	host.Start()

	next := "<!DOCTYPE html><html><body><p>two, and longer</p></body></html>"
	watcherWrite(t, dir, "apps/calc.htmlclay", next)
	select {
	case got := <-heard:
		t.Fatalf("the edit was heard with nobody asking: %s", got)
	case <-time.After(2 * watchStability):
	}
	if !host.LookAt(path) || !host.LookAt(path) {
		t.Fatal("a served page was not looked at")
	}
	told := 0
	for wait := time.After(10 * time.Second); told < 2; told++ {
		select {
		case got := <-heard:
			if got != "calc.htmlclay "+next {
				t.Fatalf("heard %q", got)
			}
		case <-wait:
			t.Fatalf("the edit was heard %d times, want once from each folder that serves the page", told)
		}
	}
	select {
	case got := <-heard:
		t.Fatalf("the edit was told again: %s", got)
	case <-time.After(2 * watchStability):
	}

	for _, other := range []string{filepath.Join(dir, "notes.txt"), filepath.Join(dir, ".git", "page.html"), filepath.Join(filepath.Dir(dir), "page.html")} {
		if host.LookAt(other) {
			t.Errorf("%s is no page of a served folder and was taken over", other)
		}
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
