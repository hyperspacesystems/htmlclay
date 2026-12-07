package served

import (
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/panphora/htmlclay/internal/wire"
)

// installedPolicy is a wire policy whose one document is an installed HTML
// file app, so its snapshot relay is refused.
type installedPolicy struct {
	framesOnly
	app string
}

func (p installedPolicy) AppInstalled(document string) bool { return filepath.Base(document) == p.app }

func c9Stand(t *testing.T, service string) (*guardV2Stand, *consultScript) {
	t.Helper()
	var script *consultScript
	host := hostTestHost(t)
	if service != "none" {
		host = switchTestHost(t)
	}
	stand := guardV2ServeWith(t, host, RootSpec{WirePolicy: installedPolicy{app: guardV2Name}, WireLogger: wireTestLogger(t)})
	switch service {
	case "stopped":
		host.DetachService()
	case "attached":
		consultShortAborts(t)
		script = newConsultScript(func(path string, body map[string]any, call int) any {
			if path == "/v1/admit" {
				return map[string]any{"decision": "proceed", "logical": body["incoming"], "file": body["incoming"]}
			}
			return nil
		})
		peer := consultSavePeer(t, script)
		if err := host.SetServicePeer(peer.URL, peer.Secret, peer.Epoch); err != nil {
			t.Fatalf("SetServicePeer: %v", err)
		}
	}
	return stand, script
}

