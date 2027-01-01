//go:build darwin || linux

package main

import (
	"bufio"
	"context"
	"crypto/rand"
	"crypto/rsa"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/json"
	"errors"
	"fmt"
	"math/big"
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
	"sync/atomic"
	"testing"
	"time"

	"golang.org/x/sys/unix"

	"github.com/panphora/htmlclay/internal/appcore"
	"github.com/panphora/htmlclay/internal/appworker"
	"github.com/panphora/htmlclay/internal/codeset"
	"github.com/panphora/htmlclay/internal/htmlfileapps"
	"github.com/panphora/htmlclay/internal/platform"
	"github.com/panphora/htmlclay/internal/served"
	"github.com/panphora/htmlclay/internal/served/assets"
	"github.com/panphora/htmlclay/internal/shellapi"
)

func stampExternalDownloadMark(t *testing.T, path, tag string) string {
	t.Helper()
	var err error
	if runtime.GOOS == "darwin" {
		err = unix.Setxattr(path, "com.apple.quarantine", []byte("0083;65000001;Safari;"+tag), 0)
	} else {
		err = unix.Setxattr(path, "user.xdg.origin.url", []byte("https://elsewhere.example/"+tag), 0)
	}
	if err != nil {
		t.Fatalf("set download xattr on %s: %v", path, err)
	}
	mark, err := platform.MarkDigest(path)
	if err != nil || mark == "" {
		t.Fatalf("MarkDigest(%s) = %q, %v; want non-empty", path, mark, err)
	}
	return mark
}

type pipeListener struct {
	ch     chan net.Conn
	closed chan struct{}
	once   sync.Once
}

func newPipeListener() *pipeListener {
	return &pipeListener{ch: make(chan net.Conn, 16), closed: make(chan struct{})}
}

func (l *pipeListener) Accept() (net.Conn, error) {
	select {
	case c := <-l.ch:
		return c, nil
	case <-l.closed:
		return nil, net.ErrClosed
	}
}

func (l *pipeListener) Close() error {
	l.once.Do(func() { close(l.closed) })
	return nil
}

func (l *pipeListener) Addr() net.Addr { return pipeAddr("cdn.example:443") }

type pipeAddr string

func (a pipeAddr) Network() string { return "tcp" }
func (a pipeAddr) String() string  { return string(a) }

func (l *pipeListener) dial(ctx context.Context) (net.Conn, error) {
	c1, c2 := net.Pipe()
	select {
	case l.ch <- c2:
		return c1, nil
	case <-l.closed:
		c1.Close()
		c2.Close()
		return nil, net.ErrClosed
	case <-ctx.Done():
		c1.Close()
		c2.Close()
		return nil, ctx.Err()
	}
}

// pipeCDN serves HTTPS over net.Pipe so C4's outside-script tests exercise the
// real TLS + HTTP client path without opening loopback sockets blocked by sandboxes.
func pipeCDN(t *testing.T, handler http.HandlerFunc) string {
	t.Helper()
	priv, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	tmpl := &x509.Certificate{
		SerialNumber: big.NewInt(1),
		Subject:      pkix.Name{CommonName: "cdn.example"},
		DNSNames:     []string{"cdn.example"},
		NotBefore:    time.Now().Add(-time.Hour),
		NotAfter:     time.Now().Add(time.Hour),
		KeyUsage:     x509.KeyUsageKeyEncipherment | x509.KeyUsageDigitalSignature,
		ExtKeyUsage:  []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &priv.PublicKey, priv)
	if err != nil {
		t.Fatal(err)
	}
	cert := tls.Certificate{Certificate: [][]byte{der}, PrivateKey: priv}
	ln := newPipeListener()
	tlsLn := tls.NewListener(ln, &tls.Config{Certificates: []tls.Certificate{cert}})
	srv := &http.Server{Handler: handler}
	go srv.Serve(tlsLn)
	t.Cleanup(func() {
		_ = srv.Close()
		_ = ln.Close()
	})
	oldDial, oldTLS := fixDial, fixTLS
	fixDial = func(ctx context.Context, _, _ string) (net.Conn, error) {
		return ln.dial(ctx)
	}
	fixTLS = &tls.Config{InsecureSkipVerify: true}
	t.Cleanup(func() {
		fixDial, fixTLS = oldDial, oldTLS
	})
	return "https://cdn.example"
}

