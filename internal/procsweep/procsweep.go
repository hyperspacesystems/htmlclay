// Package procsweep finds every process an installed app's commands started,
// including ones that left their process group, and stops them. It decides
// nothing about what may run: the host does.
package procsweep

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"time"
)

// TestMarkerEnv is set by tests on a shared Mac. While it is set, a sweep kills
// only processes whose command line holds its value; any other process it would
// have killed is left alone, counted, and named on stderr. A command never gets
// this name in its environment: the host drops every HTMLCLAY_ name (D18).
const TestMarkerEnv = "HTMLCLAY_SWEEP_TEST_MARKER"

var refused atomic.Int32

// Refused is how many processes this process's sweeps left alone because of
// TestMarkerEnv. Tests assert it stays 0.
func Refused() int { return int(refused.Load()) }

// RunningFrom reports whether a process runs an executable inside dir, such as
// a Mac app bundle.
func RunningFrom(dir string) bool {
	if real, err := filepath.EvalSymlinks(dir); err == nil {
		dir = real
	}
	prefix := filepath.Clean(dir) + string(filepath.Separator)
	for _, pid := range allPIDs() {
		if strings.HasPrefix(pidPath(pid), prefix) {
			return true
		}
	}
	return false
}

// kill is the one way a sweep stops a process.
func kill(pid int) bool {
	if marker := os.Getenv(TestMarkerEnv); marker != "" {
		if line := commandLine(pid); !strings.Contains(line, marker) {
			refused.Add(1)
			fmt.Fprintf(os.Stderr, "procsweep: left %d alone, no test marker: %s\n", pid, line)
			return false
		}
	}
	return killPID(pid)
}

// Sweeper stops one app's processes. A zero Coalition or Responsible turns
// that rule off; pipes always count.
type Sweeper struct {
	Self        int    // never killed
	Launcher    int    // never killed
	Coalition   uint64 // kill members of this resource coalition
	Responsible int    // kill processes this process is responsible for
	// Descendants kills every process whose parent chain reaches Self, except
	// the web view's own helpers and what they started. Only an app window
	// process sets it, after BecomeSubreaper, so orphans come back to it.
	Descendants bool
}

// ForWindow is an app window process's sweeper on Windows and Linux: Self is
// the window process, and Hyperclay Desktop, its parent, is never touched.
func ForWindow() Sweeper {
	return Sweeper{Self: os.Getpid(), Launcher: os.Getppid(), Descendants: descendantsAvailable}
}

// ForPageWorker is the sweeper of hyperclay --page-worker, the command worker of
// one page Hyperclay Desktop serves in a browser tab: Self is the worker, and Hyperclay
// Desktop, its parent, is never touched. It never uses ForWorker's coalition and
// responsibility rules: the worker's parent is Hyperclay Desktop itself, so those rules
// would reach Hyperclay Desktop and everything in its coalition. On Linux, after
// BecomeSubreaper, it also stops what the commands left behind.
func ForPageWorker() Sweeper {
	return Sweeper{Self: os.Getpid(), Launcher: os.Getppid(), Descendants: descendantsAvailable}
}

// Inherited wraps the session pipe's write end, which Hyperclay Desktop passed this
// window process as fd. It is marked close-on-exec, so only commands (which
// get it as an extra descriptor) hold it, never the web view's helpers. ok is
// false when fd is not a pipe.
func Inherited(fd uintptr, name string) (*Pipe, bool) {
	f := os.NewFile(fd, name)
	if f == nil {
		return nil, false
	}
	h := pipeHandleOf(f)
	if h == 0 {
		return nil, false
	}
	closeOnExec(fd)
	return &Pipe{Write: f, handle: h}, true
}

// ForWorker is the worker's sweeper; the launcher is the worker's parent. The
// coalition and responsibility rules are used only when the launcher is an app
// Launch Services started: then it is responsible for itself and for the
// worker. A launcher started from a terminal shares the terminal's coalition
// (330 processes in spike 2), so there the worker sweeps groups and pipes only.
func ForWorker() Sweeper {
	s := Sweeper{Self: os.Getpid(), Launcher: os.Getppid()}
	if responsibilityAvailable() && responsibleFor(s.Self) == s.Launcher && responsibleFor(s.Launcher) == s.Launcher {
		s.Coalition = coalitionOf(s.Self)
		s.Responsible = s.Launcher
	}
	return s
}

