package served

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/panphora/htmlclay/internal/served/assets"
	"github.com/panphora/htmlclay/internal/specwire"
)

// observeServer builds a root server with a service attached, using
// MANAGED_TRIAL_LOCAL_SOURCE when set and falling back to embedded ProductFS so
// observe tests execute identically on macOS and Linux.
func observeServer(t *testing.T, peer servicePeer) (*httptest.Server, *rootServer, string) {
	t.Helper()
	if os.Getenv("MANAGED_TRIAL_LOCAL_SOURCE") != "" {
		return consultSaveServer(t, peer)
	}
	dir := consultTestRoot(t)
	events := newEventRing()
	link := newServiceLink(events, peer)
	handler, err := newRootHandler(rootSpec{id: "root-consult", path: dir}, config{
		assets:          assets.ProductFS(),
		compileTailwind: func(string) (string, error) { return "", nil },
		events:          events,
		service:         link,
	})
	if err != nil {
		t.Fatal(err)
	}
	server := httptest.NewServer(handler)
	t.Cleanup(server.Close)
	return server, handler, dir
}

// observeHost is one served root with a service attached, the control root its
// watcher reports to, and what that root told Hyperclay Desktop it heard.
func observeHost(t *testing.T, script *consultScript) (*controlRoot, string, *heardWrites) {
	t.Helper()
	_, handler, dir := observeServer(t, consultSavePeer(t, script))
	return handler.control, dir, hearWrites(handler.control)
}

// heardWrites records the writes a control root tells Hyperclay Desktop about: a
// page's saves and Local's outside edits.
type heardWrites struct {
	framesOnly
	saved   []string
	outside []string
}

func (h *heardWrites) NoteDocumentSaved(path string, data []byte) {
	h.saved = append(h.saved, path+"\x00"+string(data))
}

func hearWrites(root *controlRoot) *heardWrites {
	heard := &heardWrites{}
	root.wirePolicy = heard
	root.onExternalWrite = func(path string, data []byte) {
		heard.outside = append(heard.outside, path+"\x00"+string(data))
	}
	return heard
}

// observePageDocument is one page document's logical form and the file it
// splits into, from the recorded ClayJS golden: the logical carries the page
// tag and the file does not, so the two differ.
func observePageDocument(t *testing.T) (string, string) {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join("testdata", "pagesplit-golden", "golden.json"))
	if err != nil {
		t.Fatal(err)
	}
	var golden pageSplitGolden
	if err := json.Unmarshal(raw, &golden); err != nil {
		t.Fatal(err)
	}
	if len(golden.Cases) == 0 {
		t.Fatal("golden.json holds no cases")
	}
	return pageGoldenInput(t, golden.Cases[0].Input), pageGoldenText(t, golden.Cases[0].Split.File)
}

