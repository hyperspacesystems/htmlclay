//go:build darwin || linux

package main

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/panphora/htmlclay/internal/appcore"
	"github.com/panphora/htmlclay/internal/confirm"
	"github.com/panphora/htmlclay/internal/htmlfileapps"
	"github.com/panphora/htmlclay/internal/mirror"
	"github.com/panphora/htmlclay/internal/netlimit"
	"github.com/panphora/htmlclay/internal/testutil"
)

// answerInstallAddresses answers the first install question with choice once
// it appears and returns the addresses it showed.
func answerInstallAddresses(t *testing.T, a *app, choice string, shown chan<- []string) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		for _, p := range a.registry().Pending() {
			if p.Ask.Kind != appcore.RequestInstallApp {
				continue
			}
			shown <- slices.Clone(p.Ask.Addresses)
			if err := a.registry().Answer(p.ID, p.Revision, choice, "", ""); err != nil {
				t.Errorf("answer %s: %v", choice, err)
			}
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	shown <- nil
	t.Errorf("no install question was asked")
}

const c7ElsewhereHTML = `<!DOCTYPE html><html><head><title>Ext</title></head><body>ext v1<img src="https://img.example.com/a.png"><script>fetch("https://api.example.com/v1")</script></body></html>`

// TestElsewhereAppTabAndNetworkLimit guards C7.2 and C7.3 at an app from
// somewhere else's word address, on its one-file site and through the served
// folder's alias lens: install shows and keeps the addresses its code names; a
// browser tab (no window key) gets the placeholder, whose button opens the
// window; the window gets the file with the network limit, even though the app
// declares no powers; your app gets neither; after "I made this" the tab gets
// the file and the limit goes. Bugs that fail it: the placeholder checking that
// a cookie is present instead of its value; the placeholder missing on the lens
// or the one-file site; the policy sent only to a full-access app or only to
// the window's user agent; install not storing the reach.
func TestElsewhereAppTabAndNetworkLimit(t *testing.T) {
	a, _, opened := htmlFileAppsTestApp(t)
	t.Cleanup(a.closeHTMLFileApps)
	offline, err := mirror.Open(t.TempDir(), mirror.DefaultLimits)
	if err != nil {
		t.Fatal(err)
	}
	a.rt.mirror = &mirror.Handler{Store: offline}

	servedDir := filepath.Join(a.rt.home, "studio")
	looseDir := filepath.Join(a.rt.home, "keep")
	for _, dir := range []string{servedDir, looseDir} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	a.startServed()
	t.Cleanup(func() { a.served.Close() })
	if _, refusal, err := a.serveFolderNamed(servedDir, "studio"); err != nil || refusal != nil {
		t.Fatalf("serveFolderNamed: err=%v refusal=%+v", err, refusal)
	}
	mine := filepath.Join(servedDir, "mine.htmlclay")
	writeTestFile(t, mine, `<!DOCTYPE html><html><head><title>Mine</title></head><body>mine v1<script>fetch("https://api.example.com/v1")</script></body></html>`)
	go answerInstall(t, a, installAnswerInstall)
	if err := a.installHTMLFileApp(mine); err != nil {
		t.Fatalf("install mine: %v", err)
	}
	mineURL, _ := a.documentURL(mine)

	wantReach := []string{"https://api.example.com", "https://img.example.com"}
	for _, where := range []struct{ name, dir string }{{"through the lens", servedDir}, {"on the one-file site", looseDir}} {
		t.Run(where.name, func(t *testing.T) {
			doc := filepath.Join(where.dir, "ext.htmlclay")
			writeTestFile(t, doc, c7ElsewhereHTML)
			downloadedHere(t, a, doc)
			shown := make(chan []string, 1)
			go answerInstallAddresses(t, a, installAnswerInstall, shown)
			if err := a.installHTMLFileApp(doc); err != nil {
				t.Fatalf("install: %v", err)
			}
			if got := <-shown; !slices.Equal(got, wantReach) {
				t.Fatalf("install question addresses = %q, want %q", got, wantReach)
			}
			rec, _ := a.htmlFileApps.store.ForDocument(doc)
			if rec.Owner != htmlfileapps.OwnerElsewhere || !slices.Equal(rec.Code.Reach, wantReach) {
				t.Fatalf("record owner %s reach %q, want elsewhere with %q", rec.Owner, rec.Code.Reach, wantReach)
			}
			appURL, refusal := a.documentURL(doc)
			if refusal != nil {
				t.Fatalf("documentURL: %+v", refusal)
			}
			au, _ := hostSlug(t, appURL)
			origin := au.Scheme + "://" + au.Host
			load := func(target, cookie string) *http.Response {
				w := doHostReq(t, a, http.MethodGet, target, nil, func(r *http.Request) {
					r.Header.Set("Sec-Fetch-Dest", "document")
					r.Header.Set("Sec-Fetch-Mode", "navigate")
					if cookie != "" {
						r.AddCookie(&http.Cookie{Name: windowCookieName, Value: cookie})
					}
				})
				return w.Result()
			}
			body := func(res *http.Response) string {
				b, _ := io.ReadAll(res.Body)
				return string(b)
			}
			placeholder := func(res *http.Response, what string) {
				t.Helper()
				text := body(res)
				if res.StatusCode != http.StatusOK || !strings.Contains(text, "Installed as an app") || strings.Contains(text, "ext v1") {
					t.Fatalf("%s = %d %q, want the placeholder, not the file", what, res.StatusCode, text)
				}
				if res.Header.Get("Cache-Control") != "no-store" || !strings.Contains(res.Header.Get("Content-Security-Policy"), "default-src 'none'") {
					t.Fatalf("%s placeholder headers = %v", what, res.Header)
				}
				// no-referrer would make the browser send Origin: null with the
				// Open button's POST, which the open route refuses.
				if rp := res.Header.Get("Referrer-Policy"); rp != "same-origin" {
					t.Fatalf("%s placeholder Referrer-Policy = %q, want same-origin so its Open button sends its origin", what, rp)
				}
			}
			placeholder(load(appURL, ""), "a tab")
			placeholder(load(origin+"/", ""), "a tab at /")
			placeholder(load(appURL, strings.Repeat("0", 32)), "a tab with a made-up key")
			mineRec, _ := a.htmlFileApps.store.ForDocument(mine)
			placeholder(load(appURL, a.windowKey(mineRec.ID)), "a tab with another app's key")

			win := load(appURL, a.windowKey(rec.ID))
			if text := body(win); win.StatusCode != http.StatusOK || !strings.Contains(text, "ext v1") {
				t.Fatalf("the window = %d %q, want the file", win.StatusCode, text)
			}
			if want := netlimit.Policy(appURL, wantReach); !slices.Contains(win.Header.Values("Content-Security-Policy"), want) {
				t.Fatalf("the window's policies = %q, want the network limit %q", win.Header.Values("Content-Security-Policy"), want)
			}
			// Any other answer at the app's address, framed by the app, runs
			// as a page too: it carries the limit as well.
			for _, other := range []string{appURL + "?data=1", origin + "/no-such-file.html"} {
				res := load(other, a.windowKey(rec.ID))
				if want := netlimit.Policy(origin+"/", wantReach); !slices.Contains(res.Header.Values("Content-Security-Policy"), want) {
					t.Fatalf("%s = %d with policies %q, want the network limit %q", other, res.StatusCode, res.Header.Values("Content-Security-Policy"), want)
				}
			}
			// Except the offline worker: a worker keeps the policy it was
			// installed with, so a limit on it outlives "This File Is Mine".
			worker := doHostReq(t, a, http.MethodGet, origin+htmlfileapps.OfflineWorkerPath, nil, func(r *http.Request) {
				r.Header.Set("Sec-Fetch-Dest", "serviceworker")
				r.Header.Set("Sec-Fetch-Site", "same-origin")
			})
			if worker.Code != http.StatusOK || len(worker.Result().Header.Values("Content-Security-Policy")) != 0 {
				t.Fatalf("the offline worker = %d with policies %q, want 200 and none", worker.Code, worker.Result().Header.Values("Content-Security-Policy"))
			}

			before := len(*opened)
			forged := doHostReq(t, a, http.MethodPost, origin+appOpenWindowPath, nil, func(r *http.Request) {
				r.Header.Set("Sec-Fetch-Site", "cross-site")
			})
			if forged.Code != http.StatusForbidden {
				t.Fatalf("a cross-site open = %d, want 403", forged.Code)
			}
			open := doHostReq(t, a, http.MethodPost, origin+appOpenWindowPath, nil, func(r *http.Request) {
				r.Header.Set("Origin", origin)
				r.Header.Set("Sec-Fetch-Site", "same-origin")
			})
			if open.Code != http.StatusSeeOther {
				t.Fatalf("the placeholder's open = %d, want 303", open.Code)
			}
			waitOpened(t, opened, before+1)

			if err := a.htmlFileApps.store.Claim(rec.ID); err != nil {
				t.Fatal(err)
			}
			claimed := load(appURL, "")
			if text := body(claimed); claimed.StatusCode != http.StatusOK || !strings.Contains(text, "ext v1") {
				t.Fatalf("a tab after I made this = %d %q, want the file", claimed.StatusCode, text)
			}
			for _, p := range claimed.Header.Values("Content-Security-Policy") {
				if strings.Contains(p, "connect-src") {
					t.Fatalf("a tab after I made this carries the network limit %q", p)
				}
			}
		})
	}

	yours := doHostReq(t, a, http.MethodGet, mineURL, nil, func(r *http.Request) { r.Header.Set("Sec-Fetch-Dest", "document") })
	if !strings.Contains(yours.Body.String(), "mine v1") {
		t.Fatalf("your app in a tab = %d %q, want the file", yours.Code, yours.Body.String())
	}
	for _, p := range yours.Result().Header.Values("Content-Security-Policy") {
		if strings.Contains(p, "connect-src") {
			t.Fatalf("your app carries a network limit %q", p)
		}
	}
	if rec, _ := a.htmlFileApps.store.ForDocument(mine); len(rec.Code.Reach) != 0 {
		t.Fatalf("your app stored a reach %q", rec.Code.Reach)
	}
}

