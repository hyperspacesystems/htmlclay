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
	srv      *Server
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
	f.srv = srv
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

// readMessage reads one line the host sent and decodes it.
func readMessage(t *testing.T, conn net.Conn) Message {
	t.Helper()
	conn.SetReadDeadline(time.Now().Add(3 * time.Second))
	line, err := bufio.NewReader(conn).ReadString('\n')
	if err != nil {
		t.Fatalf("no line: %v", err)
	}
	var m Message
	if err := json.Unmarshal([]byte(line), &m); err != nil {
		t.Fatal(err)
	}
	return m
}

// HTML Clay's quit asks a running app to save first. Bug that fails it: Flush
// returning before the app answers.
func TestFlushReachesARunningLauncher(t *testing.T) {
	f := startSocket(t)
	_, conn := f.ask(t, hello(f.record.ID))
	type answer struct{ ok, ran bool }
	done := make(chan answer, 1)
	go func() {
		ok, ran := f.srv.Flush(f.record.ID, 2*time.Second)
		done <- answer{ok, ran}
	}()
	if m := readMessage(t, conn); m.Type != "push" || m.Name != "flush" {
		t.Fatalf("push = %+v", m)
	}
	if _, err := io.WriteString(conn, `{"type":"flushed","ok":true}`+"\n"); err != nil {
		t.Fatal(err)
	}
	select {
	case got := <-done:
		if !got.ok || !got.ran {
			t.Fatalf("Flush = %+v", got)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("Flush did not return")
	}
}

// An app that never answers the flush did not save. Bug that fails it: treating
// a timeout as saved.
func TestFlushThatGetsNoAnswerIsNotSaved(t *testing.T) {
	f := startSocket(t)
	_, conn := f.ask(t, hello(f.record.ID))
	done := make(chan bool, 1)
	go func() {
		results := f.srv.FlushAll(200 * time.Millisecond)
		saved, has := results[f.record.ID]
		done <- has && !saved
	}()
	readMessage(t, conn)
	select {
	case named := <-done:
		if !named {
			t.Fatal("FlushAll did not name the app that never answered as not saved")
		}
	case <-time.After(3 * time.Second):
		t.Fatal("Flush did not return")
	}
}

// An app that is not running needs nothing saved. Bug that fails it: reporting
// a failure for a closed app.
func TestFlushOfAnAppNotRunning(t *testing.T) {
	f := startSocket(t)
	if ok, ran := f.srv.Flush("0123456789abcdef", time.Second); !ok || ran {
		t.Fatalf("Flush = %v, %v", ok, ran)
	}
}

// Quit waits for the window to close. Bug that fails it: Quit returning while
// the app is still connected.
func TestQuitWaitsForTheWindowToGo(t *testing.T) {
	f := startSocket(t)
	_, conn := f.ask(t, hello(f.record.ID))
	done := make(chan bool, 1)
	go func() { done <- f.srv.Quit(f.record.ID, 2*time.Second) }()
	if m := readMessage(t, conn); m.Type != "push" || m.Name != "quit" {
		t.Fatalf("push = %+v", m)
	}
	conn.Close()
	select {
	case ok := <-done:
		if !ok {
			t.Fatal("Quit reported the app still running")
		}
	case <-time.After(3 * time.Second):
		t.Fatal("Quit did not return")
	}
	deadline := time.Now().Add(2 * time.Second)
	for f.srv.Running(f.record.ID) && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	if f.srv.Running(f.record.ID) {
		t.Fatal("the app is still running after its connection closed")
	}
}

// A missing file's alert can still point the app at the file the person picks.
// Bug that fails it: answering locate once and closing the connection.
func TestLocateAfterAMissingFile(t *testing.T) {
	f := startSocket(t)
	f.srv.Resolve = func(Record) Launch {
		return Launch{Type: "refuse", Code: RefuseMissing, Path: "/x.htmlclay"}
	}
	gotPath := ""
	f.srv.Locate = func(r Record, path string) Launch {
		gotPath = path
		return Launch{Type: "launch", URL: "http://htmlclay1.localhost:1212/x.htmlclay", Path: path, Title: r.Name}
	}
	launch, conn := f.ask(t, hello(f.record.ID))
	if launch.Code != RefuseMissing {
		t.Fatalf("hello = %+v", launch)
	}
	if _, err := io.WriteString(conn, `{"type":"locate","path":"/x.htmlclay"}`+"\n"); err != nil {
		t.Fatal(err)
	}
	conn.SetReadDeadline(time.Now().Add(3 * time.Second))
	line, err := bufio.NewReader(conn).ReadString('\n')
	if err != nil {
		t.Fatal(err)
	}
	var answer Launch
	if err := json.Unmarshal([]byte(line), &answer); err != nil {
		t.Fatal(err)
	}
	if answer.Type != "launch" || gotPath != "/x.htmlclay" {
		t.Fatalf("locate answered %+v, got path %q", answer, gotPath)
	}
	if !f.srv.Running(f.record.ID) {
		t.Fatal("the app is not running after locating its file")
	}
}

// The app's own Uninstall menu asks the host to uninstall it. Bug that fails
// it: answering uninstall without running the hook.
func TestUninstallAtTheLaunchersRequest(t *testing.T) {
	f := startSocket(t)
	var uninstalled Record
	f.srv.Uninstall = func(r Record) error { uninstalled = r; return nil }
	_, conn := f.ask(t, hello(f.record.ID))
	if _, err := io.WriteString(conn, `{"type":"uninstall"}`+"\n"); err != nil {
		t.Fatal(err)
	}
	if m := readMessage(t, conn); m.Type != "done" {
		t.Fatalf("answer = %+v", m)
	}
	if uninstalled.ID != f.record.ID {
		t.Fatalf("uninstalled %+v", uninstalled)
	}
}

// Every other refusal closes the connection, so a launcher that was told no
// cannot ask again on it. Bug that fails it: keeping the connection after a
// failed hello.
func TestOtherRefusalsCloseTheConnection(t *testing.T) {
	f := startSocket(t)
	f.srv.Resolve = func(Record) Launch { return Refuse(RefuseFailed) }
	launch, conn := f.ask(t, hello(f.record.ID))
	if launch.Code != RefuseFailed {
		t.Fatalf("hello = %+v", launch)
	}
	conn.SetReadDeadline(time.Now().Add(2 * time.Second))
	if _, err := conn.Read(make([]byte, 1)); err != io.EOF {
		t.Fatalf("read after refusal = %v, want EOF", err)
	}
}
