package main

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/panphora/htmlclay/internal/appcore"
	"github.com/panphora/htmlclay/internal/testutil"
)

// noDialog makes any call that would open a platform dialog fail this test: it
// stands in for showing the window, so a flow that asks outside the request
// window fails here instead of on the machine.
func noDialog(t *testing.T, a *app) {
	t.Helper()
	a.rt.dialogAttempt = func(name string) {
		t.Errorf("a %s dialog was opened; every question must go through the request window", name)
	}
}

// closePendingRequests leaves no question open when the subtest ends.
func closePendingRequests(t *testing.T, a *app) {
	t.Helper()
	t.Cleanup(func() {
		for _, p := range a.registry().Pending() {
			a.registry().Close(p.ID)
		}
	})
}

// TestM3ConfirmationEntryPoints proves every entry point a page, a person or the
// Mac app can reach while the Mac app runs this host answers through the request
// window or is refused: no Go code opens a platform dialog, because nobody would
// see it.
func TestM3ConfirmationEntryPoints(t *testing.T) {
	t.Run("a read question from a page", func(t *testing.T) {
		home := evalTempHome(t)
		page := filepath.Join(home, "work", "review", "fable", "index.html")
		asset := filepath.Join(home, "work", "review", "shared", "redpen.js")
		writeTestFile(t, page, "<html><body>fable</body></html>")
		writeTestFile(t, asset, "console.log('redpen')")

		a := newShellTestApp(t, home)
		noDialog(t, a)
		s, _ := a.openForTest(t, page)

		done := make(chan int, 1)
		go func() {
			code, _, _ := fetchWithContext(context.Background(), s.url(filepath.Join("work", "review", "shared", "redpen.js")))
			done <- code
		}()
		request := waitForReadRequest(t, a, appcore.RequestFolderRead)
		if !slices.Contains(request.Answers, readChoiceTrustFolder) {
			t.Fatalf("the read question offered %v, want %s among them", request.Answers, readChoiceTrustFolder)
		}
		if _, refusal := a.do(context.Background(), testAnswer(t, "e1", request, "deny"), ChannelShell); refusal != nil {
			t.Fatalf("the shell's answer was refused: %+v", refusal)
		}
		if code := testutil.Receive(t, 10*time.Second, "the denied read", done); code != 403 {
			t.Errorf("a denied read = %d, want 403", code)
		}
	})

	t.Run("a page's own-folder trust question", func(t *testing.T) {
		home := evalTempHome(t)
		proj := filepath.Join(home, "proj")
		file := filepath.Join(proj, "index.htmlclay")
		writeTestFile(t, file, "<html><body>doc</body></html>")

		a := newShellTestApp(t, home)
		noDialog(t, a)

		type answer struct {
			url string
			ok  bool
		}
		done := make(chan answer, 1)
		go func() {
			url, ok := a.trustFromPage(file, true)
			done <- answer{url, ok}
		}()
		request := waitForReadRequest(t, a, appcore.RequestFolderReadAgain)
		if want := []string{"deny", readChoiceTrustFolder}; !slices.Equal(request.Answers, want) {
			t.Fatalf("the own-folder question offered %v, want %v", request.Answers, want)
		}
		if _, refusal := a.do(context.Background(), testAnswer(t, "e2", request, "deny"), ChannelShell); refusal != nil {
			t.Fatalf("the shell's answer was refused: %+v", refusal)
		}
		got := testutil.Receive(t, 10*time.Second, "the trust question to settle", done)
		if got.ok {
			t.Error("a denied own-folder question trusted the folder")
		}
		if trusted := a.rt.cfg.TrustedFolderList(); len(trusted) != 0 {
			t.Errorf("a denied own-folder question trusted %v", trusted)
		}
	})

	t.Run("Quit keeps its one refusal", func(t *testing.T) {
		a := newServedTestApp(t, evalTempHome(t), t.TempDir())
		a.shell = true
		noDialog(t, a)
		a.service = unsavedService(t, a)
		_, refusal := a.do(context.Background(), coreAction(t, "e10", "host.quit", map[string]any{}), ChannelShell)
		if refusal == nil || refusal.Code != appcore.RefuseQuitUnsaved || len(refusal.Documents) != 1 || refusal.Documents[0] != "index.html" {
			t.Fatalf("host.quit = %+v, want %s naming index.html", refusal, appcore.RefuseQuitUnsaved)
		}
	})

	t.Run("a direct trust choice", func(t *testing.T) {
		home := evalTempHome(t)
		a := newShellTestApp(t, home)
		noDialog(t, a)
		a.pickAndTrustFolder()
		if trusted := a.rt.cfg.TrustedFolderList(); len(trusted) != 0 {
			t.Errorf("a refused folder choice trusted %v", trusted)
		}
	})

	t.Run("a direct untrust choice", func(t *testing.T) {
		home := evalTempHome(t)
		dir := filepath.Join(home, "proj")
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
		a := newShellTestApp(t, home)
		if err := a.trustFolderOnlyForTest(dir); err != nil {
			t.Fatal(err)
		}
		noDialog(t, a)
		a.removeTrustedFolder(dir)
		if !hasFolder(a.rt.cfg.TrustedFolderList(), dir) {
			t.Errorf("a refused removal dropped %s from the trusted list", dir)
		}
	})

}
