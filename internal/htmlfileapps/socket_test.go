package htmlfileapps

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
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
	skipOnWindows(t)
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

func hello(id string) string { return helloAt(1, id) }

// helloAt is a launcher's first line in one protocol version.
func helloAt(version int, id string) string {
	return fmt.Sprintf(`{"type":"hello","v":%d,"id":"%s"}`, version, id)
}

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
	skipOnWindows(t)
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

// Hyperclay Desktop's quit asks a running app to save first. Bug that fails it: Flush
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

// fakeSession records the frames it got and whether Close ran.
type fakeSession struct {
	mu         sync.Mutex
	frames     []Frame
	closes     int
	closeCount atomic.Int32
}

func (s *fakeSession) Frame(f Frame) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.frames = append(s.frames, f)
}

func (s *fakeSession) Close() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.closes++
	s.closeCount.Add(1)
}

func (s *fakeSession) got() []Frame {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]Frame(nil), s.frames...)
}

// dialHello sends a hello line and reads the answer on one reader.
func (f *socketFixture) dialHello(t *testing.T, line string) (net.Conn, *bufio.Reader, Launch) {
	t.Helper()
	conn, err := net.Dial("unix", f.path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { conn.Close() })
	conn.SetDeadline(time.Now().Add(5 * time.Second))
	if _, err := io.WriteString(conn, line+"\n"); err != nil {
		t.Fatal(err)
	}
	r := bufio.NewReader(conn)
	text, err := r.ReadString('\n')
	if err != nil {
		t.Fatalf("no reply: %v", err)
	}
	var launch Launch
	if err := json.Unmarshal([]byte(text), &launch); err != nil {
		t.Fatal(err)
	}
	return conn, r, launch
}

func readFrameFrom(t *testing.T, r *bufio.Reader) Frame {
	t.Helper()
	text, err := r.ReadString('\n')
	if err != nil {
		t.Fatalf("no frame: %v", err)
	}
	var f Frame
	if err := json.Unmarshal([]byte(text), &f); err != nil {
		t.Fatal(err)
	}
	return f
}

// A protocol 3 window's frames reach the host's session in order, the host can
// answer through it, and Close runs when the connection ends. Bug that fails
// it: start never calling Bridge.
func TestVersion3HelloOpensABridgeSession(t *testing.T) {
	f := startSocket(t)
	sess := &fakeSession{}
	type bridged struct {
		record Record
		pid    int
		send   func(Frame) bool
	}
	got := make(chan bridged, 1)
	f.srv.Bridge = func(r Record, pid int, send func(Frame) bool) Session {
		got <- bridged{r, pid, send}
		return sess
	}
	conn, reader, launch := f.dialHello(t, `{"type":"hello","v":3,"id":"`+f.record.ID+`","pid":4242}`)
	if launch.Type != "launch" {
		t.Fatalf("hello = %+v", launch)
	}
	var b bridged
	select {
	case b = <-got:
	case <-time.After(3 * time.Second):
		t.Fatal("Bridge never ran")
	}
	if b.record.ID != f.record.ID || b.pid != 4242 || b.send == nil {
		t.Fatalf("Bridge got %+v, %d", b.record, b.pid)
	}
	io.WriteString(conn, `{"type":"page","served":"n1"}`+"\n")
	io.WriteString(conn, `{"type":"call","id":"1.1","power":"ai","method":"available"}`+"\n")
	deadline := time.Now().Add(3 * time.Second)
	for len(sess.got()) < 2 && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}
	frames := sess.got()
	if len(frames) != 2 || frames[0].Type != "page" || frames[0].Served != "n1" ||
		frames[1].Type != "call" || frames[1].ID != "1.1" || frames[1].Power != "ai" {
		t.Fatalf("session frames = %+v", frames)
	}
	if !b.send(Frame{Type: "reply", ID: "1.1", OK: true}) {
		t.Fatal("send reported the line did not go out")
	}
	if reply := readFrameFrom(t, reader); reply.Type != "reply" || reply.ID != "1.1" || !reply.OK {
		t.Fatalf("reply = %+v", reply)
	}
	conn.Close()
	deadline = time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		sess.mu.Lock()
		closes := sess.closes
		sess.mu.Unlock()
		if closes == 1 {
			break
		}
		time.Sleep(5 * time.Millisecond)
	}
	sess.mu.Lock()
	defer sess.mu.Unlock()
	if sess.closes != 1 {
		t.Fatalf("Close ran %d times", sess.closes)
	}
}