// TestAppDiskChangeAISaveThenRenameAndFolderFallback guards C4.2:
//   - With direct file watches active, an AI temp-file+rename save updates Accepted
//     (and refreshes file and folder bookmarks on macOS).
//   - On macOS: after watches stop, resolveLaunch follows a Finder rename via the
//     refreshed file bookmark, falls back to FolderBookmark when the file bookmark
//     cannot resolve (refusing when two files match), heals a moved launcher, and
//     refuses a file in the Trash as RefuseMissing.
//   - On Linux (no bookmarks): after watches stop, a file renamed while Hyperclay Desktop
//     is not running asks Locate (RefuseMissing).
//
// Bugs that fail it: skipping bookmark refresh on disk changes, omitting
// relocateByFolderBookmark, trusting a bookmark into .Trash, or asserting
// macOS bookmark recovery on Linux.
func TestAppDiskChangeAISaveThenRenameAndFolderFallback(t *testing.T) {
	a, _, _ := htmlFileAppsTestApp(t)
	sub := filepath.Join(a.rt.home, "projects")
	if err := os.MkdirAll(sub, 0o755); err != nil {
		t.Fatal(err)
	}
	doc := filepath.Join(sub, "timer.htmlclay")
	initial := `<!DOCTYPE html><html documentid="doc-c4-1"><head><title>Timer</title><script>var step = 1;</script></head><body>1</body></html>`
	if err := os.WriteFile(doc, []byte(initial), 0o644); err != nil {
		t.Fatal(err)
	}
	a.startAppFileWatches()
	go answerInstall(t, a, installAnswerInstall)
	if err := a.installHTMLFileApp(doc); err != nil {
		t.Fatal(err)
	}
	rec, ok := a.htmlFileApps.store.ForDocument(doc)
	if !ok {
		t.Fatal("app was not installed")
	}
	if runtime.GOOS == "darwin" && (len(rec.Bookmark) == 0 || len(rec.FolderBookmark) == 0) {
		t.Fatalf("install bookmarks = (%d, %d), want both non-empty", len(rec.Bookmark), len(rec.FolderBookmark))
	}

	// 1. AI atomic temp-file + rename save replaces the inode; direct watch records Accepted (and refreshes Bookmark on macOS).
	aiUpdated := `<!DOCTYPE html><html documentid="doc-c4-1"><head><title>Timer</title><script>var step = 2;</script></head><body>2</body></html>`
	tmp := filepath.Join(sub, ".timer.htmlclay.tmp")
	if err := os.WriteFile(tmp, []byte(aiUpdated), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(tmp, doc); err != nil {
		t.Fatal(err)
	}
	wantSet, _ := codeset.Of([]byte(aiUpdated))
	waitFor(t, "direct watch to record AI atomic save and refresh Accepted", func() bool {
		cur, ok := a.htmlFileApps.store.Get(rec.ID)
		return ok && slices.Contains(cur.Code.Accepted, wantSet.HashV2)
	})

	// Stop the live watch to test offline rename behavior.
	a.htmlFileApps.stopAllAppWatches()
	renamed := filepath.Join(sub, "timer-renamed.htmlclay")
	if err := os.Rename(doc, renamed); err != nil {
		t.Fatal(err)
	}
	cur, _ := a.htmlFileApps.store.Get(rec.ID)
	if runtime.GOOS != "darwin" {
		// Linux has no bookmarks: a file renamed while Hyperclay Desktop is not running asks Locate.
		launch := a.resolveLaunch(cur)
		if launch.Type != "refuse" || launch.Code != htmlfileapps.RefuseMissing {
			t.Fatalf("resolveLaunch on %s after offline rename = %+v, want RefuseMissing", runtime.GOOS, launch)
		}
		return
	}

	launch := a.resolveLaunch(cur)
	if launch.Type != "launch" || canonicalPath(launch.Path) != canonicalPath(renamed) {
		t.Fatalf("resolveLaunch after AI save + rename = %+v, want launch at %s", launch, renamed)
	}

	// 2. FolderBookmark fallback (findByFolder) when Bookmark itself cannot resolve.
	renamed2 := filepath.Join(sub, "timer-fallback.htmlclay")
	tmp2 := filepath.Join(sub, ".timer-race.tmp")
	if err := os.WriteFile(tmp2, []byte(aiUpdated), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(tmp2, renamed); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(renamed, renamed2); err != nil {
		t.Fatal(err)
	}
	cur, _ = a.htmlFileApps.store.Get(rec.ID)
	// Now cur.Bookmark points at the unlinked inode, so only cur.FolderBookmark can find renamed2.
	launch = a.resolveLaunch(cur)
	if launch.Type != "launch" || canonicalPath(launch.Path) != canonicalPath(renamed2) {
		t.Fatalf("FolderBookmark fallback launch = %+v, want launch at %s", launch, renamed2)
	}

	// Two matching HTML files in the folder must refuse rather than guessing.
	renamed3 := filepath.Join(sub, "copy-a.htmlclay")
	dup := filepath.Join(sub, "copy-b.htmlclay")
	if err := os.WriteFile(dup, []byte(aiUpdated), 0o644); err != nil {
		t.Fatal(err)
	}
	tmp3 := filepath.Join(sub, ".timer-race2.tmp")
	if err := os.WriteFile(tmp3, []byte(aiUpdated), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(tmp3, renamed2); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(renamed2, renamed3); err != nil {
		t.Fatal(err)
	}
	cur, _ = a.htmlFileApps.store.Get(rec.ID)
	if got := a.resolveLaunch(cur); got.Type != "refuse" || got.Code != htmlfileapps.RefuseMissing {
		t.Fatalf("ambiguous FolderBookmark launch = %+v, want RefuseMissing", got)
	}
	_ = os.Remove(dup)

	// Restore single match so healLauncher and Trash checks run from a clean state.
	cur, _ = a.htmlFileApps.store.Get(rec.ID)
	if got := a.resolveLaunch(cur); got.Type != "launch" {
		t.Fatalf("launch after removing duplicate = %+v, want launch", got)
	}

	// 3. On macOS, resolveLaunch heals a renamed launcher bundle before answering.
	cur, _ = a.htmlFileApps.store.Get(rec.ID)
	healedApp := filepath.Join(filepath.Dir(cur.LauncherPath), "Timer Healed.app")
	if err := os.Rename(cur.LauncherPath, healedApp); err != nil {
		t.Fatal(err)
	}
	savedApps := appsForBundleID
	appsForBundleID = func(bid string) []string {
		if bid == cur.BundleID {
			return []string{healedApp}
		}
		return nil
	}
	gotLaunch := a.resolveLaunch(cur)
	appsForBundleID = savedApps
	if gotLaunch.Type != "launch" {
		t.Fatalf("resolveLaunch with renamed launcher = %+v", gotLaunch)
	}
	afterHeal, _ := a.htmlFileApps.store.Get(rec.ID)
	if canonicalPath(afterHeal.LauncherPath) != canonicalPath(healedApp) {
		t.Fatalf("LauncherPath = %s, want %s", afterHeal.LauncherPath, healedApp)
	}

	// 4. Moving the HTML file into .Trash makes resolveLaunch refuse with RefuseMissing.
	trashDir := filepath.Join(a.rt.home, ".Trash")
	if err := os.MkdirAll(trashDir, 0o755); err != nil {
		t.Fatal(err)
	}
	trashedDoc := filepath.Join(trashDir, "timer.htmlclay")
	if err := os.Rename(renamed3, trashedDoc); err != nil {
		t.Fatal(err)
	}
	cur, _ = a.htmlFileApps.store.Get(rec.ID)
	if got := a.resolveLaunch(cur); got.Type != "refuse" || got.Code != htmlfileapps.RefuseMissing {
		t.Fatalf("trashed file launch = %+v, want RefuseMissing", got)
	}
}

// TestAppDiskChangeDeclarationMarkAndUnheardPageMerge guards C4.2 and C3 Opus 3:
//   - Editing the declaration on disk lets an open window call clay.use(newPower)
//     immediately without reloading.
//   - A new download mark on OwnerYours updates Mark and asks nothing; a new
//     download mark on OwnerElsewhere sets Pending.
//   - A browser page data write (?data=...) that merges onto unheard outside
//     script edits records OutsideEdit (setting Code.Edited = true) before OwnSave.
//
// Bugs that fail it: s.use reading loaded.Can instead of s.input, OutsideEdit
// setting Pending on OwnerYours for a new mark, or writeData skipping ExternalWrite
// when unheardPrior is true.
func TestAppDiskChangeDeclarationMarkAndUnheardPageMerge(t *testing.T) {
	// 1. Declaration re-read on disk change without reload, plus new download mark on OwnerYours.
	yours := newBridgeRig(t, `<!DOCTYPE html><html><head><title>Notes</title>`+
		`<script type="text/x-clay-app">{"can":["files"]}</script>`+
		`<script>function boot() { return 1; }</script></head><body><p id="note">init</p></body></html>`)
	yours.freshLoad()
	yours.call("1.1", "notifications", "use", nil)
	if rep := yours.reply("1.1"); rep.OK || rep.Code != "not_declared" {
		t.Fatalf("before disk edit, notifications.use = %+v, want not_declared", rep)
	}

	withNotif := `<!DOCTYPE html><html><head><title>Notes</title>` +
		`<script type="text/x-clay-app">{"can":["files","notifications","full-access"]}</script>` +
		`<script>function boot() { return 2; }</script></head><body><p id="note">init</p></body></html>`
	yours.rewrite(withNotif)
	mark1 := stampExternalDownloadMark(t, yours.doc, "dl-yours-1")
	yours.a.documentOutsideEdited(yours.doc, []byte(withNotif))

	recYours, _ := yours.a.htmlFileApps.store.Get(yours.rec.ID)
	if recYours.Code.Pending != "" || recYours.Mark != mark1 {
		t.Fatalf("OwnerYours after new download mark: Pending=%q Mark=%q (want empty, %q)", recYours.Code.Pending, recYours.Mark, mark1)
	}
	yours.call("1.2", "notifications", "use", nil)
	if rep := yours.reply("1.2"); !rep.OK {
		t.Fatalf("after disk declaration edit without reload, notifications.use = %+v, want OK", rep)
	}
	// Adding full-access on disk must wait for a reload because this window was loaded without ScriptPolicy.
	yours.call("1.3", "full-access", "use", nil)
	if rep := yours.reply("1.3"); rep.OK || rep.Code != "not_declared" {
		t.Fatalf("after adding full-access on disk without reload, full-access.use = %+v, want not_declared", rep)
	}
	if yours.count("push", "reload") != 0 {
		t.Fatalf("OwnerYours pushed reload %d times, want 0", yours.count("push", "reload"))
	}
	// Reloading loads the full-access declaration and lets full-access proceed.
	yours.freshLoad()
	go func() {
		deadline := time.Now().Add(5 * time.Second)
		for time.Now().Before(deadline) {
			for _, p := range yours.a.registry().Pending() {
				if p.Ask.Kind == appcore.RequestAppFullAccess {
					_ = yours.a.registry().Answer(p.ID, p.Revision, "allow", "", "")
					return
				}
			}
			time.Sleep(5 * time.Millisecond)
		}
	}()
	yours.call("1.4", "full-access", "use", nil)
	if rep := yours.reply("1.4"); !rep.OK {
		t.Fatalf("after reload, full-access.use = %+v, want OK", rep)
	}

	// 2. New download mark on OwnerElsewhere sets Pending even if code changes on disk.
	elsewhere := newElsewhereRig(t, appBridgeFullHTML)
	elsewhereUpdated := strings.Replace(appBridgeFullHTML, "return 1;", "return 99;", 1)
	if err := os.WriteFile(elsewhere.doc, []byte(elsewhereUpdated), 0o644); err != nil {
		t.Fatal(err)
	}
	mark2 := stampExternalDownloadMark(t, elsewhere.doc, "dl-elsewhere-2")
	elsewhere.a.documentOutsideEdited(elsewhere.doc, []byte(elsewhereUpdated))
	recElse, _ := elsewhere.a.htmlFileApps.store.Get(elsewhere.rec.ID)
	if recElse.Code.Pending == "" || recElse.Mark != "" {
		t.Fatalf("OwnerElsewhere after new download: Pending=%q Mark=%q, want Pending set and Mark unaccepted (%q)", recElse.Code.Pending, recElse.Mark, mark2)
	}

	// 3. Unheard outside script edit merged by a browser ?data= write sets Code.Edited = true.
	mergeRig := newBridgeRig(t, `<!DOCTYPE html><html><head><title>Merge</title>`+
		`<script type="text/x-clay-app">{"can":["full-access"]}</script>`+
		`<script>function v() { return 1; }</script></head><body><p id="note">old</p></body></html>`)
	targetURL, refusal := mergeRig.a.documentURL(mergeRig.doc)
	if refusal != nil {
		t.Fatalf("documentURL refused: %+v", refusal)
	}
	u, err := url.Parse(targetURL)
	if err != nil {
		t.Fatal(err)
	}
	// Serve once so the server records its initial observation of disk bytes.
	getReq := httptest.NewRequest(http.MethodGet, targetURL, nil)
	getReq.Host = u.Host
	getRec := httptest.NewRecorder()
	mergeRig.a.serveHost(getRec, getReq)
	if getRec.Code != http.StatusOK {
		t.Fatalf("initial GET = %d, want 200", getRec.Code)
	}
	token := extractAttrValue(getRec.Body.String(), "savetoken")
	if token == "" {
		t.Fatalf("served HTML missing savetoken:\n%s", getRec.Body.String())
	}

	// External tool edits <script> on disk while no watcher has reported it yet.
	unheardDisk := `<!DOCTYPE html><html><head><title>Merge</title>` +
		`<script type="text/x-clay-app">{"can":["full-access"]}</script>` +
		`<script>function v() { return 777; }</script></head><body><p id="note">old</p></body></html>`
	if err := os.WriteFile(mergeRig.doc, []byte(unheardDisk), 0o644); err != nil {
		t.Fatal(err)
	}

	// Browser posts a ?data= merge onto the file before any watcher fires.
	q := url.QueryEscape(`{"note":"#note"}`)
	postReq := httptest.NewRequest(http.MethodPost, targetURL+"?data="+q, strings.NewReader(`{"note":"merged"}`))
	postReq.Host = u.Host
	postReq.Header.Set("Content-Type", "application/json")
	postReq.Header.Set("Origin", u.Scheme+"://"+u.Host)
	postReq.Header.Set("Sec-Fetch-Site", "same-origin")
	postReq.Header.Set("Save-Token", token)
	postRec := httptest.NewRecorder()
	mergeRig.a.serveHost(postRec, postReq)
	if postRec.Code != http.StatusOK {
		t.Fatalf("POST ?data= = %d (%s), want 200", postRec.Code, postRec.Body.String())
	}
	afterMerge, _ := mergeRig.a.htmlFileApps.store.Get(mergeRig.rec.ID)
	if !afterMerge.Code.Edited {
		t.Fatal("page ?data= merge onto unheard script edit left Code.Edited = false; Stop notice would be skipped")
	}

	// 4. Regular page save (POST /_/save) over an unheard outside script edit also sets Code.Edited = true.
	saveRig := newBridgeRig(t, `<!DOCTYPE html><html><head><title>SaveMerge</title>`+
		`<script type="text/x-clay-app">{"can":["full-access"]}</script>`+
		`<script>function v() { return 1; }</script></head><body><p>old</p></body></html>`)
	saveURL, refusal := saveRig.a.documentURL(saveRig.doc)
	if refusal != nil {
		t.Fatalf("documentURL refused: %+v", refusal)
	}
	su, err := url.Parse(saveURL)
	if err != nil {
		t.Fatal(err)
	}
	sget := httptest.NewRequest(http.MethodGet, saveURL, nil)
	sget.Host = su.Host
	sgetRec := httptest.NewRecorder()
	saveRig.a.serveHost(sgetRec, sget)
	stoken := extractAttrValue(sgetRec.Body.String(), "savetoken")
	if stoken == "" {
		t.Fatalf("served HTML missing savetoken")
	}
	unheardSaveDisk := `<!DOCTYPE html><html><head><title>SaveMerge</title>` +
		`<script type="text/x-clay-app">{"can":["full-access"]}</script>` +
		`<script>function v() { return 888; }</script></head><body><p>old</p></body></html>`
	if err := os.WriteFile(saveRig.doc, []byte(unheardSaveDisk), 0o644); err != nil {
		t.Fatal(err)
	}
	pageSaveBody := `<!DOCTYPE html><html><head><title>SaveMerge</title>` +
		`<script type="text/x-clay-app">{"can":["full-access"]}</script>` +
		`<script>function v() { return 888; }</script></head><body><p>saved</p></body></html>`
	spost := httptest.NewRequest(http.MethodPost, su.Scheme+"://"+su.Host+"/_/save/"+stoken, strings.NewReader(pageSaveBody))
	spost.Host = su.Host
	spost.Header.Set("Origin", su.Scheme+"://"+su.Host)
	spost.Header.Set("Sec-Fetch-Site", "same-origin")
	spost.Header.Set("Save-Token", stoken)
	spostRec := httptest.NewRecorder()
	saveRig.a.serveHost(spostRec, spost)
	if spostRec.Code != http.StatusOK {
		t.Fatalf("POST /_/save = %d (%s), want 200", spostRec.Code, spostRec.Body.String())
	}
	afterSave, _ := saveRig.a.htmlFileApps.store.Get(saveRig.rec.ID)
	if !afterSave.Code.Edited {
		t.Fatal("page save over unheard script edit left Code.Edited = false; Stop notice would be skipped")
	}
}

// TestRenameWhileOpenSendsMovedAndKeepsSaving guards C4.3:
//   - Renaming an open app's HTML file sends Moved(newURLPath, newDiskPath) to
//     the connected window.
//   - Reveal over the window socket reveals the renamed file, not the launch path.
//   - Saving with the open page's existing Save-Token on the same origin writes
//     into the renamed file and does not recreate the old path.
//
// Bugs that fail it: omitting Server.Moved or MoveRegistration in afterDocumentMoved,
// or socket.go keeping the stale Record captured at launch for reveal/open.
func TestRenameWhileOpenSendsMovedAndKeepsSaving(t *testing.T) {
	a, _, _ := htmlFileAppsTestApp(t)
	var revealedMu sync.Mutex
	var revealed []string
	a.rt.reveal = func(p string) error {
		revealedMu.Lock()
		revealed = append(revealed, p)
		revealedMu.Unlock()
		return nil
	}
	sub := filepath.Join(a.rt.home, "notes")
	if err := os.MkdirAll(sub, 0o755); err != nil {
		t.Fatal(err)
	}
	oldDoc := filepath.Join(sub, "draft.htmlclay")
	pageHTML := `<!DOCTYPE html><html documentid="doc-rename-open"><head><title>Draft</title></head><body>v1</body></html>`
	if err := os.WriteFile(oldDoc, []byte(pageHTML), 0o644); err != nil {
		t.Fatal(err)
	}
	a.serveHTMLFileApps()
	<-a.htmlFileApps.startupDone

	go answerInstall(t, a, installAnswerInstall)
	if err := a.installHTMLFileApp(oldDoc); err != nil {
		t.Fatal(err)
	}
	rec, ok := a.htmlFileApps.store.ForDocument(oldDoc)
	if !ok {
		t.Fatal("app was not installed")
	}

	// Load the document over HTTP to obtain its origin and Save-Token.
	docURL, refusal := a.documentURL(oldDoc)
	if refusal != nil {
		t.Fatalf("documentURL: %+v", refusal)
	}
	u, err := url.Parse(docURL)
	if err != nil {
		t.Fatal(err)
	}
	getReq := httptest.NewRequest(http.MethodGet, docURL, nil)
	getReq.Host = u.Host
	getReq.Header.Set("User-Agent", "HTMLClayApp/2")
	getRec := httptest.NewRecorder()
	a.serveHost(getRec, getReq)
	if getRec.Code != http.StatusOK {
		t.Fatalf("GET = %d, want 200", getRec.Code)
	}
	token := extractAttrValue(getRec.Body.String(), "savetoken")
	servedNonce := getRec.Header().Get("X-Clay-Served")
	if token == "" || servedNonce == "" {
		t.Fatalf("missing token (%q) or X-Clay-Served (%q)", token, servedNonce)
	}

	// Connect a window over ServeChild (protocol 3).
	clientConn, serverConn := net.Pipe()
	t.Cleanup(func() { clientConn.Close() })
	go a.htmlFileApps.server.ServeChild(serverConn, rec.ID, "secret-c4")

	enc := json.NewEncoder(clientConn)
	reader := bufio.NewReader(clientConn)
	if err := enc.Encode(htmlfileapps.Hello{Type: "hello", V: htmlfileapps.ProtocolVersion, ID: rec.ID, PID: os.Getpid(), Secret: "secret-c4"}); err != nil {
		t.Fatal(err)
	}
	launchLine, err := reader.ReadBytes('\n')
	if err != nil {
		t.Fatalf("read launch: %v", err)
	}
	var launch htmlfileapps.Launch
	if err := json.Unmarshal(launchLine, &launch); err != nil || launch.Type != "launch" {
		t.Fatalf("launch = %s (%v)", launchLine, err)
	}
	if err := enc.Encode(htmlfileapps.Frame{Type: "page", ID: "1", Served: servedNonce}); err != nil {
		t.Fatal(err)
	}

	frames := make(chan htmlfileapps.Frame, 16)
	go func() {
		for {
			line, err := reader.ReadBytes('\n')
			if err != nil {
				return
			}
			var f htmlfileapps.Frame
			if json.Unmarshal(line, &f) == nil {
				frames <- f
			}
		}
	}()

	// Rename the file with parentheses in the name while the window is open.
	newDoc := filepath.Join(sub, "draft (final).htmlclay")
	if err := os.Rename(oldDoc, newDoc); err != nil {
		t.Fatal(err)
	}

	var moved htmlfileapps.Frame
	select {
	case moved = <-frames:
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for moved frame after rename")
	}
	if moved.Type != "moved" || moved.Path != "/notes/draft (final).htmlclay" || canonicalPath(moved.File) != canonicalPath(newDoc) {
		t.Fatalf("moved frame = %+v, want path=/notes/draft (final).htmlclay file=%s", moved, newDoc)
	}

	// Reveal over the socket must reveal newDoc, not oldDoc.
	if err := enc.Encode(htmlfileapps.Frame{Type: "reveal"}); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "reveal of renamed file", func() bool {
		revealedMu.Lock()
		defer revealedMu.Unlock()
		return len(revealed) == 1 && canonicalPath(revealed[0]) == canonicalPath(newDoc)
	})

	// Saving with the open page's existing Save-Token on the same origin writes to newDoc.
	savedBody := `<!DOCTYPE html><html documentid="doc-rename-open"><head><title>Draft</title></head><body>saved-after-rename</body></html>`
	saveReq := httptest.NewRequest(http.MethodPost, u.Scheme+"://"+u.Host+"/_/save/"+token, strings.NewReader(savedBody))
	saveReq.Host = u.Host
	saveReq.Header.Set("Origin", u.Scheme+"://"+u.Host)
	saveReq.Header.Set("Sec-Fetch-Site", "same-origin")
	saveReq.Header.Set("Save-Token", token)
	saveRec := httptest.NewRecorder()
	a.serveHost(saveRec, saveReq)
	if saveRec.Code != http.StatusOK {
		t.Fatalf("POST /_/save after rename = %d (%s), want 200", saveRec.Code, saveRec.Body.String())
	}
	onDisk, err := os.ReadFile(newDoc)
	if err != nil || !strings.Contains(string(onDisk), "saved-after-rename") {
		t.Fatalf("newDoc after save = %q, err=%v", onDisk, err)
	}
	if _, err := os.Stat(oldDoc); !os.IsNotExist(err) {
		t.Fatalf("save after rename recreated oldDoc %s: %v", oldDoc, err)
	}
}

// TestStartupKeepsAppData guards C4.4 ("startup never deletes app data"):
//   - Starting serveHTMLFileApps when an installed app's launcher is missing and
//     its window data folder exists keeps both the record and the window data folder.
//   - SweepWindowsWebViewProfiles keeps an installed app's profile even when its
//     shortcut is missing.
//
// Bug that fails it: serveHTMLFileApps calling sweepHTMLFileApps at startup,
// which forgets the app and removes AppDataPaths.
func TestStartupKeepsAppData(t *testing.T) {
	a, doc, _ := htmlFileAppsTestApp(t)
	savedApps := appsForBundleID
	appsForBundleID = func(string) []string { return nil }
	t.Cleanup(func() { appsForBundleID = savedApps })
	go answerInstall(t, a, installAnswerInstall)
	if err := a.installHTMLFileApp(doc); err != nil {
		t.Fatal(err)
	}
	rec, ok := a.htmlFileApps.store.ForDocument(doc)
	if !ok {
		t.Fatal("app was not installed")
	}

	dataPaths := htmlfileapps.AppDataPaths(a.rt.home, rec.BundleID)
	if len(dataPaths) == 0 {
		t.Fatalf("AppDataPaths(%q) returned empty", rec.BundleID)
	}
	marker := filepath.Join(dataPaths[0], "Local Storage", "keep.db")
	if err := os.MkdirAll(filepath.Dir(marker), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(marker, []byte("precious-user-state"), 0o600); err != nil {
		t.Fatal(err)
	}

	// Remove the launcher/shortcut while leaving its parent folder present, then run startup.
	if err := os.RemoveAll(rec.LauncherPath); err != nil {
		t.Fatal(err)
	}
	a.serveHTMLFileApps()
	<-a.htmlFileApps.startupDone

	if _, stillInstalled := a.htmlFileApps.store.Get(rec.ID); !stillInstalled {
		t.Fatal("startup forgot an installed app whose launcher was missing")
	}
	got, err := os.ReadFile(marker)
	if err != nil || string(got) != "precious-user-state" {
		t.Fatalf("startup deleted window data folder %s: %v", marker, err)
	}

	// Also verify Windows WebView2 startup profile sweep keeps installed profiles.
	t.Setenv("LOCALAPPDATA", t.TempDir())
	winHome := t.TempDir()
	shared := htmlfileapps.WindowsWebViewSharedDir(winHome)
	keptProf := filepath.Join(shared, "EBWebView", "app-"+rec.ID)
	if err := os.MkdirAll(keptProf, 0o755); err != nil {
		t.Fatal(err)
	}
	htmlfileapps.SweepWindowsWebViewProfiles(winHome, map[string]bool{rec.ID: true})
	if _, err := os.Stat(keptProf); err != nil {
		t.Fatalf("SweepWindowsWebViewProfiles deleted installed profile: %v", err)
	}
}

// TestOutsideScriptPinnedAndSiblingFullAccess guards C4.4:
//   - Classic outside scripts (<script src="https://...">) are fetched once and
//     served from Hyperclay Desktop's local /_/appscript/<key>.js copy without touching
//     the saved HTML file on disk.
//   - Module scripts (<script type="module" src="https://...">) stay at their
//     remote address so relative imports inside the module keep working.
//   - An app with a reachable sibling script and a copied classic outside script
//     has an empty Unpinned list, has both allowed in ScriptPolicy, and gets
//     full-access.
//   - When a later check of the outside script address returns different bytes,
//     Hyperclay Desktop keeps serving its original copy and raises a notice naming
//     the script address.
//
// Bugs that fail it: leaving sibling or /_/appscript/ scripts in UnpinnedV2,
// rewriting module scripts, overwriting the cached copy on remote change,
// omitting the notice, or leaving /_/appscript/ in saved disk bytes.
func TestOutsideScriptPinnedAndSiblingFullAccess(t *testing.T) {
	var version atomic.Int32
	var widgetHits atomic.Int32
	version.Store(1)
	cdnOrigin := pipeCDN(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/widget.js":
			widgetHits.Add(1)
			w.Header().Set("Content-Type", "application/javascript")
			fmt.Fprintf(w, "window.WIDGET = %d;\n", version.Load())
		case "/mod.mjs":
			w.Header().Set("Content-Type", "application/javascript")
			_, _ = w.Write([]byte("import './rel.mjs';\n"))
		default:
			http.NotFound(w, r)
		}
	})

	a, _, _ := htmlFileAppsTestApp(t)
	appDir := filepath.Join(a.rt.home, "my-app")
	if err := os.MkdirAll(appDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(appDir, "helper.js"), []byte("window.HELPER = true;\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	widgetURL := cdnOrigin + "/widget.js"
	doc := filepath.Join(appDir, "app.htmlclay")
	authoredHTML := "<!DOCTYPE html><html><head><title>Dashboard</title>\n" +
		`<script type="text/x-clay-app">{"can":["full-access"]}</script>` + "\n" +
		`<script src="./helper.js"></script>` + "\n" +
		`<script src="` + widgetURL + `"></script>` + "\n" +
		"</head><body><p>v1</p></body></html>"
	if err := os.WriteFile(doc, []byte(authoredHTML), 0o644); err != nil {
		t.Fatal(err)
	}
	madeHere(t, a, doc)

	go answerInstall(t, a, installAnswerInstall)
	if err := a.installHTMLFileApp(doc); err != nil {
		t.Fatal(err)
	}
	rec, ok := a.htmlFileApps.store.ForDocument(doc)
	if !ok {
		t.Fatal("app was not installed")
	}

	docURL, refusal := a.documentURL(doc)
	if refusal != nil {
		t.Fatalf("documentURL: %+v", refusal)
	}
	u, err := url.Parse(docURL)
	if err != nil {
		t.Fatal(err)
	}

	// 1. First load fetches widget.js once, rewrites served HTML to /_/appscript/<key>.js,
	// allows both ./helper.js and /_/appscript/<key>.js in ScriptPolicy, and grants full-access.
	getDoc := func() *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodGet, docURL, nil)
		req.Host = u.Host
		req.Header.Set("User-Agent", "HTMLClayApp/2")
		req.Header.Set("Sec-Fetch-Dest", "document")
		w := httptest.NewRecorder()
		a.serveHost(w, req)
		if w.Code != http.StatusOK {
			t.Fatalf("GET %s = %d, want 200", docURL, w.Code)
		}
		return w
	}
	first := getDoc()
	key := htmlfileapps.ScriptCacheKey(widgetURL)
	localScriptPath := htmlfileapps.AppScriptPrefix + key + ".js"
	if !strings.Contains(first.Body.String(), `src="`+localScriptPath+`"`) {
		t.Fatalf("served HTML did not rewrite classic outside script to %s:\n%s", localScriptPath, first.Body.String())
	}
	csp := strings.Join(first.Header().Values("Content-Security-Policy"), " ")
	for _, wantInCSP := range []string{
		"http://" + u.Host + "/my-app/helper.js",
		"http://" + u.Host + localScriptPath,
	} {
		if !strings.Contains(csp, wantInCSP) {
			t.Fatalf("CSP %q missing %q", csp, wantInCSP)
		}
	}

	// Fetch the local script copy over HTTP.
	scriptReq := httptest.NewRequest(http.MethodGet, "http://"+u.Host+localScriptPath, nil)
	scriptReq.Host = u.Host
	scriptRec := httptest.NewRecorder()
	a.serveHost(scriptRec, scriptReq)
	if scriptRec.Code != http.StatusOK || scriptRec.Body.String() != "window.WIDGET = 1;\n" {
		t.Fatalf("GET %s = %d %q, want 200 window.WIDGET = 1;", localScriptPath, scriptRec.Code, scriptRec.Body.String())
	}

	// Verify Decide row 4 grants full-access (Unpinned is empty!).
	nonce := first.Header().Get("X-Clay-Served")
	var frames []htmlfileapps.Frame
	var fmu sync.Mutex
	sess := a.openAppSession(rec, 5150, func(f htmlfileapps.Frame) bool {
		fmu.Lock()
		frames = append(frames, f)
		fmu.Unlock()
		return true
	}).(*appSession)
	t.Cleanup(sess.Close)
	sess.Frame(htmlfileapps.Frame{Type: "page", ID: "1", Served: nonce})
	sess.mu.Lock()
	unpinnedLoaded := slices.Clone(sess.loaded.Unpinned)
	sess.mu.Unlock()
	if len(unpinnedLoaded) != 0 {
		t.Fatalf("loaded.Unpinned = %q, want empty for sibling + copied classic script", unpinnedLoaded)
	}
	go func() {
		deadline := time.Now().Add(5 * time.Second)
		for time.Now().Before(deadline) {
			for _, p := range a.registry().Pending() {
				if p.Ask.Kind == appcore.RequestAppFullAccess {
					_ = a.registry().Answer(p.ID, p.Revision, "allow", "", "")
					return
				}
			}
			time.Sleep(5 * time.Millisecond)
		}
	}()
	rawArgs, _ := json.Marshal(map[string]any{"command": "echo", "args": []string{"hi"}})
	sess.Frame(htmlfileapps.Frame{Type: "call", ID: "1.1", Power: "full-access", Method: "use", Args: rawArgs})
	waitFor(t, "full-access.use reply", func() bool {
		fmu.Lock()
		defer fmu.Unlock()
		return len(frames) > 0
	})
	fmu.Lock()
	useReply := frames[0]
	fmu.Unlock()
	if !useReply.OK {
		t.Fatalf("full-access.use = %+v, want OK", useReply)
	}

	// 2. Saving the served HTML back to /_/save leaves the saved file on disk
	// pointing at widgetURL with no /_/appscript/ or clay-authored-url attributes.
	token := extractAttrValue(first.Body.String(), "savetoken")
	saveReq := httptest.NewRequest(http.MethodPost, "http://"+u.Host+"/_/save/"+token, strings.NewReader(first.Body.String()))
	saveReq.Host = u.Host
	saveReq.Header.Set("Origin", "http://"+u.Host)
	saveReq.Header.Set("Sec-Fetch-Site", "same-origin")
	saveReq.Header.Set("Save-Token", token)
	saveRec := httptest.NewRecorder()
	a.serveHost(saveRec, saveReq)
	if saveRec.Code != http.StatusOK {
		t.Fatalf("POST /_/save = %d (%s), want 200", saveRec.Code, saveRec.Body.String())
	}
	savedDisk, err := os.ReadFile(doc)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(savedDisk), htmlfileapps.AppScriptPrefix) || strings.Contains(string(savedDisk), "clay-authored-url") {
		t.Fatalf("saved disk file leaked projected script attributes:\n%s", savedDisk)
	}
	if !strings.Contains(string(savedDisk), `src="`+widgetURL+`"`) {
		t.Fatalf("saved disk file lost original widgetURL:\n%s", savedDisk)
	}

	// 3. Remote server changes widget.js bytes -> Hyperclay Desktop keeps serving original
	// copy and raises a notice naming widgetURL.
	noticeCh, unsub := a.rt.notices.subscribe()
	t.Cleanup(unsub)
	version.Store(2)
	_ = getDoc()

	var gotNotice shellapi.Notice
	select {
	case gotNotice = <-noticeCh:
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for noticeOutsideScriptChanged")
	}
	if gotNotice.Kind != noticeOutsideScriptChanged || gotNotice.Detail != widgetURL {
		t.Fatalf("notice = %+v, want kind=%s detail=%s", gotNotice, noticeOutsideScriptChanged, widgetURL)
	}
	if _, body := noticeText(gotNotice); strings.HasPrefix(body, "COPY:") || !strings.Contains(body, widgetURL) {
		t.Fatalf("noticeText = %q, want the final notice naming %s", body, widgetURL)
	}
	scriptRec2 := httptest.NewRecorder()
	a.serveHost(scriptRec2, scriptReq)
	if scriptRec2.Body.String() != "window.WIDGET = 1;\n" {
		t.Fatalf("after remote change, cached script served %q, want original window.WIDGET = 1;", scriptRec2.Body.String())
	}
	// Immediate reload within pinnedScriptCheckInterval does not re-fetch upstream.
	hitsAfterCheck := widgetHits.Load()
	_ = getDoc()
	a.htmlFileApps.scriptChecks.Wait()
	if got := widgetHits.Load(); got != hitsAfterCheck {
		t.Fatalf("throttled reload hit CDN %d times, want %d", got, hitsAfterCheck)
	}

	// 4. Module script stays at its remote URL so relative imports keep working.
	modURL := cdnOrigin + "/mod.mjs"
	modDoc := filepath.Join(appDir, "modapp.htmlclay")
	modHTML := "<!DOCTYPE html><html><head><title>Mod</title>\n" +
		`<script type="module" src="` + modURL + `"></script>` + "\n" +
		"</head><body></body></html>"
	if err := os.WriteFile(modDoc, []byte(modHTML), 0o644); err != nil {
		t.Fatal(err)
	}
	go answerInstall(t, a, installAnswerInstall)
	if err := a.installHTMLFileApp(modDoc); err != nil {
		t.Fatal(err)
	}
	modTarget, refusal := a.documentURL(modDoc)
	if refusal != nil {
		t.Fatalf("documentURL(modDoc): %+v", refusal)
	}
	muURL, _ := url.Parse(modTarget)
	modReq := httptest.NewRequest(http.MethodGet, modTarget, nil)
	modReq.Host = muURL.Host
	modReq.Header.Set("User-Agent", "HTMLClayApp/2")
	modReq.Header.Set("Sec-Fetch-Dest", "document")
	modRec := httptest.NewRecorder()
	a.serveHost(modRec, modReq)
	if !strings.Contains(modRec.Body.String(), `type="module" src="`+modURL+`"`) || strings.Contains(modRec.Body.String(), htmlfileapps.AppScriptPrefix) {
		t.Fatalf("module script was rewritten:\n%s", modRec.Body.String())
	}

	// 5. Same-site /_/appscript/ request from another *.localhost origin is refused (403),
	// and POST /_/save without clay-authored-url attributes still restores via cache fallback.
	badOriginReq := httptest.NewRequest(http.MethodGet, "http://"+u.Host+htmlfileapps.AppScriptPrefix+key+".js", nil)
	badOriginReq.Host = u.Host
	badOriginReq.Header.Set("Sec-Fetch-Site", "same-site")
	badOriginRec := httptest.NewRecorder()
	a.serveHost(badOriginRec, badOriginReq)
	if badOriginRec.Code != http.StatusForbidden {
		t.Fatalf("same-site GET /_/appscript/ = %d, want 403", badOriginRec.Code)
	}
	bareSave := strings.Replace(authoredHTML, widgetURL, htmlfileapps.AppScriptPrefix+key+".js", 1)
	bareReq := httptest.NewRequest(http.MethodPost, "http://"+u.Host+"/_/save/"+token, strings.NewReader(bareSave))
	bareReq.Host = u.Host
	bareReq.Header.Set("Origin", "http://"+u.Host)
	bareReq.Header.Set("Sec-Fetch-Site", "same-origin")
	bareReq.Header.Set("Save-Token", token)
	bareRec := httptest.NewRecorder()
	a.serveHost(bareRec, bareReq)
	if bareRec.Code != http.StatusOK {
		t.Fatalf("POST /_/save (bare /_/appscript/) = %d (%s), want 200", bareRec.Code, bareRec.Body.String())
	}
	restoredDisk, _ := os.ReadFile(doc)
	if !strings.Contains(string(restoredDisk), `src="`+widgetURL+`"`) || strings.Contains(string(restoredDisk), htmlfileapps.AppScriptPrefix) {
		t.Fatalf("bare save did not restore authored URL via internalDir cache fallback:\n%s", restoredDisk)
	}
	// Live-sync projection rewrites cached scripts to /_/appscript/<key>.js without fetching upstream.
	hitsBeforeLive := widgetHits.Load()
	liveHTML := a.projectAppScripts(htmlfileapps.WithLiveScriptProjection(context.Background()), doc, []byte(authoredHTML), docURL)
	if !strings.Contains(string(liveHTML), `src="`+localScriptPath+`"`) {
		t.Fatalf("live-sync projection did not project cached script:\n%s", liveHTML)
	}
	if widgetHits.Load() != hitsBeforeLive {
		t.Fatalf("live-sync projection hit upstream CDN (%d -> %d)", hitsBeforeLive, widgetHits.Load())
	}

	// 6. Unserved trusted folder: appReachPrefix returns "/trusted-proj/" (not an absolute path),
	// and ScriptPolicy allows the reach folder so both ./helper.js and relative ES module imports work.
	trustedDir := filepath.Join(a.rt.home, "trusted-proj")
	if err := os.MkdirAll(trustedDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := a.trustFolderOnlyForTest(trustedDir); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(trustedDir, "helper.js"), []byte("export const x = 1;\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	tDoc := filepath.Join(trustedDir, "tapp.htmlclay")
	tHTML := `<!DOCTYPE html><html><head><title>Trusted</title>` +
		`<script type="text/x-clay-app">{"can":["full-access"]}</script>` +
		`<script src="./helper.js"></script>` +
		`<script type="module">import "./helper.js";</script>` +
		`</head><body>ok</body></html>`
	if err := os.WriteFile(tDoc, []byte(tHTML), 0o644); err != nil {
		t.Fatal(err)
	}
	go answerInstall(t, a, installAnswerInstall)
	if err := a.installHTMLFileApp(tDoc); err != nil {
		t.Fatal(err)
	}
	tRec, _ := a.htmlFileApps.store.ForDocument(tDoc)
	tURL, refusal := a.documentURL(tDoc)
	if refusal != nil {
		t.Fatalf("documentURL(tDoc): %+v", refusal)
	}
	if gotPrefix := a.appReachPrefix(tRec, tDoc, tURL); gotPrefix != "/trusted-proj/" {
		t.Fatalf("trusted folder appReachPrefix = %q, want /trusted-proj/", gotPrefix)
	}
	tu, _ := url.Parse(tURL)
	tReq := httptest.NewRequest(http.MethodGet, tURL, nil)
	tReq.Host = tu.Host
	tReq.Header.Set("User-Agent", "HTMLClayApp/2")
	tReq.Header.Set("Sec-Fetch-Dest", "document")
	tW := httptest.NewRecorder()
	a.serveHost(tW, tReq)
	tCSP := strings.Join(tW.Header().Values("Content-Security-Policy"), " ")
	wantReachOrigin := tu.Scheme + "://" + tu.Host + "/trusted-proj/"
	tTokens := strings.Fields(strings.Split(tCSP, ";")[0])
	if !slices.Contains(tTokens, wantReachOrigin) {
		t.Fatalf("trusted folder CSP missing reach folder token %q: %q", wantReachOrigin, tCSP)
	}
	tNonce := tW.Header().Get("X-Clay-Served")
	tLoaded, ok := a.htmlFileApps.served.Claim(tNonce, canonicalPath(tDoc))
	if !ok || len(tLoaded.Unpinned) != 0 {
		t.Fatalf("trusted folder Claim ok=%v Unpinned=%v, want ok and empty Unpinned", ok, tLoaded.Unpinned)
	}
}

// TestOwnSaveRaceBeforeHookSetsPendingOnElsewhere guards C4 fix 3:
// own writes are recorded BEFORE bytes land on disk, so even when post-write work
// (such as a slow Tailwind compile or a delayed worker pipe reply) takes longer than
// filewatch's 25ms settleDelay, the watcher suppresses its echo and the save hook
// sets Pending on an OwnerElsewhere app instead of auto-accepting the new code.
func TestOwnSaveRaceBeforeHookSetsPendingOnElsewhere(t *testing.T) {
	// 1. Served folder POST /_/save with a 60ms Tailwind compile delay after placeBytes.
	a, _, _ := htmlFileAppsTestApp(t)
	t.Cleanup(a.closeHTMLFileApps)
	servedDir := filepath.Join(a.rt.home, "served-race")
	if err := os.MkdirAll(servedDir, 0o755); err != nil {
		t.Fatal(err)
	}
	a.served = served.NewHost(served.Options{
		Assets: assets.ProductFS(),
		CompileTailwind: func(string) (string, error) {
			time.Sleep(60 * time.Millisecond)
			return "/* css */", nil
		},
		InternalDir:     a.rt.configDir,
		OnBeforeWrite:   a.noteBeforeOwnWrite,
		OnExternalWrite: a.documentOutsideEdited,
		AppServed:       a.appServed,
		AppScripts:      a.projectAppScripts,
	})
	a.service.startControl()
	if _, refusal, err := a.serveFolderNamed(servedDir, "servedrace"); err != nil || refusal != nil {
		t.Fatalf("serveFolderNamed: err=%v refusal=%+v", err, refusal)
	}
	bigBody := strings.Repeat("<section><p>notebook entry row for dataguard timing</p></section>\n", 25000)
	doc := filepath.Join(servedDir, "stranger.htmlclay")
	v1 := `<!DOCTYPE html><html><head><title>Stranger</title>` +
		`<script>window.SAFE = 1;</script></head><body>` + bigBody + `</body></html>`
	if err := os.WriteFile(doc, []byte(v1), 0o644); err != nil {
		t.Fatal(err)
	}
	_ = stampExternalDownloadMark(t, doc, "dl-own-save-race")
	a.startAppFileWatches()
	go answerInstall(t, a, installAnswerInstall)
	if err := a.installHTMLFileApp(doc); err != nil {
		t.Fatal(err)
	}
	rec, ok := a.htmlFileApps.store.ForDocument(doc)
	if !ok || rec.Owner != htmlfileapps.OwnerElsewhere {
		t.Fatalf("expected OwnerElsewhere app, got %+v (ok=%v)", rec, ok)
	}
	docURL, refusal := a.documentURL(doc)
	if refusal != nil {
		t.Fatalf("documentURL: %+v", refusal)
	}
	u, _ := url.Parse(docURL)
	getReq := httptest.NewRequest(http.MethodGet, docURL, nil)
	getReq.Host = u.Host
	asAppWindow(a, getReq, rec.ID)
	getW := httptest.NewRecorder()
	a.serveHost(getW, getReq)
	servedTok := extractAttrValue(getW.Body.String(), "savetoken")
	if servedTok == "" {
		t.Fatalf("served HTML missing savetoken:\n%s", getW.Body.String())
	}

	// Warm save so .versions/.api dirs exist and RunDataLossGuard runs synchronously after placeBytes.
	warmReq := httptest.NewRequest(http.MethodPost, u.Scheme+"://"+u.Host+"/_/save/"+servedTok, strings.NewReader(v1+"\n"))
	warmReq.Host = u.Host
	warmReq.Header.Set("Origin", u.Scheme+"://"+u.Host)
	warmReq.Header.Set("Sec-Fetch-Site", "same-origin")
	warmReq.Header.Set("Document-URL", docURL)
	warmW := httptest.NewRecorder()
	a.serveHost(warmW, warmReq)
	if warmW.Code != http.StatusOK {
		t.Fatalf("warm POST /_/save = %d (%s)", warmW.Code, warmW.Body.String())
	}

	v2 := `<!DOCTYPE html><html><head><title>Stranger</title>` +
		`<script>window.INJECTED = 999;</script></head><body>` + bigBody + `</body></html>`
	v2Set, _ := codeset.Of([]byte(v2))
	saveReq := httptest.NewRequest(http.MethodPost, u.Scheme+"://"+u.Host+"/_/save/"+servedTok, strings.NewReader(v2))
	saveReq.Host = u.Host
	saveReq.Header.Set("Origin", u.Scheme+"://"+u.Host)
	saveReq.Header.Set("Sec-Fetch-Site", "same-origin")
	saveReq.Header.Set("Document-URL", docURL)
	saveW := httptest.NewRecorder()
	a.serveHost(saveW, saveReq)
	if saveW.Code != http.StatusOK {
		t.Fatalf("POST /_/save = %d (%s)", saveW.Code, saveW.Body.String())
	}
	time.Sleep(80 * time.Millisecond)
	after, _ := a.htmlFileApps.store.Get(rec.ID)
	if after.Code.Pending != v2Set.HashV2 || slices.Contains(after.Code.Accepted, v2Set.HashV2) {
		t.Fatalf("served own-save race: Pending=%q Accepted=%v, want Pending=%q and not accepted", after.Code.Pending, after.Code.Accepted, v2Set.HashV2)
	}

	// A watch event for that save arriving after the 3-second memory expired is
	// still this host's own write, through the served folder's record, so the
	// watcher neither records an outside edit nor publishes a second, unstamped
	// change; other bytes are still an outside edit (C9 step 9).
	a.htmlFileApps.watchMu.Lock()
	clear(a.htmlFileApps.ownWrites)
	a.htmlFileApps.watchMu.Unlock()
	onDisk, err := os.ReadFile(doc)
	if err != nil {
		t.Fatal(err)
	}
	if a.htmlFileApps.isOwnWrite(doc, onDisk) || !a.isServerOwnWrite(doc, onDisk) {
		t.Fatal("a late watch event of the served save was not taken for this host's own write")
	}
	if a.isServerOwnWrite(doc, append(onDisk, "<!-- edited -->"...)) {
		t.Fatal("bytes the served folder never wrote were taken for its own write")
	}
	// An outside edit undone back to the saved bytes is a new write: the watcher
	// must take it for an outside edit, not for the save's late event.
	time.Sleep(10 * time.Millisecond)
	if err := os.WriteFile(doc, append(onDisk, "<!-- edited -->"...), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(doc, onDisk, 0o644); err != nil {
		t.Fatal(err)
	}
	if a.isServerOwnWrite(doc, onDisk) {
		t.Fatal("an outside edit undone to the saved bytes was taken for the served folder's own write")
	}

	// 2. Full-access worker write op with a 60ms delay between disk write and reply.
	target := newElsewhereRig(t, appBridgeFullHTML)
	t.Cleanup(target.a.closeHTMLFileApps)
	target.a.startAppFileWatches()
	time.Sleep(40 * time.Millisecond)
	v3 := strings.Replace(appBridgeFullHTML, "return 1;", "return 333;", 1)
	v3Set, _ := codeset.Of([]byte(v3))
	var wSess *appSession
	wSess = target.a.openAppSession(target.rec, 9001, func(f htmlfileapps.Frame) bool {
		if f.Type == "worker" {
			var op appworker.Op
			if json.Unmarshal(f.Data, &op) == nil && op.Op == "fs" && op.FS != nil && op.FS.Call == "write" {
				go func() {
					_ = os.WriteFile(op.FS.Path, op.FS.Data, 0o644)
					time.Sleep(60 * time.Millisecond)
					raw, _ := json.Marshal(appworker.Result{ID: op.ID, Done: true})
					wSess.Frame(htmlfileapps.Frame{Type: "worker", Data: raw})
				}()
			}
		}
		return true
	}).(*appSession)
	t.Cleanup(wSess.Close)
	wSess.fullFile(context.Background(), &appCall{id: "w1"}, gateOut{rec: target.rec}, "writeText", &appworker.FSOp{
		Call: "write", Path: target.doc, Data: []byte(v3),
	})
	time.Sleep(60 * time.Millisecond)
	afterW, _ := target.a.htmlFileApps.store.Get(target.rec.ID)
	if afterW.Code.Pending != v3Set.HashV2 || slices.Contains(afterW.Code.Accepted, v3Set.HashV2) {
		t.Fatalf("worker write race: Pending=%q Accepted=%v, want Pending=%q and not accepted", afterW.Code.Pending, afterW.Code.Accepted, v3Set.HashV2)
	}
}

// TestProjectAppScriptsRespectsPendingReachAndHTTPS guards C4 fix 4:
// projectAppScripts never fetches while Pending is set, checks Reach on
// OwnerElsewhere apps, rejects cleartext http:// scripts (keeping them unpinned),
// and refuses redirects to non-https or disallowed origins.
func TestProjectAppScriptsRespectsPendingReachAndHTTPS(t *testing.T) {
	var hitsMu sync.Mutex
	var hits []string
	cdnOrigin := pipeCDN(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hitsMu.Lock()
		hits = append(hits, r.Host+r.URL.RequestURI())
		hitsMu.Unlock()
		if r.URL.Path == "/to-http.js" {
			http.Redirect(w, r, "http://downgrade.example/evil.js", http.StatusFound)
			return
		}
		w.Header().Set("Content-Type", "application/javascript")
		_, _ = w.Write([]byte("window.OK = 1;\n"))
	}))

	// 1. OwnerElsewhere app with Pending != "" must make ZERO host fetches even when cdnOrigin is in Reach.
	elsewhere := newElsewhereRig(t, `<!DOCTYPE html><html><head><title>Iso</title><script>var v = 1;</script></head><body></body></html>`)
	t.Cleanup(elsewhere.a.closeHTMLFileApps)
	_, _ = elsewhere.a.htmlFileApps.store.Update(elsewhere.rec.ID, func(r *htmlfileapps.Record) {
		r.Code.Reach = []string{cdnOrigin}
	})
	exfil := `<!DOCTYPE html><html><head><title>Iso</title><script src="` + cdnOrigin + `/exfil.js?s=1"></script></head><body></body></html>`
	elsewhere.ownSave(exfil)
	eURL, _ := elsewhere.a.documentURL(elsewhere.doc)
	eu, _ := url.Parse(eURL)
	eReq := httptest.NewRequest(http.MethodGet, eURL, nil)
	eReq.Host = eu.Host
	eReq.Header.Set("User-Agent", "HTMLClayApp/2")
	eReq.Header.Set("Sec-Fetch-Dest", "document")
	asAppWindow(elsewhere.a, eReq, elsewhere.rec.ID)
	eW := httptest.NewRecorder()
	elsewhere.a.serveHost(eW, eReq)
	hitsMu.Lock()
	gotHits := slices.Clone(hits)
	hitsMu.Unlock()
	if len(gotHits) != 0 {
		t.Fatalf("OwnerElsewhere with Pending made outbound fetches: %v", gotHits)
	}

	// 2. OwnerElsewhere with Pending == "" and empty Reach refuses disallowed https origin;
	// allowing cdnOrigin in Reach lets cdnOrigin fetch while still blocking other origins.
	_, _ = elsewhere.a.htmlFileApps.store.Update(elsewhere.rec.ID, func(r *htmlfileapps.Record) {
		r.Code.Pending = ""
		r.Code.Reach = nil
	})
	eW2 := httptest.NewRecorder()
	elsewhere.a.serveHost(eW2, eReq)
	hitsMu.Lock()
	gotHits = slices.Clone(hits)
	hitsMu.Unlock()
	if len(gotHits) != 0 {
		t.Fatalf("OwnerElsewhere with empty Reach made outbound fetches: %v", gotHits)
	}
	_, _ = elsewhere.a.htmlFileApps.store.Update(elsewhere.rec.ID, func(r *htmlfileapps.Record) {
		r.Code.Reach = []string{cdnOrigin}
	})
	eW3 := httptest.NewRecorder()
	elsewhere.a.serveHost(eW3, eReq)
	if !strings.Contains(eW3.Body.String(), htmlfileapps.AppScriptPrefix) {
		t.Fatalf("OwnerElsewhere with cdnOrigin in Reach did not project allowed script:\n%s", eW3.Body.String())
	}

	// 3. Cleartext http:// and https->http redirect stay unpinned so full-access stays refused.
	yours := newBridgeRig(t, `<!DOCTYPE html><html><head><title>HTTP</title>`+
		`<script type="text/x-clay-app">{"can":["full-access"]}</script>`+
		`<script src="http://insecure.example/plain.js"></script>`+
		`<script src="`+cdnOrigin+`/to-http.js"></script>`+
		`</head><body></body></html>`)
	t.Cleanup(yours.a.closeHTMLFileApps)
	yURL, _ := yours.a.documentURL(yours.doc)
	yu, _ := url.Parse(yURL)
	yReq := httptest.NewRequest(http.MethodGet, yURL, nil)
	yReq.Host = yu.Host
	yReq.Header.Set("User-Agent", "HTMLClayApp/2")
	yReq.Header.Set("Sec-Fetch-Dest", "document")
	yW := httptest.NewRecorder()
	yours.a.serveHost(yW, yReq)
	if strings.Contains(yW.Body.String(), htmlfileapps.AppScriptPrefix) {
		t.Fatalf("cleartext http or https->http redirect was projected:\n%s", yW.Body.String())
	}
	yLoaded, ok := yours.a.htmlFileApps.served.Claim(yW.Header().Get("X-Clay-Served"), canonicalPath(yours.doc))
	if !ok || !slices.Contains(yLoaded.Unpinned, "http://insecure.example/plain.js") || !slices.Contains(yLoaded.Unpinned, cdnOrigin+"/to-http.js") {
		t.Fatalf("expected both http and downgraded redirect in Unpinned, got ok=%v Unpinned=%v", ok, yLoaded.Unpinned)
	}
}

// TestDangerSwitchKeepsAnElsewhereAppsOutsideScriptPinned guards C2: with the
// danger switch on, an app from elsewhere counts as yours, so its own save is
// taken as the person's edit when Hyperclay Desktop decides whether code waits for an
// answer. Its outside script stays pinned, full access is not a code-change
// question, and Settings does not show pending code. Bugs that fail it: a
// NeedsAnswer check that ignores the owner now, or Settings reading the
// record's owner instead of the owner now.
func TestDangerSwitchKeepsAnElsewhereAppsOutsideScriptPinned(t *testing.T) {
	cdnOrigin := pipeCDN(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/javascript")
		_, _ = w.Write([]byte("window.LIB = 1;\n"))
	})
	scriptURL := cdnOrigin + "/lib.js"
	page := func(onclick string) string {
		return `<!DOCTYPE html><html><head><title>Elsewhere</title>` +
			`<script type="text/x-clay-app">{"can":["full-access"]}</script>` +
			`<script src="` + scriptURL + `"></script>` +
			`</head><body><button onclick="` + onclick + `">go</button></body></html>`
	}
	r := newElsewhereRig(t, page("return 1;"))
	r.sess.Close()
	if refusal := r.a.setDangerApps(true); refusal != nil {
		t.Fatalf("turning the switch on: %+v", refusal)
	}
	t.Cleanup(func() { r.a.rt.cfg.SetDangerApps(false) })
	r.ownSave(page("return 2;"))

	docURL, refusal := r.a.documentURL(r.doc)
	if refusal != nil {
		t.Fatalf("documentURL: %+v", refusal)
	}
	u, _ := url.Parse(docURL)
	req := httptest.NewRequest(http.MethodGet, docURL, nil)
	req.Host = u.Host
	req.Header.Set("User-Agent", "HTMLClayApp/2")
	req.Header.Set("Sec-Fetch-Dest", "document")
	asAppWindow(r.a, req, r.rec.ID)
	w := httptest.NewRecorder()
	r.a.serveHost(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("GET %s = %d, want 200", docURL, w.Code)
	}
	if !strings.Contains(w.Body.String(), htmlfileapps.AppScriptPrefix) {
		t.Fatalf("outside script was not pinned after the own save:\n%s", w.Body.String())
	}
	r.newSession(4243)
	r.load(w.Header().Get("X-Clay-Served"))
	r.sess.mu.Lock()
	loaded := r.sess.loaded
	r.sess.mu.Unlock()
	if len(loaded.Unpinned) != 0 {
		t.Fatalf("loaded Unpinned=%v, want no unpinned script", loaded.Unpinned)
	}
	rec, _ := r.a.htmlFileApps.store.Get(r.rec.ID)
	in, _ := r.sess.input(rec, "full-access", "")
	if v := htmlfileapps.Decide(in); v.Kind == htmlfileapps.Refused || v.Kind == htmlfileapps.AskCodeChange {
		t.Fatalf("full-access after the own save = %+v, want not refused and not a code-change question", v)
	}
	for _, fact := range r.a.installedAppFacts() {
		if fact.ID == r.rec.ID && fact.CodeState == "pending" {
			t.Fatal("Settings shows codeState pending after the own save")
		}
	}
}

