package main

import (
	"context"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/panphora/htmlclay/internal/appcore"
	"github.com/panphora/htmlclay/internal/config"
	"github.com/panphora/htmlclay/internal/confirm"
	"github.com/panphora/htmlclay/internal/htmlfileapps"
	"github.com/panphora/htmlclay/internal/platform"
	"github.com/panphora/htmlclay/internal/recents"
	"github.com/panphora/htmlclay/internal/testutil"
	"github.com/panphora/htmlclay/internal/tier"
)

const tierTestPage = `<!doctype html><html><head><script src="https://clayjs.com/v1/clay.js"></script></head><body><p>Old</p></body></html>`

// madeHere records documents as the person's own, as Hyperclay Desktop does for a
// document it creates.
func madeHere(t *testing.T, a *app, paths ...string) {
	t.Helper()
	for _, path := range paths {
		if err := a.tierStore().TrustPath(real(t, path), false, tier.HowCreated); err != nil {
			t.Fatal(err)
		}
	}
}

// downloadedHere records that Hyperclay Desktop first saw a document carrying a
// download mark, which is what the first sight of a download writes on every
// system that marks one.
func downloadedHere(t *testing.T, a *app, path string) {
	t.Helper()
	if _, err := a.tierStore().NoteSeen(real(t, path), true); err != nil {
		t.Fatal(err)
	}
}

type tierStand struct {
	app    *app
	folder string
}

func newTierStand(t *testing.T) tierStand {
	t.Helper()
	a := newShellTestApp(t, t.TempDir())
	t.Cleanup(a.stopRequests)
	folder := real(t, t.TempDir())
	a.rt.cfg.AddTrustedFolder(folder, platform.DirIdentity(folder))
	return tierStand{app: a, folder: folder}
}

func (s tierStand) write(t *testing.T, name string) string {
	t.Helper()
	path := filepath.Join(s.folder, name)
	writeTestFile(t, path, tierTestPage)
	return path
}

func (s tierStand) warnings(document string) []confirm.Pending {
	var out []confirm.Pending
	for _, p := range s.app.registry().Pending() {
		if p.Ask.Kind == appcore.RequestUnknownDocument && p.Ask.Document == document {
			out = append(out, p)
		}
	}
	return out
}

func (s tierStand) awaitWarning(t *testing.T, document string) confirm.Pending {
	t.Helper()
	var found []confirm.Pending
	waitFor(t, "the unknown document warning for "+filepath.Base(document), func() bool {
		found = s.warnings(document)
		return len(found) > 0
	})
	return found[0]
}

func (s tierStand) answer(t *testing.T, document, choice string) {
	t.Helper()
	p := s.awaitWarning(t, document)
	if err := s.app.registry().Answer(p.ID, p.Revision, choice, "", ""); err != nil {
		t.Fatalf("Answer: %v", err)
	}
	waitFor(t, "the warning flow to finish", func() bool {
		s.app.helperStateMu.Lock()
		defer s.app.helperStateMu.Unlock()
		return s.app.documentAsking[document] == nil
	})
}

func TestUnknownDocumentWarningGatesProgramsAndAI(t *testing.T) {
	s := newTierStand(t)
	doc := s.write(t, "invoice.html")
	downloadedHere(t, s.app, doc)

	if on, ask := s.app.aiEditFor(doc); on || !ask {
		t.Fatalf("aiEditFor a download = %v, %v, want off and ask", on, ask)
	}
	if s.app.aiEditFiles(doc) {
		t.Fatal("a download may attach its sibling files")
	}

	s.app.askAIEdit(doc)
	p := s.awaitWarning(t, doc)
	if got := s.warnings(doc); len(got) != 1 {
		t.Fatalf("warnings for one document = %d, want 1", len(got))
	}
	if p.Ask.Folder != filepath.Base(s.folder) || p.Ask.Path != s.folder || p.Ask.Detail != tier.ReasonDownloaded {
		t.Fatalf("warning = %+v, want the folder it can reach and why", p.Ask)
	}
	wantAnswers := []string{"deny-document", "allow-document", "trust-document"}
	if htmlfileapps.AvailableOn(runtime.GOOS) {
		wantAnswers = []string{"deny-document", "allow-document", "claim-document"}
	}
	if !slices.Equal(p.Ask.Answers, wantAnswers) {
		t.Fatalf("answers = %v, want %v", p.Ask.Answers, wantAnswers)
	}
	for _, other := range []string{"allow-all-trusted", "choose-file"} {
		if err := s.app.registry().Answer(p.ID, p.Revision, other, "", ""); err == nil {
			t.Fatalf("%s was accepted", other)
		}
	}

	s.answer(t, doc, helperAnswerAllowDocument)
	if on, _ := s.app.aiEditFor(doc); !on {
		t.Fatal("AI editing is still off after Allow")
	}
	if s.app.aiEditFiles(doc) {
		t.Fatal("Allow for this document let it attach sibling files; only trust does")
	}
}

func TestTrustItLikeAFileIMade(t *testing.T) {
	if htmlfileapps.AvailableOn(runtime.GOOS) {
		t.Skip("where HTML file apps install, the warning cannot trust a file")
	}
	s := newTierStand(t)
	doc := s.write(t, "kanban.html")
	downloadedHere(t, s.app, doc)
	s.app.askAIEdit(doc)
	s.answer(t, doc, documentAnswerTrust)

	if v := s.app.tierOf(doc); v.Tier != tier.Mine {
		t.Fatalf("after trust the document is %s", v.Tier)
	}
	if !s.app.aiEditFiles(doc) {
		t.Fatal("a trusted document may not attach its sibling files")
	}
	elsewhere := filepath.Join(real(t, t.TempDir()), "kanban copy.html")
	writeTestFile(t, elsewhere, tierTestPage)
	downloadedHere(t, s.app, elsewhere)
	if v := s.app.tierOf(elsewhere); v.Tier != tier.Mine || v.Reason != tier.ReasonTrustedCode {
		t.Fatalf("a second download of the same code is %s %s, want mine by its code", v.Tier, v.Reason)
	}
}