// TestASecondConnectionClosesTheFirstSession: one live session per app, so a
// second connection for the same app closes the first window's session before
// its own Bridge runs. Bug that fails it: conns.Store leaving the older session
// alive, where Revoke All and Ask AI off reach only the newest one.
func TestASecondConnectionClosesTheFirstSession(t *testing.T) {
	f := startSocket(t)
	first := &fakeSession{}
	second := &fakeSession{}
	var calls atomic.Int32
	var firstClosed atomic.Bool
	f.srv.Bridge = func(r Record, pid int, send func(Frame) bool) Session {
		if calls.Add(1) == 1 {
			return first
		}
		if first.closeCount.Load() > 0 {
			firstClosed.Store(true)
		}
		return second
	}
	conn1, _, launch := f.dialHello(t, `{"type":"hello","v":3,"id":"`+f.record.ID+`","pid":1}`)
	if launch.Type != "launch" {
		t.Fatalf("first hello = %+v", launch)
	}
	conn2, _, launch := f.dialHello(t, `{"type":"hello","v":3,"id":"`+f.record.ID+`","pid":2}`)
	if launch.Type != "launch" {
		t.Fatalf("second hello = %+v", launch)
	}
	deadline := time.Now().Add(3 * time.Second)
	for calls.Load() < 2 && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}
	if calls.Load() != 2 {
		t.Fatalf("Bridge ran %d times, want 2", calls.Load())
	}
	if !firstClosed.Load() {
		t.Fatal("the first session was still alive when the second Bridge ran")
	}
	conn1.Close()
	conn2.Close()
}

// A launcher from milestone 1 or 2 speaks protocol 1: it still opens, it has no
// session, and it is rebuilt once its window closes. Bugs that fail it: the
// version check refusing v:1, or Reseal never being asked.
func TestVersion1HelloIsServedAndResealedAfterItCloses(t *testing.T) {
	f := startSocket(t)
	bridged := false
	f.srv.Bridge = func(r Record, pid int, send func(Frame) bool) Session {
		bridged = true
		return &fakeSession{}
	}
	resealed := make(chan Record, 1)
	f.srv.Reseal = func(r Record) { resealed <- r }
	conn, _, launch := f.dialHello(t, hello(f.record.ID))
	if launch.Type != "launch" {
		t.Fatalf("hello = %+v", launch)
	}
	if bridged {
		t.Fatal("Bridge was called for a protocol 1 launcher")
	}
	io.WriteString(conn, `{"type":"call","id":"1.1","power":"ai","method":"available"}`+"\n")
	select {
	case r := <-resealed:
		t.Fatalf("resealed %s while its window was open", r.Name)
	case <-time.After(100 * time.Millisecond):
	}
	conn.Close()
	select {
	case r := <-resealed:
		if r.ID != f.record.ID {
			t.Fatalf("resealed %+v", r)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("Reseal was never asked")
	}
}

// A hello from a newer Hyperclay Desktop is refused, not half-served.
func TestHelloAboveVersion3IsRefused(t *testing.T) {
	f := startSocket(t)
	launch, _ := f.ask(t, `{"type":"hello","v":4,"id":"`+f.record.ID+`"}`)
	if launch.Type != "refuse" || launch.Code != RefuseFailed {
		t.Fatalf("hello = %+v", launch)
	}
}

// A write through the bridge carries a file whole. Bug that fails it: the read
// loop keeps milestone 2's ReadSlice, which fails past 4 KiB.
func TestALongFrameArrivesWhole(t *testing.T) {
	f := startSocket(t)
	sess := &fakeSession{}
	f.srv.Bridge = func(r Record, pid int, send func(Frame) bool) Session { return sess }
	_, _, launch := f.dialHello(t, `{"type":"hello","v":3,"id":"`+f.record.ID+`"}`)
	if launch.Type != "launch" {
		t.Fatalf("hello = %+v", launch)
	}
	big := strings.Repeat("a", 1<<20)
	args, _ := json.Marshal(map[string]string{"text": big})
	line, _ := json.Marshal(Frame{Type: "call", ID: "1.1", Power: "files", Method: "writeText", Args: args})
	conn, _, _ := f.dialHello(t, `{"type":"hello","v":3,"id":"`+f.record.ID+`"}`)
	if _, err := conn.Write(append(line, '\n')); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(5 * time.Second)
	for len(sess.got()) < 1 && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}
	frames := sess.got()
	if len(frames) != 1 {
		t.Fatalf("session frames = %d", len(frames))
	}
	var got map[string]string
	if err := json.Unmarshal(frames[0].Args, &got); err != nil {
		t.Fatal(err)
	}
	if got["text"] != big {
		t.Fatalf("args carried %d bytes, want %d", len(got["text"]), len(big))
	}
}