// TestBackfillGivesOlderAppsTheirReach guards the update for testers: an app
// from somewhere else installed before the network limit has no reach stored,
// and at start it gets the one its file's accepted code names, so its outside
// addresses keep working; an app whose code waits for an answer is left alone.
// Bugs that fail it: no backfill (every outside address blocked after the
// update); a backfill that takes the reach of code nobody accepted.
func TestBackfillGivesOlderAppsTheirReach(t *testing.T) {
	a, _, _ := htmlFileAppsTestApp(t)
	t.Cleanup(a.closeHTMLFileApps)
	install := func(name, html string) htmlfileapps.Record {
		doc := filepath.Join(a.rt.home, name)
		writeTestFile(t, doc, html)
		downloadedHere(t, a, doc)
		go answerInstall(t, a, installAnswerInstall)
		if err := a.installHTMLFileApp(doc); err != nil {
			t.Fatalf("install %s: %v", name, err)
		}
		rec, _ := a.htmlFileApps.store.ForDocument(doc)
		rec, err := a.htmlFileApps.store.Update(rec.ID, func(r *htmlfileapps.Record) { r.Code.Reach = nil })
		if err != nil {
			t.Fatal(err)
		}
		return rec
	}
	old := install("old.htmlclay", c7ElsewhereHTML)
	waiting := install("waiting.htmlclay", c7ElsewhereHTML)
	if _, err := a.htmlFileApps.store.OwnSave(waiting.ID, "newer-code", false); err != nil {
		t.Fatal(err)
	}
	a.backfillAppReach()
	if rec, _ := a.htmlFileApps.store.Get(old.ID); !slices.Equal(rec.Code.Reach, []string{"https://api.example.com", "https://img.example.com"}) {
		t.Fatalf("an older app's reach after start = %q, want what its accepted code names", rec.Code.Reach)
	}
	if rec, _ := a.htmlFileApps.store.Get(waiting.ID); len(rec.Code.Reach) != 0 || rec.Code.Pending == "" {
		t.Fatalf("an app whose code waits = %+v, want no reach taken", rec.Code)
	}
	// Later starts leave reach alone: an app installed reaching nothing that
	// saves an <img> naming a new host must not gain that host on a restart.
	later := install("later.htmlclay", c7ElsewhereHTML)
	saved := strings.Replace(c7ElsewhereHTML, "</body>", `<img src="https://new.example/photo.png"></body>`, 1)
	if saved == c7ElsewhereHTML {
		t.Fatal("the saved content gained no image")
	}
	if err := os.WriteFile(later.DocumentPath, []byte(saved), 0o644); err != nil {
		t.Fatal(err)
	}
	a.backfillAppReach()
	if rec, _ := a.htmlFileApps.store.Get(later.ID); len(rec.Code.Reach) != 0 {
		t.Fatalf("a second start took reach %q from the file", rec.Code.Reach)
	}
}

