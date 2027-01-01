//go:build darwin && m4launcher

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
	"sync/atomic"
	"testing"
	"time"

	"github.com/panphora/htmlclay/internal/procsweep"
)

// m4Session is the host side of one real launcher window: it answers the
// page's setTitle calls (so the test sees the window's web content is alive)
// and hands every worker line to the test.
type m4Session struct {
	pid     int
	send    func(Frame) bool
	titles  atomic.Int32
	results chan m4Result
}

type m4Result struct {
	ID   string `json:"id"`
	PID  int    `json:"pid"`
	Done bool   `json:"done"`
	End  string `json:"end"`
	Code string `json:"code"`
	gone bool
}

func (s *m4Session) Frame(f Frame) {
	switch f.Type {
	case "call":
		if f.Power == "app" && f.Method == "setTitle" {
			s.titles.Add(1)
			s.send(Frame{Type: "reply", ID: f.ID, OK: true})
		}
	case "worker":
		if f.Name == "gone" {
			s.results <- m4Result{gone: true}
			return
		}
		var r m4Result
		if json.Unmarshal(f.Data, &r) == nil {
			s.results <- r
		}
	}
}

func (s *m4Session) Close() {}

func (s *m4Session) op(t *testing.T, op map[string]any) {
	t.Helper()
	data, _ := json.Marshal(op)
	if !s.send(Frame{Type: "worker", Data: data}) {
		t.Fatalf("the launcher is gone; could not send %v", op)
	}
}

// await returns the first worker line for id that matches done.
func (s *m4Session) await(t *testing.T, id string, done bool) m4Result {
	t.Helper()
	deadline := time.After(10 * time.Second)
	for {
		select {
		case r := <-s.results:
			if r.gone {
				t.Fatalf("the worker went away while waiting for %s", id)
			}
			if r.ID == id && r.Done == done {
				return r
			}
		case <-deadline:
			t.Fatalf("no worker line for %s (done=%v) in 10s", id, done)
		}
	}
}

