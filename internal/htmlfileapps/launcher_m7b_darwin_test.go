//go:build darwin

package htmlfileapps

import (
	"encoding/base64"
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
	"sync/atomic"
	"testing"
	"time"

	"github.com/panphora/htmlclay/internal/procsweep"
)

// m7bProbeC is the C program the test runs through the worker: it prints the
// process macOS holds responsible for its reads, then a line every 200 ms, so
// the test sees both who it is and that its output streams.
const m7bProbeC = `#include <stdio.h>
#include <unistd.h>

extern int responsibility_get_pid_responsible_for_pid(int pid);

int main(void) {
    printf("self pid=%d responsible=%d\n", getpid(), responsibility_get_pid_responsible_for_pid(getpid()));
    fflush(stdout);
    for (int i = 0; i < 200; i++) {
        printf("tick %d\n", i);
        fflush(stdout);
        usleep(200000);
    }
    return 0;
}
`

// m7bSession is the host side of one launcher window: the worker's lines go to
// the test, and nothing asks the page anything.
type m7bSession struct {
	pid     int
	send    func(Frame) bool
	results chan map[string]any
}

func (s *m7bSession) Frame(f Frame) {
	switch f.Type {
	case "worker":
		if f.Name == "gone" {
			s.results <- map[string]any{"gone": true}
			return
		}
		var r map[string]any
		if json.Unmarshal(f.Data, &r) == nil {
			s.results <- r
		}
	}
}

func (s *m7bSession) Close() {}

func (s *m7bSession) op(t *testing.T, op map[string]any) {
	t.Helper()
	data, _ := json.Marshal(op)
	if !s.send(Frame{Type: "worker", Data: data}) {
		t.Fatalf("the launcher is gone; could not send %v", op)
	}
}

func (s *m7bSession) await(t *testing.T, id string, done bool) map[string]any {
	t.Helper()
	deadline := time.After(20 * time.Second)
	for {
		select {
		case r := <-s.results:
			if r["gone"] == true {
				t.Fatalf("the worker went away while waiting for %s", id)
			}
			if r["id"] == id && (r["done"] == true) == done {
				return r
			}
		case <-deadline:
			t.Fatalf("no worker line for %s (done=%v) in 20s", id, done)
		}
	}
}

