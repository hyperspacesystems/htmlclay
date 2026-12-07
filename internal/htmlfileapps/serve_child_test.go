package htmlfileapps

import (
	"bufio"
	"encoding/json"
	"errors"
	"io"
	"log"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"
)

// childRig is one installed app and one window process talking over io.Pipe,
// as HTML Clay and a window it started do over the window's standard pipes.
type childRig struct {
	srv    *Server
	record Record
	in     *io.PipeWriter // the window's standard output
	out    *bufio.Reader  // the window's standard input
	done   chan struct{}
	mu     sync.Mutex
	asked  []string
}

func startChild(t *testing.T, secret string) *childRig {
	t.Helper()
	dir := t.TempDir()
	store, err := OpenStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	rec := Record{ID: NewID(), Name: "Notes", DocumentPath: "/home/sam/notes.htmlclay", LauncherPath: filepath.Join(dir, "x.desktop")}
	if err := store.Put(rec); err != nil {
		t.Fatal(err)
	}
	rig := &childRig{record: rec, done: make(chan struct{})}
	rig.srv = &Server{
		Store: store,
		Resolve: func(r Record) Launch {
			return Launch{Type: "launch", URL: "http://htmlclay1.localhost:1212/notes.htmlclay", Origin: "http://htmlclay1.localhost:1212", Path: r.DocumentPath, Title: r.Name}
		},
		Logger:  log.New(io.Discard, "", 0),
		OpenURL: func(r Record, u string) { rig.note("open " + r.ID + " " + u) },
		Reveal:  func(r Record) { rig.note("reveal " + r.ID) },
	}
	hostR, windowW := io.Pipe()
	windowR, hostW := io.Pipe()
	rig.in, rig.out = windowW, bufio.NewReader(windowR)
	go func() {
		defer close(rig.done)
		rig.srv.ServeChild(NewPipeConn(hostR, hostW, nil), rec.ID, secret)
	}()
	t.Cleanup(func() {
		windowW.Close()
		windowR.Close()
		<-rig.done
	})
	return rig
}

func (r *childRig) note(s string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.asked = append(r.asked, s)
}

func (r *childRig) notes() []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]string(nil), r.asked...)
}

func (r *childRig) say(t *testing.T, v any) {
	t.Helper()
	data, _ := json.Marshal(v)
	if _, err := r.in.Write(append(data, '\n')); err != nil {
		t.Fatalf("write: %v", err)
	}
}

// hear reads the host's next line, or fails after two seconds.
func (r *childRig) hear(t *testing.T) Frame {
	t.Helper()
	type got struct {
		line string
		err  error
	}
	ch := make(chan got, 1)
	go func() {
		line, err := r.out.ReadString('\n')
		ch <- got{line, err}
	}()
	select {
	case g := <-ch:
		if g.err != nil {
			t.Fatalf("no line: %v", g.err)
		}
		var f Frame
		if err := json.Unmarshal([]byte(g.line), &f); err != nil {
			t.Fatal(err)
		}
		return f
	case <-time.After(2 * time.Second):
		t.Fatal("the host said nothing")
		return Frame{}
	}
}

const childSecret = "5f1e0c3a9b7d2e4f6a8c0b1d3e5f7a9c5f1e0c3a9b7d2e4f6a8c0b1d3e5f7a9c"

// A window process that echoes its secret gets its launch. Bug that fails it:
// ServeChild calling Verify (no code signature on Linux) instead of checking
// the secret.
func TestAChildWithItsSecretGetsALaunch(t *testing.T) {
	r := startChild(t, childSecret)
	r.say(t, Hello{Type: "hello", V: ProtocolVersion, ID: r.record.ID, PID: 77, Secret: childSecret})
	if got := r.hear(t); got.Type != "launch" || got.URL == "" {
		t.Fatalf("hello answered %+v", got)
	}
}

// A wrong secret, another app's id, or an older protocol is refused as
// untrusted. Bug that fails it: comparing only the id.
func TestAChildWithoutItsSecretIsRefused(t *testing.T) {
	for _, h := range []func(id string) Hello{
		func(id string) Hello { return Hello{Type: "hello", V: ProtocolVersion, ID: id, Secret: "wrong"} },
		func(id string) Hello { return Hello{Type: "hello", V: ProtocolVersion, ID: id} },
		func(id string) Hello { return Hello{Type: "hello", V: 2, ID: id, Secret: childSecret} },
	} {
		r := startChild(t, childSecret)
		r.say(t, h(r.record.ID))
		if got := r.hear(t); got.Type != "refuse" || got.Code != RefuseUntrusted {
			t.Fatalf("answered %+v", got)
		}
	}
	other := startChild(t, childSecret)
	other.say(t, Hello{Type: "hello", V: ProtocolVersion, ID: NewID(), Secret: childSecret})
	if got := other.hear(t); got.Type != "refuse" || got.Code != RefuseUnknown {
		t.Fatalf("another id answered %+v", got)
	}
}

// open and reveal reach the host's hooks with the app's record, and push focus
// reaches the window. Bug that fails it: serve dropping the two new frames, or
// Focus sending to a connection the map does not name.
func TestChildOpenRevealAndFocus(t *testing.T) {
	r := startChild(t, childSecret)
	r.say(t, Hello{Type: "hello", V: ProtocolVersion, ID: r.record.ID, Secret: childSecret})
	r.hear(t)
	r.say(t, Frame{Type: "open", URL: "https://example.com/a"})
	r.say(t, Frame{Type: "reveal"})
	deadline := time.Now().Add(2 * time.Second)
	for len(r.notes()) < 2 && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}
	want := []string{"open " + r.record.ID + " https://example.com/a", "reveal " + r.record.ID}
	if got := r.notes(); len(got) != 2 || got[0] != want[0] || got[1] != want[1] {
		t.Fatalf("hooks saw %q", got)
	}
	focused := make(chan bool, 1)
	go func() { focused <- r.srv.Focus(r.record.ID, "tok-1") }()
	if got := r.hear(t); got.Type != "push" || got.Name != "focus" || got.Message != "tok-1" {
		t.Fatalf("focus arrived as %+v", got)
	}
	if !<-focused {
		t.Fatal("Focus found no running window")
	}
}

// A read deadline that passes ends the blocked read and calls onExpire once.
// Bug that fails it: a deadline that only records the time, which a pipe never
// honours, so the read blocks forever.
func TestAPipeConnDeadlineEndsTheRead(t *testing.T) {
	r, w := io.Pipe()
	expired := 0
	c := NewPipeConn(r, w, func() { expired++ })
	c.SetReadDeadline(time.Now().Add(20 * time.Millisecond))
	done := make(chan error, 1)
	go func() {
		_, err := c.Read(make([]byte, 8))
		done <- err
	}()
	select {
	case err := <-done:
		if !errors.Is(err, os.ErrDeadlineExceeded) {
			t.Fatalf("read ended with %v", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("the read never ended")
	}
	if expired != 1 {
		t.Fatalf("onExpire ran %d times", expired)
	}
}