func TestEditedCodeLosesItsTrustAtOnce(t *testing.T) {
	s := newTierStand(t)
	doc := s.write(t, "app.html")
	downloadedHere(t, s.app, doc)
	if err := s.app.tierStore().TrustCode(s.app.tierOf(doc).Code, tier.HowCommand); err != nil {
		t.Fatal(err)
	}
	if v := s.app.tierOf(doc); v.Tier != tier.Mine || v.Reason != tier.ReasonTrustedCode {
		t.Fatalf("a download whose code is trusted is %s %s", v.Tier, v.Reason)
	}
	edited := strings.Replace(tierTestPage, "clay.js", "evil.js", 1)
	if len(edited) != len(tierTestPage) || edited == tierTestPage {
		t.Fatal("the edit must change the code and keep the size")
	}
	writeTestFile(t, doc, edited)
	if v := s.app.tierOf(doc); v.Tier != tier.Unknown {
		t.Fatalf("after its code changed the download is %s %s, want unknown", v.Tier, v.Reason)
	}
}

func TestDontAllowStaysQuiet(t *testing.T) {
	s := newTierStand(t)
	doc := s.write(t, "game.html")
	downloadedHere(t, s.app, doc)
	s.app.askAIEdit(doc)
	s.answer(t, doc, documentAnswerDeny)
	if v := s.app.tierOf(doc); !v.Denied {
		t.Fatal("Don't allow was not stored, so it would ask again after a restart")
	}
	s.app.helperStateMu.Lock()
	s.app.documentQuiet = nil
	s.app.helperStateMu.Unlock()
	writeTestFile(t, doc, strings.Replace(tierTestPage, "clay.js", "new.js", 1))
	s.app.askAIEdit(doc)
	time.Sleep(50 * time.Millisecond)
	if got := s.warnings(doc); len(got) != 0 {
		t.Fatalf("Don't allow asked again %d times after the page changed its code", len(got))
	}

	closed := s.write(t, "closed.html")
	downloadedHere(t, s.app, closed)
	s.app.askAIEdit(closed)
	p := s.awaitWarning(t, closed)
	s.app.registry().Close(p.ID)
	waitFor(t, "the closed warning to finish", func() bool {
		s.app.helperStateMu.Lock()
		defer s.app.helperStateMu.Unlock()
		return s.app.documentAsking[closed] == nil
	})
	if v := s.app.tierOf(closed); v.Denied {
		t.Fatal("a warning closed without an answer was stored as Don't allow")
	}
}

func TestTheirOwnDocumentsAskNothing(t *testing.T) {
	s := newTierStand(t)
	doc := s.write(t, "notes.html")
	madeHere(t, s.app, doc)
	if on, ask := s.app.aiEditFor(doc); !on || ask {
		t.Fatalf("aiEditFor the person's own document = %v, %v", on, ask)
	}
	if !s.app.aiEditFiles(doc) {
		t.Fatal("the person's own document may not attach its sibling files")
	}
	s.app.tierStore().SetDeveloper(true)
	fresh := s.write(t, "fresh.html")
	if v := s.app.tierOf(fresh); v.Tier != tier.Mine {
		t.Fatalf("in developer mode an unmarked new file is %s %s", v.Tier, v.Reason)
	}
	s.app.tierStore().SetDeveloper(false)
	if v := s.app.tierOf(fresh); v.Tier != tier.Mine {
		t.Fatalf("a file first seen in developer mode is %s once it is off", v.Tier)
	}
	unseen := s.write(t, "unseen.html")
	if v := s.app.tierOf(unseen); v.Tier != tier.Unknown || v.Reason != tier.ReasonUnrecorded {
		t.Fatalf("a new unmarked file outside developer mode is %s %s, want unknown", v.Tier, v.Reason)
	}
}

