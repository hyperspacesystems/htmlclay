package server

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/panphora/htmlclay/internal/codeset"
	"github.com/panphora/htmlclay/internal/htmlfileapps"
	"github.com/panphora/htmlclay/internal/served"
	"github.com/panphora/htmlclay/internal/served/assets"
	"github.com/panphora/htmlclay/internal/specwire"
	"github.com/panphora/htmlclay/internal/wire"
)

type recordingWirePolicy struct {
	saved func(string, []byte)
}

func (recordingWirePolicy) AIEditOffered() bool                             { return false }
func (recordingWirePolicy) AIEditFor(string) (bool, bool)                   { return false, false }
func (recordingWirePolicy) AskAIEdit(string)                                {}
func (recordingWirePolicy) AIEditFiles(string) bool                         { return false }
func (recordingWirePolicy) AIEditEngines() (string, map[string][]string)    { return "", nil }
func (recordingWirePolicy) AIEditModels() map[string]string                 { return nil }
func (recordingWirePolicy) AIEditEfforts() map[string]string                { return nil }
func (recordingWirePolicy) NoteAIEditResult(string, string, string, string) {}
func (recordingWirePolicy) NoteRetiredHelper()                              {}
func (recordingWirePolicy) RelayBlockedDocument(string) bool                { return false }
func (p recordingWirePolicy) NoteDocumentSaved(doc string, data []byte) {
	if p.saved != nil {
		p.saved(doc, data)
	}
}

