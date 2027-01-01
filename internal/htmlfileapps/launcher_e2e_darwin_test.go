//go:build darwin

package htmlfileapps

import (
	"encoding/json"
	"fmt"
	"log"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
)

// TestRealLauncherOpensItsDocument builds a launcher from the real loader, opens
// it, and waits for its window to load the page the host names, with the app
// window's user agent. It needs the built loader and window library, so it runs
// only when loaderTestHost finds them, and it shows a window for a moment.
func TestRealLauncherOpensItsDocument(t *testing.T) {
	template, standIn := loaderTestHost(t)
	page := make(chan string, 4)
	web, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer web.Close()
	go http.Serve(web, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		page <- r.UserAgent()
		fmt.Fprint(w, "<!doctype html><title>E2E</title><p>hello</p>")
	}))
	port := web.Addr().(*net.TCPAddr).Port
	target := fmt.Sprintf("http://e2e.localhost:%d/notes.htmlclay", port)

	config, err := os.MkdirTemp("/tmp", "htmlfileapps-e2e-")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(config)
	if config, err = filepath.EvalSymlinks(config); err != nil {
		t.Fatal(err)
	}
	store, err := OpenStore(config)
	if err != nil {
		t.Fatal(err)
	}
	sock := SocketPath(config)
	ln, err := Listen(sock)
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()

	id := NewID()
	seal, err := BuildLauncher(filepath.Join(config, "launchers"), template, LauncherInfo{
		ID: id, Name: "E2E Notes", HostBundleID: standIn.HostBundleID, HostAppPath: standIn.HostAppPath, TeamID: standIn.TeamID, SocketPath: sock, OwnerUID: strconv.Itoa(os.Getuid()),
	}, testICNS(t))
	if err != nil {
		t.Fatal(err)
	}
	if err := store.Put(Record{ID: id, Name: "E2E Notes", DocumentPath: "/tmp/notes.htmlclay", LauncherPath: seal.LauncherPath, CDHash: seal.CDHash}); err != nil {
		t.Fatal(err)
	}
	verified := make(chan error, 1)
	srv := &Server{
		Store: store,
		Verify: func(c net.Conn, want string) error {
			err := VerifyPeer(c, want)
			verified <- err
			return err
		},
		Resolve: func(r Record) Launch {
			return Launch{Type: "launch", URL: target, Origin: fmt.Sprintf("http://e2e.localhost:%d", port), Path: r.DocumentPath, Title: r.Name}
		},
		Logger: log.New(os.Stderr, "", 0),
	}
	go srv.Serve(ln)

	t.Cleanup(func() { exec.Command(lsregister, "-u", seal.LauncherPath).Run() })
	if out, err := exec.Command("/usr/bin/open", "-n", seal.LauncherPath).CombinedOutput(); err != nil {
		t.Fatalf("open: %v: %s", err, out)
	}
	defer func() {
		if out, err := exec.Command("/usr/bin/pkill", "-f", seal.LauncherPath+"/Contents/MacOS/").CombinedOutput(); err != nil {
			t.Errorf("found no launcher to stop (it quit early, or the pattern missed it): %v %s", err, out)
		}
	}()

	select {
	case err := <-verified:
		if err != nil {
			t.Fatalf("the host refused its own launcher: %v", err)
		}
	case <-time.After(20 * time.Second):
		t.Fatal("the launcher never said hello")
	}
	select {
	case agent := <-page:
		if !strings.Contains(agent, "HTMLClayApp/2") {
			t.Fatalf("the app window's user agent is %q, want the HTMLClayApp/2 token", agent)
		}
	case <-time.After(20 * time.Second):
		t.Fatal("the launcher's window never loaded the document")
	}
}