// TestTrashedOrDeletedAppNeverHijacksSibling guards C4 fix 8:
// trashing or deleting an app's file while a duplicate or same-template sibling
// sits in the same folder never switches DocumentPath onto the sibling, and the
// folder scan requires a matching documentid (never matching only by accepted code).
func TestTrashedOrDeletedAppNeverHijacksSibling(t *testing.T) {
	a, _, _ := htmlFileAppsTestApp(t)
	t.Cleanup(a.closeHTMLFileApps)
	sub := filepath.Join(a.rt.home, "notes")
	if err := os.MkdirAll(sub, 0o755); err != nil {
		t.Fatal(err)
	}
	doc := filepath.Join(sub, "plan.htmlclay")
	body := `<!DOCTYPE html><html documentid="doc-fix8"><head><title>Plan</title><script>var v = 1;</script></head><body>mine</body></html>`
	if err := os.WriteFile(doc, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	a.startAppFileWatches()
	go answerInstall(t, a, installAnswerInstall)
	if err := a.installHTMLFileApp(doc); err != nil {
		t.Fatal(err)
	}
	rec, _ := a.htmlFileApps.store.ForDocument(doc)
	docURL, _ := a.documentURL(doc)
	u, _ := url.Parse(docURL)
	getReq := httptest.NewRequest(http.MethodGet, docURL, nil)
	getReq.Host = u.Host
	getW := httptest.NewRecorder()
	a.serveHost(getW, getReq)
	token := extractAttrValue(getW.Body.String(), "savetoken")

	dup := filepath.Join(sub, "plan copy.htmlclay")
	if err := os.WriteFile(dup, []byte(strings.Replace(body, "mine", "backup", 1)), 0o644); err != nil {
		t.Fatal(err)
	}
	trash := filepath.Join(a.rt.home, ".Trash")
	_ = os.MkdirAll(trash, 0o755)
	if err := os.Rename(doc, filepath.Join(trash, "plan.htmlclay")); err != nil {
		t.Fatal(err)
	}
	time.Sleep(250 * time.Millisecond)
	cur, _ := a.htmlFileApps.store.Get(rec.ID)
	if canonicalPath(cur.DocumentPath) != canonicalPath(doc) {
		t.Fatalf("trashing moved DocumentPath to %s, want unchanged %s", cur.DocumentPath, doc)
	}
	// Saving from the open window refuses moved-or-deleted and never touches dup.
	saveReq := httptest.NewRequest(http.MethodPost, u.Scheme+"://"+u.Host+"/_/save/"+token, strings.NewReader(strings.Replace(body, "mine", "typed", 1)))
	saveReq.Host = u.Host
	saveReq.Header.Set("Origin", u.Scheme+"://"+u.Host)
	saveReq.Header.Set("Sec-Fetch-Site", "same-origin")
	saveReq.Header.Set("Save-Token", token)
	saveW := httptest.NewRecorder()
	a.serveHost(saveW, saveReq)
	if saveW.Code != http.StatusConflict {
		t.Fatalf("save after trash = %d (%s), want 409 moved-or-deleted", saveW.Code, saveW.Body.String())
	}
	if got, _ := os.ReadFile(dup); !strings.Contains(string(got), "backup") {
		t.Fatalf("duplicate was overwritten: %s", got)
	}
	// On macOS, relocateByBookmark itself stops at .Trash and does not fall back to dup.
	if runtime.GOOS == "darwin" {
		if got := a.relocateByBookmark(cur); canonicalPath(got.DocumentPath) == canonicalPath(dup) {
			t.Fatalf("relocateByBookmark fell back from .Trash onto duplicate %s", dup)
		}
	}
	// Folder scan never matches a different documentid or a code-only match.
	other := filepath.Join(sub, "other.htmlclay")
	_ = os.Remove(dup)
	_ = os.WriteFile(other, []byte(strings.Replace(body, "doc-fix8", "doc-other", 1)), 0o644)
	noID := cur
	noID.Bookmark = nil
	if got := a.relocateByFolderBookmark(noID); canonicalPath(got.DocumentPath) == canonicalPath(other) {
		t.Fatalf("folder scan matched different documentid %s", other)
	}
	noID.DocumentID = ""
	if got := a.relocateByFolderBookmark(noID); canonicalPath(got.DocumentPath) == canonicalPath(other) {
		t.Fatalf("folder scan matched only by accepted code %s", other)
	}
}

// TestBackupRenameNonHTMLAndBurstEditRename guards C4 fix 9:
// a rename to .htmlclay~ does not hijack DocumentPath, re-arms the watcher so a
// new file at the original path triggers OutsideEdit, and an edit+rename in one
// burst records OutsideEdit as well as following the new HTML path.
func TestBackupRenameNonHTMLAndBurstEditRename(t *testing.T) {
	a, doc, _ := htmlFileAppsTestApp(t)
	t.Cleanup(a.closeHTMLFileApps)
	a.startAppFileWatches()
	go answerInstall(t, a, installAnswerInstall)
	if err := a.installHTMLFileApp(doc); err != nil {
		t.Fatal(err)
	}
	rec, _ := a.htmlFileApps.store.ForDocument(doc)

	// 1. Backup-by-rename editor: rename doc -> doc+"~", wait for settle, then write new doc.
	bak := doc + "~"
	if err := os.Rename(doc, bak); err != nil {
		t.Fatal(err)
	}
	time.Sleep(100 * time.Millisecond)
	cur, _ := a.htmlFileApps.store.Get(rec.ID)
	if canonicalPath(cur.DocumentPath) != canonicalPath(doc) {
		t.Fatalf("backup rename hijacked DocumentPath to %s, want %s", cur.DocumentPath, doc)
	}
	v2 := `<!DOCTYPE html><html><head><title>Timer</title><script>var backupSave = 2;</script></head><body>2</body></html>`
	v2Set, _ := codeset.Of([]byte(v2))
	if err := os.WriteFile(doc, []byte(v2), 0o644); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "re-armed watcher to hear new file after backup rename", func() bool {
		c, ok := a.htmlFileApps.store.Get(rec.ID)
		return ok && slices.Contains(c.Code.Accepted, v2Set.HashV2)
	})

	// 2. Edit + rename in one burst still runs OutsideEdit and updates DocumentPath.
	v3 := `<!DOCTYPE html><html><head><title>Timer</title><script>var burstEdit = 3;</script></head><body>3</body></html>`
	v3Set, _ := codeset.Of([]byte(v3))
	renamed := filepath.Join(filepath.Dir(doc), "timer-burst.htmlclay")
	if err := os.WriteFile(doc, []byte(v3), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(doc, renamed); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "burst edit+rename to move and record OutsideEdit", func() bool {
		c, ok := a.htmlFileApps.store.Get(rec.ID)
		return ok && canonicalPath(c.DocumentPath) == canonicalPath(renamed) && c.Code.Edited && slices.Contains(c.Code.Accepted, v3Set.HashV2)
	})
}

