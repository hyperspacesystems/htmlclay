package main

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/panphora/htmlclay/internal/appcore"
	"github.com/panphora/htmlclay/internal/htmlfileapps"
	"github.com/panphora/htmlclay/internal/update"
)

// appWindowsHost gives a an app window host with one installed app. Its
// launcher sits in a folder that is not there (an unmounted disk), so the
// launcher sweep a snapshot starts keeps the app.
func appWindowsHost(t *testing.T, a *app) htmlfileapps.Record {
	t.Helper()
	store, err := htmlfileapps.OpenStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	rec := htmlfileapps.Record{ID: htmlfileapps.NewID(), Name: "Notes", DocumentPath: filepath.Join(t.TempDir(), "notes.html"),
		LauncherPath: filepath.Join(t.TempDir(), "unmounted", "Notes.app"), InstalledAt: time.Now().UTC()}
	if err := store.Put(rec); err != nil {
		t.Fatal(err)
	}
	grants, err := htmlfileapps.OpenGrants(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	server := &htmlfileapps.Server{Store: store, Logger: a.rt.logger,
		Resolve: func(htmlfileapps.Record) htmlfileapps.Launch {
			return htmlfileapps.Launch{Type: "launch", URL: "http://127.0.0.1:9/notes.html"}
		}}
	a.htmlFileApps = &htmlFileAppsHost{store: store, grants: grants, server: server, children: map[string]*appChild{}}
	return rec
}

func saveFromWindow(base string) int {
	resp, err := http.Post(base+"/_/save/tok", "text/plain", strings.NewReader("last edit"))
	if err != nil {
		return 0
	}
	resp.Body.Close()
	return resp.StatusCode
}

// startWindowProcess is an app window on Windows and Linux: a process Hyperclay
// Desktop started, which saves once as Hyperclay Desktop ends it and then leaves the
// host's list, as watchAppChild does. Each save's status goes on saves.
func startWindowProcess(t *testing.T, a *app, id, base string, saves chan<- int) {
	d := a.htmlFileApps
	mine, theirs := net.Pipe()
	child := &appChild{id: id, conn: mine, done: make(chan struct{})}
	d.childMu.Lock()
	d.children[id] = child
	d.childMu.Unlock()
	go func() {
		io.Copy(io.Discard, theirs)
		saves <- saveFromWindow(base)
		d.childMu.Lock()
		delete(d.children, id)
		d.childMu.Unlock()
		close(child.done)
	}()
}

// connectMacWindow is an app window on a Mac: its own launcher, connected to
// Hyperclay Desktop's socket, which saves when Hyperclay Desktop asks it to and stays open.
// Each save's status goes on saves.
func connectMacWindow(t *testing.T, a *app, id, base string, saves chan<- int) {
	t.Helper()
	host, window := net.Pipe()
	t.Cleanup(func() { window.Close() })
	go a.htmlFileApps.server.ServeChild(host, id, "secret")
	hello, _ := json.Marshal(htmlfileapps.Hello{Type: "hello", V: htmlfileapps.ProtocolVersion, ID: id, Secret: "secret"})
	if _, err := window.Write(append(hello, '\n')); err != nil {
		t.Fatal(err)
	}
	r := bufio.NewReader(window)
	if _, err := r.ReadBytes('\n'); err != nil {
		t.Fatal(err)
	}
	go func() {
		for {
			line, err := r.ReadBytes('\n')
			if err != nil {
				return
			}
			var m htmlfileapps.Message
			if json.Unmarshal(line, &m) != nil || m.Type != "push" || m.Name != "flush" {
				continue
			}
			code := saveFromWindow(base)
			saves <- code
			answer, _ := json.Marshal(htmlfileapps.Message{Type: "flushed", OK: code == http.StatusOK})
			window.Write(append(answer, '\n'))
		}
	}()
	waitFor(t, "the Mac app window to connect", func() bool { return a.htmlFileApps.server.Running(id) })
}

// Every restart closes writes before it quits, so each app window's last save
// must land first. A window process on Windows and Linux saves as Hyperclay Desktop
// ends it; a Mac window saves only when asked, because it stays open. Bugs for
// the planted checks: a restart path that never calls
// saveAppWindowsBeforeRestart (update, port change, Mac update), or one that
// only ends window processes, which a Mac never has, so the Mac update that
// skips the unsaved question closes writes with the window's edits unsaved.
func TestRestartLetsAppWindowsSaveFirst(t *testing.T) {
	cases := []struct {
		name    string
		app     func(t *testing.T) *app
		window  func(t *testing.T, a *app, id, base string, saves chan<- int)
		restart func(t *testing.T, a *app)
	}{
		{"update", func(t *testing.T) *app { a, _ := updateTestApp(t); return a }, startWindowProcess,
			func(t *testing.T, a *app) {
				if err := a.restartForUpdate(version, func(string) error { return nil }); err != nil {
					t.Fatalf("restartForUpdate = %v", err)
				}
			}},
		{"port change", func(t *testing.T) *app { return newTestAppWithConfigDir(t, t.TempDir(), t.TempDir()) }, startWindowProcess,
			func(t *testing.T, a *app) {
				a.rt.restartHost = func() {}
				if refusal := a.runEffect(context.Background(), appcore.Effect{Type: "host.setPort", Port: freeLoopbackPort(t)}); refusal != nil {
					t.Fatalf("host.setPort = %+v", refusal)
				}
			}},
		{"Mac update with nothing asked first", func(t *testing.T) *app { a, _ := shellUpdateTestApp(t); return a }, connectMacWindow,
			func(t *testing.T, a *app) {
				beginSparkle = func(string, update.SparkleParams) (*update.State, error) { return &update.State{Txid: "tx1"}, nil }
				if answer := a.prepareShellUpdate("9.9.9", os.Getppid(), false, true); answer != "prepared tx1" {
					t.Fatalf("update-prepare = %q, want prepared tx1", answer)
				}
			}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			a := c.app(t)
			base := writeServer(t, a, func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(http.StatusOK) })
			rec := appWindowsHost(t, a)
			saves := make(chan int, 4)
			c.window(t, a, rec.ID, base, saves)

			c.restart(t, a)
			select {
			case code := <-saves:
				if code != http.StatusOK {
					t.Fatalf("the window's last save got %d during the restart", code)
				}
			case <-time.After(time.Second):
				t.Fatal("the restart closed writes without the app window saving first")
			}
		})
	}
}