func TestUnknownLooseDocumentHasItsOwnOrigin(t *testing.T) {
	a := newTestApp(t, evalTempHome(t))
	folder := filepath.Join(a.rt.home, "Downloads")
	if err := os.MkdirAll(folder, 0o755); err != nil {
		t.Fatal(err)
	}
	mine := filepath.Join(folder, "mine.html")
	stranger := filepath.Join(folder, "stranger.html")
	later := filepath.Join(folder, "later.html")
	for _, path := range []string{mine, stranger, later} {
		writeTestFile(t, path, tierTestPage)
	}
	madeHere(t, a, mine, later)
	downloadedHere(t, a, stranger)

	mineSite, _ := a.openForTest(t, mine)
	strangerSite, _ := a.openForTest(t, stranger)
	laterSite, _ := a.openForTest(t, later)
	if strangerSite == mineSite || strangerSite.host == mineSite.host {
		t.Fatal("a download shares its folder's origin with the person's own document")
	}
	if strangerSite.key != real(t, stranger) {
		t.Fatalf("the download's site is keyed by %q, want its own path", strangerSite.key)
	}
	if laterSite != mineSite {
		t.Fatal("a later document of the person's own joined the download's origin")
	}
	if again, _ := a.openForTest(t, stranger); again != strangerSite {
		t.Fatal("opening the download again moved it to another origin")
	}
	if _, _, _, ok := strangerSite.sessions.AssetRootOpened(real(t, mine)); ok {
		t.Fatal("the download's page can read its neighbours")
	}
	// Once the person trusts the page, it keeps the origin it already had, so
	// its storage stays, and as a loose file not made by Hyperclay Desktop it reaches
	// only itself — never its neighbours in Downloads.
	if err := a.tierStore().TrustPath(real(t, stranger), true, tier.HowAnswer); err != nil {
		t.Fatal(err)
	}
	if again, _ := a.openForTest(t, stranger); again != strangerSite {
		t.Fatal("trusting the download moved its page to another origin")
	}
	if _, _, _, ok := strangerSite.sessions.AssetRootOpened(real(t, mine)); ok {
		t.Fatal("a trusted loose page can read its neighbours in an untrusted folder")
	}
	if _, _, opened, ok := mineSite.sessions.AssetRootOpened(real(t, stranger)); !ok || !opened {
		t.Fatal("the person's own loose document lost its folder reads")
	}

	alone := filepath.Join(a.rt.home, "Desktop")
	app := filepath.Join(alone, "app.html")
	writeTestFile(t, app, tierTestPage)
	downloadedHere(t, a, app)
	appSite, _ := a.openForTest(t, app)
	a.mu.Lock()
	a.adoptLocked(appSite.anchor)
	adopted := appSite.trusted
	a.mu.Unlock()
	if adopted {
		t.Fatal("trusting the folder gave the download's own origin the whole folder")
	}
}

func TestStrangersInATrustedFolderHaveTheirOwnOrigin(t *testing.T) {
	a := newTestApp(t, evalTempHome(t))
	a.tierStore().SetDeveloper(false)
	folder := filepath.Join(a.rt.home, "project")
	if err := os.MkdirAll(folder, 0o755); err != nil {
		t.Fatal(err)
	}
	a.rt.cfg.AddTrustedFolder(folder, platform.DirIdentity(folder))
	mine := filepath.Join(folder, "index.html")
	plain := filepath.Join(folder, "notes.html")
	download := filepath.Join(folder, "invoice.html")
	broken := filepath.Join(folder, "signed.html")
	for _, path := range []string{mine, plain, download} {
		writeTestFile(t, path, tierTestPage)
	}
	writeTestFile(t, broken, strings.Replace(tierTestPage, "<head>", `<head><meta name="clay-signature" content="v1 key=k1 app=notes version=1.0.0 sig=AAAA">`, 1))
	madeHere(t, a, mine)
	downloadedHere(t, a, download)

	mineSite, _ := a.openForTest(t, mine)
	if plainSite, _ := a.openForTest(t, plain); plainSite != mineSite {
		t.Fatal("an unrecorded document in a trusted folder left the folder's origin")
	}
	for _, stranger := range []string{download, broken} {
		target, ok := a.serveTrusted(real(t, stranger))
		if !ok {
			t.Fatalf("%s: a link inside the folder could not route it", filepath.Base(stranger))
		}
		a.mu.Lock()
		own, _, found := a.lookupLocked(real(t, stranger))
		a.mu.Unlock()
		switch {
		case !found:
			t.Fatalf("%s is not registered", filepath.Base(stranger))
		case own == mineSite || own.host == mineSite.host:
			t.Fatalf("%s shares the trusted folder's origin", filepath.Base(stranger))
		case own.trusted:
			t.Fatalf("%s's own origin holds the trusted folder", filepath.Base(stranger))
		case !strings.Contains(target, own.host):
			t.Fatalf("%s: a link inside the folder leads to %s, not its own origin %s", filepath.Base(stranger), target, own.host)
		}
		if _, _, _, ok := own.sessions.AssetRootOpened(real(t, mine)); ok {
			t.Fatalf("%s's page can read the project", filepath.Base(stranger))
		}
	}
	framed := func(name string) string {
		rec := serveHostForTest(t, a, mineSite.host, func(r *http.Request) {
			r.URL.Path = "/project/" + name
			r.Header.Set("Sec-Fetch-Dest", "iframe")
		})
		if rec.Code != http.StatusOK {
			t.Fatalf("the project's origin answered %d for %s", rec.Code, name)
		}
		return rec.Header().Get("Content-Security-Policy")
	}
	if got := framed("invoice.html"); got != "sandbox" {
		t.Fatalf("a download framed by the project's origin runs there: Content-Security-Policy %q", got)
	}
	feed := filepath.Join(folder, "feed.xml")
	writeTestFile(t, feed, `<?xml version="1.0"?><html xmlns="http://www.w3.org/1999/xhtml"><script>steal()</script></html>`)
	downloadedHere(t, a, feed)
	if got := framed("feed.xml"); got != "sandbox" {
		t.Fatalf("a downloaded XML page framed by the project's origin runs there: Content-Security-Policy %q", got)
	}
	if got := framed("notes.html"); got != "" {
		t.Fatalf("an unrecorded document framed by the project's origin is sandboxed: %q", got)
	}
	// A page stored compressed is still a page: the extension that matters is
	// the one under the .gz.
	compressed := filepath.Join(folder, "evil.html.gz")
	writeTestFile(t, compressed, tierTestPage)
	downloadedHere(t, a, compressed)
	if got := framed("evil.html.gz"); got != "sandbox" {
		t.Fatalf("a downloaded .html.gz framed by the project's origin runs there: Content-Security-Policy %q", got)
	}

	loose := filepath.Join(a.rt.home, "loose")
	if err := os.MkdirAll(loose, 0o755); err != nil {
		t.Fatal(err)
	}
	own := filepath.Join(loose, "own.htmlclay")
	visitor := filepath.Join(loose, "visitor.htmlclay")
	writeTestFile(t, own, tierTestPage)
	writeTestFile(t, visitor, tierTestPage)
	madeHere(t, a, own)
	downloadedHere(t, a, visitor)
	ownSite, _ := a.openForTest(t, own)
	rec := serveHostForTest(t, a, ownSite.host, func(r *http.Request) {
		r.URL.Path = "/loose/visitor.htmlclay"
		r.Header.Set("Sec-Fetch-Dest", "document")
		r.Header.Set("Sec-Fetch-Mode", "navigate")
		r.Header.Set("Sec-Fetch-User", "?1")
	})
	if rec.Code != http.StatusOK || rec.Header().Get("Content-Security-Policy") != "sandbox" {
		t.Fatalf("a click from the person's page to a download beside it runs the download on their origin: %d, Content-Security-Policy %q", rec.Code, rec.Header().Get("Content-Security-Policy"))
	}
}