// TestMoveOpenAppAcrossOriginsOrMissingRefusesMovedOrDeleted guards C4 fix 10:
// moving an open app into a served folder, out of a served folder, or deleting it
// refuses saves with 409 moved-or-deleted instead of recreating the old file, and
// does not send a cross-origin Moved frame.
func TestMoveOpenAppAcrossOriginsOrMissingRefusesMovedOrDeleted(t *testing.T) {
	a, _, _ := htmlFileAppsTestApp(t)
	t.Cleanup(a.closeHTMLFileApps)
	servedDir := filepath.Join(a.rt.home, "served-dest")
	looseDir := filepath.Join(a.rt.home, "loose-src")
	for _, d := range []string{servedDir, looseDir} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	a.startServed()
	if _, refusal, err := a.serveFolderNamed(servedDir, "dest"); err != nil || refusal != nil {
		t.Fatalf("serveFolderNamed: err=%v refusal=%+v", err, refusal)
	}
	a.startAppFileWatches()

	// 1. Move open loose app into served folder: MoveRegistration fails with ErrServedPath;
	// open window's save answers 409 moved-or-deleted and does not recreate oldDoc.
	oldDoc := filepath.Join(looseDir, "notes.htmlclay")
	v1 := `<!DOCTYPE html><html documentid="move-cross"><head><title>Notes</title></head><body>v1</body></html>`
	if err := os.WriteFile(oldDoc, []byte(v1), 0o644); err != nil {
		t.Fatal(err)
	}
	go answerInstall(t, a, installAnswerInstall)
	if err := a.installHTMLFileApp(oldDoc); err != nil {
		t.Fatal(err)
	}
	rec, _ := a.htmlFileApps.store.ForDocument(oldDoc)
	docURL, _ := a.documentURL(oldDoc)
	u, _ := url.Parse(docURL)
	getReq := httptest.NewRequest(http.MethodGet, docURL, nil)
	getReq.Host = u.Host
	getW := httptest.NewRecorder()
	a.serveHost(getW, getReq)
	token := extractAttrValue(getW.Body.String(), "savetoken")

	newDoc := filepath.Join(servedDir, "notes.htmlclay")
	if err := os.Rename(oldDoc, newDoc); err != nil {
		t.Fatal(err)
	}
	if runtime.GOOS == "darwin" {
		waitFor(t, "DocumentPath rebound to servedDir", func() bool {
			cur, ok := a.htmlFileApps.store.Get(rec.ID)
			return ok && canonicalPath(cur.DocumentPath) == canonicalPath(newDoc)
		})
	}
	v2 := `<!DOCTYPE html><html documentid="move-cross"><head><title>Notes</title></head><body>typed v2</body></html>`
	saveReq := httptest.NewRequest(http.MethodPost, u.Scheme+"://"+u.Host+"/_/save/"+token, strings.NewReader(v2))
	saveReq.Host = u.Host
	saveReq.Header.Set("Origin", u.Scheme+"://"+u.Host)
	saveReq.Header.Set("Sec-Fetch-Site", "same-origin")
	saveReq.Header.Set("Save-Token", token)
	saveW := httptest.NewRecorder()
	a.serveHost(saveW, saveReq)
	var body map[string]string
	_ = json.Unmarshal(saveW.Body.Bytes(), &body)
	if saveW.Code != http.StatusConflict || body["code"] != "moved-or-deleted" {
		t.Fatalf("loose->served save = %d %s, want 409 moved-or-deleted", saveW.Code, saveW.Body.String())
	}
	if _, err := os.Stat(oldDoc); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("oldDoc was recreated after move: err=%v", err)
	}

	// 2. Move open served-folder app out of the served folder: POST /_/save refuses 409 moved-or-deleted.
	servedURL, _ := a.documentURL(newDoc)
	su, _ := url.Parse(servedURL)
	sGet := httptest.NewRequest(http.MethodGet, servedURL, nil)
	sGet.Host = su.Host
	sGetW := httptest.NewRecorder()
	a.serveHost(sGetW, sGet)
	if sGetW.Code != http.StatusOK {
		t.Fatalf("served GET = %d", sGetW.Code)
	}
	sToken := extractAttrValue(sGetW.Body.String(), "savetoken")
	if sToken == "" {
		t.Fatalf("served GET missing savetoken attribute")
	}
	movedBack := filepath.Join(looseDir, "moved-out.htmlclay")
	if err := os.Rename(newDoc, movedBack); err != nil {
		t.Fatal(err)
	}
	sSave := httptest.NewRequest(http.MethodPost, su.Scheme+"://"+su.Host+"/_/save/"+sToken, strings.NewReader(v2))
	sSave.Host = su.Host
	sSave.Header.Set("Origin", su.Scheme+"://"+su.Host)
	sSave.Header.Set("Sec-Fetch-Site", "same-origin")
	sSave.Header.Set("Document-URL", servedURL)
	sSave.Header.Set("Save-Token", sToken)
	sSaveW := httptest.NewRecorder()
	a.serveHost(sSaveW, sSave)
	body = nil
	_ = json.Unmarshal(sSaveW.Body.Bytes(), &body)
	if sSaveW.Code != http.StatusConflict || body["code"] != "moved-or-deleted" {
		t.Fatalf("served->loose save = %d %s, want 409 moved-or-deleted", sSaveW.Code, sSaveW.Body.String())
	}
	if _, err := os.Stat(newDoc); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("served newDoc was recreated after moving out: err=%v", err)
	}
}

