package docapps

import (
	"bufio"
	"encoding/json"
	"errors"
	"io"
	"log"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

type socketFixture struct {
	path     string
	record   Record
	verified []string
	verifyOK bool
	resolved int
}

func startSocket(t *testing.T) *socketFixture {
	t.Helper()
	dir, err := os.MkdirTemp("/tmp", "dsock")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })
	launcher := filepath.Join(dir, "Notes.app")
	os.MkdirAll(launcher, 0o755)
	store, err := OpenStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	f := &socketFixture{path: filepath.Join(dir, "s.sock"), verifyOK: true}
	f.record = Record{ID: NewID(), Name: "Notes", DocumentPath: "/Users/x/notes.htmlclay", LauncherPath: launcher, CDHash: strings.Repeat("c", 40)}
	if err := store.Put(f.record); err != nil {
		t.Fatal(err)
	}
	ln, err := Listen(f.path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ln.Close() })
	srv := &Server{
		Store: store,
		Verify: func(conn net.Conn, cdhash string) error {
			f.verified = append(f.verified, cdhash)
			if !f.verifyOK {
				return ErrPeerRefused
			}
			return nil
		},
		Resolve: func(r Record) Launch {
			f.resolved++
			return Launch{Type: "launch", URL: "http://htmlclay1.localhost:1212/notes.htmlclay", Origin: "http://htmlclay1.localhost:1212", Path: r.DocumentPath, Title: r.Name}
		},
		Logger: log.New(io.Discard, "", 0),
	}
	go srv.Serve(ln)
	return f
}

func (f *socketFixture) ask(t *testing.T, line string) (Launch, net.Conn) {
	t.Helper()
	conn, err := net.Dial("unix", f.path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { conn.Close() })
	conn.SetDeadline(time.Now().Add(3 * time.Second))
	if _, err := io.WriteString(conn, line+"\n"); err != nil {
		t.Fatal(err)
	}
	reply, err := bufio.NewReader(conn).ReadString('\n')
	if err != nil {
		t.Fatalf("no reply: %v", err)
	}
	var launch Launch
	if err := json.Unmarshal([]byte(reply), &launch); err != nil {
		t.Fatal(err)
	}
	return launch, conn
}

func hello(id string) string { return `{"type":"hello","v":1,"id":"` + id + `"}` }

// A sealed launcher gets its document's current address, after the host checked
// its code hash against the record. Bug that fails it: answering before Verify.
func TestSocketAnswersAVerifiedLauncher(t *testing.T) {
	f := startSocket(t)
	launch, _ := f.ask(t, hello(f.record.ID))
	if launch.Type != "launch" || launch.URL != "http://htmlclay1.localhost:1212/notes.htmlclay" || launch.Path != f.record.DocumentPath {
		t.Fatalf("launch = %+v", launch)
	}
	if len(f.verified) != 1 || f.verified[0] != f.record.CDHash {
		t.Fatalf("verified %v, want the recorded hash once", f.verified)
	}
}

// Every refusal names its reason and never a URL. Bugs that fail it: resolving an
// unknown id, resolving after a failed verify, or a wrong protocol version passing.
func TestSocketRefusals(t *testing.T) {
	f := startSocket(t)
	if launch, _ := f.ask(t, hello(NewID())); launch.Code != RefuseUnknown || launch.URL != "" {
		t.Fatalf("unknown id: %+v", launch)
	}
	if launch, _ := f.ask(t, `{"type":"hello","v":99,"id":"`+f.record.ID+`"}`); launch.Code != RefuseFailed {
		t.Fatalf("wrong protocol: %+v", launch)
	}
	f.verifyOK = false
	if launch, _ := f.ask(t, hello(f.record.ID)); launch.Code != RefuseUntrusted || launch.URL != "" {
		t.Fatalf("unverified: %+v", launch)
	}
	if f.resolved != 0 {
		t.Fatalf("resolved %d refused launches; resolving registers the document and starts its server", f.resolved)
	}
}

// The connection stays open after a launch, so the host can talk to the window
// later. Bug that fails it: closing the connection right after the reply.
func TestSocketKeepsALaunchedConnectionOpen(t *testing.T) {
	f := startSocket(t)
	_, conn := f.ask(t, hello(f.record.ID))
	conn.SetReadDeadline(time.Now().Add(200 * time.Millisecond))
	_, err := conn.Read(make([]byte, 1))
	var ne net.Error
	if !errors.As(err, &ne) || !ne.Timeout() {
		t.Fatalf("read after launch = %v, want a timeout on an open connection", err)
	}
}

func TestSocketPathFallsBackWhenTooLong(t *testing.T) {
	short := SocketPath("/Users/a/Library/Application Support/htmlclay")
	if short != "/Users/a/Library/Application Support/htmlclay/apps/sock" {
		t.Fatalf("short = %s", short)
	}
	long := SocketPath("/Users/" + strings.Repeat("n", 80) + "/Library/Application Support/htmlclay")
	if len(long) >= 104 || !strings.HasPrefix(long, os.TempDir()) {
		t.Fatalf("long = %s (%d bytes)", long, len(long))
	}
}