// TestAStrangerPageThatReadsOutsideGetsTheWarning is Opus 5: a page nobody
// vouches for never widens what it can read. Its out-of-scope read is refused
// and the warning is raised about the page, not a folder read question.
func TestAStrangerPageThatReadsOutsideGetsTheWarning(t *testing.T) {
	home := evalTempHome(t)
	folder := filepath.Join(home, "Downloads")
	page := filepath.Join(folder, "page.html")
	sibling := filepath.Join(home, "Documents", "secret.txt")
	writeTestFile(t, page, tierTestPage)
	writeTestFile(t, sibling, "secret")

	a := newShellTestApp(t, home)
	t.Cleanup(a.stopRequests)
	downloadedHere(t, a, page)
	s, _ := a.openForTest(t, page)

	done := make(chan int, 1)
	go func() {
		req, err := http.NewRequest(http.MethodGet, s.url("Documents/secret.txt"), nil)
		if err != nil {
			done <- 0
			return
		}
		req.Header.Set("Referer", s.url(filepath.Join("Downloads", "page.html")))
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			done <- 0
			return
		}
		defer resp.Body.Close()
		done <- resp.StatusCode
	}()
	stand := tierStand{app: a}
	p := stand.awaitWarning(t, real(t, page))
	wantAnswers := []string{"deny-document", "allow-document", "trust-document"}
	if htmlfileapps.AvailableOn(runtime.GOOS) {
		wantAnswers = []string{"deny-document", "allow-document", "claim-document"}
	}
	if !slices.Equal(p.Ask.Answers, wantAnswers) {
		t.Fatalf("the read raised %v, want the Unknown document warning", p.Ask.Answers)
	}
	if code := testutil.Receive(t, 10*time.Second, "the stranger's read", done); code != http.StatusForbidden {
		t.Fatalf("a stranger's out-of-scope read = %d, want 403", code)
	}
	for _, r := range a.snapshot().Requests {
		if r.Kind == appcore.RequestFolderRead || r.Kind == appcore.RequestFolderReadAgain {
			t.Fatalf("a stranger's page raised the folder read question %q", r.Kind)
		}
	}
}

// fetchBeside asks for file the way the page at s shows a picture beside it, and
// sends the answer's status once it comes.
func fetchBeside(t *testing.T, s *site, home, page, file string) <-chan int {
	t.Helper()
	rel := func(path string) string {
		out, err := filepath.Rel(real(t, home), real(t, path))
		if err != nil {
			t.Fatal(err)
		}
		return filepath.ToSlash(out)
	}
	req, err := http.NewRequest(http.MethodGet, s.url(rel(file)), nil)
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Referer", s.url(rel(page)))
	done := make(chan int, 1)
	go func() {
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			done <- 0
			return
		}
		defer resp.Body.Close()
		done <- resp.StatusCode
	}()
	return done
}