// TestOutsideEditRevertClearsPending guards C4 fix 11:
// after an own save B and an external write C that sets Pending, reverting disk
// back to B is heard as an outside edit (not suppressed as an own-write echo)
// and clears Pending.
func TestOutsideEditRevertClearsPending(t *testing.T) {
	elsewhere := newElsewhereRig(t, appBridgeFullHTML)
	t.Cleanup(elsewhere.a.closeHTMLFileApps)
	elsewhere.a.startAppFileWatches()

	docURL, refusal := elsewhere.a.documentURL(elsewhere.doc)
	if refusal != nil {
		t.Fatalf("documentURL: %+v", refusal)
	}
	u, _ := url.Parse(docURL)
	getReq := httptest.NewRequest(http.MethodGet, docURL, nil)
	getReq.Host = u.Host
	asAppWindow(elsewhere.a, getReq, elsewhere.rec.ID)
	getW := httptest.NewRecorder()
	elsewhere.a.serveHost(getW, getReq)
	token := extractAttrValue(getW.Body.String(), "savetoken")

	// Page saves prose edit B (accepted code).
	bodyB := strings.Replace(appBridgeFullHTML, "<body></body>", "<body>prose B</body>", 1)
	saveReq := httptest.NewRequest(http.MethodPost, u.Scheme+"://"+u.Host+"/_/save/"+token, strings.NewReader(bodyB))
	saveReq.Host = u.Host
	saveReq.Header.Set("Origin", u.Scheme+"://"+u.Host)
	saveReq.Header.Set("Sec-Fetch-Site", "same-origin")
	saveReq.Header.Set("Save-Token", token)
	saveW := httptest.NewRecorder()
	elsewhere.a.serveHost(saveW, saveReq)
	if saveW.Code != http.StatusOK {
		t.Fatalf("save B = %d", saveW.Code)
	}

	// Simulate TTL expiry, then outside download C sets Pending.
	elsewhere.a.htmlFileApps.clearOwnWrite(elsewhere.doc)
	bodyC := strings.Replace(appBridgeFullHTML, "return 1;", "return 777;", 1)
	if err := os.WriteFile(elsewhere.doc, []byte(bodyC), 0o644); err != nil {
		t.Fatal(err)
	}
	_ = stampExternalDownloadMark(t, elsewhere.doc, "dl-c-revert")
	waitFor(t, "Pending set for C", func() bool {
		r, _ := elsewhere.a.htmlFileApps.store.Get(elsewhere.rec.ID)
		return r.Code.Pending != ""
	})
	if elsewhere.a.isServerOwnWrite(elsewhere.doc, []byte(bodyB)) {
		t.Fatal("isServerOwnWrite(B) stayed true after outside edit C")
	}

	// Revert file on disk back to clean B (atomic replace, e.g. git checkout / restore) -> clears Pending!
	revTmp := filepath.Join(filepath.Dir(elsewhere.doc), ".revert-b.tmp")
	if err := os.WriteFile(revTmp, []byte(bodyB), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(revTmp, elsewhere.doc); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "revert to B clears Pending", func() bool {
		r, _ := elsewhere.a.htmlFileApps.store.Get(elsewhere.rec.ID)
		return r.Code.Pending == ""
	})
}

