package main

import (
	"bufio"
	"context"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/panphora/htmlclay/internal/mirror"
	"github.com/panphora/htmlclay/internal/server"
)

// freeTestPort returns a port nothing is listening on, for the tests that need a
// legacy per-folder port or a candidate the app must skip.
func freeTestPort(t *testing.T) int {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	port := ln.Addr().(*net.TCPAddr).Port
	ln.Close()
	return port
}

// serveHostForTest drives the one handler directly, with no listener: the routing
// decisions are all in the handler, and the Host header is the whole of its input.
func serveHostForTest(t *testing.T, a *app, host string, mutate func(*http.Request)) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest("GET", "http://"+host+"/", nil)
	if mutate != nil {
		mutate(req)
	}
	rec := httptest.NewRecorder()
	a.serveHost(rec, req)
	return rec
}

func TestServeHostBareLoopbackIsTheIndexPage(t *testing.T) {
	a := buildTestApp(t, t.TempDir(), t.TempDir())
	a.rt.port = 24190
	for _, host := range []string{"localhost:24190", "127.0.0.1:24190", "[::1]:24190"} {
		rec := serveHostForTest(t, a, host, nil)
		if rec.Code != http.StatusOK {
			t.Errorf("%s: status = %d, want 200", host, rec.Code)
		}
		if !strings.Contains(rec.Body.String(), "Hyperclay Desktop is running") {
			t.Errorf("%s: body = %q, want the index page", host, rec.Body.String())
		}
	}
}

func TestServeHostRefusesForeignAndWrongPort(t *testing.T) {
	a := buildTestApp(t, t.TempDir(), t.TempDir())
	a.rt.port = 24190
	for _, host := range []string{"evil.example:24190", "x-0000.localhost:24191", "Bad_Label.localhost:24190"} {
		if rec := serveHostForTest(t, a, host, nil); rec.Code != http.StatusForbidden {
			t.Errorf("%s: status = %d, want 403", host, rec.Code)
		}
	}
}

func TestServeHostUnknownSlugIsTheRecoveryPage(t *testing.T) {
	a := buildTestApp(t, t.TempDir(), t.TempDir())
	a.rt.port = 24190
	rec := serveHostForTest(t, a, "nobody-0000.localhost:24190", nil)
	if rec.Code != http.StatusNotFound {
		t.Fatalf("status = %d, want 404", rec.Code)
	}
	if body := rec.Body.String(); body != string(recoveryPage) {
		t.Fatalf("body = %q, want the recovery page", body)
	}
	if got := rec.Header().Get("Referrer-Policy"); got != "no-referrer" {
		t.Fatalf("Referrer-Policy = %q, want no-referrer", got)
	}
}

// A cross-site load is refused, even for the index page, except the dashboard's
// frame, which Safari sends as cross-site with no Referer: it passes with a
// frame-ancestors naming only the dashboard. Bugs that fail it: refusing every
// cross-site frame (Safari's dashboard shows "Forbidden" for every file); letting
// any cross-site frame or subresource through.
func TestServeHostCrossSiteFetchIsRefusedEvenForTheIndexPage(t *testing.T) {
	a := buildTestApp(t, t.TempDir(), t.TempDir())
	a.rt.port = 24190
	load := func(mode, dest, query string) *httptest.ResponseRecorder {
		return serveHostForTest(t, a, "localhost:24190", func(r *http.Request) {
			r.URL.RawQuery = query
			r.Header.Set("Sec-Fetch-Site", "cross-site")
			r.Header.Set("Sec-Fetch-Mode", mode)
			r.Header.Set("Sec-Fetch-Dest", dest)
		})
	}
	for _, refused := range [][3]string{{"cors", "empty", ""}, {"navigate", "iframe", ""}, {"navigate", "document", "workspace-frame=3"}, {"no-cors", "script", "workspace-frame=3"}} {
		if rec := load(refused[0], refused[1], refused[2]); rec.Code != http.StatusForbidden {
			t.Fatalf("a cross-site %s load (%q) = %d, want 403", refused[1], refused[2], rec.Code)
		}
	}
	frame := load("navigate", "iframe", "workspace-frame=3")
	if frame.Code != http.StatusOK || !slices.Contains(frame.Header().Values("Content-Security-Policy"), "frame-ancestors "+a.dashboardOrigin()) {
		t.Fatalf("the dashboard's frame sent cross-site = %d with policies %q, want 200 framed only by the dashboard", frame.Code, frame.Header().Values("Content-Security-Policy"))
	}
}