// ForLauncher is the host's last layer for one app window: after the launcher
// exits, its coalition may still hold commands whose worker died. It never
// uses responsibility, because the launcher's process ID may be reused. ok is
// false when the launcher is not an app Launch Services started or shares the
// host's own coalition.
func ForLauncher(launcher int) (Sweeper, bool) {
	if launcher <= 1 || !responsibilityAvailable() || responsibleFor(launcher) != launcher {
		return Sweeper{}, false
	}
	c := coalitionOf(launcher)
	if c == 0 || c == coalitionOf(os.Getpid()) {
		return Sweeper{}, false
	}
	return Sweeper{Self: os.Getpid(), Launcher: launcher, Coalition: c}, true
}

// PipesOnly is s without the coalition and responsibility rules, for stopping
// one command while others keep running.
func (s Sweeper) PipesOnly() Sweeper { return Sweeper{Self: s.Self, Launcher: s.Launcher} }

// Pipe is a sentinel pipe one command inherits as an extra descriptor: every
// process that still holds its write end came from that command. The read end
// stays open until Close, so the kernel cannot give the pipe's handle to
// another pipe while a sweep may still look for it (spike 2: a freed and
// reused handle made the sweep kill an unrelated process).
type Pipe struct {
	Write  *os.File
	read   *os.File
	handle uint64
}

func NewPipe() (*Pipe, error) {
	r, w, err := os.Pipe()
	if err != nil {
		return nil, err
	}
	return &Pipe{Write: w, read: r, handle: pipeHandleOf(w)}, nil
}

// Started drops this process's copy of the write end once the command has it.
func (p *Pipe) Started() { p.Write.Close() }

// Close ends the pipe. Call it only after the last sweep that uses it.
func (p *Pipe) Close() {
	p.Write.Close()
	if p.read != nil {
		p.read.Close()
	}
}

// Sweep kills, passes times and wait apart, every process that holds one of
// pipes or matches s's coalition or responsibility rule, and returns how many
// it killed.
func (s Sweeper) Sweep(pipes []*Pipe, passes int, wait time.Duration) int {
	killed := 0
	for pass := 0; pass < passes; pass++ {
		if pass > 0 {
			time.Sleep(wait)
		}
		for _, pid := range allPIDs() {
			if s.match(pid, pipes) && kill(pid) {
				killed++
			}
		}
	}
	return killed
}

// match never picks this process, the launcher, process 1 or a system service.
func (s Sweeper) match(pid int, pipes []*Pipe) bool {
	if pid <= 1 || pid == s.Self || pid == s.Launcher {
		return false
	}
	hit := false
	for _, p := range pipes {
		if p.handle != 0 && holdsPipe(pid, p.handle) {
			hit = true
			break
		}
	}
	if !hit && s.Coalition != 0 && coalitionOf(pid) == s.Coalition {
		hit = true
	}
	if !hit && s.Responsible != 0 && responsibleFor(pid) == s.Responsible {
		hit = true
	}
	if !hit && s.Descendants && descendantOf(pid, s.Self, parentOf, helperRoot) {
		hit = true
	}
	return hit && !systemService(pid)
}

// descendantOf reports whether pid's parent chain reaches self without
// passing through a helper root: a direct child of self that the web view
// started (spare). A chain longer than 128 steps or with a loop counts as no.
func descendantOf(pid, self int, parent func(int) int, spare func(pid, self int) bool) bool {
	for p, hops := pid, 0; p > 1 && hops < 128; hops++ {
		up := parent(p)
		if up == self {
			return !spare(p, self)
		}
		if up <= 1 || up == p {
			return false
		}
		p = up
	}
	return false
}

// systemService is a helper macOS starts for the launcher, such as WebKit's
// web content process or the open and save panel: launchd's child, in a system
// folder (/System or /usr/libexec), inside an .xpc or .appex bundle. Spike 2
// found WebKit's four; Carbon's spike also found a /System HIServices helper.
func systemService(pid int) bool {
	path := pidPath(pid)
	return parentOf(pid) == 1 && (strings.HasPrefix(path, "/System/") || strings.HasPrefix(path, "/usr/libexec/")) &&
		(strings.Contains(path, ".xpc/Contents/MacOS/") || strings.Contains(path, ".appex/Contents/MacOS/"))
}