// TestM4RealLauncher runs full access's process lifetime through a real
// launcher that Launch Services started, with Hyperclay Desktop's real worker: a
// command leaves three kinds of sleep (one in its group, one that left its
// session but kept the sentinel pipe, one daemon that closed every descriptor,
// which only the coalition rule finds). Stop leaves only the daemon; a reload's
// stop-all, a killed launcher, and the host's last layer after the launcher
// and worker both die each leave none, while the window's own WebKit helpers keep
// running. Every process a sweep could stop carries a test marker in its
// command line, and the sweeps refuse anything else.
//
// Run: swift build --product HTMLFileAppLoader and --product HTMLFileAppHost (in macos), then
// HTMLFILEAPPS_LAUNCHER=$PWD/macos/.build/debug/HTMLFileAppLoader HTMLFILEAPPS_WINDOW_LIBRARY=$PWD/macos/.build/debug/libHTMLFileAppHost.dylib HTMLFILEAPP_TEST_SIGN_IDENTITY="Developer ID Application: <name> (<team>)" go test -tags m4launcher ./internal/htmlfileapps -run TestM4RealLauncher -count=1 -v
// It shows a window in the background for a few seconds.
func TestM4RealLauncher(t *testing.T) {
	template, standIn := loaderTestHost(t)
	marker := fmt.Sprintf("300.%09d", time.Now().UnixNano()%1_000_000_000)
	t.Setenv(procsweep.TestMarkerEnv, marker)

	config, err := os.MkdirTemp("/tmp", "htmlfileapps-m4-"+marker+"-")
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
	script := filepath.Join(config, "cmd.sh")
	if err := os.WriteFile(script, []byte(m4Script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { exec.Command("/usr/bin/pkill", "-9", "-f", "/bin/sleep "+marker).Run() })

	var firstDest atomic.Value
	page := `<!doctype html><title>M4</title><script>
window.webkit.messageHandlers.clay.postMessage({id: "t1", power: "app", method: "setTitle", args: {title: "M4"}});
</script>`
	served := NewServed()
	nonce := served.Mint(Loaded{Path: "/m4.html", Hash: "abc", Can: []string{"full-access"}})
	web, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer web.Close()
	go http.Serve(web, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/m4.html" {
			http.NotFound(w, r)
			return
		}
		firstDest.CompareAndSwap(nil, "["+r.Header.Get("Sec-Fetch-Dest")+"]")
		w.Header().Set("X-Clay-Served", nonce)
		fmt.Fprint(w, page)
	}))
	port := web.Addr().(*net.TCPAddr).Port
	origin := fmt.Sprintf("http://m4.localhost:%d", port)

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
		ID: id, Name: "M4 Lifetime", HostBundleID: standIn.HostBundleID, HostAppPath: standIn.HostAppPath, TeamID: standIn.TeamID, SocketPath: sock, OwnerUID: strconv.Itoa(os.Getuid()),
	}, testICNS(t))
	if err != nil {
		t.Fatal(err)
	}
	if err := store.Put(Record{ID: id, Name: "M4 Lifetime", DocumentPath: "/tmp/m4.html", LauncherPath: seal.LauncherPath, CDHash: seal.CDHash}); err != nil {
		t.Fatal(err)
	}
	sessions := make(chan *m4Session, 4)
	srv := &Server{
		Store:  store,
		Verify: func(c net.Conn, want string) error { return VerifyPeer(c, want) },
		Resolve: func(r Record) Launch {
			return Launch{Type: "launch", URL: origin + "/m4.html", Origin: origin, Path: "/m4.html", Title: r.Name, Worker: host}
		},
		Bridge: func(r Record, pid int, send func(Frame) bool) Session {
			s := &m4Session{pid: pid, send: send, results: make(chan m4Result, 256)}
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

	open := func() *m4Session {
		t.Helper()
		if out, err := exec.Command("/usr/bin/open", "-n", "-g", "--env", procsweep.TestMarkerEnv+"="+marker, seal.LauncherPath).CombinedOutput(); err != nil {
			t.Fatalf("open: %v: %s", err, out)
		}
		var s *m4Session
		select {
		case s = <-sessions:
		case <-time.After(25 * time.Second):
			t.Fatal("the launcher never spoke protocol 2")
		}
		for i := 0; s.titles.Load() == 0; i++ {
			if i > 250 {
				t.Fatal("the launcher's page never called the bridge")
			}
			time.Sleep(100 * time.Millisecond)
		}
		return s
	}
	sleeps := func() []string { return pgrep("/bin/sleep " + marker) }
	// ps shows the worker under /tmp, not the resolved /private/tmp, so match
	// the folder's own name.
	workerPattern := filepath.Base(config) + "/bin/htmlclay-host --app-worker"
	waitSleeps := func(want int, why string) {
		t.Helper()
		for i := 0; ; i++ {
			got := sleeps()
			if len(got) == want {
				return
			}
			if i > 50 {
				t.Fatalf("%s: %d sleeps, want %d:\n%s", why, len(got), want, psLines(got))
			}
			time.Sleep(100 * time.Millisecond)
		}
	}
	run := func(s *m4Session, runID string, want int) {
		t.Helper()
		s.op(t, map[string]any{"id": runID, "op": "exec", "exec": map[string]any{
			"argv": []string{"/bin/sh", script, marker}, "dir": config, "env": []string{"PATH=/usr/bin:/bin"},
		}})
		if r := s.await(t, runID, false); r.PID == 0 {
			t.Fatalf("%s never started: %+v", runID, r)
		}
		waitSleeps(want, runID+" started")
	}

	preOpen := " " + strings.Join(pgrep("com.apple.WebKit"), " ") + " "
	s := open()
	var helpers []int
	for _, p := range pgrep("com.apple.WebKit") {
		if !strings.Contains(preOpen, " "+p+" ") {
			pid, _ := strconv.Atoi(p)
			helpers = append(helpers, pid)
		}
	}
	if len(helpers) == 0 {
		t.Fatal("found no WebKit helper the launcher started, so the test cannot check the sweep spares them")
	}
	helpersAlive := func(after string) {
		t.Helper()
		for _, pid := range helpers {
			if !procsweep.Alive(pid) {
				t.Fatalf("%s: the launcher's WebKit helper %d is gone", after, pid)
			}
		}
	}
	t.Logf("the launcher's first document request carried Sec-Fetch-Dest %v", firstDest.Load())
	sweep, guarded := procsweep.ForLauncher(s.pid)
	if !guarded {
		t.Fatal("the launcher does not look like an app Launch Services started, so the coalition rule stays off")
	}

	run(s, "e1", 4)
	s.op(t, map[string]any{"id": "k1", "op": "kill", "kill": map[string]any{"run": "e1", "end": "stopped"}})
	if r := s.await(t, "e1", true); r.End != "stopped" {
		t.Errorf("Stop ended e1 as %q, want stopped", r.End)
	}
	// Stopping one command never sweeps the coalition, which would stop the
	// app's other commands too, so the daemon that closed its descriptors stays
	// until the next stop-all (spike 2, "Stop one command").
	waitSleeps(1, "after Stop")
	if left := sleeps(); !strings.Contains(psLines(left), "/bin/sleep "+marker+"3") {
		t.Fatalf("after Stop, the one survivor should be the daemon:\n%s", psLines(left))
	}
	helpersAlive("after Stop")

	run(s, "e2", 5)
	s.op(t, map[string]any{"id": "s1", "op": "stop-all", "kill": map[string]any{"end": "reload"}})
	if r := s.await(t, "e2", true); r.End != "reload" {
		t.Errorf("the reload's stop-all ended e2 as %q, want reload", r.End)
	}
	waitSleeps(0, "after a reload's stop-all (e2 and the daemon e1 left)")
	helpersAlive("after a reload's stop-all, which sweeps the coalition")

	run(s, "e3", 4)
	worker := pgrep(workerPattern)
	if len(worker) != 1 {
		out, _ := exec.Command("/bin/sh", "-c", "ps -A -o pid,ppid,command | grep -i -- app-worker | grep -v grep").Output()
		t.Fatalf("found %d workers, want 1 (pattern %q):\n%s", len(worker), workerPattern, out)
	}
	syscallKill(t, s.pid)
	waitSleeps(0, "after the launcher was killed")
	for i := 0; len(pgrep(workerPattern)) != 0; i++ {
		if i > 30 {
			t.Fatalf("the worker outlived its launcher by 3s: %v", pgrep(workerPattern))
		}
		time.Sleep(100 * time.Millisecond)
	}

	s = open()
	sweep, guarded = procsweep.ForLauncher(s.pid)
	if !guarded {
		t.Fatal("the second launcher does not look like an app Launch Services started")
	}
	run(s, "e4", 4)
	worker = pgrep(workerPattern)
	if len(worker) != 1 {
		t.Fatalf("found %d workers, want 1", len(worker))
	}
	w, _ := strconv.Atoi(worker[0])
	syscallKill(t, w)
	syscallKill(t, s.pid)
	for i := 0; procsweep.Alive(s.pid); i++ {
		if i > 50 {
			t.Fatal("the killed launcher is still there")
		}
		time.Sleep(100 * time.Millisecond)
	}
	if got := sleeps(); len(got) == 0 {
		t.Fatal("nothing outlived the killed launcher and worker, so the host's last layer was never tested")
	}
	sweep.Sweep(nil, 2, 100*time.Millisecond)
	waitSleeps(0, "after the host's last layer")
	if n := procsweep.Refused(); n != 0 {
		t.Errorf("the host's sweep left %d processes without the test marker alone", n)
	}
}

// m4Script is spike 2's command: a plain background sleep, a setsid escapee
// that keeps its descriptors, and a setsid daemon that closes every one.
const m4Script = `#!/bin/sh
m=$1
/bin/sleep ${m}1 &
/usr/bin/perl -MPOSIX -e 'fork and exit; POSIX::setsid(); fork and exit; exec "/bin/sleep", $ARGV[0]' ${m}2
/usr/bin/perl -MPOSIX -e 'fork and exit; POSIX::setsid(); fork and exit; POSIX::close($_) for 0..255; exec "/bin/sleep", $ARGV[0]' ${m}3
echo started
exec /bin/sleep ${m}0
`

func pgrep(pattern string) []string {
	out, _ := exec.Command("/usr/bin/pgrep", "-f", pattern).Output()
	return strings.Fields(string(out))
}

func psLines(pids []string) string {
	if len(pids) == 0 {
		return ""
	}
	out, _ := exec.Command("/bin/ps", "-o", "pid,ppid,pgid,command", "-p", strings.Join(pids, ",")).Output()
	return string(out)
}

func syscallKill(t *testing.T, pid int) {
	t.Helper()
	if out, err := exec.Command("/bin/kill", "-9", strconv.Itoa(pid)).CombinedOutput(); err != nil {
		t.Fatalf("kill -9 %d: %v %s", pid, err, out)
	}
}