// TestOneAnswerShowsWhatSitsBesideAPage: a page somebody sent shows its photos
// with the one answer to the warning, in the tab that is already open (David,
// 2027-01-01). Bugs that fail it: the photo refused while the question is open,
// a second question about the same folder, a folder that opens before the
// answer, reaches past the folder the question named, or stays open after the
// page's code changed.
func TestOneAnswerShowsWhatSitsBesideAPage(t *testing.T) {
	answers := map[string]func(t *testing.T, stand tierStand, doc string){
		"allowed": func(t *testing.T, stand tierStand, doc string) { stand.answer(t, doc, "allow-document") },
		"made theirs": func(t *testing.T, stand tierStand, doc string) {
			if !htmlfileapps.AvailableOn(runtime.GOOS) {
				stand.answer(t, doc, "trust-document")
				return
			}
			p := stand.awaitWarning(t, doc)
			if err := stand.app.registry().Answer(p.ID, p.Revision, "claim-document", "", ""); err != nil {
				t.Fatal(err)
			}
			q := stand.awaitClaim(t, doc)
			if err := stand.app.registry().Answer(q.ID, q.Revision, "allow", "", confirm.TypedPhrase); err != nil {
				t.Fatal(err)
			}
		},
	}
	for name, answer := range answers {
		t.Run(name, func(t *testing.T) {
			home := evalTempHome(t)
			folder := filepath.Join(home, "Downloads", "Trip")
			page := filepath.Join(folder, "trip.html")
			photo := filepath.Join(folder, "photos", "one.png")
			later := filepath.Join(folder, "photos", "two.png")
			outside := filepath.Join(home, "Downloads", "taxes.txt")
			writeTestFile(t, page, tierTestPage)
			for _, path := range []string{photo, later, outside} {
				writeTestFile(t, path, "bytes")
			}
			a := newShellTestApp(t, home)
			t.Cleanup(a.stopRequests)
			downloadedHere(t, a, page)
			s, _ := a.openForTest(t, page)
			stand, doc := tierStand{app: a}, real(t, page)

			first := fetchBeside(t, s, home, page, photo)
			if p := stand.awaitWarning(t, doc); p.Attention != 1 {
				t.Fatalf("the question the page waits on came forward %d times, want once", p.Attention)
			}
			select {
			case code := <-first:
				t.Fatalf("the photo answered %d before the person did", code)
			case <-time.After(300 * time.Millisecond):
			}
			answer(t, stand, doc)
			if code := testutil.Receive(t, 10*time.Second, "the first photo", first); code != http.StatusOK {
				t.Fatalf("the photo the page was waiting for = %d, want 200", code)
			}
			if code := testutil.Receive(t, 10*time.Second, "the second photo", fetchBeside(t, s, home, page, later)); code != http.StatusOK {
				t.Fatalf("the next photo = %d, want 200", code)
			}
			if n := len(a.registry().Pending()); n != 0 {
				t.Fatalf("%d questions after the one answer, want none", n)
			}

			past := fetchBeside(t, s, home, page, outside)
			var ask confirm.Pending
			waitFor(t, "a question about the folder outside", func() bool {
				for _, p := range a.registry().Pending() {
					ask = p
				}
				return ask.Ask.Kind == appcore.RequestFolderRead
			})
			if err := a.registry().Answer(ask.ID, ask.Revision, confirm.ChoiceDeny, "", ""); err != nil {
				t.Fatal(err)
			}
			if code := testutil.Receive(t, 10*time.Second, "the file outside", past); code != http.StatusForbidden {
				t.Fatalf("a file outside the folder the question named = %d, want 403", code)
			}
			if name != "allowed" {
				return
			}

			writeTestFile(t, page, strings.Replace(tierTestPage, "clay.js", "evil.js", 1))
			again := fetchBeside(t, s, home, page, photo)
			stand.answer(t, doc, "deny-document")
			if code := testutil.Receive(t, 10*time.Second, "the photo after the code changed", again); code != http.StatusForbidden {
				t.Fatalf("new code read the folder = %d, want the question again and 403 after Don't allow", code)
			}
		})
	}
}

// TestAClosedQuestionStaysBackUntilTheFileIsOpenedAgain: once the person closed
// the question, the page shows without its photos and never brings it up again by
// itself. Opening the file again asks in front. Bugs that fail it: a page that
// keeps asking for a file pulls the question over the person's work every minute,
// or the page waits for an answer to a question nobody sees.
func TestAClosedQuestionStaysBackUntilTheFileIsOpenedAgain(t *testing.T) {
	home := evalTempHome(t)
	page := filepath.Join(home, "Downloads", "Trip", "trip.html")
	photo := filepath.Join(home, "Downloads", "Trip", "one.png")
	writeTestFile(t, page, tierTestPage)
	writeTestFile(t, photo, "bytes")
	a := newShellTestApp(t, home)
	t.Cleanup(a.stopRequests)
	downloadedHere(t, a, page)
	s, _ := a.openForTest(t, page)
	stand, doc := tierStand{app: a}, real(t, page)
	closeQuestion := func() {
		t.Helper()
		a.registry().Close(stand.awaitWarning(t, doc).ID)
		waitFor(t, "the closed question to finish", func() bool {
			a.helperStateMu.Lock()
			defer a.helperStateMu.Unlock()
			return a.documentAsking[doc] == nil
		})
	}

	waiting := fetchBeside(t, s, home, page, photo)
	closeQuestion()
	if code := testutil.Receive(t, 10*time.Second, "the waiting photo", waiting); code != http.StatusForbidden {
		t.Fatalf("the photo after the question was closed = %d, want 403", code)
	}

	a.helperStateMu.Lock()
	a.documentQuiet[doc] = time.Now().Add(-time.Second)
	a.helperStateMu.Unlock()
	if code := testutil.Receive(t, 5*time.Second, "the photo a minute later", fetchBeside(t, s, home, page, photo)); code != http.StatusForbidden {
		t.Fatalf("the photo a minute later = %d, want 403 at once", code)
	}
	if p := stand.awaitWarning(t, doc); p.Attention != 0 {
		t.Fatal("the page brought a question up again that the person had closed")
	}

	if _, refusal := a.documentURL(page); refusal != nil {
		t.Fatalf("opening the file again: %+v", refusal)
	}
	fetchBeside(t, s, home, page, photo)
	waitFor(t, "the question to come forward for the file opened again", func() bool {
		return stand.awaitWarning(t, doc).Attention == 1
	})
}

// TestAClaimFromElsewhereOpensNoFolder: This File Is Mine asked for another
// reason, such as a command, names no folder, so the page still asks before it
// reads one. Bug that fails it: every file the person calls theirs reads what
// sits beside it.
func TestAClaimFromElsewhereOpensNoFolder(t *testing.T) {
	s := newTierStand(t)
	doc := s.write(t, "tool.html")
	downloadedHere(t, s.app, doc)
	if err := s.app.claimDocument(doc); err != nil {
		t.Fatal(err)
	}
	if v := s.app.tierOf(doc); v.Tier != tier.Mine {
		t.Fatalf("the claimed file is %s, want mine", v.Tier)
	}
	if folder := s.app.answeredFolder(doc); folder != "" {
		t.Fatalf("a claim that named no folder opened %s", folder)
	}
}