// A restart that does not happen opens again the app windows it ended, so a
// failed install leaves the person where they were. Bug for the planted check:
// cancelRestart reopening writes and nothing else, so the windows stay shut.
func TestCancelledRestartReopensAppWindows(t *testing.T) {
	a, _ := updateTestApp(t)
	base := writeServer(t, a, func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(http.StatusOK) })
	rec := appWindowsHost(t, a)
	startWindowProcess(t, a, rec.ID, base, make(chan int, 4))
	reopened := make(chan struct{}, 1)
	saved := appWindowExecutable
	appWindowExecutable = func() (string, error) {
		select {
		case reopened <- struct{}{}:
		default:
		}
		return "", errors.New("no window process in this test")
	}
	t.Cleanup(func() { appWindowExecutable = saved })

	if err := a.restartForUpdate(version, func(string) error { return errors.New("the install failed") }); err == nil {
		t.Fatal("restartForUpdate succeeded with a failed install")
	}
	select {
	case <-reopened:
	default:
		t.Fatal("a cancelled update left the app window it ended shut")
	}
}

// A restart ends the app windows twice: before it closes writes, and again as
// Hyperclay Desktop quits. The second call must not wait again on a window that stayed
// open, and must keep the windows the first call listed for reopening. Bugs for
// the planted checks: endAppWindows taking every window each time (a second
// three-second wait), or writing only its own list (the first window does not
// come back after the update).
func TestRestartEndsEachAppWindowOnce(t *testing.T) {
	a, _ := updateTestApp(t)
	base := writeServer(t, a, func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(http.StatusOK) })
	rec := appWindowsHost(t, a)
	a.updating.Store(true)
	saves := make(chan int, 4)
	startWindowProcess(t, a, rec.ID, base, saves)
	stays, _ := net.Pipe()
	d := a.htmlFileApps
	d.childMu.Lock()
	d.children["stays"] = &appChild{id: "stays", conn: stays, done: make(chan struct{})}
	d.childMu.Unlock()

	a.endAppWindows()
	startWindowProcess(t, a, "opened-during-restart", base, saves)
	start := time.Now()
	a.endAppWindows()
	if waited := time.Since(start); waited > appEndWait/2 {
		t.Fatalf("the second end waited %v again on a window that stayed open", waited)
	}
	data, err := os.ReadFile(reopenAppsPath(a.rt.configDir))
	if err != nil {
		t.Fatal(err)
	}
	var ids []string
	if err := json.Unmarshal(data, &ids); err != nil {
		t.Fatal(err)
	}
	if !slices.Contains(ids, rec.ID) || !slices.Contains(ids, "opened-during-restart") {
		t.Fatalf("reopen list = %v, want both %s and opened-during-restart", ids, rec.ID)
	}
}