// TestObserveOutsideNone is an outside edit where the service answers `none`:
// Hyperclay Desktop hears the unheard outside edit once, a second observe of the same
// bytes is not heard again, and a write Hyperclay Desktop made itself is never heard as
// outside.
func TestObserveOutsideNone(t *testing.T) {
	consultShortAborts(t)
	ownSave := consultSavePage[:len(consultSavePage)-len("</html>\n")] + "  <p>own</p>\n</html>\n"
	script := newConsultScript(func(path string, body map[string]any, call int) any {
		switch path {
		case "/v1/observe":
			return map[string]any{"action": "none"}
		case "/v1/admit":
			return map[string]any{
				"decision": "proceed",
				"logical":  map[string]any{"encoding": "utf8", "data": ownSave},
				"file":     map[string]any{"encoding": "utf8", "data": ownSave},
			}
		case "/v1/settle":
			return map[string]any{"ok": true}
		}
		return nil
	})
	srv, handler, dir := observeServer(t, consultSavePeer(t, script))
	host := handler.control
	heard := hearWrites(host)
	handler.wirePolicy = heard
	handler.onExternalWrite = host.onExternalWrite

	consultWriteFile(t, dir, "page.html", []byte(consultSavePage))
	outside := consultSavePage[:len(consultSavePage)-len("</html>\n")] + "  <p>outside</p>\n</html>\n"
	consultWriteFile(t, dir, "page.html", []byte(outside))

	host.observeOutside("change", "page.html")
	wantOutside := []string{realOrSame(filepath.Join(dir, "page.html")) + "\x00" + outside}
	if !slices.Equal(heard.outside, wantOutside) || len(heard.saved) != 0 {
		t.Fatalf("first observeOutside heard = %+v, want one outside edit of outside bytes", heard)
	}

	observe := script.only(t, "/v1/observe").Body
	for key, want := range map[string]any{
		"event": "change", "name": "page.html", "root": "root-consult",
		"lane": "observe", "origin": "external",
		"canonicalPath": upathJoin(dir, "page.html"),
	} {
		if observe[key] != want {
			t.Fatalf("observe %s = %v, want %v", key, observe[key], want)
		}
	}
	current := consultTestObject(t, observe["current"], "current")
	if current["exists"] != true {
		t.Fatalf("current exists = %v, want true", current["exists"])
	}
	if want := specwire.Etag([]byte(outside)); current["checksum"] != want {
		t.Fatalf("current checksum = %v, want %s", current["checksum"], want)
	}
	if count := script.count("/v1/admit"); count != 0 {
		t.Fatalf("admit was called %d times, want none", count)
	}
	if disk := consultTestDisk(t, filepath.Join(dir, "page.html")); disk != outside {
		t.Fatalf("the document on disk is %q, want the outside bytes", disk)
	}

	// A second observe of the same bytes is not heard again.
	host.observeOutside("change", "page.html")
	if len(heard.outside) != 1 {
		t.Fatalf("second observeOutside of same bytes heard %d outside writes, want 1", len(heard.outside))
	}

	// A write Hyperclay Desktop made itself is never heard as an outside edit.
	status, _, respBody := consultSavePost(t, srv, "page.html", ownSave, map[string]string{
		"Origin":         srv.URL,
		"Sec-Fetch-Site": "same-origin",
	})
	if status != http.StatusOK {
		t.Fatalf("own POST /_/save = %d (%s), want 200", status, respBody)
	}
	host.observeOutside("change", "page.html")
	if len(heard.outside) != 1 {
		t.Fatalf("observeOutside after own save heard %d outside writes, want 1 (own write must never be heard as outside)", len(heard.outside))
	}
}

// TestObserveOutsideRebase is a rebase answer: the external-rebase lane runs
// against the judged checksum, writes the answered file and settles as the
// file watcher's.
func TestObserveOutsideRebase(t *testing.T) {
	consultShortAborts(t)
	logical, file := observePageDocument(t)
	script := newConsultScript(func(path string, body map[string]any, call int) any {
		switch path {
		case "/v1/observe":
			return map[string]any{
				"action":  "rebase",
				"logical": map[string]any{"encoding": "utf8", "data": logical},
			}
		case "/v1/admit":
			return map[string]any{
				"decision": "proceed",
				"logical":  map[string]any{"encoding": "utf8", "data": logical},
				"file":     map[string]any{"encoding": "utf8", "data": file},
			}
		case "/v1/settle":
			return map[string]any{"ok": true}
		}
		return nil
	})
	host, dir, heard := observeHost(t, script)
	consultWriteFile(t, dir, "page.html", []byte(consultSavePage))

	host.observeOutside("change", "page.html")
	if want := []string{realOrSame(filepath.Join(dir, "page.html")) + "\x00" + file}; !slices.Equal(heard.outside, want) || len(heard.saved) != 0 {
		t.Fatalf("a committed rebase told Hyperclay Desktop %+v, want one outside edit of the answered file", heard)
	}

	admit := script.only(t, "/v1/admit").Body
	for key, want := range map[string]any{"lane": "rebase", "origin": "external"} {
		if admit[key] != want {
			t.Fatalf("admit %s = %v, want %v", key, admit[key], want)
		}
	}
	if disk := consultTestDisk(t, filepath.Join(dir, "page.html")); disk != file {
		t.Fatalf("the document on disk is %q, want the answered file", disk)
	}
	settle := script.only(t, "/v1/settle").Body
	if settle["sender"] != "file-watcher" {
		t.Fatalf("settle sender = %v, want file-watcher", settle["sender"])
	}
	if settle["outcome"] != "committed" {
		t.Fatalf("settle outcome = %v, want committed", settle["outcome"])
	}
}