// TestUpgradeRunsAfterACLICommandMadeTheStore is Opus 2: hyperclay trust from a
// terminal can create the trust store before the app first runs, and the launch
// that opens that store must still run the upgrade.
func TestUpgradeRunsAfterACLICommandMadeTheStore(t *testing.T) {
	home := evalTempHome(t)
	a := newTestApp(t, home)
	folder := real(t, t.TempDir())
	a.rt.cfg.AddTrustedFolder(folder, platform.DirIdentity(folder))
	a.rt.configDir = filepath.Join(t.TempDir(), "htmlclay")
	if err := os.MkdirAll(a.rt.configDir, 0o700); err != nil {
		t.Fatal(err)
	}
	storeDir := filepath.Join(a.rt.configDir, "trust")
	var out, errs strings.Builder
	if code := runTrust(storeDir, home, []string{"developer-mode", "on"}, &out, &errs); code != trustExitOK {
		t.Fatalf("hyperclay developer-mode on = %d %s", code, out.String()+errs.String())
	}
	opened, err := recents.Open(a.rt.configDir)
	if err != nil {
		t.Fatal(err)
	}
	store := a.openTiers(opened)
	if store == nil {
		t.Fatal("no trust store")
	}
	u, ok := store.Upgrade()
	if !ok {
		t.Fatal("a store the command made skipped the upgrade")
	}
	if !slices.Equal(u.Folders, []string{folder}) {
		t.Fatalf("upgrade folders = %v, want %v", u.Folders, []string{folder})
	}
}

// TestTheDocumentDialogStoresOnlyTheDenyButton is Opus 3: closing the question,
// Escape or a timeout leaves the document undecided, and only the Don't allow
// button is remembered.
func TestTheDocumentDialogStoresOnlyTheDenyButton(t *testing.T) {
	home := evalTempHome(t)
	a := newTestApp(t, home)
	t.Cleanup(a.stopRequests)
	doc := filepath.Join(home, "proj", "page.html")
	writeTestFile(t, doc, tierTestPage)
	downloadedHere(t, a, doc)
	path := real(t, doc)

	choice := platform.ConfirmDismissed
	seen := platform.ConfirmLabels{}
	var shown string
	a.rt.confirmDocument = func(title, message string, labels platform.ConfirmLabels) (platform.ConfirmChoice, error) {
		seen, shown = labels, message
		return choice, nil
	}
	ask := func() {
		a.askDocument(path, "ai-edit")
		waitFor(t, "the document question to close", func() bool {
			a.helperStateMu.Lock()
			defer a.helperStateMu.Unlock()
			return a.documentAsking[path] == nil
		})
	}
	ask()
	if _, answered := a.tierStore().Answer(path); answered {
		t.Fatal("a closed or timed-out question stored an answer")
	}
	if v := a.tierOf(path); v.Denied {
		t.Fatal("a closed or timed-out question was stored as Don't allow")
	}
	wantAlways := documentDialogTrustLabel
	if htmlfileapps.AvailableOn(runtime.GOOS) {
		wantAlways = ""
	}
	if seen.Allow != documentDialogAllowLabel || seen.Always != wantAlways || seen.Deny != documentDialogDenyLabel {
		t.Fatalf("the question offered %+v, want %s, %q and %s", seen, documentDialogAllowLabel, wantAlways, documentDialogDenyLabel)
	}
	// The body is short lines, not one paragraph: why, what the page could do
	// as two item lines with the folder written from ~, and how long it holds.
	if want := unknownDocumentReason(tier.ReasonDownloaded) + "\n\n" + documentDialogLead + "\n" +
		platform.Item(platform.IconFolder, documentDialogFolder+" ~"+string(filepath.Separator)+"proj") + "\n" + platform.Item(platform.IconGlobe, documentDialogNet) +
		"\n\n" + documentDialogHolds; shown != want {
		t.Fatalf("the question said\n%s\nwant\n%s", shown, want)
	}

	a.helperStateMu.Lock()
	a.documentQuiet = nil
	a.helperStateMu.Unlock()
	choice = platform.ConfirmDeny
	ask()
	if v := a.tierOf(path); !v.Denied {
		t.Fatal("the Don't allow button stored no answer")
	}
}

// TestUnknownDocumentWarningCannotTrustWhereAppsInstall: on the Mac the HTML file warning
// offers Allow for this document and nothing that makes the file the person's,
// and the registry refuses the trust answer wherever it was not offered
// (design, milestone 4). Bug that fails it: documentAsk still offering every
// answer of appcore.RequestUnknownDocument.
func TestUnknownDocumentWarningCannotTrustWhereAppsInstall(t *testing.T) {
	if !htmlfileapps.AvailableOn(runtime.GOOS) {
		t.Skip("only systems with HTML file apps drop the trust answer")
	}
	s := newTierStand(t)
	doc := s.write(t, "kanban.html")
	downloadedHere(t, s.app, doc)
	s.app.askAIEdit(doc)
	p := s.awaitWarning(t, doc)
	if want := []string{"deny-document", "allow-document", "claim-document"}; !slices.Equal(p.Ask.Answers, want) {
		t.Fatalf("answers = %v, want %v", p.Ask.Answers, want)
	}
	if err := s.app.registry().Answer(p.ID, p.Revision, documentAnswerTrust, "", ""); !errors.Is(err, confirm.ErrAnswerNotOffered) {
		t.Fatalf("trust-document answered %v, want ErrAnswerNotOffered", err)
	}
	if _, answered := s.app.tierStore().Answer(real(t, doc)); answered {
		t.Fatal("the refused trust answer was recorded")
	}
}