// An app's window starts again when what its launch sets changes: a claim, or
// the danger switch. A window takes its owner, its reach and its WebRTC
// setting when it starts, so Hyperclay Desktop closes it (it saves first) and opens
// the app again, on a Mac too. Bugs that fail it: a Mac window that only
// reloads, so a claimed or danger-switched window keeps WebRTC off and its
// network limit (A1); a window process reloaded in place (in the Windows VM
// pass its fetches to a local service hung until it was reopened); or opening
// the app again before the old window, or the Mac launcher's process, is gone.
func TestAnAppWindowStartsAgainWhenItsLaunchChanges(t *testing.T) {
	a, _ := updateTestApp(t)
	rec := appWindowsHost(t, a)
	d := a.htmlFileApps
	var mu sync.Mutex
	var frames []string
	sent := func() []string { mu.Lock(); defer mu.Unlock(); return slices.Clone(frames) }
	record := func(f htmlfileapps.Frame) bool {
		mu.Lock()
		frames = append(frames, f.Type+":"+f.Name)
		mu.Unlock()
		return true
	}
	var alive atomic.Bool
	opened := make(chan bool, 1)
	prevOpen, prevAlive := openAppWith, launcherAlive
	launcherAlive = func(pid int) bool { return pid == 4242 && alive.Load() }
	openAppWith = func(a *app, r htmlfileapps.Record) error {
		d.childMu.Lock()
		closed := d.children[r.ID] == nil
		d.childMu.Unlock()
		_, open := d.sessions.Load(r.ID)
		opened <- closed && !open
		return nil
	}
	t.Cleanup(func() { openAppWith, launcherAlive = prevOpen, prevAlive })

	t.Run("a Mac launcher", func(t *testing.T) {
		s := &appSession{a: a, id: rec.ID, pid: 4242, send: record}
		d.sessions.Store(rec.ID, s)
		alive.Store(true)
		a.reopenAppWindow(rec, "a test")
		waitFor(t, "Quit to reach the launcher", func() bool { return slices.Equal(sent(), []string{"push:quit"}) })
		s.Close()
		select {
		case <-opened:
			t.Fatal("the app opened again while its launcher was still running")
		case <-time.After(100 * time.Millisecond):
		}
		alive.Store(false)
		select {
		case gone := <-opened:
			if !gone {
				t.Fatal("the app opened again while its window was still listed")
			}
		case <-time.After(5 * time.Second):
			t.Fatal("the app did not open again after its launcher ended")
		}
	})

	t.Run("a window process", func(t *testing.T) {
		mu.Lock()
		frames = nil
		mu.Unlock()
		d.sessions.Store(rec.ID, &appSession{a: a, id: rec.ID, send: record})
		child := &appChild{id: rec.ID, done: make(chan struct{})}
		d.childMu.Lock()
		d.children[rec.ID] = child
		d.childMu.Unlock()
		a.reopenAppWindow(rec, "a test")
		waitFor(t, "Quit to reach the window process", func() bool { return slices.Equal(sent(), []string{"push:quit"}) })
		select {
		case <-opened:
			t.Fatal("the app opened again while its window was still open")
		case <-time.After(100 * time.Millisecond):
		}
		d.childMu.Lock()
		delete(d.children, rec.ID)
		d.childMu.Unlock()
		d.sessions.Delete(rec.ID)
		close(child.done)
		select {
		case gone := <-opened:
			if !gone {
				t.Fatal("the app opened again while its window was still listed")
			}
		case <-time.After(5 * time.Second):
			t.Fatal("the app did not open again after its window closed")
		}
	})

	t.Run("two reopen calls for one window", func(t *testing.T) {
		mu.Lock()
		frames = nil
		mu.Unlock()
		d.sessions.Store(rec.ID, &appSession{a: a, id: rec.ID, send: record})
		child := &appChild{id: rec.ID, done: make(chan struct{})}
		d.childMu.Lock()
		d.children[rec.ID] = child
		d.childMu.Unlock()
		a.reopenAppWindow(rec, "a test")
		a.reopenAppWindow(rec, "a test")
		waitFor(t, "Quit to reach the window process", func() bool { return slices.Equal(sent(), []string{"push:quit"}) })
		time.Sleep(50 * time.Millisecond)
		if got := sent(); !slices.Equal(got, []string{"push:quit"}) {
			t.Fatalf("two reopen calls sent %v, want one Quit", got)
		}
		d.childMu.Lock()
		delete(d.children, rec.ID)
		d.childMu.Unlock()
		d.sessions.Delete(rec.ID)
		close(child.done)
		select {
		case gone := <-opened:
			if !gone {
				t.Fatal("the app opened again while its window was still listed")
			}
		case <-time.After(5 * time.Second):
			t.Fatal("the app did not open again after its window closed")
		}
		select {
		case <-opened:
			t.Fatal("the app opened again twice")
		case <-time.After(200 * time.Millisecond):
		}
	})

	t.Run("closing Hyperclay Desktop while the window closes", func(t *testing.T) {
		mu.Lock()
		frames = nil
		mu.Unlock()
		d.closing.Store(true)
		t.Cleanup(func() { d.closing.Store(false) })
		d.sessions.Store(rec.ID, &appSession{a: a, id: rec.ID, send: record})
		child := &appChild{id: rec.ID, done: make(chan struct{})}
		d.childMu.Lock()
		d.children[rec.ID] = child
		d.childMu.Unlock()
		a.reopenAppWindow(rec, "a test")
		waitFor(t, "Quit to reach the window process", func() bool { return slices.Equal(sent(), []string{"push:quit"}) })
		d.childMu.Lock()
		delete(d.children, rec.ID)
		d.childMu.Unlock()
		d.sessions.Delete(rec.ID)
		close(child.done)
		select {
		case <-opened:
			t.Fatal("the app opened again while Hyperclay Desktop was closing")
		case <-time.After(200 * time.Millisecond):
		}
	})

	t.Run("an app removed from the store while waiting", func(t *testing.T) {
		mu.Lock()
		frames = nil
		mu.Unlock()
		d.sessions.Store(rec.ID, &appSession{a: a, id: rec.ID, send: record})
		child := &appChild{id: rec.ID, done: make(chan struct{})}
		d.childMu.Lock()
		d.children[rec.ID] = child
		d.childMu.Unlock()
		a.reopenAppWindow(rec, "a test")
		waitFor(t, "Quit to reach the window process", func() bool { return slices.Equal(sent(), []string{"push:quit"}) })
		if err := d.store.Remove(rec.ID); err != nil {
			t.Fatalf("removing the app: %v", err)
		}
		d.childMu.Lock()
		delete(d.children, rec.ID)
		d.childMu.Unlock()
		d.sessions.Delete(rec.ID)
		close(child.done)
		select {
		case <-opened:
			t.Fatal("the app opened again after it was removed")
		case <-time.After(200 * time.Millisecond):
		}
	})
}