// Two folders are two origins on the one port: each hostname serves its own file
// editable and hands out no token for the other folder's file.
func TestTwoFoldersAreTwoHostnamesOnOnePort(t *testing.T) {
	home, _ := filepath.EvalSymlinks(t.TempDir())
	one := filepath.Join(home, "one")
	two := filepath.Join(home, "two")
	pageOne := filepath.Join(one, "index.htmlclay")
	pageTwo := filepath.Join(two, "index.htmlclay")
	writeTestFile(t, pageOne, "<html><body>ONE</body></html>")
	writeTestFile(t, pageTwo, "<html><body>TWO</body></html>")

	a := newTestApp(t, home)
	siteOne, relOne := a.openForTest(t, pageOne)
	siteTwo, relTwo := a.openForTest(t, pageTwo)

	if siteOne.slug == siteTwo.slug {
		t.Fatalf("two folders must get two labels, both are %q", siteOne.slug)
	}
	for _, s := range []*site{siteOne, siteTwo} {
		if s.host != siteHost(s.slug, a.rt.port) {
			t.Fatalf("%s is not %s on the app's port %d", s.host, s.slug, a.rt.port)
		}
	}

	if code, body := fetch(t, siteOne.url(relOne)); code != http.StatusOK || !strings.Contains(body, "ONE") {
		t.Fatalf("the first folder's own file = %d %q", code, body)
	}
	if code, body := fetch(t, siteTwo.url(relTwo)); code != http.StatusOK || !strings.Contains(body, "TWO") {
		t.Fatalf("the second folder's own file = %d %q", code, body)
	}
	if code, body := fetch(t, siteOne.url(relTwo)); strings.Contains(body, "savetoken") {
		t.Fatalf("the first hostname handed out a token for the second folder's file: %d %q", code, body)
	}
}

// A file loose in home anchors at home, which every other such file shares, so it is
// remembered under the file itself. Two of them are two origins, and both addresses
// survive a restart on the same config.
func TestLooseHomeFilesGetTheirOwnStableHostnames(t *testing.T) {
	home, _ := filepath.EvalSymlinks(t.TempDir())
	alpha := filepath.Join(home, "alpha.htmlclay")
	beta := filepath.Join(home, "beta.htmlclay")
	writeTestFile(t, alpha, "<html><body>ALPHA</body></html>")
	writeTestFile(t, beta, "<html><body>BETA</body></html>")

	cfgBase := t.TempDir()
	a := newTestAppWithConfigDir(t, home, cfgBase)
	siteAlpha, _ := a.openForTest(t, alpha)
	siteBeta, _ := a.openForTest(t, beta)
	if siteAlpha.host == siteBeta.host || siteAlpha.slug == siteBeta.slug {
		t.Fatalf("two loose files must not share an origin: %s and %s", siteAlpha.host, siteBeta.host)
	}
	alphaHost, betaHost := siteAlpha.host, siteBeta.host
	a.shutdown()

	restarted := newTestAppWithConfigDir(t, home, cfgBase)
	againAlpha, alphaRel := restarted.openForTest(t, alpha)
	againBeta, betaRel := restarted.openForTest(t, beta)
	if againAlpha.host != alphaHost || againBeta.host != betaHost {
		t.Fatalf("a loose file's address must survive a restart: got %s/%s, want %s/%s",
			againAlpha.host, againBeta.host, alphaHost, betaHost)
	}
	for _, tc := range []struct {
		s      *site
		rel    string
		canary string
	}{{againAlpha, alphaRel, "ALPHA"}, {againBeta, betaRel, "BETA"}} {
		code, body := fetch(t, tc.s.url(tc.rel))
		if code != http.StatusOK || !strings.Contains(body, tc.canary) {
			t.Fatalf("%s = %d %q", tc.s.host, code, body)
		}
	}
}

