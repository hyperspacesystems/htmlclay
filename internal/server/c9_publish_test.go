package server

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/panphora/htmlclay/internal/specwire"
)

// TestInstalledSavePublished guards C9.1 on the one-file server: a page save of
// an installed app (whose snapshot relay is refused) reaches the other editing
// clients on the live lane as an external change carrying the saved HTML, its
// stamp and the save's Save-ID, and viewers get exactly one saved-lane frame; a
// plain file's save still goes only to viewers (its tabs relay). Bugs that fail
// it: no publish branch; broadcastDiskHTML also running (two saved frames); a
// plain file publishing too.
func TestInstalledSavePublished(t *testing.T) {
	srv, _, _ := setupHandlerTest(t)
	app := registerPageWithContent(t, srv, "app.htmlclay", "<!DOCTYPE html><html><body>v1</body></html>")
	plain := registerPageWithContent(t, srv, "plain.htmlclay", "<!DOCTYPE html><html><body>v1</body></html>")
	srv.hooks.AppInstalled = func(p string) bool { return p == app.Path() }

	live := newSubscriber(app.Path(), laneLive)
	saved := newSubscriber(app.Path(), laneSaved)
	srv.hub.add(live)
	srv.hub.add(saved)
	t.Cleanup(func() { srv.hub.remove(live); srv.hub.remove(saved) })

	body := "<!DOCTYPE html><html><body>v2</body></html>"
	if w := saveWithID(t, srv, app, body, "", "s1"); w.Code != 200 {
		t.Fatalf("save: %d %q", w.Code, w.Body.String())
	}
	notice := waitFrame(t, live, 2*time.Second)
	data, _ := notice["data"].(map[string]any)
	if notice["type"] != "notification" || data["kind"] != "external-change" || data["saveId"] != "s1" || data["etag"] != specwire.Etag([]byte(body)) {
		t.Fatalf("the live frame = %v, want an external change naming s1 with the saved stamp", notice)
	}
	if html, _ := data["html"].(string); !strings.Contains(html, "v2") {
		t.Fatalf("the live frame carries %q, want the saved HTML", data["html"])
	}
	if html, _ := waitFrame(t, saved, time.Second)["html"].(string); !strings.Contains(html, "v2") {
		t.Fatalf("viewers got %q, want the saved HTML", html)
	}
	expectNoFrame(t, saved, 200*time.Millisecond)

	plainLive := newSubscriber(plain.Path(), laneLive)
	srv.hub.add(plainLive)
	t.Cleanup(func() { srv.hub.remove(plainLive) })
	if w := saveWithID(t, srv, plain, body, "", "p1"); w.Code != 200 {
		t.Fatalf("plain save: %d", w.Code)
	}
	expectNoFrame(t, plainLive, 300*time.Millisecond)
}

// TestSenderDropsOwnFrame guards the server half of "the sender drops its own
// frame": each save's frame names exactly that save's id, in save order, and a
// save with no Save-ID (or one over the 128-character cap) names none, so a
// page never drops a frame it did not cause. The client half (ClayJS dropping a
// frame whose saveId it sent) is its live-sync test. Bugs that fail it: the id
// read from a later save's receipt; an uncapped id echoed.
func TestSenderDropsOwnFrame(t *testing.T) {
	srv, _, _ := setupHandlerTest(t)
	app := registerPageWithContent(t, srv, "app.htmlclay", "<!DOCTYPE html><html><body>v1</body></html>")
	srv.hooks.AppInstalled = func(p string) bool { return p == app.Path() }
	live := newSubscriber(app.Path(), laneLive)
	srv.hub.add(live)
	t.Cleanup(func() { srv.hub.remove(live) })

	next := func() map[string]any {
		t.Helper()
		data, _ := waitFrame(t, live, 2*time.Second)["data"].(map[string]any)
		return data
	}
	for i, id := range []string{"s1", "s2", "", strings.Repeat("x", 129)} {
		body := fmt.Sprintf("<!DOCTYPE html><html><body>v%d</body></html>", i+2)
		if w := saveWithID(t, srv, app, body, "", id); w.Code != 200 {
			t.Fatalf("save %d: %d %q", i, w.Code, w.Body.String())
		}
		data := next()
		got, present := data["saveId"]
		want := id
		if len(id) > 128 {
			want = ""
		}
		if want == "" && present {
			t.Fatalf("save %d with id %.10q published saveId %v, want none", i, id, got)
		}
		if want != "" && got != want {
			t.Fatalf("save %d published saveId %v, want %q", i, got, want)
		}
	}
}

// TestOversizeSaveStillNamesItself: a page save over the live-sync limit still
// reaches editing clients as an external change naming its Save-ID, with no
// html key, so the page that saved drops it and the others fetch the file
// instead of showing a toast. Bug that fails it: the frame sent with no data.
func TestOversizeSaveStillNamesItself(t *testing.T) {
	h := newHub("")
	live := newSubscriber("/tmp/big.html", laneLive)
	h.add(live)
	big := strings.Repeat("x", maxLiveSyncSize+1)
	h.publishExternalChangeWith("/tmp/big.html", "big.html was saved", big, "e1", "s-big", nil)
	data, _ := waitFrame(t, live, time.Second)["data"].(map[string]any)
	if data["kind"] != "external-change" || data["saveId"] != "s-big" {
		t.Fatalf("oversize save frame data = %v, want an external change naming s-big", data)
	}
	if _, present := data["html"]; present {
		t.Fatal("the oversize frame carried an html key; ClayJS would queue it instead of fetching")
	}
}