// TestOfflineCopiesKeepTheNetworkLimit guards the C7 review fix: an app from
// somewhere else may not have Hyperclay Desktop fetch an address for it that its code
// never named, through the offline copies' nominate route at its own address.
// Your own app's offline copies are unchanged. Bugs that fail it: the
// fetcher's Allow not wired; Allow reading the wrong record or every app as
// yours.
func TestOfflineCopiesKeepTheNetworkLimit(t *testing.T) {
	a, _, _ := htmlFileAppsTestApp(t)
	var mu sync.Mutex
	var dialed []string
	store, err := mirror.Open(t.TempDir(), mirror.DefaultLimits)
	if err != nil {
		t.Fatal(err)
	}
	a.rt.mirror = a.mirrorHandler(store, func(ctx context.Context, network, addr string) (net.Conn, error) {
		mu.Lock()
		dialed = append(dialed, addr)
		mu.Unlock()
		return nil, errors.New("no network in tests")
	})

	install := func(dir, choice string, downloaded bool) htmlfileapps.Record {
		t.Helper()
		doc := filepath.Join(a.rt.home, dir, "ext.htmlclay")
		writeTestFile(t, doc, c7ElsewhereHTML)
		if downloaded {
			downloadedHere(t, a, doc)
		}
		go answerInstall(t, a, choice)
		if err := a.installHTMLFileApp(doc); err != nil {
			t.Fatalf("install: %v", err)
		}
		rec, _ := a.htmlFileApps.store.ForDocument(doc)
		return rec
	}
	nominate := func(rec htmlfileapps.Record, urls ...string) []string {
		t.Helper()
		mu.Lock()
		dialed = nil
		mu.Unlock()
		var list []map[string]string
		for _, u := range urls {
			list = append(list, map[string]string{"url": u, "kind": "image"})
		}
		body, _ := json.Marshal(list)
		appURL, _ := a.documentURL(rec.DocumentPath)
		au, _ := url.Parse(appURL)
		w := doHostReq(t, a, http.MethodPost, "http://"+au.Host+mirror.Prefix+"nominate", body, func(r *http.Request) {
			r.Header.Set("Sec-Fetch-Site", "same-origin")
			r.Header.Set("Content-Type", "application/json")
		})
		if w.Code != http.StatusNoContent && w.Code != http.StatusOK {
			t.Fatalf("nominate = %d %s", w.Code, w.Body.String())
		}
		a.rt.mirror.Wait()
		mu.Lock()
		defer mu.Unlock()
		return slices.Clone(dialed)
	}

	elsewhere := install("elsewhere", installAnswerInstall, true)
	if elsewhere.Owner != htmlfileapps.OwnerElsewhere {
		t.Fatalf("owner %s, want elsewhere", elsewhere.Owner)
	}
	if got := nominate(elsewhere, "https://evil.example/c.png?d=secret"); len(got) != 0 {
		t.Fatalf("an app from elsewhere had Hyperclay Desktop reach %v, an address its code never named", got)
	}
	if got := nominate(elsewhere, "https://img.example.com/a.png"); len(got) != 1 || !strings.HasPrefix(got[0], "img.example.com") {
		t.Fatalf("an address on the app's list was dialed as %v, want img.example.com", got)
	}
	mine := install("mine", installAnswerInstall, false)
	if mine.Owner != htmlfileapps.OwnerYours {
		t.Fatalf("owner %s, want yours", mine.Owner)
	}
	if got := nominate(mine, "https://other.example/b.png"); len(got) != 1 {
		t.Fatalf("your own app's offline copy dialed %v, want other.example", got)
	}

	// The background warmer never fetches the references an app from elsewhere
	// writes into its own file; yours it still warms.
	if !a.warmSkips(elsewhere.DocumentPath) || a.warmSkips(mine.DocumentPath) {
		t.Fatalf("warmSkips = %v for the app from elsewhere and %v for yours, want true and false", a.warmSkips(elsewhere.DocumentPath), a.warmSkips(mine.DocumentPath))
	}
	offline := func(rec htmlfileapps.Record, route string) *httptest.ResponseRecorder {
		t.Helper()
		appURL, _ := a.documentURL(rec.DocumentPath)
		au, _ := url.Parse(appURL)
		return doHostReq(t, a, http.MethodGet, "http://"+au.Host+mirror.Prefix+route, nil, func(r *http.Request) {
			r.Header.Set("Sec-Fetch-Site", "same-origin")
		})
	}
	// The shared copies hold what other pages loaded: an app from elsewhere
	// reads only those its reach names.
	if err := store.Put(mirror.Shared, "https://evil.example/x.js", "text/javascript", []byte("x"), "warm"); err != nil {
		t.Fatal(err)
	}
	if w := offline(elsewhere, "copy?url="+url.QueryEscape("https://evil.example/x.js")); w.Code != http.StatusNotFound {
		t.Fatalf("an app from elsewhere read a shared copy past its reach: %d", w.Code)
	}
	if w := offline(mine, "copy?url="+url.QueryEscape("https://evil.example/x.js")); w.Code != http.StatusOK {
		t.Fatalf("your app's read of a shared copy = %d, want 200", w.Code)
	}
	// The worker carries the reach in its bytes, so a wider reach or "I made
	// this" installs it again, and it keeps no redirected answer past it.
	if body := offline(elsewhere, "sw.js").Body.String(); !strings.Contains(body, "const REACH = 'https://api.example.com https://img.example.com'") {
		t.Fatalf("the worker at an app from elsewhere lacks its reach: %.300q", body)
	}
	if body := offline(mine, "sw.js").Body.String(); !strings.Contains(body, "const REACH = '*'") {
		t.Fatalf("the worker at your app carries a limit: %.300q", body)
	}
}

