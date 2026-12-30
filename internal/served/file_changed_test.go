package served

import (
	"encoding/json"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/panphora/htmlclay/internal/served/assets"
)

// fileChangedDataOf checks one hub message is the file-changed notice and returns its data.
func fileChangedDataOf(t *testing.T, message string) map[string]any {
	t.Helper()
	_, body, ok := strings.Cut(message, "data: ")
	if !ok {
		t.Fatalf("not an SSE data frame: %q", message)
	}
	var frame map[string]any
	if err := json.Unmarshal([]byte(strings.TrimSpace(body)), &frame); err != nil {
		t.Fatalf("frame is not JSON: %v (%q)", err, body)
	}
	if frame["type"] != "notification" || frame["msgType"] != "info" || frame["msg"] != fileChangedMsg {
		t.Fatalf("frame is %v, want the file-changed notice", frame)
	}
	data, _ := frame["data"].(map[string]any)
	return data
}

// With Go's hub owning the streams, every open document of the root hears about the change on
// both lanes, with the URL path its origin serves the file at, and another root's tabs hear
// nothing. Fails if the notice goes to one lane, to one channel, or across roots.
func TestFileChangedReachesEveryOpenDocumentInTheRoot(t *testing.T) {
	root := newRootLive(nil, "")
	root.id = "root-fc"
	other := newRootLive(nil, "")
	other.id = "root-fc-other"
	editor, viewer, stranger := &frameSink{}, &frameSink{}, &frameSink{}
	root.subscribe("index.html", editor, "live")
	root.subscribe("notes/page.html", viewer, "saved")
	other.subscribe("index.html", stranger, "live")
	t.Cleanup(func() {
		root.unsubscribe("index.html", editor)
		root.unsubscribe("notes/page.html", viewer)
		other.unsubscribe("index.html", stranger)
	})

	root.notifyFileChanged("assets/edit kit.js", "change", "1733456789123")

	for name, sink := range map[string]*frameSink{"editor": editor, "viewer": viewer} {
		frames := sink.frames()
		if len(frames) != 1 {
			t.Fatalf("%s got %d frames, want one", name, len(frames))
		}
		data := fileChangedDataOf(t, frames[0])
		if data["kind"] != "file-changed" || data["path"] != "/assets/edit%20kit.js" || data["change"] != "change" || data["stamp"] != "1733456789123" {
			t.Fatalf("%s got data %v", name, data)
		}
	}
	if got := stranger.frames(); len(got) != 0 {
		t.Fatalf("another root's tab heard the change: %v", got)
	}
}

// With the JS service attached it owns the tabs' streams: the notice goes to it once, named by the
// changed file, and Go's own hub sends nothing. Fails if the notice is sent twice or to Go's hub.
func TestFileChangedGoesToTheServiceWhenItOwnsTheTabs(t *testing.T) {
	root := newRootLive(nil, "")
	root.id = "root-fc-svc"
	var names []string
	var notices []any
	root.notices = func(name string, payload any) {
		names = append(names, name)
		notices = append(notices, payload)
	}
	tab := &frameSink{}
	root.subscribe("index.html", tab, "live")
	t.Cleanup(func() { root.unsubscribe("index.html", tab) })

	root.notifyFileChanged("style.css", "add", "5")

	if len(names) != 1 || names[0] != "style.css" {
		t.Fatalf("service notices named %v, want one for style.css", names)
	}
	notice, ok := notices[0].(fileChangedNotice)
	if !ok || len(notice.Skip) != 0 {
		t.Fatalf("service notice is %T", notices[0])
	}
	data, ok := notice.Data.(fileChangedData)
	if !ok || data.Kind != "file-changed" || data.Path != "/style.css" || data.Change != "add" || data.Stamp != "5" {
		t.Fatalf("service notice data is %#v", notice.Data)
	}
	if got := tab.frames(); len(got) != 0 {
		t.Fatalf("Go's hub wrote while the service owns the tabs: %v", got)
	}
}

// The served-folder watcher reports scripts and stylesheets (any letter case) once they settle,
// and their removal, and nothing for documents or other files. Fails if publish stops calling
// fileChanged or calls it for every file.
func TestWatcherReportsChangedScriptsAndStylesheets(t *testing.T) {
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	watcher := newRootWatcher("root-fc-watch", dir, newEventRing(), nil)
	var got []string
	watcher.fileChanged = func(event, rel string, entry watchEntry) {
		got = append(got, event+" "+rel)
	}
	watcher.learn()
	for _, name := range []string{"app.js", "Theme.CSS", "page.html", "notes.txt"} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(name), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	base := time.Now()
	lookAndJudge(watcher, base)
	lookAndJudge(watcher, base.Add(watchStability+time.Millisecond))
	sort.Strings(got)
	if strings.Join(got, ",") != "add Theme.CSS,add app.js" {
		t.Fatalf("watcher reported %v", got)
	}

	got = nil
	if err := os.Remove(filepath.Join(dir, "app.js")); err != nil {
		t.Fatal(err)
	}
	lookAndJudge(watcher, base.Add(3*watchStability))
	lookAndJudge(watcher, base.Add(4*watchStability))
	if strings.Join(got, ",") != "unlink app.js" {
		t.Fatalf("removal reported %v", got)
	}
}

