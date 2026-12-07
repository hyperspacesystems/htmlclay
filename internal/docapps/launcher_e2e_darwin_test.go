//go:build darwin

package docapps

import (
	"fmt"
	"log"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"
)

// TestRealLauncherOpensItsDocument builds a launcher from the real Swift template,
// opens it, and waits for its window to load the page the host names, with the
// app window's user agent. It needs the built template, so it runs only when
// DOCAPPS_LAUNCHER names it (swift build --product HTMLClayDocApp), and it shows
// a window for a moment.
func TestRealLauncherOpensItsDocument(t *testing.T) {
	template := os.Getenv("DOCAPPS_LAUNCHER")
	if template == "" {
		t.Skip("set DOCAPPS_LAUNCHER to a built HTMLClayDocApp")
	}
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

	config, err := os.MkdirTemp("/tmp", "docapps-e2e-")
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
		ID: id, Name: "E2E Notes", HostBundleID: "com.htmlclay.none", SocketPath: sock, OwnerUID: strconv.Itoa(os.Getuid()),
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
		if !strings.Contains(agent, "HTMLClayApp/1") {
			t.Fatalf("the app window's user agent is %q, want the HTMLClayApp/1 token", agent)
		}
	case <-time.After(20 * time.Second):
		t.Fatal("the launcher's window never loaded the document")
	}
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