// A per-folder port remembered from before hostnames is bound at startup, so an old
// bookmark answers with a redirect to the folder's hostname instead of a refusal.
func TestLegacyPortRedirectsToTheHostname(t *testing.T) {
	home, _ := filepath.EvalSymlinks(t.TempDir())
	proj := filepath.Join(home, "proj")
	page := filepath.Join(proj, "index.htmlclay")
	writeTestFile(t, page, "<html><body>index</body></html>")

	cfgBase := t.TempDir()
	first := newTestAppWithConfigDir(t, home, cfgBase)
	if err := first.trustFolderOnlyForTest(proj); err != nil {
		t.Fatal(err)
	}
	first.openForTest(t, page)
	first.shutdown()

	second := newTestAppWithConfigDir(t, home, cfgBase)
	legacy := freeTestPort(t)
	second.rt.cfg.RememberSitePort(proj, legacy)
	second.startSites()
	t.Cleanup(second.shutdown)

	live := liveSite(t, second, proj)
	rel := "proj/index.htmlclay"
	bookmark := fileURL(server.LoopbackHosts(legacy)[0], rel)
	if got := recoveryRedirect(t, bookmark); got != live.url(rel) {
		t.Fatalf("the legacy port relocated to %q, want %q", got, live.url(rel))
	}
	if code, body := fetch(t, bookmark); code != http.StatusNotFound || strings.Contains(body, "savetoken") {
		t.Fatalf("a plain GET on the legacy port = %d %q", code, body)
	}
}

// A browser sends the hostname as typed; the router lowercases it before dispatch.
func TestRouterLowercasesTheHostname(t *testing.T) {
	home, _ := filepath.EvalSymlinks(t.TempDir())
	proj := filepath.Join(home, "proj")
	page := filepath.Join(proj, "index.htmlclay")
	writeTestFile(t, page, "<html><body>index</body></html>")

	a := newTestApp(t, home)
	s, rel := a.openForTest(t, page)

	req, err := http.NewRequest(http.MethodGet, s.url(rel), nil)
	if err != nil {
		t.Fatal(err)
	}
	req.Host = strings.ToUpper(s.host)
	code, _, body := do(t, http.DefaultClient, req)
	if code != http.StatusOK || !strings.Contains(body, "savetoken") {
		t.Fatalf("an uppercased Host = %d %q, want the site's own file", code, body)
	}
}

func TestStartListenerUsesTheRememberedPort(t *testing.T) {
	port := freeTestPort(t)
	a := buildTestApp(t, t.TempDir(), t.TempDir())
	a.rt.cfg.SetPort(port)
	if !a.startListener() {
		t.Fatal("the app could not bind its remembered port")
	}
	t.Cleanup(a.shutdown)
	if a.rt.port != port {
		t.Fatalf("the app bound %d, want the remembered %d", a.rt.port, port)
	}
}

func TestStartListenerTriesCandidatesInOrder(t *testing.T) {
	held, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer held.Close()
	taken := held.Addr().(*net.TCPAddr).Port

	a := buildTestApp(t, t.TempDir(), t.TempDir())
	a.rt.portCandidates = []int{taken, 0}
	logger, read := diagnosticLog(t)
	a.rt.logger = logger
	if !a.startListener() {
		t.Fatal("the app should fall through to the next candidate")
	}
	t.Cleanup(a.shutdown)
	if a.rt.port == taken {
		t.Fatalf("the app bound the taken port %d", taken)
	}
	if log := read(); !strings.Contains(log, fmt.Sprintf("Port %d is not available", taken)) {
		t.Fatalf("the log should name the port it could not take:\n%s", log)
	}
}