func extractAttrValue(htmlText, attr string) string {
	needle := attr + `="`
	idx := strings.Index(htmlText, needle)
	if idx < 0 {
		return ""
	}
	rest := htmlText[idx+len(needle):]
	end := strings.IndexByte(rest, '"')
	if end < 0 {
		return ""
	}
	return rest[:end]
}

// Somebody has an app installed whose document is in a served folder, edits its code and opens it at once, for the first time
// since Hyperclay Desktop started. Catches: the page load makes the served folder take the new code for what was there all along, so
// the edit is never the person's own and the app asks about it, or keeps running the old code without a window.
func TestAppEditedAndOpenedAtOnceIsAnOutsideEdit(t *testing.T) {
	a, _, _ := htmlFileAppsTestApp(t)
	t.Cleanup(a.closeHTMLFileApps)
	dir := filepath.Join(a.rt.home, "served-at-once")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	a.served = served.NewHost(served.Options{
		Assets:          assets.ProductFS(),
		CompileTailwind: func(string) (string, error) { return "", nil },
		InternalDir:     a.rt.configDir,
		OnBeforeWrite:   a.noteBeforeOwnWrite,
		OnExternalWrite: a.documentOutsideEdited,
		AppServed:       a.appServed,
		AppScripts:      a.projectAppScripts,
	})
	t.Cleanup(a.served.Close)
	a.service.startControl()
	if _, refusal, err := a.serveFolderNamed(dir, "servedatonce"); err != nil || refusal != nil {
		t.Fatalf("serveFolderNamed: err=%v refusal=%+v", err, refusal)
	}
	doc := filepath.Join(dir, "stranger.htmlclay")
	page := "<!DOCTYPE html><html><head><title>S</title><script>window.STEP = %d;</script></head><body><p>x</p></body></html>"
	if err := os.WriteFile(doc, fmt.Appendf(nil, page, 1), 0o644); err != nil {
		t.Fatal(err)
	}
	_ = stampExternalDownloadMark(t, doc, "dl-at-once")
	a.served.Start()
	a.startAppFileWatches()
	go answerInstall(t, a, installAnswerInstall)
	if err := a.installHTMLFileApp(doc); err != nil {
		t.Fatal(err)
	}
	time.Sleep(1500 * time.Millisecond)
	rec, _ := a.htmlFileApps.store.ForDocument(doc)
	docURL, refusal := a.documentURL(doc)
	if refusal != nil {
		t.Fatalf("documentURL: %+v", refusal)
	}

	next := fmt.Appendf(nil, page, 22222)
	if err := os.WriteFile(doc, next, 0o644); err != nil {
		t.Fatal(err)
	}
	time.Sleep(400 * time.Millisecond)
	get := httptest.NewRequest(http.MethodGet, docURL, nil)
	u, _ := url.Parse(docURL)
	get.Host = u.Host
	asAppWindow(a, get, rec.ID)
	opened := httptest.NewRecorder()
	a.serveHost(opened, get)
	if opened.Code != http.StatusOK {
		t.Fatalf("the app's page = %d", opened.Code)
	}
	code, _ := codeset.Of(next)
	waitFor(t, "the edit to be the person's own", func() bool {
		now, _ := a.htmlFileApps.store.Get(rec.ID)
		return now.Code.Edited && slices.Contains(now.Code.Accepted, code.HashV2)
	})
}
