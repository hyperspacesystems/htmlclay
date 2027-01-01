//go:build darwin

package procsweep

import (
	"bufio"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync/atomic"
	"syscall"
	"testing"
	"time"
)

var markerSeq atomic.Int64

// marker is a unique string every command this test starts carries, so the
// test can prove it left nothing running and a sweep can tell its processes
// from everyone else's on this Mac.
func marker(t *testing.T) string {
	t.Helper()
	return fmt.Sprintf("%d-%d-%d", os.Getpid(), time.Now().UnixNano(), markerSeq.Add(1))
}

// stillRunning reports whether pid exists.
func stillRunning(pid int) bool { return syscall.Kill(pid, 0) == nil }

// awaitGone polls until pid is gone, at most 2 s.
func awaitGone(t *testing.T, pid int) {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for stillRunning(pid) {
		if time.Now().After(deadline) {
			t.Fatalf("%d is still running", pid)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// sleepCommand is a long sleep whose command line carries m: macOS sleep
// rejects a duration with letters in it, so the marker rides in argv[0].
func sleepCommand(m string) *exec.Cmd {
	cmd := exec.Command("/bin/sleep", "300")
	cmd.Args[0] = "sleep-" + m
	return cmd
}

// leftNothingRunning fails when any command the test started with m survives.
func leftNothingRunning(t *testing.T, m string) {
	t.Helper()
	out, _ := exec.Command("/usr/bin/pgrep", "-f", m).Output()
	if s := strings.TrimSpace(string(out)); s != "" {
		for _, pid := range strings.Fields(s) {
			syscall.Kill(atoi(pid), syscall.SIGKILL)
		}
		t.Fatalf("left running: %s", s)
	}
}

func atoi(s string) int { n, _ := strconv.Atoi(s); return n }

// TestPipeFindsAnEscapedChild: a command's child that made its own process
// group is still found by the sentinel pipe. Bug that fails it: NewPipe reading
// the handle of the read end instead of the write end.
func TestPipeFindsAnEscapedChild(t *testing.T) {
	m := marker(t)
	t.Setenv(TestMarkerEnv, m)
	p, err := NewPipe()
	if err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command("/bin/sh", "-c", "set -m; /bin/sh -c 'exec -a sleep-"+m+" /bin/sleep 300' & echo $!; wait")
	cmd.ExtraFiles = []*os.File{p.Write}
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	p.Started()
	line, err := bufio.NewReader(stdout).ReadString('\n')
	if err != nil {
		t.Fatalf("reading the child's pid: %v", err)
	}
	child := atoi(strings.TrimSpace(line))
	if child <= 1 {
		t.Fatalf("child pid %q", line)
	}
	t.Cleanup(func() {
		syscall.Kill(child, syscall.SIGKILL)
		syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
	})
	syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
	cmd.Wait()
	time.Sleep(50 * time.Millisecond)
	if !stillRunning(child) {
		t.Skip("the child did not outlive its group here")
	}
	Sweeper{Self: os.Getpid()}.Sweep([]*Pipe{p}, 2, 50*time.Millisecond)
	awaitGone(t, child)
	p.Close()
	if got := Refused(); got != 0 {
		t.Fatalf("the sweep left %d processes alone", got)
	}
	leftNothingRunning(t, m)
}

// TestSweepNeverKillsTheLauncherOrItself: the exclusions win over every rule,
// so a sweep can never take out the worker or the launcher that owns it. Bug
// that fails it: match checking the exclusions after the rules.
func TestSweepNeverKillsTheLauncherOrItself(t *testing.T) {
	self, launcher := os.Getpid(), os.Getppid()
	// The coalition rule below would pick this very process, so only the
	// exclusions can keep it alive.
	s := Sweeper{Self: self, Launcher: launcher, Coalition: coalitionOf(self), Responsible: launcher}
	for _, pid := range []int{1, self, launcher} {
		if s.match(pid, nil) {
			t.Fatalf("match(%d) is true", pid)
		}
	}
}

// TestForWorkerFromATerminalIsNotTrusted: a worker started from a shell shares
// the terminal's coalition, so its sweeper must not use the coalition or
// responsibility rules: sweeping them would kill the person's terminal. Bug
// that fails it: ForWorker setting Coalition before the responsibility check.
func TestForWorkerFromATerminalIsNotTrusted(t *testing.T) {
	s := ForWorker()
	if s.Coalition != 0 || s.Responsible != 0 {
		t.Fatalf("ForWorker from a terminal = %+v, want no coalition and no responsibility", s)
	}
}

// TestPipeHandlesStayUnique: handles of pipes made in a row stay distinct while
// every read end is still open. Bug that fails it: Started closing the read end
// too, so the kernel reuses a handle another sweep could still be holding.
func TestPipeHandlesStayUnique(t *testing.T) {
	var pipes []*Pipe
	t.Cleanup(func() {
		for _, p := range pipes {
			p.Close()
		}
	})
	seen := map[uint64]bool{}
	for range 50 {
		p, err := NewPipe()
		if err != nil {
			t.Fatal(err)
		}
		pipes = append(pipes, p)
		p.Started()
		if p.handle == 0 {
			t.Fatal("a pipe has no handle")
		}
		if seen[p.handle] {
			t.Fatalf("handle %d came back while its read end was open", p.handle)
		}
		seen[p.handle] = true
	}
}

// TestATestMarkerLimitsTheSweep: while the marker is set, a sweep kills only
// the processes whose command line holds it, and counts the others it spared.
// Bug that fails it: kill ignoring TestMarkerEnv, so a shared Mac loses an
// unrelated process.
func TestATestMarkerLimitsTheSweep(t *testing.T) {
	mine, other := marker(t), marker(t)
	t.Setenv(TestMarkerEnv, mine)
	p, err := NewPipe()
	if err != nil {
		t.Fatal(err)
	}
	start := func(m string) int {
		t.Helper()
		cmd := sleepCommand(m)
		cmd.ExtraFiles = []*os.File{p.Write}
		if err := cmd.Start(); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() {
			syscall.Kill(cmd.Process.Pid, syscall.SIGKILL)
			cmd.Wait()
		})
		go cmd.Wait()
		return cmd.Process.Pid
	}
	minePID, otherPID := start(mine), start(other)
	p.Started()
	before := Refused()
	Sweeper{Self: os.Getpid()}.Sweep([]*Pipe{p}, 1, 0)
	awaitGone(t, minePID)
	if !stillRunning(otherPID) {
		t.Fatal("the sweep killed a process without the test marker")
	}
	if got := Refused() - before; got != 1 {
		t.Fatalf("Refused grew by %d, want 1", got)
	}
	syscall.Kill(otherPID, syscall.SIGKILL)
	awaitGone(t, otherPID)
	p.Close()
	leftNothingRunning(t, mine)
	leftNothingRunning(t, other)
}

// RunningFrom finds this test's own process by the folder its executable sits
// in, and nothing in a folder whose name only starts the same way. Bugs that
// fail it: matching the folder name without its separator, so an app named
// "Notes" counts as running while "Notes 2" is open, or never finding anything.
func TestRunningFromFindsAProcessByItsFolder(t *testing.T) {
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	dir, err := filepath.EvalSymlinks(filepath.Dir(exe))
	if err != nil {
		t.Fatal(err)
	}
	if !RunningFrom(dir) {
		t.Fatalf("RunningFrom(%s) = false for this test's own folder", dir)
	}
	if RunningFrom(dir[:len(dir)-1]) {
		t.Fatalf("RunningFrom(%s) matched a longer folder name", dir[:len(dir)-1])
	}
	if RunningFrom(t.TempDir()) {
		t.Fatal("RunningFrom of an empty folder = true")
	}
}

// TestPageWorkerSweeperNeverUsesTheCoalitionRules keeps the page worker from
// sweeping Hyperclay Desktop's own coalition: its launcher is Hyperclay Desktop itself.
// Bug: building the page worker's sweeper with ForWorker().
func TestPageWorkerSweeperNeverUsesTheCoalitionRules(t *testing.T) {
	s := ForPageWorker()
	if s.Coalition != 0 || s.Responsible != 0 {
		t.Fatalf("page worker sweeper uses the coalition rules: %+v", s)
	}
	if s.Self != os.Getpid() || s.Launcher != os.Getppid() || s.Descendants != descendantsAvailable {
		t.Fatalf("page worker sweeper is %+v, want self %d and launcher %d", s, os.Getpid(), os.Getppid())
	}
}