// An app installed from somewhere else may load only its own uploads (AppLens), so it hears about a
// change there, at the /_/uploads/ address, and about nothing else, under any letter case of its
// path. Every other document hears about each file at its folder path, and about a file in uploads
// at its /_/uploads/ address too. Fails if the app hears another file's name or loses its own
// uploads, or if the folder's pages lose either address.
func TestKeptApartAppHearsOnlyItsOwnUploads(t *testing.T) {
	root := newRootLive(nil, "")
	root.id = "root-apart"
	root.keptApart = func() []string { return []string{"tools/Calc.html"} }
	page, app := &frameSink{}, &frameSink{}
	root.subscribe("index.html", page, "live")
	root.subscribe("tools/calc.html", app, "live")
	t.Cleanup(func() {
		root.unsubscribe("index.html", page)
		root.unsubscribe("tools/calc.html", app)
	})
	paths := func(sink *frameSink) string {
		var got []string
		for _, frame := range sink.frames() {
			got = append(got, fileChangedDataOf(t, frame)["path"].(string))
		}
		sort.Strings(got)
		return strings.Join(got, ",")
	}

	root.notifyFileChanged("secret-plan.js", "change", "1")
	root.notifyFileChanged("uploads/assets-other/theme.css", "change", "2")
	if got := paths(app); got != "" {
		t.Fatalf("the app installed from elsewhere heard about %v", got)
	}

	root.notifyFileChanged("uploads/assets-calc/app.js", "change", "3")
	if got := paths(app); got != "/_/uploads/assets-calc/app.js" {
		t.Fatalf("the app heard %q, want only its own upload's address", got)
	}
	want := "/_/uploads/assets-calc/app.js,/_/uploads/assets-other/theme.css,/secret-plan.js,/uploads/assets-calc/app.js,/uploads/assets-other/theme.css"
	if got := paths(page); got != want {
		t.Fatalf("the folder's page heard %q, want %q", got, want)
	}
}

// With the JS service attached, each notice reaches it with the documents it must skip: every app
// installed from somewhere else for a folder path, and every such app but the owner for an upload's
// address. The list rides beside the notice, never inside the data a tab receives. Fails if the
// service is not told whom to skip, or if the list leaks into the data.
func TestFileChangedTellsTheServiceWhichAppsToSkip(t *testing.T) {
	root := newRootLive(nil, "")
	root.id = "root-apart-svc"
	root.keptApart = func() []string { return []string{"calc.html", "notes/todo.html"} }
	var got []fileChangedNotice
	root.notices = func(name string, payload any) { got = append(got, payload.(fileChangedNotice)) }

	root.notifyFileChanged("uploads/assets-calc/app.js", "change", "9")

	if len(got) != 2 {
		t.Fatalf("service got %d notices, want the folder path and the upload address", len(got))
	}
	folder, upload := got[0], got[1]
	if folder.Data.(fileChangedData).Path != "/uploads/assets-calc/app.js" || strings.Join(folder.Skip, ",") != "calc.html,notes/todo.html" {
		t.Fatalf("folder-path notice is %+v", folder)
	}
	if upload.Data.(fileChangedData).Path != "/_/uploads/assets-calc/app.js" || strings.Join(upload.Skip, ",") != "notes/todo.html" {
		t.Fatalf("upload-address notice is %+v", upload)
	}
	encoded, err := json.Marshal(upload)
	if err != nil {
		t.Fatal(err)
	}
	var wire map[string]any
	if err := json.Unmarshal(encoded, &wire); err != nil {
		t.Fatal(err)
	}
	data, _ := wire["data"].(map[string]any)
	if _, inData := data["skip"]; inData || wire["skip"] == nil || wire["msgType"] != "info" {
		t.Fatalf("encoded notice is %s", encoded)
	}
}

// Options.KeptApart reaches each served folder's live state with that folder's id. Fails if the host
// drops the hook, which would let every app installed from elsewhere hear about every file.
func TestKeptApartReachesTheFolder(t *testing.T) {
	var asked string
	host := NewHost(Options{
		Assets:          assets.ProductFS(),
		CompileTailwind: func(string) (string, error) { return "", nil },
		KeptApart: func(rootID string) []string {
			asked = rootID
			return []string{"calc.html"}
		},
	})
	t.Cleanup(host.Close)
	handler, err := host.AddRoot(RootSpec{ID: "kept-root", Path: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	server, ok := handler.(*rootServer)
	if !ok {
		t.Fatalf("AddRoot returned %T", handler)
	}
	if server.live.keptApart == nil || strings.Join(server.live.keptApart(), ",") != "calc.html" || asked != "kept-root" {
		t.Fatalf("the folder's live state did not get the hook (asked %q)", asked)
	}
}