// loaderTestHost is what a real launcher test needs to open a window through
// the loader: the built loader as the template, and a stand-in Hyperclay Desktop that
// Launch Services knows, holding the built window library signed as a release
// signs it. It skips unless HTMLFILEAPPS_LAUNCHER names the built loader (swift
// build --product HTMLFileAppLoader, in macos), HTMLFILEAPPS_WINDOW_LIBRARY the
// built library (--product HTMLFileAppHost), and HTMLFILEAPP_TEST_SIGN_IDENTITY
// a Developer ID on this Mac: the loader refuses a library signed ad hoc.
func loaderTestHost(t *testing.T) (string, LauncherInfo) {
	t.Helper()
	template, library, identity := os.Getenv("HTMLFILEAPPS_LAUNCHER"), os.Getenv("HTMLFILEAPPS_WINDOW_LIBRARY"), os.Getenv("HTMLFILEAPP_TEST_SIGN_IDENTITY")
	if template == "" || library == "" || identity == "" {
		t.Skip("set HTMLFILEAPPS_LAUNCHER, HTMLFILEAPPS_WINDOW_LIBRARY and HTMLFILEAPP_TEST_SIGN_IDENTITY to the built loader, the built window library and a Developer ID")
	}
	host := filepath.Join(t.TempDir(), "Hyperclay Desktop Test Host.app")
	frameworks := filepath.Join(host, "Contents", "Frameworks")
	if err := os.MkdirAll(frameworks, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(host, "Contents", "MacOS"), 0o755); err != nil {
		t.Fatal(err)
	}
	id := "com.htmlclay.test.host." + NewID()
	plist := fmt.Sprintf(`<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0"><dict><key>CFBundleIdentifier</key><string>%s</string><key>CFBundleExecutable</key><string>host</string><key>CFBundlePackageType</key><string>APPL</string></dict></plist>
`, id)
	if err := os.WriteFile(filepath.Join(host, "Contents", "Info.plist"), []byte(plist), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := copyFile("/usr/bin/true", filepath.Join(host, "Contents", "MacOS", "host"), 0o755); err != nil {
		t.Fatal(err)
	}
	lib := filepath.Join(frameworks, LibraryName)
	if err := copyFile(library, lib, 0o755); err != nil {
		t.Fatal(err)
	}
	if out, err := exec.Command("/usr/bin/codesign", "--force", "--sign", identity, "--timestamp=none", "--options", "runtime", "--identifier", "com.htmlclay.framework.app-host", lib).CombinedOutput(); err != nil {
		t.Fatalf("codesign the window library: %v %s", err, out)
	}
	if out, err := exec.Command("/usr/bin/codesign", "--force", "--sign", "-", host).CombinedOutput(); err != nil {
		t.Fatalf("codesign the stand-in host: %v %s", err, out)
	}
	team, err := TeamID(lib)
	if err != nil || team == "" {
		t.Fatalf("the window library has no team: %q, %v", team, err)
	}
	if out, err := exec.Command(lsregister, "-f", host).CombinedOutput(); err != nil {
		t.Fatalf("lsregister: %v %s", err, out)
	}
	t.Cleanup(func() { exec.Command(lsregister, "-u", host).Run() })
	return template, LauncherInfo{HostBundleID: id, HostAppPath: host, TeamID: team}
}

func testICNS(t *testing.T) []byte {
	t.Helper()
	img, err := Monogram("E2E Notes")
	if err != nil {
		t.Fatal(err)
	}
	icns, err := ICNS(img)
	if err != nil {
		t.Fatal(err)
	}
	return icns
}

// e2eBridge is the host for one app window: it answers the bridge calls the
// page makes and records every frame.
type e2eBridge struct {
	mu     sync.Mutex
	frames []Frame
	send   func(Frame) bool
	page   string
	title  string
	did    chan struct{}
}

func (b *e2eBridge) Frame(f Frame) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.frames = append(b.frames, f)
	switch f.Type {
	case "page":
		b.page = f.Served
	case "call":
		switch f.Power + "." + f.Method {
		case "files.use":
			b.send(Frame{Type: "reply", ID: f.ID, OK: true, Value: json.RawMessage("{}")})
		case "ai.ask":
			for _, chunk := range []string{`"mock answer"`, `": hello"`} {
				b.send(Frame{Type: "event", ID: f.ID, Name: "text", Data: json.RawMessage(chunk)})
			}
			value, _ := json.Marshal(map[string]any{"text": "mock answer: hello", "engine": "claude", "model": "mock"})
			b.send(Frame{Type: "reply", ID: f.ID, OK: true, Value: value})
		case "app.setTitle":
			var args struct {
				Title string `json:"title"`
			}
			json.Unmarshal(f.Args, &args)
			b.title = args.Title
			b.send(Frame{Type: "reply", ID: f.ID, OK: true})
			b.did <- struct{}{}
		}
	}
}

func (b *e2eBridge) Close() {}