// A line past MaxFrame closes the connection and the session with it.
func TestAFrameOverTheLimitClosesTheConnection(t *testing.T) {
	f := startSocket(t)
	sess := &fakeSession{}
	f.srv.Bridge = func(r Record, pid int, send func(Frame) bool) Session { return sess }
	conn, _, launch := f.dialHello(t, `{"type":"hello","v":3,"id":"`+f.record.ID+`"}`)
	if launch.Type != "launch" {
		t.Fatalf("hello = %+v", launch)
	}
	conn.SetWriteDeadline(time.Now().Add(20 * time.Second))
	chunk := make([]byte, 1<<20)
	for i := range chunk {
		chunk[i] = 'a'
	}
	left := MaxFrame + 8192
	for left > 0 {
		n := len(chunk)
		if n > left {
			n = left
		}
		if _, err := conn.Write(chunk[:n]); err != nil {
			break
		}
		left -= n
	}
	conn.SetReadDeadline(time.Now().Add(10 * time.Second))
	if _, err := conn.Read(make([]byte, 1)); err == nil {
		t.Fatal("the connection stayed open past MaxFrame")
	}
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		sess.mu.Lock()
		closes := sess.closes
		sess.mu.Unlock()
		if closes > 0 {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatal("the session's Close did not run")
}

// A launcher from milestone 7a speaks protocol 2: it still opens, it has no
// session, and it is rebuilt once its window closes, so the 22 MiB ask and the
// pick message reach it. Bugs that fail it: ProtocolVersion left at 2 while the
// launcher says 3 (a v2 launcher would then get a bridge session), or Reseal
// never being asked for the older protocol.
func TestVersion2HelloIsServedAndResealedAfterItCloses(t *testing.T) {
	f := startSocket(t)
	bridged := false
	f.srv.Bridge = func(r Record, pid int, send func(Frame) bool) Session {
		bridged = true
		return &fakeSession{}
	}
	resealed := make(chan Record, 1)
	f.srv.Reseal = func(r Record) { resealed <- r }
	conn, _, launch := f.dialHello(t, helloAt(2, f.record.ID))
	if launch.Type != "launch" {
		t.Fatalf("hello = %+v", launch)
	}
	if bridged {
		t.Fatal("Bridge was called for a protocol 2 launcher")
	}
	io.WriteString(conn, `{"type":"call","id":"1.1","power":"ai","method":"available"}`+"\n")
	select {
	case r := <-resealed:
		t.Fatalf("resealed %s while its window was open", r.Name)
	case <-time.After(100 * time.Millisecond):
	}
	conn.Close()
	select {
	case r := <-resealed:
		if r.ID != f.record.ID {
			t.Fatalf("resealed %+v", r)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("Reseal was never asked")
	}
}

// A Mac bundle that holds a full copy of the window program (Loader 0) speaks
// protocol 3 and is rebuilt with the loader once its window closes, so an app
// that was open while Hyperclay Desktop started is not missed; a loader bundle is never
// rebuilt. Bugs that fail it: resealing on the protocol alone (the old bundle
// keeps its window copy until the next start), or resealing every bundle.
func TestAnOldFullBundleIsResealedAfterItCloses(t *testing.T) {
	for _, tc := range []struct {
		name   string
		loader int
		want   bool
	}{{"full copy", 0, true}, {"loader", LoaderVersion, false}} {
		t.Run(tc.name, func(t *testing.T) {
			f := startSocket(t)
			f.record.Loader = tc.loader
			if err := f.srv.Store.Put(f.record); err != nil {
				t.Fatal(err)
			}
			f.srv.Bridge = func(r Record, pid int, send func(Frame) bool) Session { return &fakeSession{} }
			resealed := make(chan Record, 1)
			f.srv.Reseal = func(r Record) { resealed <- r }
			conn, _, launch := f.dialHello(t, helloAt(ProtocolVersion, f.record.ID))
			if launch.Type != "launch" {
				t.Fatalf("hello = %+v", launch)
			}
			conn.Close()
			select {
			case r := <-resealed:
				if !tc.want {
					t.Fatalf("resealed %s, which already holds the loader", r.Name)
				}
				if r.ID != f.record.ID {
					t.Fatalf("resealed %+v", r)
				}
			case <-time.After(500 * time.Millisecond):
				if tc.want {
					t.Fatal("the full bundle was not resealed after its window closed")
				}
			}
		})
	}
}

// TestMovedFrameAndRevealOpenUseCurrentRecord: a launched connection is tracked
// before its launch reply arrives on the wire, Moved sends both the address
// path and the file path on disk, and reveal / open look up the current record
// in the store rather than the stale launch copy. Bugs that fail it: replying
// before storing the connection in conns, omitting file from Moved, or passing
// the launch-time record to Reveal and OpenURL after a rename.
func TestMovedFrameAndRevealOpenUseCurrentRecord(t *testing.T) {
	store, err := OpenStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	id := NewID()
	rec := Record{ID: id, Name: "Notes", DocumentPath: "/Users/x/old.htmlclay", InstalledAt: time.Now().UTC()}
	if err := store.Put(rec); err != nil {
		t.Fatal(err)
	}
	revealed := make(chan Record, 1)
	opened := make(chan Record, 1)
	srv := &Server{
		Store: store,
		Resolve: func(r Record) Launch {
			return Launch{Type: "launch", URL: "http://127.0.0.1:1212/old.htmlclay", Origin: "http://127.0.0.1:1212", Path: r.DocumentPath, Title: r.Name}
		},
		Logger:  log.New(io.Discard, "", 0),
		Reveal:  func(r Record) { revealed <- r },
		OpenURL: func(r Record, _ string) { opened <- r },
	}
	clientConn, serverConn := net.Pipe()
	t.Cleanup(func() { clientConn.Close() })
	go srv.ServeChild(serverConn, id, "secret-1")

	go func() {
		_, _ = io.WriteString(clientConn, `{"type":"hello","v":3,"id":"`+id+`","pid":77,"secret":"secret-1"}`+"\n")
	}()
	reader := bufio.NewReader(clientConn)
	line, err := reader.ReadString('\n')
	if err != nil {
		t.Fatal(err)
	}
	var launch Launch
	if err := json.Unmarshal([]byte(line), &launch); err != nil || launch.Type != "launch" {
		t.Fatalf("hello = %s (%v)", line, err)
	}
	// Immediately after reading launch, the connection must already be tracked.
	if !srv.Running(id) {
		t.Fatal("connection was not tracked in conns when launch arrived")
	}

	frames := make(chan Frame, 4)
	go func() {
		for {
			text, rerr := reader.ReadString('\n')
			if rerr != nil {
				return
			}
			var f Frame
			if json.Unmarshal([]byte(text), &f) == nil {
				frames <- f
			}
		}
	}()

	if _, err := store.Update(id, func(r *Record) {
		r.DocumentPath = "/Users/x/renamed.htmlclay"
	}); err != nil {
		t.Fatal(err)
	}
	if !srv.Moved(id, "/renamed.htmlclay", "/Users/x/renamed.htmlclay") {
		t.Fatal("Moved reported the window was not running")
	}
	var gotMoved Frame
	select {
	case gotMoved = <-frames:
	case <-time.After(3 * time.Second):
		t.Fatal("Moved frame never arrived")
	}
	if gotMoved.Type != "moved" || gotMoved.Path != "/renamed.htmlclay" || gotMoved.File != "/Users/x/renamed.htmlclay" {
		t.Fatalf("moved frame = %+v", gotMoved)
	}

	if _, err := io.WriteString(clientConn, `{"type":"reveal"}`+"\n"+`{"type":"open","url":"https://example.com"}`+"\n"); err != nil {
		t.Fatal(err)
	}
	select {
	case r := <-revealed:
		if r.DocumentPath != "/Users/x/renamed.htmlclay" {
			t.Fatalf("Reveal got path %q, want /Users/x/renamed.htmlclay", r.DocumentPath)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("Reveal did not run")
	}
	select {
	case r := <-opened:
		if r.DocumentPath != "/Users/x/renamed.htmlclay" {
			t.Fatalf("OpenURL got path %q, want /Users/x/renamed.htmlclay", r.DocumentPath)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("OpenURL did not run")
	}
}
