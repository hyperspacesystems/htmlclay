//go:build linux

package procsweep

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
)

// markedSleep starts bash, which starts a sleep that leaves its session and
// whose parent exits at once, so the sleep is an orphan. It returns the
// orphan's pid, read from a file bash writes.
func markedSleep(t *testing.T, marker string, extra *os.File) int {
	t.Helper()
	pidFile := t.TempDir() + "/pid"
	cmd := exec.Command("/bin/bash", "-c", "setsid bash -c 'exec -a sleep-"+marker+" sleep 300' & echo $! > "+pidFile)
	if extra != nil {
		cmd.ExtraFiles = []*os.File{extra}
	}
	if err := cmd.Run(); err != nil {
		t.Fatal(err)
	}
	for deadline := time.Now().Add(3 * time.Second); time.Now().Before(deadline); time.Sleep(20 * time.Millisecond) {
		if data, err := os.ReadFile(pidFile); err == nil {
			if pid, err := strconv.Atoi(strings.TrimSpace(string(data))); err == nil && Alive(pid) {
				t.Cleanup(func() { syscall.Kill(pid, syscall.SIGKILL) })
				waitMarked(t, pid, marker)
				return pid
			}
		}
	}
	t.Fatal("the orphan never started")
	return 0
}

// waitMarked waits until pid itself runs the marked command, read the way the
// sweep reads it: the command line in /proc/<pid>. Bash starts the orphan in
// shell processes that carry the marker in their arguments, and the kernel
// shows an empty command line while one of them is in execve, so a sweep run
// too early finds no marker, leaves the orphan alone, and counts it refused.
func waitMarked(t *testing.T, pid int, marker string) {
	t.Helper()
	want := "sleep-" + marker
	var line string
	for deadline := time.Now().Add(5 * time.Second); time.Now().Before(deadline); time.Sleep(10 * time.Millisecond) {
		if line = commandLine(pid); strings.HasPrefix(line, want) {
			return
		}
	}
	t.Fatalf("%d never ran %s; its command line is %q", pid, want, line)
}

// A process that holds the pipe is found and stopped after it left its
// session. Bug that fails it: holdsPipe comparing the fd number instead of the
// pipe inode.
func TestLinuxSweepStopsAnOrphanHoldingThePipe(t *testing.T) {
	marker := fmt.Sprintf("plinux-%d-%d", os.Getpid(), time.Now().UnixNano())
	t.Setenv(TestMarkerEnv, marker)
	p, err := NewPipe()
	if err != nil {
		t.Fatal(err)
	}
	defer p.Close()
	pid := markedSleep(t, marker, p.Write)
	p.Started()
	if n := (Sweeper{Self: os.Getpid()}).Sweep([]*Pipe{p}, 3, 100*time.Millisecond); n < 1 {
		t.Fatalf("swept %d", n)
	}
	waitGone(t, pid)
}

// With BecomeSubreaper, an orphan comes back to this process and the
// descendant rule stops it even though it holds no pipe; ReapOrphans then
// waits for it. Bug that fails it: BecomeSubreaper doing nothing, so the
// orphan goes to init and the sweep never sees it.
func TestLinuxDescendantsReachADoubleForkedOrphan(t *testing.T) {
	marker := fmt.Sprintf("dlinux-%d-%d", os.Getpid(), time.Now().UnixNano())
	t.Setenv(TestMarkerEnv, marker)
	if err := BecomeSubreaper(); err != nil {
		t.Fatal(err)
	}
	pid := markedSleep(t, marker, nil)
	if parentOf(pid) != os.Getpid() {
		t.Fatalf("the orphan's parent is %d, not this process", parentOf(pid))
	}
	s := Sweeper{Self: os.Getpid(), Descendants: true}
	if n := s.Sweep(nil, 3, 100*time.Millisecond); n < 1 {
		t.Fatalf("swept %d", n)
	}
	waitGone(t, pid)
	ReapOrphans(nil)
	if _, state, _, ok := readStat(pid); ok && state == 'Z' {
		t.Fatal("ReapOrphans left the zombie")
	}
}

// readStat survives a command name with spaces and parentheses. Bug that
// fails it: cutting the name at the first ")" instead of the last.
func TestReadStatParsesAnAwkwardName(t *testing.T) {
	exe := filepath.Join(t.TempDir(), "a (b) c")
	data, err := os.ReadFile("/bin/sleep")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(exe, data, 0o755); err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(exe, "5")
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	defer cmd.Process.Kill()
	time.Sleep(100 * time.Millisecond)
	comm, state, ppid, ok := readStat(cmd.Process.Pid)
	if !ok || comm != "a (b) c" || ppid != os.Getpid() || state == 0 {
		t.Fatalf("comm %q, state %q, ppid %d, ok %v", comm, state, ppid, ok)
	}
}

// A temporary binary named WebKitWebProcess or spoofing comm is never treated
// as a trusted WebKit helper. Bug that fails it: helperRoot matching comm or
// basename without checking trustedHelperDir.
func TestHelperRootRejectsTempCopyAndCommSpoof(t *testing.T) {
	exe := filepath.Join(t.TempDir(), "WebKitWebProcess")
	data, err := os.ReadFile("/bin/sleep")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(exe, data, 0o755); err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(exe, "5")
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	defer cmd.Process.Kill()
	time.Sleep(50 * time.Millisecond)
	if helperRoot(cmd.Process.Pid, os.Getpid()) {
		t.Fatal("helperRoot trusted a copy of sleep in TempDir")
	}
}

func waitGone(t *testing.T, pid int) {
	t.Helper()
	for deadline := time.Now().Add(3 * time.Second); Alive(pid); time.Sleep(20 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatalf("%d is still alive", pid)
		}
	}
	if Refused() != 0 {
		t.Fatalf("the sweep left %d processes alone", Refused())
	}
}