// TestLauncherBridgeEndToEnd opens a real launcher on a page whose script calls
// the bridge directly, with no ClayJS, and checks what the host saw: a files.use
// that resolved, an Ask AI answer that streamed, and a sibling file of the app's
// own folder that never ran in a frame.
func TestLauncherBridgeEndToEnd(t *testing.T) {
	template, standIn := loaderTestHost(t)
	served := NewServed()
	nonce := served.Mint(Loaded{Path: "/app.html", Hash: "abc", Can: []string{"files"}})

	appPage := `<!doctype html><title>E2E</title>
<script>
const clay = window.webkit.messageHandlers.clay;
const seen = [];
window.addEventListener("clayapp", e => {
  if (e.detail && e.detail.kind === "event") seen.push(e.detail.data);
});
addEventListener("message", e => { seen.push("frame:" + e.data); title(); });
function title() {
  clay.postMessage({id: "t1", power: "app", method: "setTitle", args: {title: document.title + " || " + seen.join(" | ")}});
}
(async () => {
  const use = await clay.postMessage({id: "c1", power: "files", method: "use", args: {}});
  seen.push("use:" + (use.ok ? "ok" : use.code));
  const ask = await clay.postMessage({id: "c2", power: "ai", method: "ask", args: {prompt: "hello"}});
  seen.push("ask:" + (ask.ok ? ask.value.text : ask.code) + "/" + seen.length);
  setTimeout(title, 500);
})();
</script>
<iframe src="/sibling.html"></iframe>
<iframe src="UPPER/sibling.html"></iframe>
<iframe src="OTHER/other.html"></iframe>
`
	sibling := `<!doctype html><script>
parent.document.title += " sibling-ran";
parent.webkit.messageHandlers.clay.postMessage({id: "s1", power: "ai", method: "use", args: {}})
  .then(r => { parent.document.title += " sibling-" + (r.ok ? "ok" : r.code); });
</script>`
	other := `<!doctype html><script>
window.webkit.messageHandlers.clay.postMessage({id: "x1", power: "ai", method: "available", args: {}})
  .then(r => parent.postMessage(r.ok ? "ok" : r.code, "*"));
</script>`

	web, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer web.Close()
	port := web.Addr().(*net.TCPAddr).Port
	otherWeb, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer otherWeb.Close()
	go http.Serve(otherWeb, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, other)
	}))
	otherPort := otherWeb.Addr().(*net.TCPAddr).Port
	appPage = strings.ReplaceAll(appPage, "UPPER", fmt.Sprintf("HTTP://E2E.LOCALHOST:%d", port))
	appPage = strings.ReplaceAll(appPage, "OTHER", fmt.Sprintf("http://frames.localhost:%d", otherPort))
	go http.Serve(web, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/app.html":
			w.Header().Set("X-Clay-Served", nonce)
			fmt.Fprint(w, appPage)
		case "/sibling.html":
			fmt.Fprint(w, sibling)
		default:
			http.NotFound(w, r)
		}
	}))
	target := fmt.Sprintf("http://e2e.localhost:%d/app.html", port)
	origin := fmt.Sprintf("http://e2e.localhost:%d", port)

	config, err := os.MkdirTemp("/tmp", "htmlfileapps-bridge-")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(config)
	if config, err = filepath.EvalSymlinks(config); err != nil {
		t.Fatal(err)
	}
	store, err := OpenStore(config)
	if err != nil {
		t.Fatal(err)
	}
	sock := SocketPath(config)
	ln, err := Listen(sock)
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()

	id := NewID()
	seal, err := BuildLauncher(filepath.Join(config, "launchers"), template, LauncherInfo{
		ID: id, Name: "E2E Bridge", HostBundleID: standIn.HostBundleID, HostAppPath: standIn.HostAppPath, TeamID: standIn.TeamID, SocketPath: sock, OwnerUID: strconv.Itoa(os.Getuid()),
	}, testICNS(t))
	if err != nil {
		t.Fatal(err)
	}
	if err := store.Put(Record{ID: id, Name: "E2E Bridge", DocumentPath: "/tmp/app.html", LauncherPath: seal.LauncherPath, CDHash: seal.CDHash}); err != nil {
		t.Fatal(err)
	}
	bridge := &e2eBridge{did: make(chan struct{}, 1)}
	srv := &Server{
		Store: store,
		Verify: func(c net.Conn, want string) error {
			return VerifyPeer(c, want)
		},
		Resolve: func(r Record) Launch {
			return Launch{Type: "launch", URL: target, Origin: origin, Path: "/app.html", Title: r.Name}
		},
		Bridge: func(r Record, pid int, send func(Frame) bool) Session {
			bridge.send = send
			return bridge
		},
		Logger: log.New(os.Stderr, "", 0),
	}
	go srv.Serve(ln)

	t.Cleanup(func() { exec.Command(lsregister, "-u", seal.LauncherPath).Run() })
	if out, err := exec.Command("/usr/bin/open", "-n", seal.LauncherPath).CombinedOutput(); err != nil {
		t.Fatalf("open: %v: %s", err, out)
	}
	defer func() {
		if out, err := exec.Command("/usr/bin/pkill", "-f", seal.LauncherPath+"/Contents/MacOS/").CombinedOutput(); err != nil {
			t.Errorf("found no launcher to stop (it quit early, or the pattern missed it): %v %s", err, out)
		}
	}()

	select {
	case <-bridge.did:
	case <-time.After(25 * time.Second):
		bridge.mu.Lock()
		t.Fatalf("the page never reported; frames so far: %v", bridge.frames)
	}
	bridge.mu.Lock()
	defer bridge.mu.Unlock()
	if bridge.page != nonce {
		t.Errorf("the page frame carried nonce %q, want the one the host minted, %q", bridge.page, nonce)
	}
	title := bridge.title
	for _, want := range []string{"use:ok", "ask:mock answer: hello", "frame:permission_denied"} {
		if !strings.Contains(title, want) {
			t.Errorf("the page saw %q, want it to hold %q", title, want)
		}
	}
	if strings.Contains(title, "sibling-ran") || strings.Contains(title, "sibling-") {
		t.Errorf("a sibling file of the app's folder ran in a frame: %q", title)
	}
	for _, f := range bridge.frames {
		if f.Type == "worker" {
			t.Errorf("the host sent a worker frame, want none: %+v", f)
		}
	}
}
