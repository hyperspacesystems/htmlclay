//go:build darwin || linux

package main

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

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
	ownSave := doHostReq(t, a, http.MethodPost, bu.Scheme+"://"+bu.Host+"/_/save", []byte(strings.Replace(docHTML, "board v1", "board v2", 1)), func(r *http.Request) {
		r.Header.Set("Origin", bu.Scheme+"://"+bu.Host)
		r.Header.Set("Sec-Fetch-Site", "same-origin")
		r.Header.Set("Document-URL", boardURL)
	})
	if ownSave.Code != http.StatusOK {
		t.Fatalf("POST own /_/save = %d %s, want 200", ownSave.Code, ownSave.Body.String())
	}
	sibSave := doHostReq(t, a, http.MethodPost, bu.Scheme+"://"+bu.Host+"/_/save", []byte(`<!DOCTYPE html><html><body>pwn</body></html>`), func(r *http.Request) {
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
// unserved, untrusted folder, a loose file HTML Clay made (madeHere) reaches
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

	// 3. Loose file HTML Clay made (madeHere), installed as an app, loads sibling .css 200,
	//    redirects neighbour .html 302, and gets C4 appReachPrefix; an OwnerYours loose app
	//    not made by HTML Clay gets empty appReachPrefix.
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
	if got := a.appReachPrefix(madeRec, canonicalPath(made), mURL); got != "/Downloads/" {
		t.Fatalf("appReachPrefix(made) = %q, want /Downloads/", got)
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
	_, folderSlug := hostSlug(t, preFolderURL)
	if config.IsWordSlug(folderSlug) {
		t.Fatalf("trusted folder got word slug %q, want numbered slug", folderSlug)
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
	redirFromFolder := doHostReq(t, a, http.MethodGet, preFolderURL, nil, func(r *http.Request) {
		r.Header.Set("Sec-Fetch-Dest", "document")
	})
	if redirFromFolder.Code != http.StatusFound || redirFromFolder.Header().Get("Location") != sharedAppURL {
		t.Fatalf("GET %s on folder site %s = %d Location=%q, want 302 %q", preFolderURL, folderSite.host, redirFromFolder.Code, redirFromFolder.Header().Get("Location"), sharedAppURL)
	}

	// 3. Pre-C5 records with Address=="" migrate on initHTMLFileAppAddresses.
	legacyDoc := filepath.Join(looseDir, "legacy.htmlclay")
	writeTestFile(t, legacyDoc, page)
	a.rt.cfg.RememberSiteSlug(real(t, legacyDoc), "htmlclay-meadow")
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

	getLoose := doHostReq(t, a, http.MethodGet, looseURL, nil, nil)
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

	postedServed := strings.Replace(getServed.Body.String(), "entry 1", "entry 3", 1)
	saveServed := doHostReq(t, a, http.MethodPost, su.Scheme+"://"+su.Host+"/_/save", []byte(postedServed), func(r *http.Request) {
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
