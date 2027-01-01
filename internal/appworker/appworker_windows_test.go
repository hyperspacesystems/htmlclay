//go:build windows

package appworker

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
	"unsafe"

	"github.com/panphora/htmlclay/internal/procsweep"
	"golang.org/x/sys/windows"
)

// results collects the worker's answers and waits for the ones a test needs.
type results struct {
	mu   sync.Mutex
	seen []Result
}

func (c *results) Write(p []byte) (int, error) {
	var r Result
	if json.Unmarshal(p, &r) == nil {
		c.mu.Lock()
		c.seen = append(c.seen, r)
		c.mu.Unlock()
	}
	return len(p), nil
}

// wait waits until a result for id matches, and fails the test after ten
// seconds: a worker that never answers would otherwise hang the run.
func (c *results) wait(t *testing.T, id string, match func(Result) bool) Result {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		c.mu.Lock()
		for _, r := range c.seen {
			if r.ID == id && match(r) {
				c.mu.Unlock()
				return r
			}
		}
		c.mu.Unlock()
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatalf("no result for %q", id)
	return Result{}
}

func startWorker(t *testing.T) (*Local, *results) {
	t.Helper()
	out := &results{}
	l := StartLocal(out, procsweep.Sweeper{Self: os.Getpid(), Launcher: os.Getppid()}, nil)
	t.Cleanup(l.Stop)
	return l, out
}

func sendOp(t *testing.T, l *Local, op Op) {
	t.Helper()
	line, err := json.Marshal(op)
	if err != nil {
		t.Fatal(err)
	}
	if !l.Write(line) {
		t.Fatal("the worker refused the op")
	}
}

// longCommand is a command that keeps running and starts a child which keeps
// running too: cmd.exe holds a ping.exe of its own.
func longCommand(t *testing.T) (Op, string) {
	t.Helper()
	comspec := os.Getenv("COMSPEC")
	if comspec == "" {
		comspec = filepath.Join(os.Getenv("SystemRoot"), "System32", "cmd.exe")
	}
	root := os.Getenv("SystemRoot")
	return Op{Op: "exec", Exec: &ExecOp{
		Argv: []string{comspec, "/d", "/s", "/c", "ping -n 60 127.0.0.1 >nul & ping -n 60 127.0.0.1 >nul"},
		Dir:  os.TempDir(),
		Env:  []string{"SystemRoot=" + root, "PATH=" + filepath.Join(root, "System32") + ";" + root},
	}}, "PING.EXE"
}

// childNamed is the first process named name whose parent is parent, or 0.
func childNamed(parent uint32, name string) uint32 {
	snapshot, err := windows.CreateToolhelp32Snapshot(windows.TH32CS_SNAPPROCESS, 0)
	if err != nil {
		return 0
	}
	defer windows.CloseHandle(snapshot)
	entry := windows.ProcessEntry32{}
	entry.Size = uint32(unsafe.Sizeof(entry))
	for err = windows.Process32First(snapshot, &entry); err == nil; err = windows.Process32Next(snapshot, &entry) {
		if entry.ParentProcessID == parent && strings.EqualFold(windows.UTF16ToString(entry.ExeFile[:]), name) {
			return entry.ProcessID
		}
	}
	return 0
}

