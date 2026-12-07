//go:build darwin || linux

package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

// TestC6SaveRouteRulesRouter guards C6's end-to-end router integration:
//   - A served-folder installed app keeps its save token across an OS rename
//     inside one served folder and across two served folders (including an
//     in-flight save carrying the pre-Moved Document-URL), while forged and
//     sibling tokens are refused 403.
//   - Moving a loose app into a served folder returns 409 moved-or-deleted only
//     for the retired pre-move token with same-origin fetch headers, refusing
//     headerless posts and forged tokens with 403, while allowing the new served
//     save token (200).
//   - Recovery (MovedFirstSiteKey) and kept-page (/recovered/action) routes
//     refuse headerless POSTs.
//
// Bugs that fail it: omitting MovePageToken/TransferPageToken in
// afterDocumentMoved, returning 409 unconditionally in serveAppSlug before
// checking sameOriginAppPost and isMovedOutToken, or relaxing Sec-Fetch-Site /
// Origin on refuseMovedFirstSiteWrite and serveKept.
func TestC6SaveRouteRulesRouter(t *testing.T) {
	a, _, _ := htmlFileAppsTestApp(t)
	t.Cleanup(a.closeHTMLFileApps)

	dir1 := filepath.Join(a.rt.home, "served-one")
	dir2 := filepath.Join(a.rt.home, "served-two")
	looseDir := filepath.Join(a.rt.home, "loose-c6")
	for _, d := range []string{dir1, dir2, looseDir} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	a.startServed()
	if _, refusal, err := a.serveFolderNamed(dir1, "one"); err != nil || refusal != nil {
		t.Fatalf("serveFolderNamed(one): err=%v refusal=%+v", err, refusal)
	}
	if _, refusal, err := a.serveFolderNamed(dir2, "two"); err != nil || refusal != nil {
		t.Fatalf("serveFolderNamed(two): err=%v refusal=%+v", err, refusal)
	}

	makeDoc := func(id, title string) string {
		return `<!DOCTYPE html><html documentid="` + id + `"><head><title>` + title + `</title></head><body><p>` + title + `</p></body></html>`
	}

	// 1. Served-folder app rename (same folder + across served folders).
	app1 := filepath.Join(dir1, "board.htmlclay")
	sib1 := filepath.Join(dir1, "sibling.htmlclay")
	if err := os.WriteFile(app1, []byte(makeDoc("c6-board", "BoardV1")), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(sib1, []byte(makeDoc("c6-sib", "SibV1")), 0o644); err != nil {
		t.Fatal(err)
	}
	go answerInstall(t, a, installAnswerInstall)
	if err := a.installHTMLFileApp(app1); err != nil {
		t.Fatal(err)
	}
	rec, ok := a.htmlFileApps.store.ForDocument(app1)
	if !ok {
		t.Fatal("app1 record not found")
	}
	appURL, refusal := a.documentURL(app1)
	if refusal != nil || appURL == "" {
		t.Fatalf("documentURL(app1) failed: %+v", refusal)
	}
	au, _ := url.Parse(appURL)

	getApp := httptest.NewRequest(http.MethodGet, appURL, nil)
	getApp.Host = au.Host
	getAppW := httptest.NewRecorder()
	a.serveHost(getAppW, getApp)
	if getAppW.Code != http.StatusOK {
		t.Fatalf("GET app1 = %d", getAppW.Code)
	}
	appTok := extractAttrValue(getAppW.Body.String(), "savetoken")
	if appTok == "" {
		t.Fatal("served app GET missing savetoken")
	}

	folderHost1 := servedHostName("one", a.rt.port)
	sibTok := servedSaveToken(t, a, folderHost1, "sibling.htmlclay")

	postApp := func(path, body string, headers map[string]string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodPost, "http://"+au.Host+path, strings.NewReader(body))
		req.Host = au.Host
		for k, v := range headers {
			req.Header.Set(k, v)
		}
		w := httptest.NewRecorder()
		a.serveHost(w, req)
		return w
	}
	sameOrig := func(docPath string) map[string]string {
		return map[string]string{
			"Origin":         "http://" + au.Host,
			"Sec-Fetch-Site": "same-origin",
			"Document-URL":   "http://" + au.Host + docPath,
			"Content-Type":   "text/html",
		}
	}

	// Forged token and sibling token are refused 403 on the word address; valid token succeeds 200.
	if w := postApp("/_/save/forged-token", makeDoc("c6-board", "Forged"), sameOrig("/board.htmlclay")); w.Code != http.StatusForbidden {
		t.Fatalf("forged token on served app = %d (%s), want 403", w.Code, w.Body.String())
	}
	if w := postApp("/_/save/"+sibTok, makeDoc("c6-board", "SibTok"), sameOrig("/board.htmlclay")); w.Code != http.StatusForbidden {
		t.Fatalf("sibling token on served app = %d (%s), want 403", w.Code, w.Body.String())
	}
	if w := postApp("/_/save/"+appTok, makeDoc("c6-board", "BoardV2"), sameOrig("/board.htmlclay")); w.Code != http.StatusOK {
		t.Fatalf("valid token on served app = %d (%s), want 200", w.Code, w.Body.String())
	}

	// Rename inside dir1: token rebinds via followDocument -> MovePageToken, and
	// an in-flight save with stale pre-Moved Document-URL writes to renamed file.
	renamed1 := filepath.Join(dir1, "renamed.htmlclay")
	if err := os.Rename(app1, renamed1); err != nil {
		t.Fatal(err)
	}
	rec = a.followDocument(rec, renamed1)
	if w := postApp("/_/save/"+appTok, makeDoc("c6-board", "BoardV3"), sameOrig("/board.htmlclay")); w.Code != http.StatusOK {
		t.Fatalf("in-flight save after same-folder rename = %d (%s), want 200", w.Code, w.Body.String())
	}
	if got, _ := os.ReadFile(renamed1); !strings.Contains(string(got), "BoardV3") {
		t.Fatalf("renamed1 missing BoardV3: %s", got)
	}

	// Move across two served folders (dir1 -> dir2): token transfers via TransferPageToken.
	moved2 := filepath.Join(dir2, "moved-two.htmlclay")
	if err := os.Rename(renamed1, moved2); err != nil {
		t.Fatal(err)
	}
	rec = a.followDocument(rec, moved2)
	if w := postApp("/_/save/"+appTok, makeDoc("c6-board", "BoardV4"), sameOrig("/moved-two.htmlclay")); w.Code != http.StatusOK {
		t.Fatalf("save after cross-folder move = %d (%s), want 200", w.Code, w.Body.String())
	}
	if got, _ := os.ReadFile(moved2); !strings.Contains(string(got), "BoardV4") {
		t.Fatalf("moved2 missing BoardV4: %s", got)
	}

	// 2. Loose -> served move: retired loose token gets 403 without headers,
	// 409 moved-or-deleted with same-origin headers, while a freshly loaded
	// served token gets 200.
	looseDoc := filepath.Join(looseDir, "migrated.htmlclay")
	if err := os.WriteFile(looseDoc, []byte(makeDoc("c6-mig", "MigV1")), 0o644); err != nil {
		t.Fatal(err)
	}
	go answerInstall(t, a, installAnswerInstall)
	if err := a.installHTMLFileApp(looseDoc); err != nil {
		t.Fatal(err)
	}
	migRec, _ := a.htmlFileApps.store.ForDocument(looseDoc)
	migURL, _ := a.documentURL(looseDoc)
	mu, _ := url.Parse(migURL)
	getMig := httptest.NewRequest(http.MethodGet, migURL, nil)
	getMig.Host = mu.Host
	getMigW := httptest.NewRecorder()
	a.serveHost(getMigW, getMig)
	oldLooseTok := extractAttrValue(getMigW.Body.String(), "savetoken")

	migDest := filepath.Join(dir1, "migrated.htmlclay")
	if err := os.Rename(looseDoc, migDest); err != nil {
		t.Fatal(err)
	}
	a.followDocument(migRec, migDest)

	// Headerless POST with retired token must be 403, never 409.
	noHdr := httptest.NewRequest(http.MethodPost, "http://"+mu.Host+"/_/save/"+oldLooseTok, strings.NewReader(makeDoc("c6-mig", "NoHdr")))
	noHdr.Host = mu.Host
	noHdrW := httptest.NewRecorder()
	a.serveHost(noHdrW, noHdr)
	if noHdrW.Code != http.StatusForbidden {
		t.Fatalf("headerless POST with retired loose token = %d (%s), want 403", noHdrW.Code, noHdrW.Body.String())
	}

	// Same-origin POST with retired token answers 409 moved-or-deleted.
	oldSave := httptest.NewRequest(http.MethodPost, "http://"+mu.Host+"/_/save/"+oldLooseTok, strings.NewReader(makeDoc("c6-mig", "OldTok")))
	oldSave.Host = mu.Host
	oldSave.Header.Set("Origin", "http://"+mu.Host)
	oldSave.Header.Set("Sec-Fetch-Site", "same-origin")
	oldSaveW := httptest.NewRecorder()
	a.serveHost(oldSaveW, oldSave)
	var conflictBody map[string]string
	_ = json.Unmarshal(oldSaveW.Body.Bytes(), &conflictBody)
	if oldSaveW.Code != http.StatusConflict || conflictBody["code"] != "moved-or-deleted" {
		t.Fatalf("same-origin POST with retired loose token = %d (%s), want 409 moved-or-deleted", oldSaveW.Code, oldSaveW.Body.String())
	}

	// Fresh reload at served destination gets a served token that saves 200.
	newMigURL, _ := a.documentURL(migDest)
	nmu, _ := url.Parse(newMigURL)
	getNew := httptest.NewRequest(http.MethodGet, newMigURL, nil)
	getNew.Host = nmu.Host
	getNewW := httptest.NewRecorder()
	a.serveHost(getNewW, getNew)
	newServedTok := extractAttrValue(getNewW.Body.String(), "savetoken")
	newSave := httptest.NewRequest(http.MethodPost, "http://"+nmu.Host+"/_/save/"+newServedTok, strings.NewReader(makeDoc("c6-mig", "MigV2")))
	newSave.Host = nmu.Host
	newSave.Header.Set("Origin", "http://"+nmu.Host)
	newSave.Header.Set("Sec-Fetch-Site", "same-origin")
	newSave.Header.Set("Document-URL", newMigURL)
	newSave.Header.Set("Content-Type", "text/html")
	newSaveW := httptest.NewRecorder()
	a.serveHost(newSaveW, newSave)
	if newSaveW.Code != http.StatusOK {
		t.Fatalf("fresh served save after loose->served move = %d (%s), want 200", newSaveW.Code, newSaveW.Body.String())
	}

	// 3. Recovery (MovedFirstSiteKey) and kept-page (/recovered/action) refuse headerless POSTs.
	portStr := strconv.Itoa(a.rt.port)
	keptReq := httptest.NewRequest(http.MethodPost, "http://127.0.0.1:"+portStr+"/recovered/action", strings.NewReader("action=delete"))
	keptReq.Host = "127.0.0.1:" + portStr
	keptReq.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	keptW := httptest.NewRecorder()
	a.serveKept(keptW, keptReq)
	if keptW.Code != http.StatusForbidden {
		t.Fatalf("headerless POST /recovered/action = %d, want 403", keptW.Code)
	}

	f := newAddressFixture(t, "notes")
	f.seed(t, f.firstSite(f.docs))
	b := f.launch(t)
	recNoHdr := httptest.NewRequest(http.MethodPost, "http://"+dashboardAddress+"/_/save/abc", strings.NewReader("x"))
	recNoHdr.Host = dashboardAddress
	recNoHdrW := httptest.NewRecorder()
	if b.refuseMovedFirstSiteWrite(recNoHdrW, recNoHdr) {
		t.Fatalf("refuseMovedFirstSiteWrite answered headerless POST with %d", recNoHdrW.Code)
	}
	recSameOrig := httptest.NewRequest(http.MethodPost, "http://"+dashboardAddress+"/_/save/abc", strings.NewReader("x"))
	recSameOrig.Host = dashboardAddress
	recSameOrig.Header.Set("Sec-Fetch-Site", "same-origin")
	recSameOrigW := httptest.NewRecorder()
	if !b.refuseMovedFirstSiteWrite(recSameOrigW, recSameOrig) || recSameOrigW.Code != http.StatusConflict {
		t.Fatalf("refuseMovedFirstSiteWrite same-origin = %d, want 409", recSameOrigW.Code)
	}
}
