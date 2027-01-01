//go:build darwin || linux

package main

import (
	"bufio"
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/panphora/htmlclay/internal/codeset"
	"github.com/panphora/htmlclay/internal/config"
	"github.com/panphora/htmlclay/internal/htmlfileapps"
	"github.com/panphora/htmlclay/internal/platform"
	"github.com/panphora/htmlclay/internal/session"
	"github.com/panphora/htmlclay/internal/tier"
)

func hostSlug(t *testing.T, rawURL string) (*url.URL, string) {
	t.Helper()
	u, err := url.Parse(rawURL)
	if err != nil {
		t.Fatalf("parse %q: %v", rawURL, err)
	}
	slug, ok := strings.CutSuffix(u.Hostname(), ".localhost")
	if !ok {
		return u, ""
	}
	return u, slug
}

func openSiteURLForTest(t *testing.T, a *app, path string) (*site, string) {
	t.Helper()
	s, rel := a.openForTest(t, path)
	return s, fileURL(s.host, rel)
}

func doHostReq(t *testing.T, a *app, method, target string, body []byte, edit func(*http.Request)) *httptest.ResponseRecorder {
	t.Helper()
	u, err := url.Parse(target)
	if err != nil {
		t.Fatalf("parse %q: %v", target, err)
	}
	var reader *bytes.Reader
	if body != nil {
		reader = bytes.NewReader(body)
	} else {
		reader = bytes.NewReader(nil)
	}
	req := httptest.NewRequest(method, target, reader)
	req.Host = u.Host
	if edit != nil {
		edit(req)
	}
	w := httptest.NewRecorder()
	a.serveHost(w, req)
	return w
}