func waitChild(t *testing.T, parent uint32, name string) uint32 {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		if pid := childNamed(parent, name); pid != 0 {
			return pid
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatalf("%s never started under %d", name, parent)
	return 0
}

// waitGone waits until pid ends, and fails the test if it still runs after
// limit. Bug that fails it: skipping AssignProcessToJobObject, so the command's
// grandchild outlives the kill, as it would on a machine where a stopped
// command keeps running.
func waitGone(t *testing.T, pid uint32, limit time.Duration) {
	t.Helper()
	deadline := time.Now().Add(limit)
	for time.Now().Before(deadline) {
		if !testProcessAlive(int(pid)) {
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	testKillProcess(int(pid))
	t.Fatalf("process %d still runs %v after its job ended", pid, limit)
}

func TestWindowsJobObjectKillsGrandchild(t *testing.T) {
	l, out := startWorker(t)
	op, wanted := longCommand(t)
	op.ID = "run"
	sendOp(t, l, op)
	leader := out.wait(t, "run", func(r Result) bool { return r.PID != 0 })
	child := waitChild(t, uint32(leader.PID), wanted)

	sendOp(t, l, Op{ID: "kill", Op: "kill", Kill: &KillOp{Run: "run", End: "stopped"}})
	out.wait(t, "kill", func(r Result) bool { return r.Done })
	out.wait(t, "run", func(r Result) bool { return r.Done })

	waitGone(t, uint32(leader.PID), 2*time.Second)
	waitGone(t, child, 2*time.Second)
}

// TestWindowsTimeoutEndsWithTimeout: a command over its timeout ends with
// timeout, and its job takes the child with it. Bug that fails it: the timer
// ending the leader without closing the job, or without naming the end.
func TestWindowsTimeoutEndsWithTimeout(t *testing.T) {
	l, out := startWorker(t)
	op, wanted := longCommand(t)
	op.ID = "run"
	op.Exec.TimeoutMs = 1500
	sendOp(t, l, op)
	leader := out.wait(t, "run", func(r Result) bool { return r.PID != 0 })
	child := waitChild(t, uint32(leader.PID), wanted)
	if done := out.wait(t, "run", func(r Result) bool { return r.Done }); done.End != "timeout" {
		t.Fatalf("end %q, want timeout", done.End)
	}
	waitGone(t, uint32(leader.PID), 2*time.Second)
	waitGone(t, child, 2*time.Second)
}

func TestWindowsStopAllKillsChildren(t *testing.T) {
	l, out := startWorker(t)
	var leaders []uint32
	var children []uint32
	for _, id := range []string{"one", "two"} {
		op, wanted := longCommand(t)
		op.ID = id
		sendOp(t, l, op)
		leader := out.wait(t, id, func(r Result) bool { return r.PID != 0 })
		leaders = append(leaders, uint32(leader.PID))
		children = append(children, waitChild(t, uint32(leader.PID), wanted))
	}

	sendOp(t, l, Op{ID: "stop", Op: "stop-all", Kill: &KillOp{End: "quit"}})
	out.wait(t, "stop", func(r Result) bool { return r.Done })

	for _, pid := range append(leaders, children...) {
		waitGone(t, pid, 2*time.Second)
	}
}

// TestWindowsFindEnvPathAndPathExt: the command's own PATH and PATHEXT
// find the program, whatever case they are written in, and a batch file resolves
// to cmd.exe. Bug that fails it: reading the worker's own PATH, or ignoring
// PATHEXT, so a .cmd on the command's PATH is not found.
func TestWindowsFindEnvPathAndPathExt(t *testing.T) {
	dir := t.TempDir()
	script := filepath.Join(dir, "thing.CMD")
	if err := os.WriteFile(script, []byte("@echo off\r\necho here\r\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	env := []string{"Path=" + dir, "PathExt=.CMD;.EXE"}
	found, ok := Find("thing", t.TempDir(), env)
	if !ok || !strings.EqualFold(found, script) {
		t.Fatalf("Find = %q, %v, want %q", found, ok, script)
	}
	if _, ok := Find("thing", t.TempDir(), []string{"Path=" + dir, "PathExt=.EXE"}); ok {
		t.Fatal("a .cmd was found with PATHEXT naming only .EXE")
	}
	if _, ok := Find("thing", t.TempDir(), []string{"Path=" + dir + ";relative", "PathExt=.EXE"}); ok {
		t.Fatal("a .exe was found where there is none")
	}
	if found, ok := Find(script, t.TempDir(), nil); !ok || found != script {
		t.Fatalf("Find(path) = %q, %v", found, ok)
	}
	// Hyperclay Desktop finds a program once before its question and starts the path it
	// found, so finding that path again must answer the same path.
	for _, name := range []string{"both.exe", "both.cmd", "only.bat", "dotted.v2.exe"} {
		if err := os.WriteFile(filepath.Join(dir, name), nil, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	env = []string{"Path=" + dir, "PATHEXT=.COM;.EXE;.BAT;.CMD"}
	for name, want := range map[string]string{"both": "both.exe", "both.cmd": "both.cmd", "only": "only.bat", "dotted.v2": "dotted.v2.exe"} {
		first, ok := Find(name, t.TempDir(), env)
		if !ok || !strings.EqualFold(filepath.Base(first), want) {
			t.Fatalf("Find(%s) = %q, %v, want %s", name, first, ok, want)
		}
		if again, ok := Find(first, t.TempDir(), env); !ok || again != first {
			t.Fatalf("Find(%q) = %q, %v, want the same path", first, again, ok)
		}
	}
	if cmd, err := commandFor(script, []string{script}, nil); err != nil || !strings.EqualFold(filepath.Base(cmd.Path), "cmd.exe") || cmd.SysProcAttr == nil || cmd.SysProcAttr.CmdLine == "" {
		t.Fatalf("a .cmd runs as %v, err=%v", cmd, err)
	}
}

// TestWindowsBatchQuotingAndMetacharacters: a .cmd script receives URLs and
// patterns with & and | inside quotes instead of cmd.exe running a second
// command, % or " in batch arguments is refused cleanly, and a command receives
// only its own environment plus SystemRoot.
// Bug that fails it: using syscall.EscapeArg on space-free batch arguments,
// leaving & and | unquoted on the cmd.exe command line, or passing nil to
// cmd.Env so the worker's environment leaks in.
func TestWindowsBatchQuotingAndMetacharacters(t *testing.T) {
	dir := t.TempDir()
	marker := filepath.Join(dir, "pwned.txt")
	script := filepath.Join(dir, "echoargs.cmd")
	body := "@echo off\r\necho ONE=%1\r\necho TWO=%2\r\n"
	if err := os.WriteFile(script, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	root := os.Getenv("SystemRoot")
	env := []string{"SystemRoot=" + root, "PATH=" + filepath.Join(root, "System32") + ";" + root}

	t.Setenv("WORKER_SECRET_TEST", "never-leak")
	l, out := startWorker(t)
	arg1 := "https://example.com/pkg?a=1&echo pwn > " + marker
	arg2 := "login|signup"
	sendOp(t, l, Op{ID: "bat-ok", Op: "exec", Exec: &ExecOp{
		Argv: []string{script, arg1, arg2},
		Dir:  dir,
		Env:  env,
	}})
	done := out.wait(t, "bat-ok", func(r Result) bool { return r.Done })
	if done.Code != "" {
		t.Fatalf("bat-ok refused: code=%q", done.Code)
	}
	var val ExecValue
	if err := json.Unmarshal(done.Value, &val); err != nil {
		t.Fatal(err)
	}
	stdout := string(val.Stdout)
	if !strings.Contains(stdout, `ONE="`+arg1+`"`) || !strings.Contains(stdout, `TWO="`+arg2+`"`) {
		t.Fatalf("stdout = %q, stderr = %q", stdout, string(val.Stderr))
	}
	if _, err := os.Stat(marker); err == nil {
		t.Fatalf("cmd.exe executed unquoted & command and created %s", marker)
	}

	for _, bad := range []string{"%SystemRoot%", `break"&calc`} {
		id := "bat-bad-" + bad[:3]
		sendOp(t, l, Op{ID: id, Op: "exec", Exec: &ExecOp{
			Argv: []string{script, bad},
			Dir:  dir,
			Env:  env,
		}})
		refused := out.wait(t, id, func(r Result) bool { return r.Done })
		if refused.Code != CodeInvalid {
			t.Fatalf("expected %q on %q in batch arg, got %+v", CodeInvalid, bad, refused)
		}
	}

	comspec := filepath.Join(root, "System32", "cmd.exe")
	sendOp(t, l, Op{ID: "env-iso", Op: "exec", Exec: &ExecOp{
		Argv: []string{comspec, "/d", "/c", "set"},
		Dir:  dir,
		Env:  []string{"ONLY_GIVEN=42"},
	}})
	envDone := out.wait(t, "env-iso", func(r Result) bool { return r.Done })
	var envVal ExecValue
	if err := json.Unmarshal(envDone.Value, &envVal); err != nil {
		t.Fatal(err)
	}
	envOut := string(envVal.Stdout)
	if !strings.Contains(envOut, "ONLY_GIVEN=42") || strings.Contains(envOut, "WORKER_SECRET_TEST") {
		t.Fatalf("environment output = %q", envOut)
	}
}
