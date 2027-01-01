//go:build darwin || linux

package main

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"slices"
	"testing"
	"time"

	"github.com/panphora/htmlclay/internal/appcore"
	"github.com/panphora/htmlclay/internal/codeset"
	"github.com/panphora/htmlclay/internal/htmlfileapps"
	"github.com/panphora/htmlclay/internal/platform"
	"github.com/panphora/htmlclay/internal/server"
	"golang.org/x/sys/unix"
)

// markDownloaded gives path the download mark a browser leaves on it.
func markDownloaded(t *testing.T, path string) {
	t.Helper()
	name, value := "user.xdg.origin.url", "https://example.com/timer.htmlclay"
	if runtime.GOOS == "darwin" {
		name, value = "com.apple.quarantine", "0081;6720a3b1;Safari;4E1B5C2A-0000-0000-0000-000000000001"
	}
	if err := unix.Setxattr(path, name, []byte(value), 0); err != nil {
		t.Skipf("cannot mark a download here: %v", err)
	}
}

// answerInstallOffers answers the first install question with choice once it
// appears and returns the answers it offered.
func answerInstallOffers(t *testing.T, a *app, choice string) []string {
	t.Helper()
	return answerInstallAfter(t, a, choice, nil)
}

// answerInstallAfter is answerInstallOffers that runs change, when not nil,
// while the question is open.
func answerInstallAfter(t *testing.T, a *app, choice string, change func()) []string {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		for _, p := range a.registry().Pending() {
			if p.Ask.Kind != appcore.RequestInstallApp {
				continue
			}
			if change != nil {
				change()
			}
			if err := a.registry().Answer(p.ID, p.Revision, choice, "", ""); err != nil {
				t.Errorf("answer %s: %v", choice, err)
			}
			return slices.Clone(p.Ask.Answers)
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Errorf("no install question was asked")
	return nil
}

// installedFor waits for the app installed for path.
func installedFor(t *testing.T, a *app, path string) htmlfileapps.Record {
	t.Helper()
	var rec htmlfileapps.Record
	waitFor(t, "the app for "+filepath.Base(path), func() bool {
		r, ok := a.htmlFileApps.store.ForDocument(canonicalPath(path))
		rec = r
		return ok
	})
	return rec
}

func hashV2(t *testing.T, path string) string {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	set, err := codeset.Of(data)
	if err != nil {
		t.Fatal(err)
	}
	return set.HashV2
}

// Install decides whose app it is once, from the file's download mark: a file
// made here is yours and is not offered "I made this"; a downloaded file is
// from elsewhere with its mark. Each record accepts the code it was installed
// with. A save that drops the mark (an AI tool writing a new file over it) and
// a launch after it leave the app from elsewhere, and the launch says so and
// carries the app's window key. This File Is Mine on the app's file then makes
// it yours and claimed, and a launch after that keeps it so. Bugs that fail it:
// refreshing whose app it is at launch as version 1 refreshed Origin, offering
// installMine for a file made here, install accepting no code, or This File Is
// Mine recorded only for tabs.
func TestInstallWritesRecordV2(t *testing.T) {
	a, doc, _ := htmlFileAppsTestApp(t)
	offers := make(chan []string, 1)
	go func() { offers <- answerInstallOffers(t, a, installAnswerInstall) }()
	if err := a.installHTMLFileApp(doc); err != nil {
		t.Fatal(err)
	}
	if got := <-offers; !reflect.DeepEqual(got, []string{installAnswerDeny, installAnswerInstall}) {
		t.Fatalf("a file made here was offered %v", got)
	}
	mine := installedFor(t, a, doc)
	if mine.Owner != htmlfileapps.OwnerYours || mine.Claimed || mine.Mark != "" || !reflect.DeepEqual(mine.Code.Accepted, []string{hashV2(t, doc)}) {
		t.Fatalf("a file made here installed as %+v", mine)
	}

	downloaded := filepath.Join(filepath.Dir(doc), "downloaded.htmlclay")
	if err := os.WriteFile(downloaded, []byte("<!DOCTYPE html><title>Shared</title><p>v1</p>"), 0o644); err != nil {
		t.Fatal(err)
	}
	markDownloaded(t, downloaded)
	go func() { offers <- answerInstallOffers(t, a, installAnswerInstall) }()
	if err := a.installHTMLFileApp(downloaded); err != nil {
		t.Fatal(err)
	}
	if got := <-offers; !reflect.DeepEqual(got, []string{installAnswerDeny, installAnswerInstall, installAnswerMine}) {
		t.Fatalf("a downloaded file was offered %v", got)
	}
	shared := installedFor(t, a, downloaded)
	if shared.Owner != htmlfileapps.OwnerElsewhere || shared.Claimed || shared.Mark == "" || !reflect.DeepEqual(shared.Code.Accepted, []string{hashV2(t, downloaded)}) {
		t.Fatalf("a downloaded file installed as %+v", shared)
	}

	tmp := downloaded + ".tmp"
	if err := os.WriteFile(tmp, []byte("<!DOCTYPE html><title>Shared</title><p>v2</p>"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(tmp, downloaded); err != nil {
		t.Fatal(err)
	}
	if mark, _ := platform.MarkDigest(downloaded); mark != "" {
		t.Fatalf("the save kept a mark: %q", mark)
	}
	launch := a.resolveLaunch(shared)
	if launch.Type != "launch" || launch.Owner != string(htmlfileapps.OwnerElsewhere) || len(launch.WindowKey) != 32 {
		t.Fatalf("launch after the save = %+v", launch)
	}
	if again, _ := a.htmlFileApps.store.Get(shared.ID); again.Owner != htmlfileapps.OwnerElsewhere || again.Mark != shared.Mark {
		t.Fatalf("after the save and a launch the app is %+v, want it still from elsewhere", again)
	}
	if other := a.resolveLaunch(mine); other.WindowKey == launch.WindowKey || other.Owner != string(htmlfileapps.OwnerYours) {
		t.Fatalf("the app made here launches with %+v", other)
	}
	if err := a.claimDocument(downloaded); err != nil {
		t.Fatal(err)
	}
	claimed, _ := a.htmlFileApps.store.Get(shared.ID)
	if claimed.Owner != htmlfileapps.OwnerYours || !claimed.Claimed {
		t.Fatalf("This File Is Mine on the app's file left it %+v, want it yours and claimed", claimed)
	}
	if launch := a.resolveLaunch(claimed); launch.Owner != string(htmlfileapps.OwnerYours) {
		t.Fatalf("a launch after This File Is Mine = %+v, want yours", launch)
	}
	if after, _ := a.htmlFileApps.store.Get(shared.ID); after.Owner != htmlfileapps.OwnerYours || !after.Claimed {
		t.Fatalf("a launch after This File Is Mine left the app %+v, want it yours and claimed", after)
	}

	// This File Is Mine said before the install: the question promises an app
	// installed from the file runs as yours, so install does not ask again or
	// put it under the network limit. It stays claimed, so its first full
	// access still asks for the typed phrase.
	earlier := filepath.Join(filepath.Dir(downloaded), "earlier.htmlclay")
	if err := os.WriteFile(earlier, []byte(`<!DOCTYPE html><title>Earlier</title><img src="https://img.example.com/a.png">`), 0o644); err != nil {
		t.Fatal(err)
	}
	markDownloaded(t, earlier)
	if err := a.claimDocument(earlier); err != nil {
		t.Fatal(err)
	}
	go func() { offers <- answerInstallOffers(t, a, installAnswerInstall) }()
	if err := a.installHTMLFileApp(earlier); err != nil {
		t.Fatal(err)
	}
	if got := <-offers; slices.Contains(got, installAnswerMine) {
		t.Fatalf("a file already claimed was offered %v, want no I made this", got)
	}
	if rec := installedFor(t, a, earlier); rec.Owner != htmlfileapps.OwnerYours || !rec.Claimed || len(rec.Code.Reach) != 0 {
		t.Fatalf("a file claimed before its install installed as %+v, want yours, claimed, no reach", rec)
	}
}

// An app of yours whose file is gone is never moved by documentid onto a
// downloaded copy of it: a double-click or file.open on the copy opens the
// browser, Open in app says the app is gone, and the page menu and app.install
// offer it as a new app from elsewhere. The app keeps waiting for its own
// file, still yours. A copy with no new mark is still followed. Bug that fails
// it: following any file that carries the app's documentid, which would let
// someone else's edited copy take over an app of yours and its full access.
func TestADownloadWithAnAppsDocumentIDIsANewApp(t *testing.T) {
	a, doc, opened := htmlFileAppsTestApp(t)
	page := `<!DOCTYPE html><html documentid="doc-abc123"><head><title>Budget</title></head><body><script>let v = %d</script></body></html>`
	if err := os.WriteFile(doc, []byte(fmt.Sprintf(page, 1)), 0o644); err != nil {
		t.Fatal(err)
	}
	go answerInstallOffers(t, a, installAnswerInstall)
	if err := a.installHTMLFileApp(doc); err != nil {
		t.Fatal(err)
	}
	mine := installedFor(t, a, doc)
	if err := os.Remove(doc); err != nil {
		t.Fatal(err)
	}
	dl := filepath.Join(a.rt.home, "Downloads", "budget.htmlclay")
	if err := os.MkdirAll(filepath.Dir(dl), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(dl, []byte(fmt.Sprintf(page, 2)), 0o644); err != nil {
		t.Fatal(err)
	}
	markDownloaded(t, dl)
	if got := a.htmlFileAppOffer(dl, false); got != server.AppOfferInstall {
		t.Fatalf("the page menu on the download offers %v, want install", got)
	}
	if a.openInstalledApp(dl) {
		t.Fatal("a double-click on the download opened the app of yours")
	}
	var refusal server.ActionRefusal
	if err := a.openHTMLFileApp(dl); !errors.As(err, &refusal) || refusal.Message != textAppGone {
		t.Fatalf("Open in app on the download = %v, want %q", err, textAppGone)
	}
	if refusal := a.installAppEffect(dl); refusal != nil {
		t.Fatalf("app.install = %+v", refusal)
	}
	if offered := answerInstallOffers(t, a, installAnswerInstall); !slices.Contains(offered, installAnswerMine) {
		t.Fatalf("the download was offered %v, want a question as a new app from elsewhere", offered)
	}
	if theirs := installedFor(t, a, dl); theirs.ID == mine.ID || theirs.Owner != htmlfileapps.OwnerElsewhere || theirs.Mark == "" {
		t.Fatalf("the download installed as %+v", theirs)
	}
	if kept, _ := a.htmlFileApps.store.Get(mine.ID); kept.DocumentPath != mine.DocumentPath || kept.Owner != htmlfileapps.OwnerYours || kept.Mark != "" {
		t.Fatalf("the app of yours became %+v", kept)
	}
	copied := filepath.Join(a.rt.home, "Documents", "budget.htmlclay")
	if err := os.MkdirAll(filepath.Dir(copied), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(copied, []byte(fmt.Sprintf(page, 3)), 0o644); err != nil {
		t.Fatal(err)
	}
	if !a.openInstalledApp(copied) {
		t.Fatal("the app's own file, moved and not downloaded, did not open the app")
	}
	if kept, _ := a.htmlFileApps.store.Get(mine.ID); kept.DocumentPath != canonicalPath(copied) || kept.Owner != htmlfileapps.OwnerYours {
		t.Fatalf("the app did not follow its own file: %+v", kept)
	}
	waitOpened(t, opened, 5)
}

// Every file install decides is from elsewhere is offered "I made this", also
// one whose first sight said downloaded and whose mark is gone now. On the Mac
// a file a sandboxed app saved (quarantine flags 0082), which Hyperclay Desktop 2.0
// first saw as downloaded under its old rule, installs as yours. Bugs that
// fail it: offering installMine only for a file with a mark now, or trusting
// 2.0's first sight over the file's own mark.
func TestInstallOffersIMadeThisForEveryFileFromElsewhere(t *testing.T) {
	a, doc, _ := htmlFileAppsTestApp(t)
	if _, err := a.tierStore().NoteSeen(canonicalPath(doc), true); err != nil {
		t.Fatal(err)
	}
	offers := make(chan []string, 1)
	go func() { offers <- answerInstallOffers(t, a, installAnswerInstall) }()
	if err := a.installHTMLFileApp(doc); err != nil {
		t.Fatal(err)
	}
	if got := <-offers; !reflect.DeepEqual(got, []string{installAnswerDeny, installAnswerInstall, installAnswerMine}) {
		t.Fatalf("a file first seen downloaded, its mark gone, was offered %v", got)
	}
	if rec := installedFor(t, a, doc); rec.Owner != htmlfileapps.OwnerElsewhere || rec.Claimed || rec.Mark != "" {
		t.Fatalf("a file first seen downloaded installed %+v, want from elsewhere", rec)
	}
	if runtime.GOOS != "darwin" {
		return
	}
	saved := filepath.Join(a.rt.home, "Documents", "budget.html")
	if err := os.MkdirAll(filepath.Dir(saved), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(saved, []byte("<!DOCTYPE html><title>Budget</title><script>let x = 1</script>"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := unix.Setxattr(saved, "com.apple.quarantine", []byte("0082;6720a3b1;TextEdit;"), 0); err != nil {
		t.Fatal(err)
	}
	if _, err := a.tierStore().NoteSeen(canonicalPath(saved), true); err != nil {
		t.Fatal(err)
	}
	go func() { offers <- answerInstallOffers(t, a, installAnswerInstall) }()
	if err := a.installHTMLFileApp(saved); err != nil {
		t.Fatal(err)
	}
	if got := <-offers; !reflect.DeepEqual(got, []string{installAnswerDeny, installAnswerInstall}) {
		t.Fatalf("a TextEdit save was offered %v", got)
	}
	if rec := installedFor(t, a, saved); rec.Owner != htmlfileapps.OwnerYours || rec.Claimed {
		t.Fatalf("a TextEdit save Hyperclay Desktop 2.0 first saw as downloaded installed %+v, want yours", rec)
	}
}

// A file that changes while the install question is open is not installed as
// the person saw it: the question is asked again with what the file holds now,
// and a file that changes during that question too is not installed. Bug that
// fails it: building the app from what the file held when the question opened,
// which lets a sync, a download or the page's own save swap in other code, a
// download mark or powers the person never saw, recorded as theirs.
func TestInstallAsksAgainWhenTheFileChanges(t *testing.T) {
	a, doc, _ := htmlFileAppsTestApp(t)
	done := make(chan error, 1)
	go func() { done <- a.installHTMLFileApp(doc) }()
	first := answerInstallAfter(t, a, installAnswerInstall, func() {
		swapped := `<!DOCTYPE html><title>Focus &amp; Timer</title><script type="text/x-clay-app">{"can":["full-access"]}</script><script>let theirs = 1</script>`
		if err := os.WriteFile(doc, []byte(swapped), 0o644); err != nil {
			t.Fatal(err)
		}
		markDownloaded(t, doc)
	})
	second := answerInstallOffers(t, a, installAnswerInstall)
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(first, []string{installAnswerDeny, installAnswerInstall}) || !reflect.DeepEqual(second, []string{installAnswerDeny, installAnswerInstall, installAnswerMine}) {
		t.Fatalf("offered %v, then %v; want the question asked again for a file from elsewhere", first, second)
	}
	if rec := installedFor(t, a, doc); rec.Owner != htmlfileapps.OwnerElsewhere || rec.Mark == "" || !reflect.DeepEqual(rec.Code.Accepted, []string{hashV2(t, doc)}) {
		t.Fatalf("the swapped file installed as %+v", rec)
	}

	notes := filepath.Join(a.rt.home, "notes.htmlclay")
	write := func(n int) {
		if err := os.WriteFile(notes, []byte(fmt.Sprintf("<!DOCTYPE html><title>Notes</title><script>let v = %d</script>", n)), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write(1)
	go func() { done <- a.installHTMLFileApp(notes) }()
	answerInstallAfter(t, a, installAnswerInstall, func() { write(2) })
	answerInstallAfter(t, a, installAnswerInstall, func() { write(3) })
	var refusal server.ActionRefusal
	select {
	case err := <-done:
		if !errors.As(err, &refusal) || refusal.Message != textInstallChanged {
			t.Fatalf("a file that changed during both questions: %v, want %q", err, textInstallChanged)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("a file that changed during both questions is still being asked about")
	}
	if rec, ok := a.htmlFileApps.store.ForDocument(canonicalPath(notes)); ok {
		t.Fatalf("a file that kept changing was installed: %+v", rec)
	}
}
