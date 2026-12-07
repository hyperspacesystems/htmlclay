package server

import (
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"testing"
	"time"

	"github.com/panphora/htmlclay/internal/session"
)

// assetWatchFixture is one opened document with an editing tab and a viewing tab on it, a watcher
// polling fast, and a script beside the document.
type assetWatchFixture struct {
	fx    *fileFixture
	live  *subscriber
	saved *subscriber
	js    string
}

func setupAssetWatch(t *testing.T) *assetWatchFixture {
	t.Helper()
	fx := setupFileTest(t, "index.htmlclay", page("app"))
	site := filepath.Join(fx.home, "site")
	if err := os.MkdirAll(site, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(site, "index.htmlclay"), []byte(page("app")), 0o644); err != nil {
		t.Fatal(err)
	}
	// The home directory itself is never a read root, so the page and its script live in a
	// subfolder, as a real folder's do.
	fx = fx.reopen(t, "site/index.htmlclay")
	fx.srv.watcher.poll = 10 * time.Millisecond
	fx.srv.watcher.quiet = 40 * time.Millisecond
	js := filepath.Join(site, "edit-kit.js")
	if err := os.WriteFile(js, []byte("console.log(1)\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	a := &assetWatchFixture{
		fx:    fx,
		live:  newSubscriber(fx.file.Path(), laneLive),
		saved: newSubscriber(fx.file.Path(), laneSaved),
		js:    js,
	}
	fx.srv.hub.add(a.live)
	fx.srv.hub.add(a.saved)
	fx.srv.watcher.watch(fx.file)
	return a
}

// nextFileChanged returns the data of the next file-changed notice sub receives, skipping any other
// frame (the document's own first poll can publish one).
func nextFileChanged(t *testing.T, sub *subscriber, within time.Duration) map[string]interface{} {
	t.Helper()
	deadline := time.After(within)
	for {
		select {
		case raw := <-sub.ch:
			_, out := splitFrame(t, raw.frame)
			data, ok := out["data"].(map[string]interface{})
			if !ok || data["kind"] != "file-changed" {
				continue
			}
			if out["type"] != "notification" || out["msgType"] != "info" || out["msg"] != fileChangedMsg {
				t.Fatalf("file-changed frame is %v", out)
			}
			return data
		case <-deadline:
			t.Fatal("no file-changed notice arrived")
			return nil
		}
	}
}

// noFileChanged fails if a file-changed notice reaches sub within d. d is many quiet intervals.
func noFileChanged(t *testing.T, sub *subscriber, d time.Duration) {
	t.Helper()
	deadline := time.After(d)
	for {
		select {
		case raw := <-sub.ch:
			_, out := splitFrame(t, raw.frame)
			if data, ok := out["data"].(map[string]interface{}); ok && data["kind"] == "file-changed" {
				t.Fatalf("unexpected file-changed notice: %v", out)
			}
		case <-deadline:
			return
		}
	}
}

// A script the page loaded changes on disk: both the editing and the viewing tab are told, with the
// URL path the page fetched it at. Fails if serveAsset stops tracking, the poll stops checking
// assets, or the hub sends on one lane only.
func TestServedScriptChangeReachesOpenTabs(t *testing.T) {
	a := setupAssetWatch(t)
	if w := serveAssetRequest(t, a.fx, "site/edit-kit.js", nil); w.Code != 200 {
		t.Fatalf("serving the script answered %d", w.Code)
	}
	if err := os.WriteFile(a.js, []byte("console.log('changed')\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	data := nextFileChanged(t, a.live, 2*time.Second)
	if data["path"] != "/site/edit-kit.js" || data["change"] != "change" {
		t.Fatalf("editing tab got %v", data)
	}
	if _, err := strconv.ParseInt(data["stamp"].(string), 10, 64); err != nil {
		t.Fatalf("stamp %v is not a number", data["stamp"])
	}
	if viewer := nextFileChanged(t, a.saved, 2*time.Second); viewer["path"] != "/site/edit-kit.js" {
		t.Fatalf("viewing tab got %v", viewer)
	}
}

// An editor that writes a file twice in a row sends one notice. Fails if a change is sent before it
// holds still for the quiet interval.
func TestScriptWrittenTwiceQuicklySendsOneNotice(t *testing.T) {
	a := setupAssetWatch(t)
	serveAssetRequest(t, a.fx, "site/edit-kit.js", nil)
	if err := os.WriteFile(a.js, []byte("console.log(2)\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	time.Sleep(15 * time.Millisecond)
	if err := os.WriteFile(a.js, []byte("console.log(333)\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	nextFileChanged(t, a.live, 2*time.Second)
	noFileChanged(t, a.live, 400*time.Millisecond)
}

// A removed script is reported as unlink, which ClayJS ignores. Fails if a vanished file is sent as
// a change or not at all.
func TestRemovedScriptSendsUnlink(t *testing.T) {
	a := setupAssetWatch(t)
	serveAssetRequest(t, a.fx, "site/edit-kit.js", nil)
	if err := os.Remove(a.js); err != nil {
		t.Fatal(err)
	}
	if data := nextFileChanged(t, a.live, 2*time.Second); data["change"] != "unlink" {
		t.Fatalf("removal sent %v", data)
	}
}

// A script no page loaded is not watched, so nothing is sent. Fails if the host starts watching
// files it never served.
func TestUnservedScriptChangeSendsNothing(t *testing.T) {
	a := setupAssetWatch(t)
	if err := os.WriteFile(a.js, []byte("console.log('changed')\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	noFileChanged(t, a.live, 400*time.Millisecond)
}

// A stranger document opened from the same folder runs its own site on the shared hub. It cannot
// read our script, so it must never hear about it. Fails if notices match by folder.
func TestStrangerSiteHearsNothingAboutNeighbourScripts(t *testing.T) {
	a := setupAssetWatch(t)
	strangerPath := filepath.Join(a.fx.home, "site", "stranger.htmlclay")
	if err := os.WriteFile(strangerPath, []byte(page("stranger")), 0o644); err != nil {
		t.Fatal(err)
	}
	strangerMgr := newTestManager(t, a.fx.home)
	strangerMgr.SetFileOnly()
	strangerFile, err := strangerMgr.Register(strangerPath, session.ViaOsOpen)
	if err != nil {
		t.Fatal(err)
	}
	stranger := newSubscriber(strangerFile.Path(), laneLive)
	a.fx.srv.hub.add(stranger)
	a.fx.srv.watcher.watch(strangerFile)

	if w := serveAssetRequest(t, a.fx, "site/edit-kit.js", nil); w.Code != 200 {
		t.Fatalf("serving the script answered %d", w.Code)
	}
	if err := os.WriteFile(a.js, []byte("console.log('changed')\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	if data := nextFileChanged(t, a.live, 2*time.Second); data["path"] != "/site/edit-kit.js" {
		t.Fatalf("our tab got %v", data)
	}
	noFileChanged(t, stranger, 400*time.Millisecond)
}

// A page may load a script from a folder it was granted, outside its own. Changing it must reach
// that page. Fails if notices match by the asset's read root instead of the site that served it.
func TestGrantedReadRootScriptReachesTheDocument(t *testing.T) {
	a := setupAssetWatch(t)
	shared := filepath.Join(a.fx.home, "shared")
	if err := os.MkdirAll(shared, 0o755); err != nil {
		t.Fatal(err)
	}
	kit := filepath.Join(shared, "kit.js")
	if err := os.WriteFile(kit, []byte("console.log(1)\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := a.fx.srv.sessions.GrantReadRoot(shared); err != nil {
		t.Fatal(err)
	}
	if w := serveAssetRequest(t, a.fx, "shared/kit.js", nil); w.Code != 200 {
		t.Fatalf("serving the granted script answered %d", w.Code)
	}
	if err := os.WriteFile(kit, []byte("console.log('shared')\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	if data := nextFileChanged(t, a.live, 2*time.Second); data["path"] != "/shared/kit.js" {
		t.Fatalf("the page that loaded the granted script got %v", data)
	}
}

// A script in a subfolder, served before and after a document in that subfolder was opened, is one
// file of one site: each open document hears the change exactly once. Fails if a file is watched
// once per read root.
func TestNestedDocumentsGetOneNotice(t *testing.T) {
	a := setupAssetWatch(t)
	subDir := filepath.Join(a.fx.home, "site", "sub")
	if err := os.MkdirAll(subDir, 0o755); err != nil {
		t.Fatal(err)
	}
	subPage := filepath.Join(subDir, "page.htmlclay")
	if err := os.WriteFile(subPage, []byte(page("sub")), 0o644); err != nil {
		t.Fatal(err)
	}
	subJS := filepath.Join(subDir, "sub-kit.js")
	if err := os.WriteFile(subJS, []byte("console.log(1)\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	if w := serveAssetRequest(t, a.fx, "site/sub/sub-kit.js", nil); w.Code != 200 {
		t.Fatalf("serving the subfolder script answered %d", w.Code)
	}
	subFile, err := a.fx.srv.sessions.Register(subPage, session.ViaOsOpen)
	if err != nil {
		t.Fatal(err)
	}
	sub := newSubscriber(subFile.Path(), laneLive)
	a.fx.srv.hub.add(sub)
	a.fx.srv.watcher.watch(subFile)
	if w := serveAssetRequest(t, a.fx, "site/sub/sub-kit.js", nil); w.Code != 200 {
		t.Fatalf("serving the subfolder script again answered %d", w.Code)
	}

	if err := os.WriteFile(subJS, []byte("console.log('changed')\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if data := nextFileChanged(t, sub, 2*time.Second); data["path"] != "/site/sub/sub-kit.js" {
		t.Fatalf("the subfolder tab got %v", data)
	}
	if data := nextFileChanged(t, a.live, 2*time.Second); data["path"] != "/site/sub/sub-kit.js" {
		t.Fatalf("the outer tab got %v", data)
	}
	noFileChanged(t, sub, 400*time.Millisecond)
	noFileChanged(t, a.live, 400*time.Millisecond)
}

// A tab that re-fetches the script right after a save must not swallow the notice the site's other
// tabs are owed. Fails if serving a file again moves its baseline.
func TestRefetchRightAfterSaveStillNotifies(t *testing.T) {
	a := setupAssetWatch(t)
	if w := serveAssetRequest(t, a.fx, "site/edit-kit.js", nil); w.Code != 200 {
		t.Fatalf("serving the script answered %d", w.Code)
	}
	if err := os.WriteFile(a.js, []byte("console.log('saved')\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	// Before any poll can have seen the change.
	if w := serveAssetRequest(t, a.fx, "site/edit-kit.js", nil); w.Code != 200 {
		t.Fatalf("re-serving the script answered %d", w.Code)
	}

	if data := nextFileChanged(t, a.live, 2*time.Second); data["change"] != "change" {
		t.Fatalf("the change was watered down to %v", data)
	}
}

// Once the unlink notice is out the file is forgotten, so a vanished script stops being polled.
// Fails if gone files stay watched.
func TestRemovedScriptIsForgotten(t *testing.T) {
	a := setupAssetWatch(t)
	if w := serveAssetRequest(t, a.fx, "site/edit-kit.js", nil); w.Code != 200 {
		t.Fatalf("serving the script answered %d", w.Code)
	}
	if err := os.Remove(a.js); err != nil {
		t.Fatal(err)
	}
	if data := nextFileChanged(t, a.live, 2*time.Second); data["change"] != "unlink" {
		t.Fatalf("removal sent %v", data)
	}

	deadline := time.Now().Add(400 * time.Millisecond)
	for {
		a.fx.srv.watcher.assetsMu.Lock()
		n := len(a.fx.srv.watcher.assets)
		a.fx.srv.watcher.assetsMu.Unlock()
		if n == 0 {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("the watcher still tracks %d site(s) after the unlink notice", n)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// A page that keeps ClayJS beside itself loads about 100 of its files in edit mode, after the page's
// own scripts. The page's script must still be watched. Fails if the cap drops it.
func TestPageScriptStaysWatchedBesideALocalClayJS(t *testing.T) {
	a := setupAssetWatch(t)
	if w := serveAssetRequest(t, a.fx, "site/edit-kit.js", nil); w.Code != 200 {
		t.Fatalf("serving the script answered %d", w.Code)
	}
	clay := filepath.Join(filepath.Dir(a.js), "clay", "m")
	if err := os.MkdirAll(clay, 0o755); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 150; i++ {
		name := fmt.Sprintf("c-%03d.js", i)
		if err := os.WriteFile(filepath.Join(clay, name), []byte("export {}\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		if w := serveAssetRequest(t, a.fx, "site/clay/m/"+name, nil); w.Code != 200 {
			t.Fatalf("serving %s answered %d", name, w.Code)
		}
	}
	if err := os.WriteFile(a.js, []byte("console.log('changed')\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if data := nextFileChanged(t, a.live, 2*time.Second); data["path"] != "/site/edit-kit.js" {
		t.Fatalf("editing tab got %v", data)
	}
}