// heardOnce waits for a frame holding every part: on the tab's own stream, or
// with viaService on the event stream the attached service relays from.
func heardOnce(t *testing.T, s *guardV2Stand, sink *agentSaveSink, held int, viaService bool, parts ...string) {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for {
		if viaService && agentSaveFrame(s.root.control.events.heldFrames()[held:], parts...) || !viaService && sink.heard(parts...) {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("no frame holds %q: stream %v, events %v", parts, sink.frames, s.root.control.events.heldFrames()[held:])
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// TestInstalledSavePublishedServed guards C9.1 in a served folder: a page save
// of an installed app reaches the other editing clients as an external change
// in the keys ClayJS reads, naming the save's Save-ID, whether the live-room
// service is not configured, stopped, or attached (then through the event
// stream it relays). Bugs that fail it: the publish only in Go's native branch
// (attached fails); notices sent to a stopped service (stopped fails); the
// notice encoded with Go's field names ("Kind").
func TestInstalledSavePublishedServed(t *testing.T) {
	for _, service := range []string{"none", "stopped", "attached"} {
		t.Run(service, func(t *testing.T) {
			s, _ := c9Stand(t, service)
			s.put(t, guardV2Doc("List", "first note", "alpha"))
			editing := &agentSaveSink{}
			s.root.live.subscribe(guardV2Name, editing, "live")
			t.Cleanup(func() { s.root.live.unsubscribe(guardV2Name, editing) })
			held := len(s.root.control.events.heldFrames())

			answer := s.send(t, true, http.MethodPost, "/_/save", "text/html", guardV2Doc("Saved in the window", "first note", "alpha"), map[string]string{"Save-Trigger": "user", "Save-ID": "s1"})
			if answer.status != http.StatusOK {
				t.Fatalf("the page's save answered %s", answer)
			}
			heardOnce(t, s, editing, held, service == "attached", `"kind":"external-change"`, `"saveId":"s1"`, "Saved in the window")
		})
	}
}

// TestServedSavePublishScope: a data API write keeps its one notice (no second
// "was saved"), and a plain page's save publishes none, because its tabs relay.
// Bugs that fail it: the publish not limited to page saves; not limited to
// documents whose relay is refused.
func TestServedSavePublishScope(t *testing.T) {
	s, _ := c9Stand(t, "none")
	s.put(t, guardV2Doc("List", "first note", "alpha"))
	editing := &agentSaveSink{}
	s.root.live.subscribe(guardV2Name, editing, "live")
	t.Cleanup(func() { s.root.live.unsubscribe(guardV2Name, editing) })
	_, etag := agentSaveRead(t, s)
	if _, err := agentSaveDo(s, guardV2Doc("By a program", "first note", "alpha"), etag, ""); err != nil {
		t.Fatalf("SaveDocument: %v", err)
	}
	heardOnce(t, s, editing, 0, false, `"kind":"external-change"`, "By a program")
	time.Sleep(100 * time.Millisecond)
	if editing.heard("was saved") {
		t.Fatalf("a data API write also published a page save: %v", editing.frames)
	}

	const other = "other.html"
	if err := os.WriteFile(filepath.Join(s.dir, other), []byte(guardV2Doc("Other", "note", "a")), 0o644); err != nil {
		t.Fatal(err)
	}
	viewing := &agentSaveSink{}
	s.root.live.subscribe(other, viewing, "live")
	t.Cleanup(func() { s.root.live.unsubscribe(other, viewing) })
	answer := s.send(t, true, http.MethodPost, "/_/save", "text/html", guardV2Doc("Plain save", "note", "a"), map[string]string{"Save-Trigger": "user", "Document-URL": "http://" + guardV2Host + "/" + other})
	if answer.status != http.StatusOK {
		t.Fatalf("the plain page's save answered %s", answer)
	}
	time.Sleep(200 * time.Millisecond)
	if viewing.heard("external-change") {
		t.Fatalf("a plain page's save published an external change: %v", viewing.frames)
	}
}

// TestRelayIntoInstalledAppRefusedBeforeService: with the live-room service
// attached, a relay naming an installed app is refused here and never reaches
// the service, as the relay Go serves itself refuses it; a plain page's relay
// still goes to the service. Bug that fails it: relays forwarded before the
// RelayBlocked check (another same-origin tab's snapshot would run in the app).
func TestRelayIntoInstalledAppRefusedBeforeService(t *testing.T) {
	s, script := c9Stand(t, "attached")
	s.put(t, guardV2Doc("List", "first note", "alpha"))
	before := script.count("/sync")
	answer := s.send(t, true, http.MethodPost, "/_/sync", "application/json", `{"snapshot":"<!doctype html><html><body>peer</body></html>"}`, nil)
	if answer.status != http.StatusForbidden || !strings.Contains(answer.raw, wire.RelayBlockedText) {
		t.Fatalf("a relay into the installed app answered %s, want 403 %q", answer, wire.RelayBlockedText)
	}
	if script.count("/sync") != before {
		t.Fatal("the relay reached the service")
	}

	other := "other.html"
	if err := os.WriteFile(filepath.Join(s.dir, other), []byte(guardV2Doc("Other", "note", "a")), 0o644); err != nil {
		t.Fatal(err)
	}
	answer = s.send(t, true, http.MethodPost, "/_/sync", "application/json", `{"snapshot":"<!doctype html><html><body>peer</body></html>"}`, map[string]string{"Document-URL": "http://" + guardV2Host + "/" + other})
	if strings.Contains(answer.raw, wire.RelayBlockedText) {
		t.Fatalf("a plain page's relay was refused: %s", answer)
	}
}

// TestServedChannelsArePerFolder: two served folders that both hold
// index.html never share a channel in Go's own hub. Bug that fails it: the
// channel keyed by the relative path alone, so a save in one folder morphs a
// tab of the other folder's file.
func TestServedChannelsArePerFolder(t *testing.T) {
	a := newRootLive(nil, "")
	a.id = "folder-a"
	b := newRootLive(nil, "")
	b.id = "folder-b"
	sink := &agentSaveSink{}
	b.subscribe("index.html", sink, "live")
	t.Cleanup(func() { b.unsubscribe("index.html", sink) })

	a.notify("index.html", liveNotice{MsgType: "warning", Msg: "from folder a", Data: externalChange{Kind: "external-change"}}, "live")
	b.notify("index.html", liveNotice{MsgType: "warning", Msg: "from folder b", Data: externalChange{Kind: "external-change"}}, "live")
	deadline := time.Now().Add(time.Second)
	for !sink.heard("from folder b") {
		if time.Now().After(deadline) {
			t.Fatalf("folder b's own notice never arrived: %v", sink.frames)
		}
		time.Sleep(10 * time.Millisecond)
	}
	if sink.heard("from folder a") {
		t.Fatalf("a notice for folder a's index.html reached folder b's tab: %v", sink.frames)
	}
}