// TestObserveOutsideChangedMeanwhile is the edit that lands between the
// snapshot and the rebase: the lane refuses `changed` and nothing is admitted.
func TestObserveOutsideChangedMeanwhile(t *testing.T) {
	consultShortAborts(t)
	logical, _ := observePageDocument(t)
	other := consultSavePage[:len(consultSavePage)-len("</html>\n")] + "  <p>later</p>\n</html>\n"
	var dir string
	script := newConsultScript(func(path string, body map[string]any, call int) any {
		if path != "/v1/observe" {
			return nil
		}
		if err := os.WriteFile(filepath.Join(dir, "page.html"), []byte(other), 0o644); err != nil {
			t.Errorf("rewriting the document: %v", err)
		}
		return map[string]any{
			"action":  "rebase",
			"logical": map[string]any{"encoding": "utf8", "data": logical},
		}
	})
	host, root, _ := observeHost(t, script)
	dir = root
	consultWriteFile(t, dir, "page.html", []byte(consultSavePage))

	host.observeOutside("change", "page.html")

	if count := script.count("/v1/admit"); count != 0 {
		t.Fatalf("admit was called %d times, want none", count)
	}
	if disk := consultTestDisk(t, filepath.Join(dir, "page.html")); disk != other {
		t.Fatalf("the document on disk is %q, want the bytes that landed meanwhile", disk)
	}
}

// Catches: a version Claude Code writes right after another one that is lost, because the first was written back over it.
func TestObserveOutsideWrittenAgainWhileItIsJudged(t *testing.T) {
	consultShortAborts(t)
	logical, file := observePageDocument(t)
	newest := strings.Replace(consultSavePage, "</html>", "<p>later</p></html>", 1)
	var dir string
	script := newConsultScript(func(path string, body map[string]any, call int) any {
		switch path {
		case "/v1/observe":
			return map[string]any{"action": "rebase", "logical": map[string]any{"encoding": "utf8", "data": logical}}
		case "/v1/admit":
			if err := os.WriteFile(filepath.Join(dir, "page.html"), []byte(newest), 0o644); err != nil {
				t.Errorf("rewriting the document: %v", err)
			}
			return map[string]any{
				"decision": "proceed",
				"logical":  map[string]any{"encoding": "utf8", "data": logical},
				"file":     map[string]any{"encoding": "utf8", "data": file},
			}
		case "/v1/settle":
			return map[string]any{"ok": true}
		}
		return nil
	})
	host, root, _ := observeHost(t, script)
	dir = root
	consultWriteFile(t, dir, "page.html", []byte(consultSavePage))

	host.observeOutside("change", "page.html")

	if disk := consultTestDisk(t, filepath.Join(dir, "page.html")); disk != newest {
		t.Fatalf("the document on disk is %q, want the newest version", disk)
	}
	if outcome := script.only(t, "/v1/settle").Body["outcome"]; outcome != "failed" {
		t.Fatalf("the service heard that the write %v, want failed", outcome)
	}
}

// TestObserveOutsideUnlink is a removal: the snapshot says the document is not
// there.
func TestObserveOutsideUnlink(t *testing.T) {
	consultShortAborts(t)
	script := newConsultScript(func(path string, body map[string]any, call int) any {
		if path == "/v1/observe" {
			return map[string]any{"action": "none"}
		}
		return nil
	})
	host, dir, _ := observeHost(t, script)
	consultWriteFile(t, dir, "page.html", []byte(consultSavePage))
	if err := os.Remove(filepath.Join(dir, "page.html")); err != nil {
		t.Fatal(err)
	}

	host.observeOutside("unlink", "page.html")

	observe := script.only(t, "/v1/observe").Body
	if observe["event"] != "unlink" {
		t.Fatalf("observe event = %v, want unlink", observe["event"])
	}
	current := consultTestObject(t, observe["current"], "current")
	if current["exists"] != false {
		t.Fatalf("current exists = %v, want false", current["exists"])
	}
}