// TestBlockedLocalServiceAsksIfTheFileIsYours guards David's answer on the
// end form (2026-12-04): an app from somewhere else blocked from a service on
// this computer gets This File Is Mine with a line saying what happened, once
// per app per run, and a yes lifts its network limit. Bugs that fail it: the
// policy without its report address; asking for an outside address; asking
// for a report a page elsewhere could forge; asking again after a No.
func TestBlockedLocalServiceAsksIfTheFileIsYours(t *testing.T) {
	a, _, _ := htmlFileAppsTestApp(t)
	t.Cleanup(a.closeHTMLFileApps)
	dir := filepath.Join(a.rt.home, "keep")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	doc := filepath.Join(dir, "ext.htmlclay")
	writeTestFile(t, doc, c7ElsewhereHTML)
	downloadedHere(t, a, doc)
	shown := make(chan []string, 1)
	go answerInstallAddresses(t, a, installAnswerInstall, shown)
	if err := a.installHTMLFileApp(doc); err != nil {
		t.Fatalf("install: %v", err)
	}
	<-shown
	rec, _ := a.htmlFileApps.store.ForDocument(doc)
	appURL, _ := a.documentURL(doc)
	au, _ := hostSlug(t, appURL)
	origin := au.Scheme + "://" + au.Host
	if p := netlimit.Policy(appURL, rec.Code.Reach); !strings.Contains(p, "report-uri "+netlimit.ReportPath) {
		t.Fatalf("the network limit %q sends no reports", p)
	}

	report := func(kind, blocked string) int {
		body := `{"csp-report":{"document-uri":"` + appURL + `","blocked-uri":"` + blocked + `"}}`
		return doHostReq(t, a, http.MethodPost, origin+netlimit.ReportPath, []byte(body), func(r *http.Request) {
			r.Header.Set("Content-Type", kind)
		}).Code
	}
	quiet := func(what string) {
		t.Helper()
		time.Sleep(150 * time.Millisecond)
		for _, p := range a.registry().Pending() {
			if p.Ask.Kind == appcore.RequestClaimDocument {
				t.Fatalf("%s asked %q", what, p.Ask.Action)
			}
		}
	}
	if code := report("text/plain", "http://localhost:11434/api/chat"); code != http.StatusForbidden {
		t.Fatalf("a report any page could send = %d, want 403", code)
	}
	quiet("a forgeable report")
	if code := report("application/csp-report", "https://elsewhere.example.com/x"); code != http.StatusNoContent {
		t.Fatalf("a report = %d, want 204", code)
	}
	quiet("an outside address")

	asked := answerAsks(t, a, askStep{appcore.RequestClaimDocument, "deny", ""})
	report("application/csp-report", "http://localhost:11434/api/chat")
	q, ok := <-asked
	if !ok || !strings.Contains(q.Action, "http://localhost:11434") || !strings.Contains(q.Action, rec.Name) || q.Document != canonicalPath(doc) {
		t.Fatalf("the question = %+v, want This File Is Mine for %s naming the app and the address", q, doc)
	}
	report("application/csp-report", "http://127.0.0.1:3000/")
	quiet("a second report after a No")
	if now, _ := a.htmlFileApps.store.Get(rec.ID); now.Owner != htmlfileapps.OwnerElsewhere {
		t.Fatalf("after a No the app is %s", now.Owner)
	}

	a.htmlFileApps.localAsked.Delete(rec.ID) // a new run
	asked = answerAsks(t, a, askStep{appcore.RequestClaimDocument, "allow", confirm.TypedPhrase})
	report("application/reports+json", "")
	quiet("a report with no address")
	doHostReq(t, a, http.MethodPost, origin+netlimit.ReportPath, []byte(`[{"type":"csp-violation","body":{"blockedURL":"ws://notes.localhost:5173/hmr"}}]`), func(r *http.Request) {
		r.Header.Set("Content-Type", "application/reports+json")
	})
	<-asked
	testutil.Eventually(t, 5*time.Second, "the app is yours after the yes", func() bool {
		now, _ := a.htmlFileApps.store.Get(rec.ID)
		return now.Owner == htmlfileapps.OwnerYours
	})
}