// A config remembering one of the old default ports is treated like a first launch once:
// it takes the first free new default, saves it, and says the addresses changed.
func TestStartListenerMovesOffAnOldDefaultPort(t *testing.T) {
	a := buildTestApp(t, t.TempDir(), t.TempDir())
	a.rt.cfg.SetPort(24190)
	a.rt.portCandidates = []int{0}
	notices := make(chan string, 1)
	a.rt.notify = func(title, message string) error {
		notices <- message
		return nil
	}
	if !a.startListener() {
		t.Fatal("the app should move off the old default port")
	}
	t.Cleanup(a.shutdown)
	if a.rt.port == 24190 {
		t.Fatalf("the app kept the old default port %d", a.rt.port)
	}
	if got := a.rt.cfg.Port(); got != a.rt.port {
		t.Fatalf("remembered port = %d, want the bound port %d", got, a.rt.port)
	}
	select {
	case msg := <-notices:
		if !strings.Contains(msg, "htmlclay1.localhost") {
			t.Fatalf("the notice should show a numbered address:\n%s", msg)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the user was never told the addresses changed")
	}
}

func TestStartListenerKeepsTheOldPortWhenNoNewOneIsFree(t *testing.T) {
	held, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer held.Close()
	taken := held.Addr().(*net.TCPAddr).Port

	probe, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	old := probe.Addr().(*net.TCPAddr).Port
	probe.Close()

	saved := oldDefaultPorts
	oldDefaultPorts = []int{old}
	t.Cleanup(func() { oldDefaultPorts = saved })

	a := buildTestApp(t, t.TempDir(), t.TempDir())
	a.rt.cfg.SetPort(old)
	a.rt.portCandidates = []int{taken}
	a.rt.notify = func(string, string) error { return nil }
	if !a.startListener() {
		t.Fatal("an upgrading app with no free new port must fall back to its old port, not quit")
	}
	t.Cleanup(a.shutdown)
	if a.rt.port != old {
		t.Fatalf("bound %d, want the old remembered port %d", a.rt.port, old)
	}
}

func TestStartListenerFallsBackToARandomPortWhenEveryCandidateIsTaken(t *testing.T) {
	held, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer held.Close()
	taken := held.Addr().(*net.TCPAddr).Port
	free := freeTestPort(t)

	a := buildTestApp(t, t.TempDir(), t.TempDir())
	a.rt.portCandidates = []int{taken}
	a.rt.randomPort = func() int { return free }
	if !a.startListener() {
		t.Fatal("with every candidate taken the app must fall back to a random port, not quit")
	}
	t.Cleanup(a.shutdown)
	if a.rt.port != free {
		t.Fatalf("bound %d, want the random port %d", a.rt.port, free)
	}
	if got := a.rt.cfg.Port(); got != free {
		t.Fatalf("saved port %d, want the random port %d so addresses stay the same", got, free)
	}
}

func TestStartListenerQuitsOnlyWhenRandomPortsAreTakenToo(t *testing.T) {
	held, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer held.Close()
	taken := held.Addr().(*net.TCPAddr).Port

	a := buildTestApp(t, t.TempDir(), t.TempDir())
	a.rt.portCandidates = []int{taken}
	tries := 0
	a.rt.randomPort = func() int { tries++; return taken }
	notices := make(chan string, 1)
	a.rt.notify = func(title, message string) error {
		notices <- message
		return nil
	}
	if a.startListener() {
		t.Cleanup(a.shutdown)
		t.Fatal("the app bound a port although every candidate and random pick was taken")
	}
	if tries != randomPortTries {
		t.Fatalf("tried %d random ports, want %d", tries, randomPortTries)
	}
	select {
	case msg := <-notices:
		if !strings.Contains(msg, "could not find a free port") {
			t.Fatalf("notice = %q", msg)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("no notice that no port could be found")
	}
}

func TestRandomPortStaysInTheSafeRange(t *testing.T) {
	for range 5000 {
		p := randomPort()
		if p < 10000 || p > 32767 || p == 10080 {
			t.Fatalf("randomPort() = %d, want 10000-32767 and never 10080", p)
		}
	}
}

// The bare host is how a program that cannot resolve *.localhost reaches a folder:
// a /_/api/ request with neither Origin nor Sec-Fetch-Site is a local process, and it
// is routed to whichever live site serves the file. A browser page is not, and keeps
// getting the index page.
func TestBareHostServesAScriptsDataAPIRequestFromTheFolderThatServesIt(t *testing.T) {
	for _, dev := range []bool{false, true} {
		t.Run(fmt.Sprintf("developer=%v", dev), func(t *testing.T) {
			home, _ := resolveSymlinks(t.TempDir())
			proj := filepath.Join(home, "proj")
			notes := filepath.Join(proj, "notes.htmlclay")
			writeTestFile(t, notes, `<!DOCTYPE html>
<html><head><script type="application/json" data-rules-name="api" data-rules-version="1">{t:"h1"}</script></head>
<body><h1>REVIEW_CANARY</h1></body></html>
`)
			unopened := filepath.Join(home, "elsewhere", "x.htmlclay")
			writeTestFile(t, unopened, `<!DOCTYPE html>
<html><head><script type="application/json" data-rules-name="api" data-rules-version="1">{t:"h1"}</script></head>
<body><h1>PRIVATE_UNOPENED</h1></body></html>
`)

			a := newTestApp(t, home)
			if err := a.tierStore().SetDeveloper(dev); err != nil {
				t.Fatal(err)
			}
			if err := a.trustFolderOnlyForTest(proj); err != nil {
				t.Fatal(err)
			}
			liveSite(t, a, proj)
			bare := "127.0.0.1:" + strconv.Itoa(a.rt.port)

			api := func(target string, mutate func(*http.Request)) *httptest.ResponseRecorder {
				t.Helper()
				req := httptest.NewRequest(http.MethodGet, target, nil)
				req.Host = bare
				if mutate != nil {
					mutate(req)
				}
				rec := httptest.NewRecorder()
				a.serveHost(rec, req)
				return rec
			}

			script := api("/_/api/proj/notes.htmlclay", nil)
			if script.Code != http.StatusOK || !strings.Contains(script.Body.String(), "REVIEW_CANARY") {
				t.Fatalf("a local process's data API request on the bare host = %d %q", script.Code, script.Body.String())
			}

			crossSite := api("/_/api/proj/notes.htmlclay", func(r *http.Request) {
				r.Header.Set("Sec-Fetch-Site", "cross-site")
			})
			if crossSite.Code == http.StatusOK && strings.Contains(crossSite.Body.String(), "REVIEW_CANARY") {
				t.Fatalf("a cross-site request was answered with the data: %d %q", crossSite.Code, crossSite.Body.String())
			}

			fromElsewhere := api("/_/api/proj/notes.htmlclay", func(r *http.Request) {
				r.Header.Set("Origin", "http://localhost:3000")
			})
			if strings.Contains(fromElsewhere.Body.String(), "REVIEW_CANARY") {
				t.Fatalf("a browser on another origin was answered with the data: %d %q",
					fromElsewhere.Code, fromElsewhere.Body.String())
			}

			noSite := api("/_/api/elsewhere/x.htmlclay", nil)
			if noSite.Code != http.StatusNotFound || !strings.Contains(noSite.Body.String(), "No open folder") {
				t.Fatalf("a file no live site serves = %d %q, want 404 No open folder", noSite.Code, noSite.Body.String())
			}
			if slug := a.rt.cfg.SiteSlug(real(t, unopened)); slug != "" {
				t.Fatalf("unopened bare-host probe allocated SiteSlug %q", slug)
			}

			escape := api("/_/api/proj/notes.htmlclay", func(r *http.Request) {
				r.URL.Path = "/_/api/../../etc/x.htmlclay"
			})
			if escape.Code != http.StatusNotFound || !strings.Contains(escape.Body.String(), "No open folder") {
				t.Fatalf("a path that escapes home = %d %q, want 404 No open folder", escape.Code, escape.Body.String())
			}
		})
	}
}

// The router looks a site up and dispatches to it in two steps, and a folder untrusted
// between them must not be served. afterLookup is the seam that reaches that window.
func TestRouterRefusesASiteClosedBetweenLookupAndArm(t *testing.T) {
	home, _ := resolveSymlinks(t.TempDir())
	proj := filepath.Join(home, "proj")
	page := filepath.Join(proj, "index.htmlclay")
	writeTestFile(t, page, "<html><body>REVIEW_CANARY</body></html>")

	a := newTestApp(t, home)
	if err := a.trustFolderOnlyForTest(proj); err != nil {
		t.Fatal(err)
	}
	s := liveSite(t, a, proj)

	a.rt.afterLookup = func(*site) {
		a.rt.afterLookup = nil
		if err := a.untrustFolder(proj); err != nil {
			t.Error(err)
		}
	}

	req := httptest.NewRequest(http.MethodGet, "/proj/index.htmlclay", nil)
	req.Host = s.host
	req.Header.Set("Sec-Fetch-Site", "none")
	req.Header.Set("Sec-Fetch-Mode", "navigate")
	req.Header.Set("Sec-Fetch-Dest", "document")
	rec := httptest.NewRecorder()
	a.serveHost(rec, req)

	if rec.Code == http.StatusOK || strings.Contains(rec.Body.String(), "REVIEW_CANARY") {
		t.Fatalf("a site closed inside the lookup window served the page: %d %q", rec.Code, rec.Body.String())
	}
	// The router's own answer, not the closed site's: the site would refuse this request
	// with a bare 403 on its own, so only the retired page shows that the window was
	// handled here.
	if rec.Code != http.StatusNotFound || rec.Body.String() != string(recoveryPage) {
		t.Fatalf("a site closed inside the lookup window answered %d %q, want the retired page",
			rec.Code, rec.Body.String())
	}
	if !s.closed.Load() {
		t.Fatal("the folder was untrusted inside the window, but the site is not closed")
	}
}

// TestBareHostSendsAStrangerItsOwnSite is Carbon 9: a local script writing to a
// download through the loopback data API reaches the site that serves the
// document, and the address the agent lane lists for it opens it.
func TestBareHostSendsAStrangerItsOwnSite(t *testing.T) {
	home, _ := resolveSymlinks(t.TempDir())
	proj := filepath.Join(home, "proj")
	notes := filepath.Join(proj, "notes.htmlclay")
	writeTestFile(t, notes, `<!DOCTYPE html>
<html><head><script type="application/json" data-rules-name="api" data-rules-version="1">{"title":"h1"}</script></head>
<body><h1>BEFORE</h1></body></html>
`)

	a := newTestApp(t, home)
	a.tierStore().SetDeveloper(false)
	if err := a.trustFolderOnlyForTest(proj); err != nil {
		t.Fatal(err)
	}
	liveSite(t, a, proj)
	downloadedHere(t, a, notes)
	bare := "127.0.0.1:" + strconv.Itoa(a.rt.port)

	write := servedRequest(t, a, http.MethodPost, bare, "/_/api/proj/notes.htmlclay", `{"title":"AFTER"}`, map[string]string{
		"Content-Type": "application/json",
	})
	if write.Code != http.StatusOK {
		t.Fatalf("a program's data write to a download in a trusted folder = %d %s", write.Code, write.Body.String())
	}
	if saved, _ := os.ReadFile(notes); !strings.Contains(string(saved), "AFTER") {
		t.Fatalf("the write did not reach the document: %s", saved)
	}

	docs, _, err := agentHost{a: a}.List(context.Background(), 0)
	if err != nil {
		t.Fatal(err)
	}
	address := ""
	for _, doc := range docs {
		if doc.Path == notes {
			address = doc.URL
		}
	}
	if address == "" {
		t.Fatalf("the list gave %s no address: %+v", notes, docs)
	}
	status, body, err := fetchWithContext(context.Background(), address)
	if err != nil || status != http.StatusOK || !strings.Contains(body, "AFTER") {
		t.Fatalf("the listed address %s = %d %q (%v), want the document", address, status, body, err)
	}
}

// The offline routes answer on the two hosts a document is served at, and nowhere else:
// the dashboard and the bare loopback host get no service worker scope.
func TestOfflineRoutesReachTheMirrorOnDocumentHostsOnly(t *testing.T) {
	home, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	a := buildTestApp(t, home, t.TempDir())
	a.rt.port = servedTestPort
	store, err := mirror.Open(t.TempDir(), mirror.DefaultLimits)
	if err != nil {
		t.Fatal(err)
	}
	a.rt.mirror = &mirror.Handler{Store: store}

	worker := func(r *http.Request) {
		r.URL.Path = "/_/offline/sw.js"
		r.RequestURI = "/_/offline/sw.js"
	}

	page := filepath.Join(home, "one", "index.htmlclay")
	writeTestFile(t, page, "<html><body>ONE</body></html>")
	s, _ := a.openForTest(t, page)
	rec := serveHostForTest(t, a, s.host, worker)
	if rec.Code != http.StatusOK {
		t.Fatalf("the worker on a site host = %d %s, want 200", rec.Code, rec.Body.String())
	}
	if got := rec.Header().Get("Service-Worker-Allowed"); got != "/" {
		t.Fatalf("Service-Worker-Allowed on a site host = %q, want /", got)
	}

	dir := filepath.Join(home, "notes")
	writeTestFile(t, filepath.Join(dir, "index.html"), servedTestDocument)
	a.rt.folderLockDir = t.TempDir()
	a.startServed()
	t.Cleanup(func() {
		if a.served != nil {
			a.served.Close()
		}
	})
	if _, refusal, err := a.serveFolder(dir, "notes"); err != nil || refusal != nil {
		t.Fatalf("serveFolder: refusal=%+v err=%v", refusal, err)
	}
	rec = serveHostForTest(t, a, "notes.htmlclay.localhost:"+strconv.Itoa(servedTestPort), worker)
	if rec.Code != http.StatusOK {
		t.Fatalf("the worker on a served host = %d %s, want 200", rec.Code, rec.Body.String())
	}
	if got := rec.Header().Get("Service-Worker-Allowed"); got != "/" {
		t.Fatalf("Service-Worker-Allowed on a served host = %q, want /", got)
	}

	for _, host := range []string{
		"htmlclay.localhost:" + strconv.Itoa(servedTestPort),
		"localhost:" + strconv.Itoa(servedTestPort),
	} {
		rec := serveHostForTest(t, a, host, worker)
		if got := rec.Header().Get("Service-Worker-Allowed"); got != "" {
			t.Fatalf("Service-Worker-Allowed on %s = %q, want none", host, got)
		}
	}
}

// The app's own offlineBoot seam adds the boot script only while offline copies are on
// and the mirror is there to serve its worker. The switch is read on every load.
func TestOfflineBootFollowsTheSwitch(t *testing.T) {
	home, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	a := buildTestApp(t, home, t.TempDir())
	a.rt.port = servedTestPort
	store, err := mirror.Open(t.TempDir(), mirror.DefaultLimits)
	if err != nil {
		t.Fatal(err)
	}
	a.rt.mirror = &mirror.Handler{Store: store, Off: func() bool { return !a.rt.cfg.OfflineCopies() }}

	const document = "<html><head></head><body>x</body></html>"
	if got := string(a.offlineBoot([]byte(document))); !strings.Contains(got, "/_/offline/boot.js") {
		t.Fatalf("offline copies on: the document has no boot script: %q", got)
	}

	a.rt.cfg.SetOfflineCopies(false)
	if got := string(a.offlineBoot([]byte(document))); strings.Contains(got, "/_/offline/boot.js") {
		t.Fatalf("offline copies off: the document still has a boot script: %q", got)
	}
	a.rt.cfg.SetOfflineCopies(true)

	a.rt.mirror = nil
	if got := string(a.offlineBoot([]byte(document))); strings.Contains(got, "/_/offline/boot.js") {
		t.Fatalf("no mirror: the document still has a boot script: %q", got)
	}
}

// On macOS 14 and 15, mDNSResponder does not synthesize *.localhost, so
// HTMLFileApp's WKWebView routes its own .localhost hostname to Hyperclay Desktop's
// loopback port over HTTP CONNECT. Bugs that fail it: serveHost treats CONNECT
// like GET and returns the recovery or document page before establishing the
// tunnel, or accepts CONNECT for non-.localhost hosts or other ports.
func TestConnectTunnelServesLocalhostSubdomainsAndRefusesOtherHosts(t *testing.T) {
	home, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	page := filepath.Join(home, "app", "index.html")
	writeTestFile(t, page, "<!doctype html><html><body>TUNNEL_PAGE_OK</body></html>")

	a := newTestApp(t, home)
	s, rel := a.openForTest(t, page)
	addr := fmt.Sprintf("127.0.0.1:%d", a.rt.port)

	conn, err := net.DialTimeout("tcp", addr, 5*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	_ = conn.SetDeadline(time.Now().Add(5 * time.Second))

	if _, err := fmt.Fprintf(conn, "CONNECT %s HTTP/1.1\r\nHost: %s\r\n\r\n", s.host, s.host); err != nil {
		t.Fatal(err)
	}
	br := bufio.NewReader(conn)
	connectResp, err := http.ReadResponse(br, &http.Request{Method: http.MethodConnect})
	if err != nil {
		t.Fatalf("read CONNECT reply: %v", err)
	}
	if connectResp.StatusCode != http.StatusOK {
		t.Fatalf("CONNECT %s status = %d, want 200", s.host, connectResp.StatusCode)
	}

	if _, err := fmt.Fprintf(conn, "GET /%s HTTP/1.1\r\nHost: %s\r\n\r\n", rel, s.host); err != nil {
		t.Fatal(err)
	}
	pageResp, err := http.ReadResponse(br, nil)
	if err != nil {
		t.Fatalf("read tunneled GET reply: %v", err)
	}
	body, err := io.ReadAll(pageResp.Body)
	pageResp.Body.Close()
	if err != nil {
		t.Fatal(err)
	}
	if pageResp.StatusCode != http.StatusOK || !strings.Contains(string(body), "TUNNEL_PAGE_OK") {
		t.Fatalf("tunneled GET = %d %q, want 200 containing TUNNEL_PAGE_OK", pageResp.StatusCode, string(body))
	}

	if _, err := fmt.Fprintf(conn, "CONNECT %s HTTP/1.1\r\nHost: %s\r\n\r\n", s.host, s.host); err != nil {
		t.Fatal(err)
	}
	nestedResp, err := http.ReadResponse(br, &http.Request{Method: http.MethodConnect})
	if err != nil {
		t.Fatalf("read nested CONNECT reply: %v", err)
	}
	if nestedResp.StatusCode != http.StatusForbidden {
		t.Fatalf("nested CONNECT status = %d, want 403", nestedResp.StatusCode)
	}

	for _, bad := range []string{
		fmt.Sprintf("localhost:%d", a.rt.port),
		fmt.Sprintf("127.0.0.1:%d", a.rt.port),
		fmt.Sprintf("evil.example:%d", a.rt.port),
		fmt.Sprintf("%s.localhost:%d", s.slug, a.rt.port+1),
	} {
		c2, err := net.DialTimeout("tcp", addr, 5*time.Second)
		if err != nil {
			t.Fatal(err)
		}
		_ = c2.SetDeadline(time.Now().Add(5 * time.Second))
		_, _ = fmt.Fprintf(c2, "CONNECT %s HTTP/1.1\r\nHost: %s\r\n\r\n", bad, bad)
		resp, err := http.ReadResponse(bufio.NewReader(c2), &http.Request{Method: http.MethodConnect})
		c2.Close()
		if err != nil {
			t.Fatalf("CONNECT %s read: %v", bad, err)
		}
		if resp.StatusCode != http.StatusForbidden {
			t.Fatalf("CONNECT %s status = %d, want 403", bad, resp.StatusCode)
		}
	}
}