// TestObserveOutsideNotDocument is any other file: nothing is sent.
func TestObserveOutsideNotDocument(t *testing.T) {
	consultShortAborts(t)
	script := newConsultScript(func(path string, body map[string]any, call int) any {
		return map[string]any{"action": "none"}
	})
	host, dir, _ := observeHost(t, script)
	consultWriteFile(t, dir, "notes.txt", []byte("notes"))

	host.observeOutside("change", "notes.txt")

	if found := script.find("/v1/observe"); len(found) != 0 {
		t.Fatalf("observe was called with %v, want nothing", found)
	}
}

// TestObserveOutsideRecoveredCopy is the pending batch before the answer: the
// room's unsaved edits land as a recovered copy under the root's folder, and
// the receipt names what was written.
func TestObserveOutsideRecoveredCopy(t *testing.T) {
	consultShortAborts(t)
	script := newConsultScript(func(path string, body map[string]any, call int) any {
		switch path {
		case "/v1/observe":
			return map[string]any{
				"pending": true,
				"artifacts": []any{
					map[string]any{
						"artifactId": "aaaaaaaaaaaaaaaa", "type": "recovered-copy",
						"root": "root-consult", "name": "page.html",
						"logical": map[string]any{"encoding": "utf8", "data": "<p>unsaved</p>"},
					},
				},
			}
		case "/v1/artifacts-written":
			return map[string]any{"action": "none"}
		}
		return nil
	})
	host, dir, _ := observeHost(t, script)
	consultWriteFile(t, dir, "page.html", []byte(consultSavePage))

	host.observeOutside("change", "page.html")

	copies := consultTestFiles(t, filepath.Join(dir, ".hyperclay", "recovered", "page"))
	if len(copies) != 1 {
		t.Fatalf("recovered copies = %v, want one", copies)
	}
	if data := consultTestDisk(t, copies[0]); data != "<p>unsaved</p>" {
		t.Fatalf("recovered copy = %q, want the unsaved edits", data)
	}
	receipts := consultTestReceipts(t, script.only(t, "/v1/artifacts-written").Body)
	if len(receipts) != 1 {
		t.Fatalf("receipts = %v, want one", receipts)
	}
	if receipts[0]["version"] != filepath.Base(copies[0]) {
		t.Fatalf("receipt version = %v, want %s", receipts[0]["version"], filepath.Base(copies[0]))
	}
	sum := sha256.Sum256([]byte("<p>unsaved</p>"))
	if receipts[0]["sha256"] != hex.EncodeToString(sum[:]) {
		t.Fatalf("receipt sha256 = %v, want %s", receipts[0]["sha256"], hex.EncodeToString(sum[:]))
	}
}

// TestWatcherPublishesToObserve is the wiring: a reported document reaches the
// service, and anything else does not.
func TestWatcherPublishesToObserve(t *testing.T) {
	consultShortAborts(t)
	script := newConsultScript(func(path string, body map[string]any, call int) any {
		if path == "/v1/observe" {
			return map[string]any{"action": "none"}
		}
		return nil
	})
	_, handler, dir := observeServer(t, consultSavePeer(t, script))
	consultWriteFile(t, dir, "page.html", []byte(consultSavePage))
	watcher := handler.control.watcher
	watcher.learn()
	consultWriteFile(t, dir, "page.html", []byte(consultSavePage+"\n"))
	consultWriteFile(t, dir, "sub/kept.txt", []byte("kept"))
	base := time.Now()
	lookAndJudge(watcher, base)
	lookAndJudge(watcher, base.Add(watchStability))

	if count := script.count("/v1/observe"); count != 1 {
		t.Fatalf("observe was called %d times, want once", count)
	}
	observe := script.only(t, "/v1/observe").Body
	if observe["event"] != "change" || observe["name"] != "page.html" {
		t.Fatalf("observe = %v, want the page document's change", observe)
	}
}