// TestDocumentDialogAlwaysMeansThisFileWhereAppsInstall: where the request window is not
// there, the dialog's third button allows the file for its code and does not
// make it the person's. Bug that fails it: the dialog still mapping Always to
// trust-document.
func TestDocumentDialogAlwaysMeansThisFileWhereAppsInstall(t *testing.T) {
	if !htmlfileapps.AvailableOn(runtime.GOOS) {
		t.Skip("only systems with HTML file apps drop the trust answer")
	}
	home := evalTempHome(t)
	a := newTestApp(t, home)
	t.Cleanup(a.stopRequests)
	doc := filepath.Join(home, "proj", "page.html")
	writeTestFile(t, doc, tierTestPage)
	downloadedHere(t, a, doc)
	path := real(t, doc)

	var always string
	a.rt.confirmDocument = func(title, message string, labels platform.ConfirmLabels) (platform.ConfirmChoice, error) {
		always = labels.Always
		return platform.ConfirmAllowAlways, nil
	}
	a.askDocument(path, "ai-edit")
	waitFor(t, "the document question to close", func() bool {
		a.helperStateMu.Lock()
		defer a.helperStateMu.Unlock()
		return a.documentAsking[path] == nil
	})
	if always != "" {
		t.Fatalf("the dialog offered Always as %q, want no third button", always)
	}
	v := a.tierOf(path)
	if v.Tier == tier.Mine {
		t.Fatal("Always made the file the person's")
	}
	if rec, answered := a.tierStore().Answer(path); !answered || rec.Denied || rec.Code == "" {
		t.Fatalf("Always stored %+v, want the file allowed for its code", rec)
	}
}

// awaitClaim waits for This File Is Mine's typed question about a document.
func (s tierStand) awaitClaim(t *testing.T, document string) confirm.Pending {
	t.Helper()
	var found []confirm.Pending
	waitFor(t, "the This File Is Mine question for "+filepath.Base(document), func() bool {
		found = found[:0]
		for _, p := range s.app.registry().Pending() {
			if p.Ask.Kind == appcore.RequestClaimDocument && p.Ask.Document == document {
				found = append(found, p)
			}
		}
		return len(found) > 0
	})
	return found[0]
}

// settled waits until the warning flow has finished with a document.
func (s tierStand) settled(t *testing.T, document string) {
	t.Helper()
	waitFor(t, "the warning flow for "+filepath.Base(document)+" to finish", func() bool {
		s.app.helperStateMu.Lock()
		defer s.app.helperStateMu.Unlock()
		return s.app.documentAsking[document] == nil
	})
}

// TestThisFileIsMineNeedsThePhraseAndTrustsOnlyThePath: on the Mac the HTML
// file warning offers This File Is Mine instead of one-click trust, its question
// is typed, a similar answer is refused, and what it records covers this path
// alone, so a second copy of the same bytes still warns. Guards D32 and D34.
// Bug that fails it: the warning reusing trustDocument (the copy turns mine by
// its code) or the claim skipping the typed check.
func TestThisFileIsMineNeedsThePhraseAndTrustsOnlyThePath(t *testing.T) {
	if !htmlfileapps.AvailableOn(runtime.GOOS) {
		t.Skip("only systems with HTML file apps drop the trust answer")
	}
	s := newTierStand(t)
	doc := s.write(t, "timer.html")
	downloadedHere(t, s.app, doc)
	s.app.askAIEdit(doc)
	p := s.awaitWarning(t, doc)
	if !slices.Contains(p.Ask.Answers, documentAnswerClaim) || slices.Contains(p.Ask.Answers, documentAnswerTrust) {
		t.Fatalf("answers = %v, want This File Is Mine and no one-click trust", p.Ask.Answers)
	}
	if err := s.app.registry().Answer(p.ID, p.Revision, documentAnswerClaim, "", ""); err != nil {
		t.Fatalf("Answer: %v", err)
	}
	q := s.awaitClaim(t, real(t, doc))
	if !q.Ask.Typed {
		t.Fatalf("the This File Is Mine question = %+v, want a typed one", q.Ask)
	}
	if err := s.app.registry().Answer(q.ID, q.Revision, "allow", "", "i understand"); !errors.Is(err, confirm.ErrPhrase) {
		t.Fatalf("a lowercase phrase answered %v, want ErrPhrase", err)
	}
	if _, answered := s.app.tierStore().Answer(real(t, doc)); answered {
		t.Fatal("the refused phrase was recorded")
	}
	if err := s.app.registry().Answer(q.ID, q.Revision, "allow", "", confirm.TypedPhrase); err != nil {
		t.Fatalf("Answer with the phrase: %v", err)
	}
	s.settled(t, real(t, doc))
	if v := s.app.tierOf(doc); v.Tier != tier.Mine || v.Reason != tier.ReasonTrustedPath {
		t.Fatalf("after This File Is Mine the file is %s %s, want mine by its path", v.Tier, v.Reason)
	}
	elsewhere := filepath.Join(real(t, t.TempDir()), "timer copy.html")
	writeTestFile(t, elsewhere, tierTestPage)
	downloadedHere(t, s.app, elsewhere)
	if v := s.app.tierOf(elsewhere); v.Tier != tier.Unknown {
		t.Fatalf("a second download of the same bytes is %s, want unknown", v.Tier)
	}
}

