//go:build darwin || linux

package main

import (
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/panphora/htmlclay/internal/appcore"
	"github.com/panphora/htmlclay/internal/platform"
)

// TestTrustedFolderAsksOnceForCommands runs a command from one page in a
// trusted folder that shares the folder's address, answers the one question,
// then runs the same command, started in the same folder, from a page in another
// of its folders. Started in that page's own folder it asks again. The answer is
// kept for the whole trusted folder, so the second page runs without a question,
// and the question never offers an answer for the one file. Bug that fails it:
// the answer kept for the one file or its own folder, so other pages ask again.
func TestTrustedFolderAsksOnceForCommands(t *testing.T) {
	a, _ := pageTestApp(t)
	folder := filepath.Join(a.rt.home, "project")
	page := filepath.Join(folder, "pages", "tuesday.htmlclay")
	sibling := filepath.Join(folder, "wednesday.htmlclay")
	for _, p := range []string{page, sibling} {
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte("<p>x</p>"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	a.rt.cfg.AddTrustedFolder(folder, platform.DirIdentity(folder))
	a.rt.cfg.SetTrustedOwnAddress(folder, true)
	if !a.onSharedTrustedAddress(page) {
		t.Fatal("precondition: the page does not share the trusted folder's address")
	}

	asked := answerAsks(t, a, askStep{appcore.RequestRunCommand, "allow-folder", ""})
	if reply := runPage(t, a, page, "", "0000000000000001", "printf", "hi"); reply["ok"] != true {
		t.Fatalf("run = %v, want ok", reply)
	}
	q := <-asked
	if q.Folder != "project" || slices.Contains(q.Answers, "allow-file") {
		t.Fatalf("the question is %+v, want it to name the folder and offer no answer for one file", q)
	}
	started := map[string]any{"command": "printf", "args": []string{"hi"}, "cwd": filepath.Dir(page)}
	if reply := runWith(t, a, sibling, "", "0000000000000002", started); reply["ok"] != true {
		t.Fatalf("the sibling's run = %v, want it to run on the folder's answer", reply)
	}
	noQuestion(t, a)
	answerAsks(t, a, askStep{appcore.RequestRunCommand, "deny", ""})
	if reply := runPage(t, a, sibling, "", "0000000000000003", "printf", "hi"); reply["code"] != "dismissed" {
		t.Fatalf("the sibling's run in its own folder = %v, want it to ask", reply)
	}
}

// TestTrustedFolderSiteOffersCommands builds the site a trusted folder's pages
// share and checks its server answers page command calls. Bug that fails it:
// commands wired only for a file at its own address.
func TestTrustedFolderSiteOffersCommands(t *testing.T) {
	home, _ := resolveSymlinks(t.TempDir())
	proj := filepath.Join(home, "proj")
	writeTestFile(t, filepath.Join(proj, "index.htmlclay"), "<p>x</p>")
	a := newTestApp(t, home)
	if err := a.trustFolderOnlyForTest(proj); err != nil {
		t.Fatal(err)
	}
	if !liveSite(t, a, proj).srv.OffersCommands() {
		t.Fatal("the trusted folder's shared site offers no page commands")
	}
}