// TestOwnSaveAcceptedList guards the writer table against the real HTTP save,
// data API, restore and watcher lanes:
//  1. "Keep mine" after a 412 conflict with an outside edit asks nothing,
//     because the page's earlier code is still on Accepted.
//  2. An own save of new code leaves Pending set and Accepted unchanged, and
//     the watcher hears no outside edit in the server's own write.
//  3. A page's fetch on the data routes (both loose server and served folder)
//     and a restore the person starts (the page's route or the dashboard's) is
//     treated as an own save, never as a program write, while a program's
//     POST /_/api without fetch headers is an outside edit.
//  4. The ExternalWrite hook may take the file's lock, as Hyperclay Desktop's does.
//
// Bugs that make it fail: comparing OwnSave only against the newest hash on
// disk ("keep mine" asks), failing to suppress the watcher's echo of a server
// write (it is heard as an outside edit), omitting Hooks.Saved / NoteDocumentSaved on a
// page's data API or restore write (page code enters Accepted without asking),
// or calling ExternalWrite with the file still locked (the watcher deadlocks
// and every request for the file hangs).
func TestOwnSaveAcceptedList(t *testing.T) {
	hashOf := func(html string) string {
		t.Helper()
		set, err := codeset.Of([]byte(html))
		if err != nil {
			t.Fatal(err)
		}
		return set.HashV2
	}

	t.Run("keep mine after conflict asks nothing and watcher echo keeps Pending", func(t *testing.T) {
		srv, f, _ := setupHandlerTest(t)
		store, err := htmlfileapps.OpenStore(t.TempDir())
		if err != nil {
			t.Fatal(err)
		}

		docX := "<!DOCTYPE html>\n<html><head><script>window.v = 1;</script></head><body><p>mine</p></body></html>\n"
		docY := "<!DOCTYPE html>\n<html><head><script>window.v = 2;</script></head><body><p>outside</p></body></html>\n"
		docZ := "<!DOCTYPE html>\n<html><head><script>window.v = 3;</script></head><body><p>new-own</p></body></html>\n"
		writeHome(t, srv, "test.htmlclay", docX)

		appID := htmlfileapps.NewID()
		rec := htmlfileapps.Record{
			ID:           appID,
			Name:         "Elsewhere",
			DocumentPath: f.AbsPath,
			LauncherPath: filepath.Join(t.TempDir(), "Elsewhere.app"),
			InstalledAt:  time.Now().UTC(),
			Owner:        htmlfileapps.OwnerElsewhere,
			Mark:         "m1",
		}
		rec.Code.Accept(hashOf(docX))
		if err := store.Put(rec); err != nil {
			t.Fatal(err)
		}

		var echoes atomic.Int32
		srv.SetHooks(Hooks{
			Saved: func(absPath string, data []byte) {
				if absPath == f.AbsPath {
					if _, err := store.OwnSave(appID, hashOf(string(data)), false); err != nil {
						t.Errorf("OwnSave: %v", err)
					}
				}
			},
			ExternalWrite: func(absPath string, data []byte) {
				if absPath == f.AbsPath {
					echoes.Add(1)
					f.Lock()
					f.NoteExternalWrite(hashOf(string(data)))
					f.Unlock()
					if err := store.OutsideEdit(appID, hashOf(string(data)), "m1", nil, false); err != nil {
						t.Errorf("OutsideEdit: %v", err)
					}
				}
			},
		})

		origin := fmt.Sprintf("http://127.0.0.1:%d", srv.port)
		host := fmt.Sprintf("127.0.0.1:%d", srv.port)
		etagX := specwire.Etag([]byte(docX))

		// Initial read observes docX.
		getReq := httptest.NewRequest("GET", "/test.htmlclay", nil)
		getReq.Host = host
		getW := httptest.NewRecorder()
		srv.httpServer.Handler.ServeHTTP(getW, getReq)
		if getW.Code != http.StatusOK {
			t.Fatalf("GET status = %d", getW.Code)
		}

		// Outside editor writes docY; watcher publishes external change.
		if err := os.WriteFile(f.AbsPath, []byte(docY), 0o600); err != nil {
			t.Fatal(err)
		}
		wt := srv.watcher
		wt.quiet = 0
		entry := &watchEntry{file: f, refs: 1}
		checked := make(chan struct{})
		go func() {
			wt.check(entry)
			wt.check(entry)
			close(checked)
		}()
		select {
		case <-checked:
		case <-time.After(5 * time.Second):
			t.Fatal("the watcher hung publishing an outside edit to a hook that takes the file's lock")
		}

		got, _ := store.Get(appID)
		if htmlfileapps.NeedsAnswer(got) || !slices.Equal(got.Code.Accepted, []string{hashOf(docX), hashOf(docY)}) {
			t.Fatalf("after outside edit Y: %+v", got.Code)
		}

		// Page saves with stale If-Match etagX -> 412 conflict.
		postSave := func(body, ifMatch string) *httptest.ResponseRecorder {
			req := httptest.NewRequest("POST", "/_/save/"+f.Token, strings.NewReader(body))
			req.Host = host
			req.Header.Set("Origin", origin)
			req.Header.Set("Sec-Fetch-Site", "same-origin")
			req.Header.Set("Content-Type", "text/html; charset=utf-8")
			if ifMatch != "" {
				req.Header.Set("If-Match", ifMatch)
			}
			w := httptest.NewRecorder()
			srv.httpServer.Handler.ServeHTTP(w, req)
			return w
		}
		if w := postSave(docX, etagX); w.Code != http.StatusPreconditionFailed {
			t.Fatalf("stale save status = %d, want 412: %s", w.Code, w.Body.String())
		}

		// Person chooses "Keep mine": page saves docX over docY -> asks nothing.
		etagY := specwire.Etag([]byte(docY))
		if w := postSave(docX, etagY); w.Code != http.StatusOK {
			t.Fatalf("keep-mine save status = %d: %s", w.Code, w.Body.String())
		}
		got, _ = store.Get(appID)
		if htmlfileapps.NeedsAnswer(got) {
			t.Fatalf("keep-mine left Pending set: %+v", got.Code)
		}

		// Page now saves new code docZ -> Pending is set, and the watcher hears
		// no outside edit in the server's own write.
		echoes.Store(0)
		if w := postSave(docZ, ""); w.Code != http.StatusOK {
			t.Fatalf("own save Z status = %d: %s", w.Code, w.Body.String())
		}
		wt.check(entry)
		wt.check(entry)

		got, _ = store.Get(appID)
		if got.Code.Pending != hashOf(docZ) || slices.Contains(got.Code.Accepted, hashOf(docZ)) {
			t.Fatalf("after own save Z: %+v, want Pending=%s and Z not in Accepted", got.Code, hashOf(docZ))
		}
		if n := echoes.Load(); n != 0 {
			t.Fatalf("the watcher heard the server's own save as %d outside edits", n)
		}
	})

	t.Run("page fetch on data routes and restore is an own save while program POST is an outside edit", func(t *testing.T) {
		apiExecDoc := "<!DOCTYPE html>\n<html><head><script type=\"application/json\" data-rules-name=\"api\" data-rules-version=\"1\">{step:\"div@data-step\"}</script><script>window.go = (el) => el.exec['data-step']();</script></head><body><div data-step=\"init()\">Hi</div></body></html>\n"

		// 1. Loose server: page fetch vs program POST on /_/api/test.htmlclay, plus page restore.
		srv, f, _ := setupHandlerTest(t)
		store, err := htmlfileapps.OpenStore(t.TempDir())
		if err != nil {
			t.Fatal(err)
		}
		writeHome(t, srv, "test.htmlclay", apiExecDoc)

		appID := htmlfileapps.NewID()
		rec := htmlfileapps.Record{
			ID:           appID,
			Name:         "DataApp",
			DocumentPath: f.AbsPath,
			LauncherPath: filepath.Join(t.TempDir(), "DataApp.app"),
			InstalledAt:  time.Now().UTC(),
			Owner:        htmlfileapps.OwnerElsewhere,
			Mark:         "m1",
		}
		rec.Code.Accept(hashOf(apiExecDoc))
		if err := store.Put(rec); err != nil {
			t.Fatal(err)
		}
		srv.SetHooks(Hooks{
			Saved: func(absPath string, data []byte) {
				if absPath == f.AbsPath {
					_, _ = store.OwnSave(appID, hashOf(string(data)), false)
				}
			},
			ExternalWrite: func(absPath string, data []byte) {
				if absPath == f.AbsPath {
					_ = store.OutsideEdit(appID, hashOf(string(data)), "m1", nil, false)
				}
			},
		})

		origin := fmt.Sprintf("http://127.0.0.1:%d", srv.port)
		// Program POST (no Origin, no Sec-Fetch-Site): outside edit -> Edited=true, Pending="".
		if w := postDataWrite(t, srv, "/_/api/test.htmlclay", `{"step":"progOne()"}`, nil); w.Code != http.StatusOK {
			t.Fatalf("program data write status = %d: %s", w.Code, w.Body.String())
		}
		got, _ := store.Get(appID)
		if htmlfileapps.NeedsAnswer(got) || !got.Code.Edited {
			t.Fatalf("after program data write: %+v, want Pending empty and Edited=true", got.Code)
		}

		// Page fetch on /_/api/test.htmlclay (Sec-Fetch-Site + Origin + Save-Token): own save -> Pending set!
		if w := postDataWrite(t, srv, "/_/api/test.htmlclay", `{"step":"pageTwo()"}`, map[string]string{
			"Origin":         origin,
			"Sec-Fetch-Site": "same-origin",
			wire.TokenHeader: f.Token,
		}); w.Code != http.StatusOK {
			t.Fatalf("page data write status = %d: %s", w.Code, w.Body.String())
		}
		got, _ = store.Get(appID)
		if !htmlfileapps.NeedsAnswer(got) {
			t.Fatalf("page fetch on loose /_/api was treated as outside edit: %+v", got.Code)
		}

		// The dashboard's restore (the person's) of code the app never accepted is an own save: it waits.
		now := hashOf(docString(t, f.AbsPath))
		older := ""
		for _, name := range listVersionNames(t, srv, f) {
			if w := getThroughMux(t, srv, "/_/version/"+f.Token+"/"+name); w.Code == 200 && hashOf(w.Body.String()) != now {
				older = name
				break
			}
		}
		if older == "" {
			t.Fatal("no version with other code to restore; the restore lane would prove nothing")
		}
		if _, err := store.Update(appID, func(r *htmlfileapps.Record) {
			r.Code = htmlfileapps.CodeState{Accepted: []string{now}}
		}); err != nil {
			t.Fatal(err)
		}
		if err := srv.RestoreVersion(f, origin[len("http://"):], older); err != nil {
			t.Fatalf("dashboard restore: %v", err)
		}
		if got, _ = store.Get(appID); !htmlfileapps.NeedsAnswer(got) || got.Code.Pending != hashOf(docString(t, f.AbsPath)) {
			t.Fatalf("a restore the person started was treated as an outside edit: %+v", got.Code)
		}

		// 2. Served folder: page fetch vs program POST on /_/api/doc.html.
		rootDir := t.TempDir()
		realRoot, err := filepath.EvalSymlinks(rootDir)
		if err != nil {
			realRoot = rootDir
		}
		servedDoc := filepath.Join(realRoot, "doc.html")
		if err := os.WriteFile(servedDoc, []byte(apiExecDoc), 0o600); err != nil {
			t.Fatal(err)
		}
		servedAppID := htmlfileapps.NewID()
		servedRec := htmlfileapps.Record{
			ID:           servedAppID,
			Name:         "ServedApp",
			DocumentPath: servedDoc,
			LauncherPath: filepath.Join(t.TempDir(), "ServedApp.app"),
			InstalledAt:  time.Now().UTC(),
			Owner:        htmlfileapps.OwnerElsewhere,
			Mark:         "m2",
		}
		servedRec.Code.Accept(hashOf(apiExecDoc))
		if err := store.Put(servedRec); err != nil {
			t.Fatal(err)
		}

		pubHost := "proj.htmlclay.localhost:1212"
		host := served.NewHost(served.Options{
			Assets:          assets.ProductFS(),
			CompileTailwind: func(string) (string, error) { return "", nil },
			OnExternalWrite: func(absPath string, data []byte) {
				if absPath == servedDoc {
					_ = store.OutsideEdit(servedAppID, hashOf(string(data)), "m2", nil, false)
				}
			},
		})
		handler, err := host.AddRoot(served.RootSpec{
			ID:         "r1",
			Path:       realRoot,
			PublicHost: pubHost,
			WirePolicy: recordingWirePolicy{
				saved: func(absPath string, data []byte) {
					if absPath == servedDoc {
						_, _ = store.OwnSave(servedAppID, hashOf(string(data)), false)
					}
				},
			},
		})
		if err != nil {
			t.Fatal(err)
		}

		// The page loads first and sends the token its load carried, as ClayJS does.
		load := httptest.NewRequest("GET", "/doc.html", nil)
		load.Host = pubHost
		loaded := httptest.NewRecorder()
		handler.ServeHTTP(loaded, load)
		_, rest, found := strings.Cut(loaded.Body.String(), `savetoken="`)
		pageToken, _, _ := strings.Cut(rest, `"`)
		if loaded.Code != http.StatusOK || !found || pageToken == "" {
			t.Fatalf("served page load = %d, want 200 with a savetoken: %s", loaded.Code, loaded.Body.String())
		}

		doServed := func(body string, asPage bool) *httptest.ResponseRecorder {
			req := httptest.NewRequest("POST", "/_/api/doc.html", strings.NewReader(body))
			req.Host = pubHost
			req.Header.Set("Content-Type", "application/json")
			if asPage {
				req.Header.Set("Origin", "http://"+pubHost)
				req.Header.Set("Sec-Fetch-Site", "same-origin")
				req.Header.Set(wire.TokenHeader, pageToken)
			}
			w := httptest.NewRecorder()
			handler.ServeHTTP(w, req)
			return w
		}

		// Program POST on served folder (neither Origin nor Sec-Fetch-Site): outside edit.
		if w := doServed(`{"step":"servedProg()"}`, false); w.Code != http.StatusOK {
			t.Fatalf("served program POST status = %d: %s", w.Code, w.Body.String())
		}
		got, _ = store.Get(servedAppID)
		if htmlfileapps.NeedsAnswer(got) || !got.Code.Edited {
			t.Fatalf("served program POST: %+v, want Pending empty and Edited=true", got.Code)
		}

		// Page fetch on served folder (Origin + Sec-Fetch-Site): own save -> Pending set!
		if w := doServed(`{"step":"servedPage()"}`, true); w.Code != http.StatusOK {
			t.Fatalf("served page fetch status = %d: %s", w.Code, w.Body.String())
		}
		got, _ = store.Get(servedAppID)
		if !htmlfileapps.NeedsAnswer(got) {
			t.Fatalf("served page fetch on /_/api was taken for a program: %+v", got.Code)
		}
	})
}