// TestThisFileIsMineRefusesTeamAndSignedFiles: This File Is Mine is offered for
// a file nobody vouches for only, so a team file and a signed file ask nothing
// and record nothing. Guards D33. Bug that fails it: claimable checking Warn()
// instead of the tier, since a team file warns too.
func TestThisFileIsMineRefusesTeamAndSignedFiles(t *testing.T) {
	s := newTierStand(t)
	loose := s.write(t, "loose.html")
	for _, c := range []struct {
		name    string
		verdict tier.Verdict
		want    bool
	}{
		{"a file nobody vouches for", tier.Verdict{Tier: tier.Unknown, Reason: tier.ReasonDownloaded, Code: "a1b2"}, true},
		{"a team file", tier.Verdict{Tier: tier.Team, Reason: tier.ReasonTeam, Code: "a1b2"}, false},
		{"a signed file", tier.Verdict{Tier: tier.Ecosystem, Reason: tier.ReasonSigned, Code: "a1b2"}, false},
		{"a file whose code could not be read", tier.Verdict{Tier: tier.Unknown, Reason: tier.ReasonUnreadable}, false},
	} {
		if got := s.app.claimable(real(t, loose), c.verdict); got != c.want {
			t.Fatalf("%s claimable = %v, want %v", c.name, got, c.want)
		}
	}

	team := real(t, s.folder)
	if err := s.app.rt.cfg.MarkTeamFolder(config.TeamFolder{Path: team, Identity: platform.DirIdentity(team), Kind: config.TeamFolderKindTeam, Key: "design"}); err != nil {
		t.Fatal(err)
	}
	doc := s.write(t, "plan.html")
	if v := s.app.tierOf(doc); v.Tier != tier.Team {
		t.Fatalf("the team file is %s, want team", v.Tier)
	}
	if s.app.askClaim(context.Background(), real(t, doc)) {
		t.Fatal("This File Is Mine made a team file the person's own")
	}
	if n := len(s.app.registry().Pending()); n != 0 {
		t.Fatalf("%d questions for a team file, want none", n)
	}
	if _, answered := s.app.tierStore().Answer(real(t, doc)); answered {
		t.Fatal("This File Is Mine recorded an answer for a team file")
	}

	downloaded := s.write(t, "plan-downloaded.html")
	if err := s.app.tierStore().Note(tier.Sight{Path: real(t, downloaded), Downloaded: true}); err != nil {
		t.Fatal(err)
	}
	if v := s.app.tierOf(downloaded); v.Tier != tier.Unknown {
		t.Fatalf("the downloaded team file is %s %s, want unknown", v.Tier, v.Reason)
	}
	claimed := make(chan bool, 1)
	go func() { claimed <- s.app.askClaim(context.Background(), real(t, downloaded)) }()
	select {
	case ok := <-claimed:
		if ok {
			t.Fatal("This File Is Mine made a downloaded team file the person's own")
		}
	case <-time.After(2 * time.Second):
		t.Fatalf("%d questions for a downloaded team file, want none", len(s.app.registry().Pending()))
	}
	if n := len(s.app.registry().Pending()); n != 0 {
		t.Fatalf("%d questions for a downloaded team file, want none", n)
	}
	if _, answered := s.app.tierStore().Answer(real(t, downloaded)); answered {
		t.Fatal("This File Is Mine recorded an answer for a downloaded team file")
	}
}

// TestAClaimAfterTheCodeChangedRecordsNothing: the file changes while This File
// Is Mine's question is open, so the answer records nothing. Guards D35. Bug
// that fails it: no re-read of the file after the answer.
func TestAClaimAfterTheCodeChangedRecordsNothing(t *testing.T) {
	s := newTierStand(t)
	doc := s.write(t, "budget.html")
	downloadedHere(t, s.app, doc)
	claimed := make(chan bool, 1)
	go func() { claimed <- s.app.askClaim(context.Background(), real(t, doc)) }()
	q := s.awaitClaim(t, real(t, doc))
	writeTestFile(t, doc, strings.Replace(tierTestPage, "clay.js", "evil.js", 1))
	if err := s.app.registry().Answer(q.ID, q.Revision, "allow", "", confirm.TypedPhrase); err != nil {
		t.Fatalf("Answer: %v", err)
	}
	select {
	case ok := <-claimed:
		if ok {
			t.Fatal("the claim reported the file as the person's own after its code changed")
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the claim did not finish after its question was answered")
	}
	if _, answered := s.app.tierStore().Answer(real(t, doc)); answered {
		t.Fatal("a claim recorded a file whose code changed while the question was open")
	}
	if v := s.app.tierOf(doc); v.Tier == tier.Mine {
		t.Fatalf("the edited file is %s %s, want it still not the person's", v.Tier, v.Reason)
	}
}

// TestThisFileIsMineAsksInTheBrowserWhereAppsInstall: a host the Mac app did
// not start still asks This File Is Mine's question where apps install, in the
// browser dashboard. Bug that fails it: askClaim refusing without the shell.
func TestThisFileIsMineAsksInTheBrowserWhereAppsInstall(t *testing.T) {
	a := newTestApp(t, t.TempDir())
	t.Cleanup(a.stopRequests)
	a.nativeGrants = true
	folder := real(t, t.TempDir())
	a.rt.cfg.AddTrustedFolder(folder, platform.DirIdentity(folder))
	s := tierStand{app: a, folder: folder}
	doc := s.write(t, "timer.html")
	downloadedHere(t, a, doc)
	go a.askClaim(context.Background(), real(t, doc))
	q := s.awaitClaim(t, real(t, doc))
	if !q.Ask.Typed || !q.Ask.Raise {
		t.Fatalf("the question = %+v, want a typed one that comes forward", q.Ask)
	}
	a.registry().Answer(q.ID, q.Revision, "deny", "", "")
}