// TestAProcessTheWorkerStartsIsTheApps keeps spike 1's proof: a process the
// app's worker starts reports the launcher, not the test, as the process macOS
// holds responsible for what it reads, its output streams while it runs, and a
// kill op leaves nothing behind. No real agent runs here, and the probe reads
// no guarded folder.
//
// Run: swift build --product HTMLFileAppLoader and --product HTMLFileAppHost (in macos), then
// HTMLFILEAPPS_LAUNCHER=$PWD/macos/.build/debug/HTMLFileAppLoader HTMLFILEAPPS_WINDOW_LIBRARY=$PWD/macos/.build/debug/libHTMLFileAppHost.dylib HTMLFILEAPP_TEST_SIGN_IDENTITY="Developer ID Application: <name> (<team>)" go test ./internal/htmlfileapps -run TestAProcessTheWorkerStartsIsTheApps -count=1
func TestAProcessTheWorkerStartsIsTheApps(t *testing.T) {
	template, standIn := loaderTestHost(t)
	marker := fmt.Sprintf("300.%09d", time.Now().UnixNano()%1_000_000_000)
	t.Setenv(procsweep.TestMarkerEnv, marker)

	config, err := os.MkdirTemp("/tmp", "htmlfileapps-m7b-"+marker+"-")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(config)
	if config, err = filepath.EvalSymlinks(config); err != nil {
		t.Fatal(err)
	}
	host := filepath.Join(config, "bin", "htmlclay-host")
	if out, err := exec.Command("go", "build", "-o", host, "github.com/panphora/htmlclay/cmd/htmlclay").CombinedOutput(); err != nil {
		t.Fatalf("building the host: %v\n%s", err, out)
	}

	probeSource := filepath.Join(config, "probe.c")
	if err := os.WriteFile(probeSource, []byte(m7bProbeC), 0o644); err != nil {
		t.Fatal(err)
	}
	probe := filepath.Join(config, "probe")
	if out, err := exec.Command("xcrun", "clang", "-o", probe, probeSource).CombinedOutput(); err != nil {
		t.Fatalf("building the probe: %v\n%s", err, out)
	}
	t.Cleanup(func() { exec.Command("/usr/bin/pkill", "-9", "-f", probe).Run() })

	web, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer web.Close()
	go http.Serve(web, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, "<!doctype html><title>M7B</title><p>probe</p>")
	}))
	port := web.Addr().(*net.TCPAddr).Port
	origin := fmt.Sprintf("http://m7b.localhost:%d", port)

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
		ID: id, Name: "M7B Worker", HostBundleID: standIn.HostBundleID, HostAppPath: standIn.HostAppPath, TeamID: standIn.TeamID, SocketPath: sock, OwnerUID: strconv.Itoa(os.Getuid()),
	}, testICNS(t))
	if err != nil {
		t.Fatal(err)
	}
	if err := store.Put(Record{ID: id, Name: "M7B Worker", DocumentPath: "/tmp/m7b.html", LauncherPath: seal.LauncherPath, CDHash: seal.CDHash}); err != nil {
		t.Fatal(err)
	}
	sessions := make(chan *m7bSession, 2)
	srv := &Server{
		Store:  store,
		Verify: func(c net.Conn, want string) error { return VerifyPeer(c, want) },
		Resolve: func(r Record) Launch {
			return Launch{Type: "launch", URL: origin + "/m7b.html", Origin: origin, Path: "/m7b.html", Title: r.Name, Worker: host}
		},
		Bridge: func(r Record, pid int, send func(Frame) bool) Session {
			s := &m7bSession{pid: pid, send: send, results: make(chan map[string]any, 256)}
			sessions <- s
			return s
		},
		Logger: log.New(os.Stderr, "", 0),
	}
	go srv.Serve(ln)
	t.Cleanup(func() {
		exec.Command("/usr/bin/pkill", "-9", "-f", seal.LauncherPath+"/Contents/MacOS/").Run()
		exec.Command(lsregister, "-u", seal.LauncherPath).Run()
	})

	if out, err := exec.Command("/usr/bin/open", "-n", "-g", "--env", procsweep.TestMarkerEnv+"="+marker, seal.LauncherPath).CombinedOutput(); err != nil {
		t.Fatalf("open: %v: %s", err, out)
	}
	var s *m7bSession
	select {
	case s = <-sessions:
	case <-time.After(25 * time.Second):
		t.Fatal("the launcher never said hello")
	}
	launcher := s.pid

	var self atomic.Value
	s.op(t, map[string]any{"id": "run-1", "op": "exec", "exec": map[string]any{
		"argv": []string{probe}, "dir": config, "env": []string{"PATH=/usr/bin:/bin"}, "stream": true,
	}})
	deadline := time.Now().Add(20 * time.Second)
	var lines, ticks int
	for lines == 0 || ticks == 0 {
		var r map[string]any
		select {
		case r = <-s.results:
		case <-time.After(time.Until(deadline)):
			t.Fatalf("the probe printed %d self lines and %d ticks in 20s", lines, ticks)
		}
		if r["gone"] == true {
			t.Fatal("the worker went away while the probe ran")
		}
		// JSON carries the worker's []byte chunk as base64.
		encoded, _ := r["chunk"].(string)
		chunk, _ := base64.StdEncoding.DecodeString(encoded)
		for _, line := range strings.Split(string(chunk), "\n") {
			if strings.HasPrefix(line, "self ") {
				self.Store(line)
				lines++
			}
			if strings.HasPrefix(line, "tick ") {
				ticks++
			}
		}
		if r["done"] == true {
			break
		}
	}
	line, _ := self.Load().(string)
	if line == "" {
		t.Fatalf("the probe never named its responsible process; saw %q", line)
	}
	var pid, responsible int
	if _, err := fmt.Sscanf(line, "self pid=%d responsible=%d", &pid, &responsible); err != nil {
		t.Fatalf("the probe's line %q: %v", line, err)
	}
	t.Logf("probe %d, responsible %d, launcher %d, test %d", pid, responsible, launcher, os.Getpid())
	if responsible != launcher {
		t.Fatalf("the probe's responsible process is %d, want the launcher %d (the test is %d)", responsible, launcher, os.Getpid())
	}
	if responsible == os.Getpid() {
		t.Fatal("macOS judges the probe's reads as the test's, not the app's")
	}

	s.op(t, map[string]any{"id": "kill-1", "op": "kill", "kill": map[string]any{"run": "run-1", "end": "stopped"}})
	s.await(t, "kill-1", true)
	gone := make(chan struct{})
	go func() {
		defer close(gone)
		for deadline := time.Now().Add(10 * time.Second); time.Now().Before(deadline); time.Sleep(100 * time.Millisecond) {
			if out, err := exec.Command("pgrep", "-f", probe).Output(); err != nil || len(strings.TrimSpace(string(out))) == 0 {
				return
			}
		}
	}()
	select {
	case <-gone:
	case <-time.After(11 * time.Second):
		t.Fatal("the probe outlived its kill op")
	}
	if out, err := exec.Command("pgrep", "-f", probe).Output(); err == nil && len(strings.TrimSpace(string(out))) > 0 {
		t.Fatalf("the probe still runs after the kill: %s", out)
	}
}