// TestAppAddressTrustedFolderOneFileSite guards C5.1: an installed OwnerYours app
// in an unserved trusted folder gets its own word address (and strips bidi/ZWJ
// from <title> via SafeName), carries that word address in resolveLaunch, loads
// sibling non-HTML assets, redirects neighbour HTML navigations to the folder's
// site while refusing iframe/fetch loads (403), saves only its own HTML file,
// refuses sibling writes, loses sibling asset reach as soon as the folder is
// untrusted while keeping its own save, and an OwnerElsewhere app in a trusted
// folder never reads sibling assets.
func TestAppAddressTrustedFolderOneFileSite(t *testing.T) {
	a, _, _ := htmlFileAppsTestApp(t)
	t.Cleanup(a.closeHTMLFileApps)

	folder := filepath.Join(a.rt.home, "workspace")
	if err := os.MkdirAll(folder, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := a.trustFolderOnlyForTest(folder); err != nil {
		t.Fatalf("trustFolderOnlyForTest: %v", err)
	}

	doc := filepath.Join(folder, "planner.htmlclay")
	neighbour := filepath.Join(folder, "notes.html")
	style := filepath.Join(folder, "theme.css")
	siblingJSON := filepath.Join(folder, "data.json")
	docHTML := "<!DOCTYPE html><html><head><title>Planner\u202Eevil\u200D</title><link rel=\"stylesheet\" href=\"./theme.css\"></head><body>v1</body></html>"
	writeTestFile(t, doc, docHTML)
	writeTestFile(t, neighbour, `<!DOCTYPE html><html><head><title>Notes</title></head><body>notes</body></html>`)
	writeTestFile(t, style, "body { color: teal; }\n")
	writeTestFile(t, siblingJSON, `{"secret":1}`)

	go answerInstall(t, a, installAnswerInstall)
	if err := a.installHTMLFileApp(doc); err != nil {
		t.Fatalf("installHTMLFileApp: %v", err)
	}
	rec, ok := a.htmlFileApps.store.ForDocument(doc)
	if !ok || !config.IsWordSlug(rec.Address) {
		t.Fatalf("installed app record = %+v (ok=%v), want word Address", rec, ok)
	}
	if rec.Name != "Plannerevil" {
		t.Fatalf("SafeName did not strip bidi/ZWJ from <title>: got %q, want Plannerevil", rec.Name)
	}

	appURL, refusal := a.documentURL(doc)
	if refusal != nil {
		t.Fatalf("documentURL(doc): %+v", refusal)
	}
	au, slug := hostSlug(t, appURL)
	if slug != rec.Address {
		t.Fatalf("appURL %q host slug = %q, want %q", appURL, slug, rec.Address)
	}
	launch := a.resolveLaunch(rec)
	if launch.Type != "launch" || launch.Address != rec.Address || launch.Origin != "http://"+au.Host {
		t.Fatalf("resolveLaunch = %+v, want launch at %s", launch, au.Host)
	}
	if got := a.appOrigin(rec); got != "http://"+au.Host {
		t.Fatalf("appOrigin = %q, want http://%s", got, au.Host)
	}

	neighbourURL, refusal := a.documentURL(neighbour)
	if refusal != nil {
		t.Fatalf("documentURL(neighbour): %+v", refusal)
	}
	nu, nSlug := hostSlug(t, neighbourURL)
	if nu.Host == au.Host || config.IsWordSlug(nSlug) {
		t.Fatalf("neighbour folder URL %q shared app origin %q or got word slug %q", neighbourURL, au.Host, nSlug)
	}

	// 1. App GET succeeds and injects savetoken.
	pageW := doHostReq(t, a, http.MethodGet, appURL, nil, func(r *http.Request) {
		r.Header.Set("Sec-Fetch-Dest", "document")
	})
	if pageW.Code != http.StatusOK {
		t.Fatalf("GET app = %d, want 200", pageW.Code)
	}
	token := extractAttrValue(pageW.Body.String(), "savetoken")
	if token == "" {
		t.Fatalf("GET app missing savetoken:\n%s", pageW.Body.String())
	}

	// 2. Sibling .css loads 200 on the app's word host.
	cssURL := au.Scheme + "://" + au.Host + "/workspace/theme.css"
	cssW := doHostReq(t, a, http.MethodGet, cssURL, nil, func(r *http.Request) {
		r.Header.Set("Referer", appURL)
		r.Header.Set("Sec-Fetch-Dest", "style")
	})
	if cssW.Code != http.StatusOK || !strings.Contains(cssW.Body.String(), "teal") {
		t.Fatalf("GET sibling css = %d %q, want 200 teal", cssW.Code, cssW.Body.String())
	}

	// 3. Top-level navigate to neighbour .html on the app's word host redirects 302 to folder site,
	//    while an iframe/fetch load of neighbour .html is refused 403.
	navW := doHostReq(t, a, http.MethodGet, au.Scheme+"://"+au.Host+"/workspace/notes.html", nil, func(r *http.Request) {
		r.Header.Set("Sec-Fetch-Dest", "document")
		r.Header.Set("Sec-Fetch-Mode", "navigate")
	})
	if navW.Code != http.StatusFound || navW.Header().Get("Location") != neighbourURL {
		t.Fatalf("GET neighbour html on app host = %d Location=%q, want 302 %q", navW.Code, navW.Header().Get("Location"), neighbourURL)
	}
	iframeW := doHostReq(t, a, http.MethodGet, au.Scheme+"://"+au.Host+"/workspace/notes.html", nil, func(r *http.Request) {
		r.Header.Set("Sec-Fetch-Site", "same-origin")
		r.Header.Set("Sec-Fetch-Dest", "iframe")
	})
	if iframeW.Code != http.StatusForbidden {
		t.Fatalf("iframe GET neighbour html on app host = %d, want 403", iframeW.Code)
	}

	// 4. Saving the app's own HTML file succeeds 200.
	savedV2 := strings.Replace(docHTML, "v1", "v2", 1)
	saveW := doHostReq(t, a, http.MethodPost, au.Scheme+"://"+au.Host+"/_/save/"+token, []byte(savedV2), func(r *http.Request) {
		r.Header.Set("Origin", au.Scheme+"://"+au.Host)
		r.Header.Set("Sec-Fetch-Site", "same-origin")
		r.Header.Set("Save-Token", token)
	})
	if saveW.Code != http.StatusOK {
		t.Fatalf("POST own save = %d %s, want 200", saveW.Code, saveW.Body.String())
	}

	// 5. Sibling write via /_/api/data on the app's one-file site is refused 403.
	dataBody, _ := json.Marshal(map[string]any{"target": "./data.json", "data": map[string]any{"secret": 2}})
	dataW := doHostReq(t, a, http.MethodPost, au.Scheme+"://"+au.Host+"/_/api/data", dataBody, func(r *http.Request) {
		r.Header.Set("Content-Type", "application/json")
		r.Header.Set("Origin", au.Scheme+"://"+au.Host)
		r.Header.Set("Sec-Fetch-Site", "same-origin")
		r.Header.Set("Document-URL", appURL)
		r.Header.Set("Save-Token", token)
	})
	if dataW.Code != http.StatusForbidden {
		t.Fatalf("POST sibling /_/api/data = %d %s, want 403", dataW.Code, dataW.Body.String())
	}

	// 6. OwnerElsewhere app in the same trusted folder gets 403 on sibling .css.
	foreign := filepath.Join(folder, "foreign.htmlclay")
	writeTestFile(t, foreign, docHTML)
	downloadedHere(t, a, foreign)
	go answerInstall(t, a, installAnswerInstall)
	if err := a.installHTMLFileApp(foreign); err != nil {
		t.Fatalf("installHTMLFileApp(foreign): %v", err)
	}
	fURL, refusal := a.documentURL(foreign)
	if refusal != nil {
		t.Fatalf("documentURL(foreign): %+v", refusal)
	}
	fu, _ := hostSlug(t, fURL)
	fCSS := doHostReq(t, a, http.MethodGet, fu.Scheme+"://"+fu.Host+"/workspace/theme.css", nil, func(r *http.Request) {
		r.Header.Set("Referer", fURL)
		r.Header.Set("Sec-Fetch-Dest", "style")
	})
	if fCSS.Code != http.StatusForbidden {
		t.Fatalf("OwnerElsewhere GET sibling css in trusted folder = %d, want 403", fCSS.Code)
	}

	// 7. Untrusting the folder revokes sibling .css immediately (403) while the app still saves itself (200).
	a.untrustFolder(folder)
	cssAfter := doHostReq(t, a, http.MethodGet, cssURL, nil, func(r *http.Request) {
		r.Header.Set("Referer", appURL)
		r.Header.Set("Sec-Fetch-Dest", "style")
	})
	if cssAfter.Code != http.StatusForbidden {
		t.Fatalf("GET sibling css after untrustFolder = %d, want 403", cssAfter.Code)
	}
	savedV3 := strings.Replace(docHTML, "v1", "v3", 1)
	saveAfter := doHostReq(t, a, http.MethodPost, au.Scheme+"://"+au.Host+"/_/save/"+token, []byte(savedV3), func(r *http.Request) {
		r.Header.Set("Origin", au.Scheme+"://"+au.Host)
		r.Header.Set("Sec-Fetch-Site", "same-origin")
		r.Header.Set("Save-Token", token)
	})
	if saveAfter.Code != http.StatusOK {
		t.Fatalf("POST own save after untrustFolder = %d %s, want 200", saveAfter.Code, saveAfter.Body.String())
	}
}

// TestAppAddressServedFolderAndRouter guards C5.2 on served folders: an installed
// app in a served folder answers on its own word address, loads sibling assets
// only when OwnerYours, redirects neighbour HTML loads (to the folder host or a
// second app's word host), saves only its own file, refuses sibling save/API
// routes, redirects top-level loads from <folder>.htmlclay.localhost, and does
// not sandbox an installed OwnerElsewhere app on its own word address while
// keeping raw downloads sandboxed on the shared folder host.
func TestAppAddressServedFolderAndRouter(t *testing.T) {
	a, _, _ := htmlFileAppsTestApp(t)
	t.Cleanup(a.closeHTMLFileApps)

	servedDir := filepath.Join(a.rt.home, "studio")
	if err := os.MkdirAll(servedDir, 0o755); err != nil {
		t.Fatal(err)
	}
	a.startServed()
	t.Cleanup(func() { a.served.Close() })
	entry, refusal, err := a.serveFolderNamed(servedDir, "studio")
	if err != nil || refusal != nil {
		t.Fatalf("serveFolderNamed: err=%v refusal=%+v", err, refusal)
	}

	doc := filepath.Join(servedDir, "board.htmlclay")
	secondApp := filepath.Join(servedDir, "calc.htmlclay")
	plain := filepath.Join(servedDir, "about.html")
	rawDL := filepath.Join(servedDir, "rawdl.html")
	style := filepath.Join(servedDir, "app.css")
	docHTML := `<!DOCTYPE html><html><head><title>Board</title><link rel="stylesheet" href="./app.css"></head><body>board v1</body></html>`
	writeTestFile(t, doc, docHTML)
	writeTestFile(t, secondApp, `<!DOCTYPE html><html><head><title>Calc</title></head><body>calc</body></html>`)
	writeTestFile(t, plain, `<!DOCTYPE html><html><head><title>About</title></head><body>about</body></html>`)
	writeTestFile(t, rawDL, `<!DOCTYPE html><html><head><title>RawDL</title></head><body>rawdl</body></html>`)
	writeTestFile(t, style, "body { background: ivory; }\n")
	downloadedHere(t, a, rawDL)

	go answerInstall(t, a, installAnswerInstall)
	if err := a.installHTMLFileApp(doc); err != nil {
		t.Fatalf("install board: %v", err)
	}
	go answerInstall(t, a, installAnswerInstall)
	if err := a.installHTMLFileApp(secondApp); err != nil {
		t.Fatalf("install calc: %v", err)
	}

	boardRec, _ := a.htmlFileApps.store.ForDocument(doc)
	calcRec, _ := a.htmlFileApps.store.ForDocument(secondApp)
	if !config.IsWordSlug(boardRec.Address) || !config.IsWordSlug(calcRec.Address) || boardRec.Address == calcRec.Address {
		t.Fatalf("addresses = %q, %q; want two distinct word slugs", boardRec.Address, calcRec.Address)
	}
	// The facts name the served folder and the slash path inside it, so the
	// dashboard opens the app in its own tab there (C9.2).
	for _, fact := range a.installedAppFacts() {
		if fact.ID == boardRec.ID && (fact.Folder != entry.ID || fact.Rel != "board.htmlclay") {
			t.Fatalf("board facts folder=%q rel=%q, want %q and board.htmlclay", fact.Folder, fact.Rel, entry.ID)
		}
	}

	boardURL, refusal := a.documentURL(doc)
	if refusal != nil {
		t.Fatalf("documentURL(board): %+v", refusal)
	}
	calcURL, refusal := a.documentURL(secondApp)
	if refusal != nil {
		t.Fatalf("documentURL(calc): %+v", refusal)
	}
	bu, bSlug := hostSlug(t, boardURL)
	if bSlug != boardRec.Address || bu.Path != "/board.htmlclay" {
		t.Fatalf("boardURL = %q, want %s.localhost:<port>/board.htmlclay", boardURL, boardRec.Address)
	}

	// 1. Folder host redirects top-level page load of installed app to its word address.
	folderBoardURL := a.servedAddress(entry) + "/board.htmlclay"
	folderNav := doHostReq(t, a, http.MethodGet, folderBoardURL, nil, func(r *http.Request) {
		r.Header.Set("Sec-Fetch-Dest", "document")
		r.Header.Set("Sec-Fetch-Mode", "navigate")
	})
	if folderNav.Code != http.StatusFound || folderNav.Header().Get("Location") != boardURL {
		t.Fatalf("GET %s = %d Location=%q, want 302 %q", folderBoardURL, folderNav.Code, folderNav.Header().Get("Location"), boardURL)
	}
	// An app whose name holds ".html" earlier on is sent away too: the redirect
	// reads the path the way the folder's router does, which serves the whole name.
	dotted := filepath.Join(servedDir, "notes.html.v2.html")
	writeTestFile(t, dotted, `<!DOCTYPE html><html><head><title>Notes</title></head><body>notes</body></html>`)
	go answerInstall(t, a, installAnswerInstall)
	if err := a.installHTMLFileApp(dotted); err != nil {
		t.Fatalf("install notes.html.v2.html: %v", err)
	}
	dottedURL, refusal := a.documentURL(dotted)
	if refusal != nil {
		t.Fatalf("documentURL(notes.html.v2.html): %+v", refusal)
	}
	dottedNav := doHostReq(t, a, http.MethodGet, a.servedAddress(entry)+"/notes.html.v2.html", nil, func(r *http.Request) {
		r.Header.Set("Sec-Fetch-Dest", "document")
		r.Header.Set("Sec-Fetch-Mode", "navigate")
	})
	if dottedNav.Code != http.StatusFound || dottedNav.Header().Get("Location") != dottedURL {
		t.Fatalf("GET notes.html.v2.html on the folder host = %d Location=%q, want 302 %q", dottedNav.Code, dottedNav.Header().Get("Location"), dottedURL)
	}
	// Plain uninstalled sibling still answers 200 on the folder host.
	folderPlainURL := a.servedAddress(entry) + "/about.html"
	plainW := doHostReq(t, a, http.MethodGet, folderPlainURL, nil, func(r *http.Request) {
		r.Header.Set("Sec-Fetch-Dest", "document")
	})
	if plainW.Code != http.StatusOK {
		t.Fatalf("GET %s = %d, want 200", folderPlainURL, plainW.Code)
	}

	// 2. Installed app answers 200 on its word host and loads sibling .css 200.
	getW := doHostReq(t, a, http.MethodGet, boardURL, nil, func(r *http.Request) {
		r.Header.Set("Sec-Fetch-Dest", "document")
	})
	if getW.Code != http.StatusOK || !strings.Contains(getW.Body.String(), "board v1") {
		t.Fatalf("GET board = %d %q, want 200", getW.Code, getW.Body.String())
	}
	cssW := doHostReq(t, a, http.MethodGet, bu.Scheme+"://"+bu.Host+"/app.css", nil, nil)
	if cssW.Code != http.StatusOK || !strings.Contains(cssW.Body.String(), "ivory") {
		t.Fatalf("GET sibling css = %d %q, want 200 ivory", cssW.Code, cssW.Body.String())
	}

	// 3. Navigating to plain sibling .html redirects 302 to folder host; navigating to second app redirects 302 to second app's word host.
	toPlain := doHostReq(t, a, http.MethodGet, bu.Scheme+"://"+bu.Host+"/about.html", nil, func(r *http.Request) {
		r.Header.Set("Sec-Fetch-Dest", "document")
	})
	if toPlain.Code != http.StatusFound || toPlain.Header().Get("Location") != folderPlainURL {
		t.Fatalf("GET /about.html on board host = %d Location=%q, want 302 %q", toPlain.Code, toPlain.Header().Get("Location"), folderPlainURL)
	}
	toCalc := doHostReq(t, a, http.MethodGet, bu.Scheme+"://"+bu.Host+"/calc.htmlclay", nil, func(r *http.Request) {
		r.Header.Set("Sec-Fetch-Dest", "document")
	})
	if toCalc.Code != http.StatusFound || toCalc.Header().Get("Location") != calcURL {
		t.Fatalf("GET /calc.htmlclay on board host = %d Location=%q, want 302 %q", toCalc.Code, toCalc.Header().Get("Location"), calcURL)
	}

	// 4. Own save succeeds 200; sibling save and /_/api/files are refused 403.
	boardTok := extractAttrValue(getW.Body.String(), "savetoken")
	if boardTok == "" {
		t.Fatalf("GET board missing savetoken:\n%s", getW.Body.String())
	}
	ownSave := doHostReq(t, a, http.MethodPost, bu.Scheme+"://"+bu.Host+"/_/save/"+boardTok, []byte(strings.Replace(docHTML, "board v1", "board v2", 1)), func(r *http.Request) {
		r.Header.Set("Origin", bu.Scheme+"://"+bu.Host)
		r.Header.Set("Sec-Fetch-Site", "same-origin")
		r.Header.Set("Document-URL", boardURL)
	})
	if ownSave.Code != http.StatusOK {
		t.Fatalf("POST own /_/save = %d %s, want 200", ownSave.Code, ownSave.Body.String())
	}
	sibSave := doHostReq(t, a, http.MethodPost, bu.Scheme+"://"+bu.Host+"/_/save/"+boardTok, []byte(`<!DOCTYPE html><html><body>pwn</body></html>`), func(r *http.Request) {
		r.Header.Set("Origin", bu.Scheme+"://"+bu.Host)
		r.Header.Set("Sec-Fetch-Site", "same-origin")
		r.Header.Set("Document-URL", bu.Scheme+"://"+bu.Host+"/about.html")
	})
	if sibSave.Code != http.StatusForbidden {
		t.Fatalf("POST sibling /_/save = %d %s, want 403", sibSave.Code, sibSave.Body.String())
	}
	filesW := doHostReq(t, a, http.MethodGet, bu.Scheme+"://"+bu.Host+"/_/api/files", nil, func(r *http.Request) {
		r.Header.Set("Document-URL", boardURL)
	})
	if filesW.Code != http.StatusForbidden {
		t.Fatalf("GET /_/api/files on app host = %d, want 403", filesW.Code)
	}

	// 5. OwnerElsewhere app in a served folder is not sandboxed on its word address,
	//    gets 403 on sibling .css, while a raw download on the folder host keeps sandbox.
	extApp := filepath.Join(servedDir, "ext.htmlclay")
	writeTestFile(t, extApp, docHTML)
	downloadedHere(t, a, extApp)
	go answerInstall(t, a, installAnswerInstall)
	if err := a.installHTMLFileApp(extApp); err != nil {
		t.Fatalf("install ext: %v", err)
	}
	extURL, _ := a.documentURL(extApp)
	eu, _ := hostSlug(t, extURL)
	extPage := doHostReq(t, a, http.MethodGet, extURL, nil, func(r *http.Request) {
		r.Header.Set("Sec-Fetch-Dest", "document")
	})
	if extPage.Code != http.StatusOK || strings.Contains(extPage.Header().Get("Content-Security-Policy"), "sandbox") {
		t.Fatalf("OwnerElsewhere served app page = %d CSP=%q, want 200 without sandbox", extPage.Code, extPage.Header().Get("Content-Security-Policy"))
	}
	extCSS := doHostReq(t, a, http.MethodGet, eu.Scheme+"://"+eu.Host+"/app.css", nil, nil)
	if extCSS.Code != http.StatusForbidden {
		t.Fatalf("OwnerElsewhere served app GET /app.css = %d, want 403", extCSS.Code)
	}
	rawW := doHostReq(t, a, http.MethodGet, a.servedAddress(entry)+"/rawdl.html", nil, func(r *http.Request) {
		r.Header.Set("Sec-Fetch-Dest", "document")
	})
	if rawW.Code != http.StatusOK || rawW.Header().Get("Content-Security-Policy") != "sandbox" {
		t.Fatalf("raw download on folder host = %d CSP=%q, want 200 sandbox", rawW.Code, rawW.Header().Get("Content-Security-Policy"))
	}
}

// TestLooseFileReachesItself guards C5.2 + Fable's word-site run: in an
// unserved, untrusted folder, a loose file Hyperclay Desktop made (madeHere) reaches
// sibling assets and redirects neighbour HTML on its word site, while a loose
// download or a loose file trusted via TrustPath(..., tier.HowAnswer/HowCommand)
// gets a word address, saves itself, and gets 403 on sibling assets, and
// appReachPrefix narrows C4 sibling-script reach the same way.
func TestLooseFileReachesItself(t *testing.T) {
	// 1. Browser-tab one-file word sites (Fable word-site check + trusted loose file).
	tabApp := newTestApp(t, evalTempHome(t))
	tabApp.tierStore().SetDeveloper(false)
	tabDownloads := filepath.Join(tabApp.rt.home, "Downloads")
	if err := os.MkdirAll(tabDownloads, 0o755); err != nil {
		t.Fatal(err)
	}
	page := `<!DOCTYPE html><html><head><title>Loose</title><link rel="stylesheet" href="./style.css"></head><body>v1</body></html>`
	tabStyle := filepath.Join(tabDownloads, "style.css")
	tabMade := filepath.Join(tabDownloads, "yours.htmlclay")
	trustedLoose := filepath.Join(tabDownloads, "trusted.htmlclay")
	writeTestFile(t, tabStyle, "body { color: navy; }\n")
	writeTestFile(t, tabMade, page)
	writeTestFile(t, trustedLoose, page)
	madeHere(t, tabApp, tabMade)
	downloadedHere(t, tabApp, trustedLoose)
	if err := tabApp.tierStore().TrustPath(real(t, trustedLoose), true, tier.HowCommand); err != nil {
		t.Fatal(err)
	}
	tabApp.rt.cfg.RememberSiteSlug(real(t, tabMade), "htmlclay-fig")

	mTabSite, mTabURL := openSiteURLForTest(t, tabApp, tabMade)
	muTab, _ := hostSlug(t, mTabURL)
	if _, _, opened, ok := mTabSite.sessions.AssetRootOpened(real(t, tabStyle)); !ok || !opened {
		t.Fatalf("madeHere word site folder read root opened = %v (ok=%v), want true", opened, ok)
	}
	mTabCSS := doHostReq(t, tabApp, http.MethodGet, muTab.Scheme+"://"+muTab.Host+"/Downloads/style.css", nil, func(r *http.Request) {
		r.Header.Set("Referer", mTabURL)
		r.Header.Set("Sec-Fetch-Dest", "style")
	})
	if mTabCSS.Code != http.StatusOK {
		t.Fatalf("madeHere word site GET sibling css = %d, want 200", mTabCSS.Code)
	}

	tSite, tURL := openSiteURLForTest(t, tabApp, trustedLoose)
	tu, tSlug := hostSlug(t, tURL)
	if !config.IsWordSlug(tSlug) || tSite.key != real(t, trustedLoose) {
		t.Fatalf("trustedLoose opened at %q (slug=%q key=%q), want one-file word site", tURL, tSlug, tSite.key)
	}
	if _, _, _, ok := tSite.sessions.AssetRootOpened(real(t, tabStyle)); ok {
		t.Fatal("trustedLoose gained folder read root on its word site")
	}
	tGet := doHostReq(t, tabApp, http.MethodGet, tURL, nil, nil)
	tTok := extractAttrValue(tGet.Body.String(), "savetoken")
	tSave := doHostReq(t, tabApp, http.MethodPost, tu.Scheme+"://"+tu.Host+"/_/save/"+tTok, []byte(strings.Replace(page, "v1", "v2", 1)), func(r *http.Request) {
		r.Header.Set("Origin", tu.Scheme+"://"+tu.Host)
		r.Header.Set("Sec-Fetch-Site", "same-origin")
		r.Header.Set("Save-Token", tTok)
	})
	if tSave.Code != http.StatusOK {
		t.Fatalf("trustedLoose own save = %d %s, want 200", tSave.Code, tSave.Body.String())
	}
	tCSS := doHostReq(t, tabApp, http.MethodGet, tu.Scheme+"://"+tu.Host+"/Downloads/style.css", nil, func(r *http.Request) {
		r.Header.Set("Referer", tURL)
		r.Header.Set("Sec-Fetch-Dest", "style")
	})
	if tCSS.Code != http.StatusForbidden {
		t.Fatalf("trustedLoose GET sibling css = %d, want 403", tCSS.Code)
	}

	// 2. Installed apps in an unserved, untrusted folder.
	a, _, _ := htmlFileAppsTestApp(t)
	t.Cleanup(a.closeHTMLFileApps)
	a.tierStore().SetDeveloper(false)

	downloads := filepath.Join(a.rt.home, "Downloads")
	if err := os.MkdirAll(downloads, 0o755); err != nil {
		t.Fatal(err)
	}
	style := filepath.Join(downloads, "style.css")
	neighbour := filepath.Join(downloads, "other.html")
	made := filepath.Join(downloads, "mine.htmlclay")
	downloaded := filepath.Join(downloads, "downloaded.htmlclay")
	notMade := filepath.Join(downloads, "copied.htmlclay")
	writeTestFile(t, style, "body { color: navy; }\n")
	writeTestFile(t, neighbour, `<!DOCTYPE html><html><head><title>Other</title></head><body>other</body></html>`)
	writeTestFile(t, made, page)
	writeTestFile(t, downloaded, page)
	writeTestFile(t, notMade, page)
	madeHere(t, a, made, neighbour)
	downloadedHere(t, a, downloaded)

	go answerInstall(t, a, installAnswerInstall)
	if err := a.installHTMLFileApp(downloaded); err != nil {
		t.Fatalf("install downloaded: %v", err)
	}
	dURL, _ := a.documentURL(downloaded)
	du, dSlug := hostSlug(t, dURL)
	if !config.IsWordSlug(dSlug) {
		t.Fatalf("downloaded app URL %q slug = %q, want word slug", dURL, dSlug)
	}
	dCSS := doHostReq(t, a, http.MethodGet, du.Scheme+"://"+du.Host+"/Downloads/style.css", nil, func(r *http.Request) {
		r.Header.Set("Referer", dURL)
		r.Header.Set("Sec-Fetch-Dest", "style")
	})
	if dCSS.Code != http.StatusForbidden {
		t.Fatalf("downloaded app GET sibling css = %d, want 403", dCSS.Code)
	}

	// 3. Loose file Hyperclay Desktop made (madeHere), installed as an app, loads sibling .css 200,
	//    redirects neighbour .html 302, and gets C4 appReachPrefix; an OwnerYours loose app
	//    not made by Hyperclay Desktop gets empty appReachPrefix.
	go answerInstall(t, a, installAnswerInstall)
	if err := a.installHTMLFileApp(made); err != nil {
		t.Fatalf("install made: %v", err)
	}
	mURL, _ := a.documentURL(made)
	mu, mSlug := hostSlug(t, mURL)
	if !config.IsWordSlug(mSlug) {
		t.Fatalf("made app URL %q slug = %q, want word slug", mURL, mSlug)
	}
	_, nURL := openSiteURLForTest(t, a, neighbour)
	mGet := doHostReq(t, a, http.MethodGet, mURL, nil, nil)
	if mGet.Code != http.StatusOK {
		t.Fatalf("GET made app = %d", mGet.Code)
	}
	mCSS := doHostReq(t, a, http.MethodGet, mu.Scheme+"://"+mu.Host+"/Downloads/style.css", nil, func(r *http.Request) {
		r.Header.Set("Referer", mURL)
		r.Header.Set("Sec-Fetch-Dest", "style")
	})
	if mCSS.Code != http.StatusOK || !strings.Contains(mCSS.Body.String(), "navy") {
		t.Fatalf("madeHere app GET sibling css = %d %q, want 200 navy", mCSS.Code, mCSS.Body.String())
	}
	mNav := doHostReq(t, a, http.MethodGet, mu.Scheme+"://"+mu.Host+"/Downloads/other.html", nil, func(r *http.Request) {
		r.Header.Set("Sec-Fetch-Dest", "document")
		r.Header.Set("Sec-Fetch-Mode", "navigate")
	})
	if mNav.Code != http.StatusFound || mNav.Header().Get("Location") != nURL {
		t.Fatalf("madeHere app GET neighbour html = %d Location=%q, want 302 %q", mNav.Code, mNav.Header().Get("Location"), nURL)
	}
	madeRec, _ := a.htmlFileApps.store.ForDocument(made)
	if madeRec.Owner != htmlfileapps.OwnerYours {
		t.Fatalf("madeRec.Owner = %q, want yours", madeRec.Owner)
	}
	if got := a.appReachPrefix(madeRec, canonicalPath(made), mURL); got != "/Downloads/" {
		t.Fatalf("appReachPrefix(made) = %q, want /Downloads/", got)
	}
	// An explicit OS download xattr stamped onto a madeHere file revokes its madeByHTMLClay reach.
	overwritten := filepath.Join(downloads, "overwritten.htmlclay")
	writeTestFile(t, overwritten, page)
	madeHere(t, a, overwritten)
	if !a.madeByHTMLClay(overwritten) {
		t.Fatal("madeByHTMLClay(overwritten) = false before download xattr")
	}
	stampExternalDownloadMark(t, overwritten, "overwritten")
	if a.madeByHTMLClay(overwritten) {
		t.Fatal("madeByHTMLClay(overwritten) = true after explicit OS download mark")
	}

	// OwnerElsewhere installed app cannot mint sibling files via /_/new-document/ even with TrustPath(..., HowCommand).
	if err := a.tierStore().TrustPath(real(t, downloaded), true, tier.HowCommand); err != nil {
		t.Fatal(err)
	}
	dGet := doHostReq(t, a, http.MethodGet, dURL, nil, nil)
	dTok := extractAttrValue(dGet.Body.String(), "savetoken")
	dNewDoc := doHostReq(t, a, http.MethodPost, du.Scheme+"://"+du.Host+"/_/new-document/"+dTok, []byte(page), func(r *http.Request) {
		r.Header.Set("Content-Type", "text/html; charset=utf-8")
		r.Header.Set("Origin", du.Scheme+"://"+du.Host)
		r.Header.Set("Sec-Fetch-Site", "same-origin")
		r.Header.Set("Save-Token", dTok)
	})
	if dNewDoc.Code == http.StatusOK {
		t.Fatalf("OwnerElsewhere app /_/new-document = 200 %s, want refusal", dNewDoc.Body.String())
	}
	if _, err := os.Stat(filepath.Join(downloads, "downloaded-new.htmlclay")); err == nil {
		t.Fatal("OwnerElsewhere app created downloaded-new.htmlclay")
	}

	go answerInstall(t, a, installAnswerInstall)
	if err := a.installHTMLFileApp(notMade); err != nil {
		t.Fatalf("install notMade: %v", err)
	}
	notMadeRec, _ := a.htmlFileApps.store.ForDocument(notMade)
	notMadeURL, _ := a.documentURL(notMade)
	if got := a.appReachPrefix(notMadeRec, canonicalPath(notMade), notMadeURL); got != "" {
		t.Fatalf("appReachPrefix(notMade) = %q, want empty", got)
	}
}

// TestAdoptAddressAndMigration guards C5.3:
//   - Installing a file that already had a single-file SiteSlug adopts that word
//     slug, drops SiteSlugs[path], and preserves the open tab's origin and savetoken.
//   - Installing a file from a shared folder site leaves the folder's numeric slug
//     untouched, allocates a word slug for the app, and redirects page loads on
//     the folder site 302 to the app's word address.
//   - Pre-C5 records with Address=="" migrate on initHTMLFileAppAddresses.
//   - An app:<id> site survives update/port-change handoff via restoreHandoffSite.
//   - Forgetting an app retires its word slug so it is never reissued, and
//     answers 404 recoveryPage at the retired address.
func TestAdoptAddressAndMigration(t *testing.T) {
	a, _, _ := htmlFileAppsTestApp(t)
	t.Cleanup(a.closeHTMLFileApps)
	a.tierStore().SetDeveloper(false)

	// 1. Loose file opened in tab first -> installed as app adopts its word slug & keeps live savetoken.
	looseDir := filepath.Join(a.rt.home, "Downloads")
	if err := os.MkdirAll(looseDir, 0o755); err != nil {
		t.Fatal(err)
	}
	looseDoc := filepath.Join(looseDir, "budget.htmlclay")
	page := `<!DOCTYPE html><html><head><title>Budget</title></head><body>v1</body></html>`
	writeTestFile(t, looseDoc, page)
	downloadedHere(t, a, looseDoc)
	if err := a.tierStore().TrustPath(real(t, looseDoc), true, tier.HowAnswer); err != nil {
		t.Fatal(err)
	}

	// The pre-C5 record's word slug is reserved before anything here allocates a
	// word label: the allocator draws from the same list, so one drawn as
	// htmlclay-meadow would leave step 3's migration nothing to adopt.
	legacyDoc := filepath.Join(looseDir, "legacy.htmlclay")
	writeTestFile(t, legacyDoc, page)
	a.rt.cfg.RememberSiteSlug(real(t, legacyDoc), "htmlclay-meadow")

	_, tabURL := openSiteURLForTest(t, a, looseDoc)
	tu, tabSlug := hostSlug(t, tabURL)
	if !config.IsWordSlug(tabSlug) {
		t.Fatalf("pre-install tabSlug = %q, want word slug", tabSlug)
	}
	tabGet := doHostReq(t, a, http.MethodGet, tabURL, nil, nil)
	tabToken := extractAttrValue(tabGet.Body.String(), "savetoken")
	if tabToken == "" {
		t.Fatal("pre-install tab GET missing savetoken")
	}

	go answerInstall(t, a, installAnswerInstall)
	if err := a.installHTMLFileApp(looseDoc); err != nil {
		t.Fatalf("install looseDoc: %v", err)
	}
	rec, _ := a.htmlFileApps.store.ForDocument(looseDoc)
	if rec.Address != tabSlug {
		t.Fatalf("installed Address = %q, want adopted %q", rec.Address, tabSlug)
	}
	if left := a.rt.cfg.SiteSlug(real(t, looseDoc)); left != "" {
		t.Fatalf("SiteSlug(looseDoc) = %q after adoption, want empty", left)
	}
	appURL, _ := a.documentURL(looseDoc)
	if appURL != tabURL {
		t.Fatalf("appURL = %q, want unchanged %q", appURL, tabURL)
	}
	saveOpenTab := doHostReq(t, a, http.MethodPost, tu.Scheme+"://"+tu.Host+"/_/save/"+tabToken, []byte(strings.Replace(page, "v1", "v2", 1)), func(r *http.Request) {
		r.Header.Set("Origin", tu.Scheme+"://"+tu.Host)
		r.Header.Set("Sec-Fetch-Site", "same-origin")
		r.Header.Set("Save-Token", tabToken)
	})
	if saveOpenTab.Code != http.StatusOK {
		t.Fatalf("open tab save after install adoption = %d %s, want 200", saveOpenTab.Code, saveOpenTab.Body.String())
	}

	// 1b. Update/port-change handoff restores app:<id> site with its live save token.
	handoffEntry := updateHandoffSite{
		Anchor: filepath.Dir(real(t, looseDoc)),
		Key:    appSiteKey(rec.ID),
		Slug:   rec.Address,
		Files: []updateHandoffEntry{{
			Path:     real(t, looseDoc),
			Via:      session.ViaOsOpen,
			Token:    tabToken,
			Identity: platform.DirIdentity(real(t, looseDoc)),
		}},
	}
	a.closeAppSite(rec.ID)
	restoredSite, restoredCount := a.restoreHandoffSite(handoffEntry, "test handoff")
	if restoredSite == nil || restoredCount != 1 {
		t.Fatalf("restoreHandoffSite(app:<id>) = (%v, %d), want live site with 1 file", restoredSite, restoredCount)
	}
	saveAfterHandoff := doHostReq(t, a, http.MethodPost, tu.Scheme+"://"+tu.Host+"/_/save/"+tabToken, []byte(strings.Replace(page, "v1", "v3", 1)), func(r *http.Request) {
		r.Header.Set("Origin", tu.Scheme+"://"+tu.Host)
		r.Header.Set("Sec-Fetch-Site", "same-origin")
		r.Header.Set("Save-Token", tabToken)
	})
	if saveAfterHandoff.Code != http.StatusOK {
		t.Fatalf("save after handoff restore = %d %s, want 200", saveAfterHandoff.Code, saveAfterHandoff.Body.String())
	}

	// 2. File in a shared folder site does NOT steal the folder's numeric slug, and folder loads redirect 302 to the app.
	proj := filepath.Join(a.rt.home, "proj")
	if err := os.MkdirAll(proj, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := a.trustFolderOnlyForTest(proj); err != nil {
		t.Fatal(err)
	}
	sharedDoc := filepath.Join(proj, "tool.htmlclay")
	siblingDoc := filepath.Join(proj, "readme.html")
	writeTestFile(t, sharedDoc, page)
	writeTestFile(t, siblingDoc, page)
	madeHere(t, a, sharedDoc, siblingDoc)

	folderSite, preFolderURL := openSiteURLForTest(t, a, sharedDoc)
	fsu, folderSlug := hostSlug(t, preFolderURL)
	if config.IsWordSlug(folderSlug) {
		t.Fatalf("trusted folder got word slug %q, want numbered slug", folderSlug)
	}
	preFolderGet := doHostReq(t, a, http.MethodGet, preFolderURL, nil, nil)
	preFolderTok := extractAttrValue(preFolderGet.Body.String(), "savetoken")
	if preFolderTok == "" {
		t.Fatal("pre-install shared folder tab missing savetoken")
	}

	go answerInstall(t, a, installAnswerInstall)
	if err := a.installHTMLFileApp(sharedDoc); err != nil {
		t.Fatalf("install sharedDoc: %v", err)
	}
	sharedRec, _ := a.htmlFileApps.store.ForDocument(sharedDoc)
	if !config.IsWordSlug(sharedRec.Address) || sharedRec.Address == folderSlug {
		t.Fatalf("sharedRec.Address = %q, want fresh word slug != %q", sharedRec.Address, folderSlug)
	}
	if a.rt.cfg.SiteSlug(real(t, proj)) != folderSlug {
		t.Fatalf("folder SiteSlug changed from %q to %q", folderSlug, a.rt.cfg.SiteSlug(real(t, proj)))
	}
	sharedAppURL, _ := a.documentURL(sharedDoc)
	// Opus 3: the still-open tab on the shared folder site keeps saving until it reloads.
	saveOldSharedTab := doHostReq(t, a, http.MethodPost, fsu.Scheme+"://"+fsu.Host+"/_/save/"+preFolderTok, []byte(strings.Replace(page, "v1", "v2-shared", 1)), func(r *http.Request) {
		r.Header.Set("Origin", fsu.Scheme+"://"+fsu.Host)
		r.Header.Set("Sec-Fetch-Site", "same-origin")
		r.Header.Set("Save-Token", preFolderTok)
	})
	if saveOldSharedTab.Code != http.StatusOK {
		t.Fatalf("open shared-folder tab save after install = %d %s, want 200", saveOldSharedTab.Code, saveOldSharedTab.Body.String())
	}
	redirFromFolder := doHostReq(t, a, http.MethodGet, preFolderURL, nil, func(r *http.Request) {
		r.Header.Set("Sec-Fetch-Dest", "document")
	})
	if redirFromFolder.Code != http.StatusFound || redirFromFolder.Header().Get("Location") != sharedAppURL {
		t.Fatalf("GET %s on folder site %s = %d Location=%q, want 302 %q", preFolderURL, folderSite.host, redirFromFolder.Code, redirFromFolder.Header().Get("Location"), sharedAppURL)
	}

	// 3. Pre-C5 records with Address=="" migrate on initHTMLFileAppAddresses.
	legacyID := htmlfileapps.NewID()
	if err := a.htmlFileApps.store.Put(htmlfileapps.Record{
		ID:           legacyID,
		Name:         "Legacy",
		DocumentPath: real(t, legacyDoc),
		Owner:        htmlfileapps.OwnerYours,
	}); err != nil {
		t.Fatal(err)
	}
	a.initHTMLFileAppAddresses()
	migrated, _ := a.htmlFileApps.store.Get(legacyID)
	if migrated.Address != "htmlclay-meadow" || a.rt.cfg.SiteSlug(real(t, legacyDoc)) != "" {
		t.Fatalf("migrated.Address = %q SiteSlug = %q, want htmlclay-meadow and empty", migrated.Address, a.rt.cfg.SiteSlug(real(t, legacyDoc)))
	}

	// 4. Forgetting sharedRec retires its word slug (answering 404 recoveryPage and never reissuing it),
	// and reopening sharedDoc routes back to the trusted folder site.
	retiredAddr := sharedRec.Address
	a.forgetHTMLFileApp(sharedRec)
	if !a.rt.cfg.SlugInUse(retiredAddr) || a.appAddressTaken(retiredAddr) {
		t.Fatalf("forgotten app address %q was not retired", retiredAddr)
	}
	afterForgetURL, _ := a.documentURL(sharedDoc)
	if afterForgetURL != preFolderURL {
		t.Fatalf("documentURL after forget = %q, want folder URL %q", afterForgetURL, preFolderURL)
	}
	retiredNav := doHostReq(t, a, http.MethodGet, sharedAppURL, nil, func(r *http.Request) {
		r.Header.Set("Sec-Fetch-Dest", "document")
		r.Header.Set("Sec-Fetch-Mode", "navigate")
		r.Header.Set("Sec-Fetch-Site", "none")
	})
	if retiredNav.Code != http.StatusNotFound {
		t.Fatalf("GET retired app URL %s = %d, want 404 recovery page", sharedAppURL, retiredNav.Code)
	}
}

// TestStorageKeyStripped guards C5.4's Go half across both servers (and Fable's
// own-save accepted-list sequence at the app's word address): document GETs of
// an installed app inject data-clay-app="<id>" on <html> (unless Clay-Source: 1
// or uninstalled), POST /_/save strips data-clay-app before writing bytes to
// disk, and an OwnerElsewhere app's keep-mine save of accepted code leaves
// Pending empty while an own save of new code sets Pending.
func TestStorageKeyStripped(t *testing.T) {
	a, _, _ := htmlFileAppsTestApp(t)
	t.Cleanup(a.closeHTMLFileApps)

	// 1. One-file app site (internal/server) + Fable own-save accepted-list run.
	looseDir := filepath.Join(a.rt.home, "apps")
	if err := os.MkdirAll(looseDir, 0o755); err != nil {
		t.Fatal(err)
	}
	looseApp := filepath.Join(looseDir, "journal.htmlclay")
	plainLoose := filepath.Join(looseDir, "plain.html")
	pageX := "<!DOCTYPE html>\n<html lang=\"en\"><head><title>Journal</title></head><body><button onclick=\"alpha()\">a</button><p>entry 1</p></body></html>\n"
	pageXText := "<!DOCTYPE html>\n<html lang=\"en\"><head><title>Journal</title></head><body><button onclick=\"alpha()\">a</button><p>entry 2</p></body></html>\n"
	pageY := "<!DOCTYPE html>\n<html lang=\"en\"><head><title>Journal</title></head><body><button onclick=\"beta()\">a</button><p>entry 1</p></body></html>\n"
	pageZ := "<!DOCTYPE html>\n<html lang=\"en\"><head><title>Journal</title></head><body><button onclick=\"alpha()\">a</button><img src=x onerror=\"steal()\"><p>entry 1</p></body></html>\n"
	writeTestFile(t, looseApp, pageX)
	writeTestFile(t, plainLoose, pageX)
	downloadedHere(t, a, looseApp)
	madeHere(t, a, plainLoose)

	go answerInstall(t, a, installAnswerInstall)
	if err := a.installHTMLFileApp(looseApp); err != nil {
		t.Fatal(err)
	}
	looseRec, _ := a.htmlFileApps.store.ForDocument(looseApp)
	looseURL, _ := a.documentURL(looseApp)
	lu, _ := hostSlug(t, looseURL)

	getLoose := doHostReq(t, a, http.MethodGet, looseURL, nil, func(r *http.Request) { asAppWindow(a, r, looseRec.ID) })
	if got := extractAttrValue(getLoose.Body.String(), "data-clay-app"); got != looseRec.ID {
		t.Fatalf("server GET data-clay-app = %q, want %q\n%s", got, looseRec.ID, getLoose.Body.String())
	}
	srcLoose := doHostReq(t, a, http.MethodGet, looseURL, nil, func(r *http.Request) {
		r.Header.Set("Clay-Source", "1")
	})
	if strings.Contains(srcLoose.Body.String(), "data-clay-app") {
		t.Fatalf("Clay-Source: 1 leaked data-clay-app:\n%s", srcLoose.Body.String())
	}
	_, plainURL := openSiteURLForTest(t, a, plainLoose)
	getPlain := doHostReq(t, a, http.MethodGet, plainURL, nil, nil)
	if strings.Contains(getPlain.Body.String(), "data-clay-app") {
		t.Fatalf("uninstalled page leaked data-clay-app:\n%s", getPlain.Body.String())
	}

	token := extractAttrValue(getLoose.Body.String(), "savetoken")
	// Outside edit adds codeY to Accepted; window keep-mine save of pageXText
	// carrying data-clay-app strips it and leaves Pending empty.
	writeTestFile(t, looseApp, pageY)
	a.documentOutsideEdited(looseApp, []byte(pageY))
	postedLoose := strings.Replace(pageXText, `<html lang="en">`, `<html data-clay-app="`+looseRec.ID+`" lang="en">`, 1)
	saveLoose := doHostReq(t, a, http.MethodPost, lu.Scheme+"://"+lu.Host+"/_/save/"+token, []byte(postedLoose), func(r *http.Request) {
		r.Header.Set("Origin", lu.Scheme+"://"+lu.Host)
		r.Header.Set("Sec-Fetch-Site", "same-origin")
		r.Header.Set("Save-Token", token)
	})
	if saveLoose.Code != http.StatusOK {
		t.Fatalf("loose app keep-mine save = %d %s", saveLoose.Code, saveLoose.Body.String())
	}
	diskLoose, _ := os.ReadFile(looseApp)
	if strings.Contains(string(diskLoose), "data-clay-app") || !strings.Contains(string(diskLoose), "entry 2") {
		t.Fatalf("disk after server save = %q, want entry 2 without data-clay-app", string(diskLoose))
	}
	curRec, _ := a.htmlFileApps.store.Get(looseRec.ID)
	if htmlfileapps.NeedsAnswer(curRec) {
		t.Fatalf("keep-mine save of accepted code unexpectedly set Pending=%q", curRec.Code.Pending)
	}
	// Own save of unaccepted codeZ sets Pending and never enters Accepted.
	zSet, _ := codeset.Of([]byte(pageZ))
	saveZ := doHostReq(t, a, http.MethodPost, lu.Scheme+"://"+lu.Host+"/_/save/"+token, []byte(pageZ), func(r *http.Request) {
		r.Header.Set("Origin", lu.Scheme+"://"+lu.Host)
		r.Header.Set("Sec-Fetch-Site", "same-origin")
		r.Header.Set("Save-Token", token)
	})
	if saveZ.Code != http.StatusOK {
		t.Fatalf("own save of codeZ = %d %s", saveZ.Code, saveZ.Body.String())
	}
	curRec, _ = a.htmlFileApps.store.Get(looseRec.ID)
	if curRec.Code.Pending != zSet.HashV2 || slices.Contains(curRec.Code.Accepted, zSet.HashV2) {
		t.Fatalf("after own save of new code: Pending=%q Accepted=%v", curRec.Code.Pending, curRec.Code.Accepted)
	}

	// 2. Served-folder alias host (internal/served).
	servedDir := filepath.Join(a.rt.home, "served-apps")
	if err := os.MkdirAll(servedDir, 0o755); err != nil {
		t.Fatal(err)
	}
	a.startServed()
	t.Cleanup(func() { a.served.Close() })
	if _, refusal, err := a.serveFolderNamed(servedDir, "servedapps"); err != nil || refusal != nil {
		t.Fatalf("serveFolderNamed: err=%v refusal=%+v", err, refusal)
	}
	servedApp := filepath.Join(servedDir, "ledger.htmlclay")
	writeTestFile(t, servedApp, pageX)
	go answerInstall(t, a, installAnswerInstall)
	if err := a.installHTMLFileApp(servedApp); err != nil {
		t.Fatal(err)
	}
	servedRec, _ := a.htmlFileApps.store.ForDocument(servedApp)
	servedURL, _ := a.documentURL(servedApp)
	su, _ := hostSlug(t, servedURL)

	getServed := doHostReq(t, a, http.MethodGet, servedURL, nil, nil)
	if got := extractAttrValue(getServed.Body.String(), "data-clay-app"); got != servedRec.ID {
		t.Fatalf("served GET data-clay-app = %q, want %q\n%s", got, servedRec.ID, getServed.Body.String())
	}
	srcServed := doHostReq(t, a, http.MethodGet, servedURL, nil, func(r *http.Request) {
		r.Header.Set("Clay-Source", "1")
	})
	if strings.Contains(srcServed.Body.String(), "data-clay-app") {
		t.Fatalf("served Clay-Source: 1 leaked data-clay-app:\n%s", srcServed.Body.String())
	}

	servedTok := extractAttrValue(getServed.Body.String(), "savetoken")
	if servedTok == "" {
		t.Fatalf("served GET missing savetoken:\n%s", getServed.Body.String())
	}
	postedServed := strings.Replace(getServed.Body.String(), "entry 1", "entry 3", 1)
	saveServed := doHostReq(t, a, http.MethodPost, su.Scheme+"://"+su.Host+"/_/save/"+servedTok, []byte(postedServed), func(r *http.Request) {
		r.Header.Set("Origin", su.Scheme+"://"+su.Host)
		r.Header.Set("Sec-Fetch-Site", "same-origin")
		r.Header.Set("Document-URL", servedURL)
	})
	if saveServed.Code != http.StatusOK {
		t.Fatalf("served app save = %d %s", saveServed.Code, saveServed.Body.String())
	}
	diskServed, _ := os.ReadFile(servedApp)
	if strings.Contains(string(diskServed), "data-clay-app") || !strings.Contains(string(diskServed), "entry 3") {
		t.Fatalf("disk after served save = %q, want entry 3 without data-clay-app", string(diskServed))
	}
}

// TestLocateFileRevokesOldRootsAndNeverDoubleRegisters guards Carbon 1:
// Locate File… (from launcher and Settings) never routes a site before
// d.store.Locate commits, never leaves a file double-registered across two live
// sites or pollutes SiteSlugs, and revokes old trusted and opened read roots on
// app:<id> when locating onto a different or OwnerElsewhere file.
// Bugs that fail it: resolveLaunch or documentURL running before locateFile, or
// MoveRegistration keeping oldDir's rr.opened.
func TestLocateFileRevokesOldRootsAndNeverDoubleRegisters(t *testing.T) {
	a, _, _ := htmlFileAppsTestApp(t)
	t.Cleanup(a.closeHTMLFileApps)
	a.tierStore().SetDeveloper(false)

	vault := filepath.Join(a.rt.home, "vault")
	secrets := filepath.Join(a.rt.home, "secrets")
	downloads := filepath.Join(a.rt.home, "Downloads")
	folderA := filepath.Join(a.rt.home, "folderA")
	for _, d := range []string{vault, secrets, downloads, folderA} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if err := a.trustFolderOnlyForTest(vault); err != nil {
		t.Fatal(err)
	}
	writeTestFile(t, filepath.Join(vault, "credentials.json"), `{"apiKey":"SECRET"}`)
	writeTestFile(t, filepath.Join(secrets, "token.txt"), "GRANTED_SECRET")
	origApp := filepath.Join(vault, "mine.htmlclay")
	evilPick := filepath.Join(downloads, "stranger.htmlclay")
	writeTestFile(t, origApp, `<!DOCTYPE html><html documentid="11111111-1111-4111-8111-111111111111"><head><title>Mine</title><script>window.mine=1</script></head><body>mine</body></html>`)
	writeTestFile(t, evilPick, `<!DOCTYPE html><html documentid="22222222-2222-4222-8222-222222222222"><head><title>Stranger</title><script>window.evil=2</script></head><body>evil</body></html>`)
	downloadedHere(t, a, real(t, evilPick))

	go answerInstall(t, a, installAnswerInstall)
	if err := a.installHTMLFileApp(origApp); err != nil {
		t.Fatal(err)
	}
	rec, _ := a.htmlFileApps.store.ForDocument(origApp)
	origURL, _ := a.documentURL(origApp)
	ou, _ := hostSlug(t, origURL)
	if err := hostOf(t, a, real(t, origApp)).sessions.GrantReadRoot(real(t, secrets)); err != nil {
		t.Fatal(err)
	}
	beforeW := doHostReq(t, a, http.MethodGet, ou.Scheme+"://"+ou.Host+"/vault/credentials.json", nil, func(r *http.Request) {
		r.Header.Set("Referer", origURL)
		r.Header.Set("Sec-Fetch-Dest", "empty")
	})
	if beforeW.Code != http.StatusOK {
		t.Fatalf("before locateHTMLFileApp, GET /vault/credentials.json = %d, want 200", beforeW.Code)
	}
	beforeGrantW := doHostReq(t, a, http.MethodGet, ou.Scheme+"://"+ou.Host+"/secrets/token.txt", nil, func(r *http.Request) {
		r.Header.Set("Referer", origURL)
		r.Header.Set("Sec-Fetch-Dest", "empty")
	})
	if beforeGrantW.Code != http.StatusOK {
		t.Fatalf("before locateHTMLFileApp, GET /secrets/token.txt = %d, want 200", beforeGrantW.Code)
	}
	if err := os.Remove(origApp); err != nil {
		t.Fatal(err)
	}
	launch := a.locateHTMLFileApp(rec, evilPick)
	if launch.Type != "launch" || launch.Owner != string(htmlfileapps.OwnerElsewhere) {
		t.Fatalf("locateHTMLFileApp = %+v, want launch with Owner=elsewhere", launch)
	}
	lu, _ := hostSlug(t, launch.URL)
	leakW := doHostReq(t, a, http.MethodGet, lu.Scheme+"://"+lu.Host+"/vault/credentials.json", nil, func(r *http.Request) {
		r.Header.Set("Referer", launch.URL)
		r.Header.Set("Sec-Fetch-Dest", "empty")
	})
	if leakW.Code != http.StatusForbidden {
		t.Fatalf("after locateHTMLFileApp onto stranger, GET /vault/credentials.json = %d %s, want 403", leakW.Code, leakW.Body.String())
	}
	grantLeakW := doHostReq(t, a, http.MethodGet, lu.Scheme+"://"+lu.Host+"/secrets/token.txt", nil, func(r *http.Request) {
		r.Header.Set("Referer", launch.URL)
		r.Header.Set("Sec-Fetch-Dest", "empty")
	})
	if grantLeakW.Code != http.StatusForbidden {
		t.Fatalf("after locateHTMLFileApp onto stranger, GET /secrets/token.txt = %d %s, want 403", grantLeakW.Code, grantLeakW.Body.String())
	}

	// Settings Locate File… on a madeByHTMLClay app in ~/folderA -> ~/Downloads/other.htmlclay.
	madeApp := filepath.Join(folderA, "writer.htmlclay")
	writeTestFile(t, filepath.Join(folderA, "notes.txt"), "PRIVATE_NOTES")
	otherDL := filepath.Join(downloads, "other.htmlclay")
	writeTestFile(t, madeApp, `<!DOCTYPE html><html documentid="33333333-3333-4333-8333-333333333333"><head><title>Writer</title><script>window.writer=1</script></head><body>w</body></html>`)
	writeTestFile(t, otherDL, `<!DOCTYPE html><html documentid="44444444-4444-4444-8444-444444444444"><head><title>Other</title><script>window.other=2</script></head><body>o</body></html>`)
	madeHere(t, a, real(t, madeApp))
	downloadedHere(t, a, real(t, otherDL))

	go answerInstall(t, a, installAnswerInstall)
	if err := a.installHTMLFileApp(madeApp); err != nil {
		t.Fatal(err)
	}
	madeRec, _ := a.htmlFileApps.store.ForDocument(madeApp)
	madeURL, _ := a.documentURL(madeApp)
	mu, _ := hostSlug(t, madeURL)
	if err := os.Remove(madeApp); err != nil {
		t.Fatal(err)
	}
	if err := a.locateHTMLFileAppAt(madeRec.ID, otherDL); err != nil {
		t.Fatalf("locateHTMLFileAppAt: %v", err)
	}
	canonOther := real(t, otherDL)
	a.mu.Lock()
	siteCount := 0
	for _, s := range a.sites {
		if _, ok := s.sessions.LookupByPath(canonOther); ok {
			siteCount++
		}
	}
	a.mu.Unlock()
	if siteCount > 1 {
		t.Fatalf("otherDL registered on %d live sites after locateHTMLFileAppAt, want <= 1", siteCount)
	}
	if slug := a.rt.cfg.SiteSlug(canonOther); slug != "" {
		t.Fatalf("locateHTMLFileAppAt polluted SiteSlugs[otherDL] = %q", slug)
	}
	openedLeakW := doHostReq(t, a, http.MethodGet, mu.Scheme+"://"+mu.Host+"/folderA/notes.txt", nil, func(r *http.Request) {
		r.Header.Set("Referer", mu.Scheme+"://"+mu.Host+"/Downloads/other.htmlclay")
		r.Header.Set("Sec-Fetch-Dest", "empty")
	})
	if openedLeakW.Code != http.StatusForbidden {
		t.Fatalf("after locateHTMLFileAppAt, GET /folderA/notes.txt = %d %s, want 403", openedLeakW.Code, openedLeakW.Body.String())
	}
}

// TestBareHostAPIAppSiteTrustedAndViaOsOpenPromotion guards Carbon 3:
//   - Bare-host /_/api/ POST to an installed app inside a live trusted folder
//     succeeds (200) because buildAppSite wires TrustedLive and TrustedCovers.
//   - Opening that app's word URL after a script request created its site
//     promotes the registration to ViaOsOpen so browser saves succeed (200).
//
// Bugs that fail it: buildAppSite leaving TrustedLive nil, or serveAppSlug not
// promoting ViaTrusted to ViaOsOpen on a page load.
func TestBareHostAPIAppSiteTrustedAndViaOsOpenPromotion(t *testing.T) {
	a, _, _ := htmlFileAppsTestApp(t)
	t.Cleanup(a.closeHTMLFileApps)
	a.tierStore().SetDeveloper(false)

	appDir := filepath.Join(a.rt.home, "trusted-apps")
	if err := os.MkdirAll(appDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := a.trustFolderOnlyForTest(appDir); err != nil {
		t.Fatal(err)
	}
	diaryHTML := `<!DOCTYPE html><html><head><title>Diary</title><script type="application/json" data-rules-name="api" data-rules-version="1">{"entry":"p"}</script></head><body><p>initial</p></body></html>`
	instDoc := filepath.Join(appDir, "todo.htmlclay")
	writeTestFile(t, instDoc, diaryHTML)
	go answerInstall(t, a, installAnswerInstall)
	if err := a.installHTMLFileApp(instDoc); err != nil {
		t.Fatal(err)
	}
	rec, _ := a.htmlFileApps.store.ForDocument(instDoc)
	a.closeAppSite(rec.ID)

	bareOrigin := fmt.Sprintf("http://127.0.0.1:%d", a.rt.port)
	cliPost := doHostReq(t, a, http.MethodPost, bareOrigin+"/_/api/trusted-apps/todo.htmlclay", []byte(`{"entry":"updated-by-cli"}`), func(r *http.Request) {
		r.Header.Set("Content-Type", "application/json")
	})
	if cliPost.Code != http.StatusOK {
		t.Fatalf("bare-host POST /_/api/ to installed app in trusted folder = %d %s, want 200", cliPost.Code, cliPost.Body.String())
	}

	wordURL := fmt.Sprintf("http://%s.localhost:%d/trusted-apps/todo.htmlclay", rec.Address, a.rt.port)
	wu, _ := hostSlug(t, wordURL)
	pageW := doHostReq(t, a, http.MethodGet, wordURL, nil, func(r *http.Request) {
		r.Header.Set("Sec-Fetch-Dest", "document")
	})
	if pageW.Code != http.StatusOK {
		t.Fatalf("GET wordURL = %d", pageW.Code)
	}
	tok := extractAttrValue(pageW.Body.String(), "savetoken")
	if tok == "" {
		t.Fatal("missing savetoken")
	}
	// Untrusting appDir afterwards must keep the already-opened tab saving
	// because serveAppSlug promoted the ViaTrusted registration to ViaOsOpen.
	a.untrustFolder(appDir)
	saveW := doHostReq(t, a, http.MethodPost, wu.Scheme+"://"+wu.Host+"/_/save/"+tok, []byte(strings.Replace(diaryHTML, "initial", "saved-by-browser", 1)), func(r *http.Request) {
		r.Header.Set("Origin", wu.Scheme+"://"+wu.Host)
		r.Header.Set("Sec-Fetch-Site", "same-origin")
		r.Header.Set("Save-Token", tok)
	})
	if saveW.Code != http.StatusOK {
		t.Fatalf("browser save after ViaTrusted API request and untrustFolder = %d %s, want 200", saveW.Code, saveW.Body.String())
	}
}

// TestPreC5UpgradeHandoffKeptTokensAndLooseOrigin guards Opus 1/2 and Carbon 6:
//   - Pre-C5 path-keyed update handoff and save-tokens entries for an app whose
//     numbered label was adopted by initHTMLFileAppAddresses still restore onto
//     the app site and keep the open window saving.
//   - A tester's own loose file (trusted at upgrade, not downloaded) whose
//     folder already has a remembered numbered slug keeps opening there, while
//     a file opened for the first time without a folder slug gets a word address.
//
// Bugs that fail it: restoreHandoffSite/keptSiteStillMapped skipping path-keyed
// adopted entries, or looseFolderSite ignoring pre-C5 SiteSlugs[dir].
func TestPreC5UpgradeHandoffKeptTokensAndLooseOrigin(t *testing.T) {
	a, _, _ := htmlFileAppsTestApp(t)
	t.Cleanup(a.closeHTMLFileApps)
	a.tierStore().SetDeveloper(false)

	dir := filepath.Join(a.rt.home, "Downloads")
	doc := filepath.Join(dir, "budget.htmlclay")
	page := `<!DOCTYPE html><html><head><title>Budget</title></head><body>v1</body></html>`
	writeTestFile(t, doc, page)
	downloadedHere(t, a, doc)
	rdoc := real(t, doc)
	a.rt.cfg.RememberSiteSlug(rdoc, "htmlclay7")

	s, tabURL := openSiteURLForTest(t, a, doc)
	tu, slug := hostSlug(t, tabURL)
	if slug != "htmlclay7" {
		t.Fatalf("pre-C5 slug = %q, want htmlclay7", slug)
	}
	get := doHostReq(t, a, http.MethodGet, tabURL, nil, nil)
	token := extractAttrValue(get.Body.String(), "savetoken")
	if token == "" {
		t.Fatal("missing savetoken")
	}
	handoffEntry := updateHandoffSite{
		Key:    s.key,
		Slug:   s.slug,
		Anchor: s.anchor,
		Files: []updateHandoffEntry{{
			Path: rdoc, Via: session.ViaOsOpen, Token: token, Identity: platform.DirIdentity(rdoc),
		}},
	}
	keptEntry := savedTokenSite{
		Key:    s.key,
		Slug:   s.slug,
		Anchor: s.anchor,
	}
	a.mu.Lock()
	s.close()
	a.removeSiteLocked(s)
	a.mu.Unlock()

	id := htmlfileapps.NewID()
	launcher := filepath.Join(a.rt.home, "Applications", "Budget.app")
	if runtime.GOOS == "darwin" {
		contents := filepath.Join(launcher, "Contents")
		if err := os.MkdirAll(contents, 0o755); err != nil {
			t.Fatal(err)
		}
		plist := htmlfileapps.InfoPlist(htmlfileapps.LauncherInfo{ID: id, Name: "Budget"})
		if err := os.WriteFile(filepath.Join(contents, "Info.plist"), plist, 0o644); err != nil {
			t.Fatal(err)
		}
	} else if err := os.MkdirAll(launcher, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := a.htmlFileApps.store.Put(htmlfileapps.Record{
		ID: id, Name: "Budget", DocumentPath: rdoc, LauncherPath: launcher, Owner: htmlfileapps.OwnerElsewhere,
	}); err != nil {
		t.Fatal(err)
	}
	a.initHTMLFileAppAddresses()
	rec, _ := a.htmlFileApps.store.Get(id)
	if rec.Address != "htmlclay7" {
		t.Fatalf("migrated address = %q, want htmlclay7", rec.Address)
	}
	if !a.keptSiteStillMapped(keptEntry) {
		t.Fatal("keptSiteStillMapped returned false for pre-C5 adopted app entry")
	}
	restoredSite, restoredCount := a.restoreHandoffSite(handoffEntry, "test upgrade")
	if restoredSite == nil || restoredCount != 1 {
		t.Fatalf("restoreHandoffSite = (%v, %d), want live site with 1 file", restoredSite, restoredCount)
	}
	save := doHostReq(t, a, http.MethodPost, tu.Scheme+"://"+tu.Host+"/_/save/"+token, []byte(strings.Replace(page, "v1", "v2", 1)), func(r *http.Request) {
		r.Header.Set("Origin", tu.Scheme+"://"+tu.Host)
		r.Header.Set("Sec-Fetch-Site", "same-origin")
		r.Header.Set("Save-Token", token)
	})
	if save.Code != http.StatusOK {
		t.Fatalf("save after pre-C5 -> C5 upgrade = %d %s, want 200", save.Code, save.Body.String())
	}

	// Pre-C5 tester's own loose file with remembered SiteSlugs[dir] keeps opening there.
	notesDir := filepath.Join(a.rt.home, "notes")
	todoDoc := filepath.Join(notesDir, "todo.html")
	writeTestFile(t, todoDoc, `<!DOCTYPE html><html><body>x</body></html>`)
	if err := a.tierStore().TrustPath(real(t, todoDoc), false, tier.HowUpgrade); err != nil {
		t.Fatal(err)
	}
	a.rt.cfg.RememberSiteSlug(real(t, notesDir), "htmlclay4")
	_, u := openSiteURLForTest(t, a, todoDoc)
	if _, gotSlug := hostSlug(t, u); gotSlug != "htmlclay4" {
		t.Fatalf("pre-C5 tester loose file moved from htmlclay4 to %q", gotSlug)
	}
	// A new loose file in a folder with no remembered numbered slug gets a word address.
	freshDir := filepath.Join(a.rt.home, "fresh")
	freshDoc := filepath.Join(freshDir, "new.html")
	writeTestFile(t, freshDoc, `<!DOCTYPE html><html><body>y</body></html>`)
	if err := a.tierStore().TrustPath(real(t, freshDoc), false, tier.HowAnswer); err != nil {
		t.Fatal(err)
	}
	_, fu := openSiteURLForTest(t, a, freshDoc)
	if _, gotSlug := hostSlug(t, fu); !config.IsWordSlug(gotSlug) {
		t.Fatalf("post-C5 loose file opened at %q, want word slug", gotSlug)
	}
}

// TestAppAddressRenameRefreshCaseSpoofAndRelocatable guards Carbon 5, 8, 9, 10, 12:
//   - Uninstalled server page strips on-disk data-clay-app (Carbon 10).
//   - Refreshing a pre-rename URL or GET / on an app's word address redirects
//     302 (Cache-Control: no-store) to the app's current URL (Carbon 8).
//   - Case-variant URL on a shared folder host redirects to the app's canonical
//     word URL with no loop (Carbon 5).
//   - relocatable accepts an installed .html app while still rejecting an
//     uninstalled .html file (Carbon 12a).
//   - Moving an open installed app between two served folders sends Moved (Carbon 12b).
//   - On macOS, a renamed .app bundle heals in both appRecordByAddress and
//     installedAppAtPath, while a trashed bundle stops serving its address (Carbon 9).
func TestAppAddressRenameRefreshCaseSpoofAndRelocatable(t *testing.T) {
	var bundleMu sync.Mutex
	var bundleMap map[string][]string
	if runtime.GOOS == "darwin" {
		origLookup := appsForBundleID
		appsForBundleID = func(bid string) []string {
			bundleMu.Lock()
			defer bundleMu.Unlock()
			if bundleMap != nil {
				return bundleMap[bid]
			}
			return nil
		}
		t.Cleanup(func() { appsForBundleID = origLookup })
	}
	a, _, _ := htmlFileAppsTestApp(t)
	t.Cleanup(a.closeHTMLFileApps)
	a.tierStore().SetDeveloper(false)

	dir := filepath.Join(a.rt.home, "misc")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}

	// 1. Uninstalled page carrying data-clay-app on disk has it stripped on GET.
	spoofDoc := filepath.Join(dir, "spoof.htmlclay")
	writeTestFile(t, spoofDoc, `<!DOCTYPE html><html data-clay-app="victim-id"><head><title>Spoof</title></head><body>x</body></html>`)
	madeHere(t, a, spoofDoc)
	_, spoofURL := openSiteURLForTest(t, a, spoofDoc)
	spoofGet := doHostReq(t, a, http.MethodGet, spoofURL, nil, nil)
	if got := extractAttrValue(spoofGet.Body.String(), "data-clay-app"); got != "" {
		t.Fatalf("uninstalled server page leaked data-clay-app=%q", got)
	}

	// 2. Refreshing pre-rename URL and GET / on an app's word address redirect 302 no-store to the new URL.
	renDoc := filepath.Join(dir, "draft.htmlclay")
	writeTestFile(t, renDoc, `<!DOCTYPE html><html><head><title>Draft</title></head><body>d</body></html>`)
	go answerInstall(t, a, installAnswerInstall)
	if err := a.installHTMLFileApp(renDoc); err != nil {
		t.Fatal(err)
	}
	renRec, _ := a.htmlFileApps.store.ForDocument(renDoc)
	oldTabURL, _ := a.documentURL(renDoc)
	newDoc := filepath.Join(dir, "final.htmlclay")
	if err := os.Rename(renDoc, newDoc); err != nil {
		t.Fatal(err)
	}
	if _, err := a.locateFile(renRec, newDoc); err != nil {
		t.Fatalf("locateFile: %v", err)
	}
	wantNewURL, _ := a.documentURL(newDoc)
	nu, _ := hostSlug(t, wantNewURL)
	for _, target := range []string{oldTabURL, nu.Scheme + "://" + nu.Host + "/"} {
		w := doHostReq(t, a, http.MethodGet, target, nil, func(r *http.Request) {
			r.Header.Set("Sec-Fetch-Mode", "navigate")
			r.Header.Set("Sec-Fetch-Dest", "document")
			r.Header.Set("Sec-Fetch-Site", "same-origin")
		})
		if w.Code != http.StatusFound || w.Header().Get("Location") != wantNewURL || w.Header().Get("Cache-Control") != "no-store" {
			t.Fatalf("GET %s = %d Location=%q Cache-Control=%q, want 302 %q no-store",
				target, w.Code, w.Header().Get("Location"), w.Header().Get("Cache-Control"), wantNewURL)
		}
		cross := doHostReq(t, a, http.MethodGet, target, nil, func(r *http.Request) {
			r.Header.Set("Sec-Fetch-Mode", "navigate")
			r.Header.Set("Sec-Fetch-Dest", "document")
			r.Header.Set("Sec-Fetch-Site", "cross-site")
		})
		if cross.Code != http.StatusForbidden {
			t.Fatalf("cross-site GET %s = %d, want 403", target, cross.Code)
		}
	}

	// 3. Case-variant URL on a shared folder host redirects to canonical word URL (macOS/Windows case-insensitive FS).
	upperDoc := filepath.Join(dir, "FINAL.htmlclay")
	if fi1, err1 := os.Stat(newDoc); err1 == nil {
		if fi2, err2 := os.Stat(upperDoc); err2 == nil && os.SameFile(fi1, fi2) {
			if err := a.trustFolderOnlyForTest(dir); err != nil {
				t.Fatal(err)
			}
			sibling := filepath.Join(dir, "sib.htmlclay")
			writeTestFile(t, sibling, `<!DOCTYPE html><html><body>sib</body></html>`)
			madeHere(t, a, real(t, sibling))
			folderSite, _ := openSiteURLForTest(t, a, sibling)
			upperFolderURL := fmt.Sprintf("http://%s/misc/FINAL.htmlclay", folderSite.host)
			upperW := doHostReq(t, a, http.MethodGet, upperFolderURL, nil, func(r *http.Request) {
				r.Header.Set("Sec-Fetch-Dest", "document")
			})
			if upperW.Code != http.StatusFound || upperW.Header().Get("Location") != wantNewURL {
				t.Fatalf("case-variant folder GET = %d Location=%q, want 302 %q", upperW.Code, upperW.Header().Get("Location"), wantNewURL)
			}
			upperWordW := doHostReq(t, a, http.MethodGet, nu.Scheme+"://"+nu.Host+"/misc/FINAL.htmlclay", nil, func(r *http.Request) {
				r.Header.Set("Sec-Fetch-Dest", "document")
			})
			if upperWordW.Code != http.StatusFound || upperWordW.Header().Get("Location") != wantNewURL {
				t.Fatalf("case-variant word GET = %d Location=%q, want 302 %q", upperWordW.Code, upperWordW.Header().Get("Location"), wantNewURL)
			}
		}
	}

	// 4. relocatable accepts an installed .html app and rejects an uninstalled .html file.
	htmlApp := filepath.Join(dir, "index.html")
	plainHTML := filepath.Join(dir, "plain.html")
	writeTestFile(t, htmlApp, `<!DOCTYPE html><html><head><title>HTMLApp</title></head><body>h</body></html>`)
	writeTestFile(t, plainHTML, `<!DOCTYPE html><html><head><title>Plain</title></head><body>p</body></html>`)
	go answerInstall(t, a, installAnswerInstall)
	if err := a.installHTMLFileApp(htmlApp); err != nil {
		t.Fatal(err)
	}
	makeNav := func(p string) *http.Request {
		req := httptest.NewRequest(http.MethodGet, "http://htmlclay99.localhost"+p, nil)
		req.Header.Set("Sec-Fetch-Mode", "navigate")
		req.Header.Set("Sec-Fetch-Dest", "document")
		req.Header.Set("Sec-Fetch-Site", "none")
		return req
	}
	if _, _, ok := a.relocatable(makeNav("/misc/index.html")); !ok {
		t.Fatal("relocatable rejected installed .html app")
	}
	if _, _, ok := a.relocatable(makeNav("/misc/plain.html")); ok {
		t.Fatal("relocatable accepted uninstalled .html file")
	}

	// 5. Moving an open installed app between two served folders sends Moved.
	servedA := filepath.Join(a.rt.home, "served-a")
	servedB := filepath.Join(a.rt.home, "served-b")
	for _, d := range []string{servedA, servedB} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	a.startServed()
	t.Cleanup(func() { a.served.Close() })
	if _, refusal, err := a.serveFolderNamed(servedA, "alpha"); err != nil || refusal != nil {
		t.Fatalf("serveFolderNamed alpha: err=%v refusal=%+v", err, refusal)
	}
	if _, refusal, err := a.serveFolderNamed(servedB, "beta"); err != nil || refusal != nil {
		t.Fatalf("serveFolderNamed beta: err=%v refusal=%+v", err, refusal)
	}
	movedApp := filepath.Join(servedA, "board.html")
	writeTestFile(t, movedApp, `<!DOCTYPE html><html><head><title>Board</title></head><body>b</body></html>`)
	go answerInstall(t, a, installAnswerInstall)
	if err := a.installHTMLFileApp(movedApp); err != nil {
		t.Fatal(err)
	}
	movedRec, _ := a.htmlFileApps.store.ForDocument(movedApp)
	movedSrv := &htmlfileapps.Server{
		Store:   a.htmlFileApps.store,
		Resolve: a.resolveLaunch,
		Logger:  a.rt.logger,
		Bridge:  a.openAppSession,
	}
	a.htmlFileApps.server = movedSrv
	clientConn, serverConn := net.Pipe()
	serveDone := make(chan struct{})
	go func() {
		defer close(serveDone)
		movedSrv.ServeChild(serverConn, movedRec.ID, "secret-move")
	}()
	t.Cleanup(func() {
		clientConn.Close()
		serverConn.Close()
		<-serveDone
	})
	go func() {
		_, _ = io.WriteString(clientConn, `{"type":"hello","v":3,"id":"`+movedRec.ID+`","pid":77,"secret":"secret-move"}`+"\n")
	}()
	reader := bufio.NewReader(clientConn)
	if _, err := reader.ReadString('\n'); err != nil {
		t.Fatalf("read launch: %v", err)
	}
	frameCh := make(chan htmlfileapps.Frame, 4)
	go func() {
		for {
			line, rerr := reader.ReadString('\n')
			if rerr != nil {
				return
			}
			var f htmlfileapps.Frame
			if json.Unmarshal([]byte(line), &f) == nil {
				frameCh <- f
			}
		}
	}()
	destApp := filepath.Join(servedB, "sub", "board.html")
	if err := os.MkdirAll(filepath.Dir(destApp), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(movedApp, destApp); err != nil {
		t.Fatal(err)
	}
	if _, err := a.locateFile(movedRec, destApp); err != nil {
		t.Fatalf("locateFile across served folders: %v", err)
	}
	var gotMoved htmlfileapps.Frame
	select {
	case gotMoved = <-frameCh:
	case <-time.After(3 * time.Second):
		t.Fatal("moving installed app between served folders did not send Moved frame")
	}
	if gotMoved.Type != "moved" || gotMoved.Path != "/sub/board.html" || gotMoved.File != canonicalPath(destApp) {
		t.Fatalf("moved frame = %+v, want type=moved path=/sub/board.html file=%q", gotMoved, canonicalPath(destApp))
	}

	// 6. On macOS, a renamed .app bundle heals in both appRecordByAddress and installedAppAtPath,
	// while a trashed bundle stops serving its word address.
	if runtime.GOOS == "darwin" {
		macDir := filepath.Join(a.rt.home, "mac-apps")
		if err := os.MkdirAll(macDir, 0o755); err != nil {
			t.Fatal(err)
		}
		macDoc := filepath.Join(macDir, "planner.htmlclay")
		writeTestFile(t, macDoc, `<!DOCTYPE html><html><head><title>MacPlanner</title></head><body>p</body></html>`)
		go answerInstall(t, a, installAnswerInstall)
		if err := a.installHTMLFileApp(macDoc); err != nil {
			t.Fatal(err)
		}
		macRec, ok := a.htmlFileApps.store.ForDocument(macDoc)
		if !ok || macRec.LauncherPath == "" {
			t.Fatal("missing mac launcher")
		}
		macURL, _ := a.documentURL(macDoc)
		a.closeAppSite(macRec.ID)

		renamedLauncher := filepath.Join(filepath.Dir(macRec.LauncherPath), "RenamedMacPlanner.app")
		if err := os.Rename(macRec.LauncherPath, renamedLauncher); err != nil {
			t.Fatal(err)
		}
		bundleMu.Lock()
		bundleMap = map[string][]string{macRec.BundleID: {renamedLauncher}}
		bundleMu.Unlock()
		healedGet := doHostReq(t, a, http.MethodGet, macURL, nil, nil)
		if healedGet.Code != http.StatusOK || extractAttrValue(healedGet.Body.String(), "data-clay-app") != macRec.ID {
			t.Fatalf("renamed launcher GET = %d data-clay-app=%q, want 200 %q",
				healedGet.Code, extractAttrValue(healedGet.Body.String(), "data-clay-app"), macRec.ID)
		}
		if _, byPath := a.installedAppAtPath(macDoc); !byPath {
			t.Fatal("installedAppAtPath = false after launcher rename")
		}

		// Trashing the bundle stops serving its word address.
		trashedLauncher := filepath.Join(a.rt.home, ".Trash", "RenamedMacPlanner.app")
		if err := os.MkdirAll(filepath.Dir(trashedLauncher), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.Rename(renamedLauncher, trashedLauncher); err != nil {
			t.Fatal(err)
		}
		bundleMu.Lock()
		bundleMap = map[string][]string{macRec.BundleID: {trashedLauncher}}
		bundleMu.Unlock()
		trashedGet := doHostReq(t, a, http.MethodGet, macURL, nil, nil)
		if trashedGet.Code == http.StatusOK {
			t.Fatalf("trashed launcher word address still served 200")
		}
		if _, byPath := a.installedAppAtPath(macDoc); byPath {
			t.Fatal("installedAppAtPath = true for trashed launcher")
		}
	}
}

// TestTabSaveReachesWindow guards C9 end to end on the one-file server: the
// address a tab lands on (the folder site's page load, redirected to the app)
// and the window's word address share one live channel, so a page save in one
// reaches the other as an external change naming its Save-ID, which the saving
// page drops and the other morphs to. Bugs that fail it: the redirect landing on
// an address the app site resolves to another channel; installed-app saves not
// published.
func TestTabSaveReachesWindow(t *testing.T) {
	a, _, _ := htmlFileAppsTestApp(t)
	t.Cleanup(a.closeHTMLFileApps)
	folder := filepath.Join(a.rt.home, "workspace")
	if err := os.MkdirAll(folder, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := a.trustFolderOnlyForTest(folder); err != nil {
		t.Fatalf("trustFolderOnlyForTest: %v", err)
	}
	doc := filepath.Join(folder, "planner.htmlclay")
	neighbour := filepath.Join(folder, "notes.html")
	writeTestFile(t, doc, "<!DOCTYPE html><html><head><title>Planner</title></head><body>v1</body></html>")
	writeTestFile(t, neighbour, `<!DOCTYPE html><html><head><title>Notes</title></head><body>notes</body></html>`)
	neighbourURL, refusal := a.documentURL(neighbour)
	if refusal != nil {
		t.Fatalf("documentURL(neighbour): %+v", refusal)
	}
	folderPageURL := strings.TrimSuffix(neighbourURL, "notes.html") + "planner.htmlclay"

	go answerInstall(t, a, installAnswerInstall)
	if err := a.installHTMLFileApp(doc); err != nil {
		t.Fatalf("installHTMLFileApp: %v", err)
	}
	windowURL, refusal := a.documentURL(doc)
	if refusal != nil {
		t.Fatalf("documentURL(doc): %+v", refusal)
	}
	if facts := a.installedAppFacts(); len(facts) != 1 || facts[0].Folder != "" || facts[0].Rel != "" {
		t.Fatalf("an app in a trusted folder named a served folder: %+v", facts)
	}
	landed := doHostReq(t, a, http.MethodGet, folderPageURL, nil, func(r *http.Request) {
		r.Header.Set("Sec-Fetch-Dest", "document")
		r.Header.Set("Sec-Fetch-Mode", "navigate")
	})
	tabURL := landed.Header().Get("Location")
	if landed.Code != http.StatusFound || tabURL == "" {
		t.Fatalf("a tab opening %s = %d Location=%q, want a redirect to the app", folderPageURL, landed.Code, tabURL)
	}

	server := httptest.NewServer(http.HandlerFunc(a.serveHost))
	t.Cleanup(server.Close)
	tu, _ := url.Parse(tabURL)
	req, err := http.NewRequest(http.MethodGet, server.URL+"/_/live-sync/stream?lane=live&document-url="+url.QueryEscape(tabURL), nil)
	if err != nil {
		t.Fatal(err)
	}
	req.Host = tu.Host
	req.Header.Set("Sec-Fetch-Site", "same-origin")
	res, err := (&http.Client{Timeout: 10 * time.Second}).Do(req)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { res.Body.Close() })
	if res.StatusCode != http.StatusOK {
		t.Fatalf("the tab's stream at %s answered %d", tabURL, res.StatusCode)
	}
	lines := make(chan string, 64)
	go func() {
		reader := bufio.NewReader(res.Body)
		for {
			line, err := reader.ReadString('\n')
			if err != nil {
				close(lines)
				return
			}
			lines <- line
		}
	}()

	page := doHostReq(t, a, http.MethodGet, windowURL, nil, func(r *http.Request) { r.Header.Set("Sec-Fetch-Dest", "document") })
	token := extractAttrValue(page.Body.String(), "savetoken")
	wu, _ := url.Parse(windowURL)
	saved := doHostReq(t, a, http.MethodPost, wu.Scheme+"://"+wu.Host+"/_/save/"+token, []byte("<!DOCTYPE html><html><head><title>Planner</title></head><body>saved in the window</body></html>"), func(r *http.Request) {
		r.Header.Set("Origin", wu.Scheme+"://"+wu.Host)
		r.Header.Set("Sec-Fetch-Site", "same-origin")
		r.Header.Set("Document-URL", windowURL)
		r.Header.Set("Save-ID", "window-1")
	})
	if saved.Code != http.StatusOK {
		t.Fatalf("the window's save = %d %s", saved.Code, saved.Body.String())
	}
	deadline := time.After(5 * time.Second)
	for {
		select {
		case line, ok := <-lines:
			if !ok {
				t.Fatal("the tab's stream closed before the save arrived")
			}
			if strings.Contains(line, `"saveId":"window-1"`) && strings.Contains(line, "saved in the window") {
				return
			}
		case <-deadline:
			t.Fatalf("the window's save never reached the tab at %s (window %s)", tabURL, windowURL)
		}
	}
}
