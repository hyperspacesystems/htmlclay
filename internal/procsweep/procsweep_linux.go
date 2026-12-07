//go:build linux

package procsweep

import (
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"

	"golang.org/x/sys/unix"
)

const descendantsAvailable = true

func responsibilityAvailable() bool { return false }
func responsibleFor(pid int) int    { return 0 }
func coalitionOf(pid int) uint64    { return 0 }

// readStat reads /proc/<pid>/stat: the command name (15 bytes at most), the
// state letter and the parent. The name is in parentheses and may hold spaces
// or parentheses itself, so it ends at the last ")".
func readStat(pid int) (comm string, state byte, ppid int, ok bool) {
	data, err := os.ReadFile("/proc/" + strconv.Itoa(pid) + "/stat")
	if err != nil {
		return "", 0, 0, false
	}
	s := string(data)
	open, end := strings.IndexByte(s, '('), strings.LastIndexByte(s, ')')
	if open < 0 || end < open || end+2 > len(s) {
		return "", 0, 0, false
	}
	fields := strings.Fields(s[end+1:])
	if len(fields) < 2 || fields[0] == "" {
		return "", 0, 0, false
	}
	ppid, err = strconv.Atoi(fields[1])
	if err != nil {
		return "", 0, 0, false
	}
	return s[open+1 : end], fields[0][0], ppid, true
}

func parentOf(pid int) int {
	_, _, ppid, ok := readStat(pid)
	if !ok {
		return 0
	}
	return ppid
}

// holdsPipe reports whether pid has the pipe whose inode is h open. A process
// of another user cannot be read and counts as no.
func holdsPipe(pid int, h uint64) bool {
	dir := "/proc/" + strconv.Itoa(pid) + "/fd"
	entries, err := os.ReadDir(dir)
	if err != nil {
		return false
	}
	want := "pipe:[" + strconv.FormatUint(h, 10) + "]"
	for _, e := range entries {
		if link, err := os.Readlink(dir + "/" + e.Name()); err == nil && link == want {
			return true
		}
	}
	return false
}

func killPID(pid int) bool { return syscall.Kill(pid, syscall.SIGKILL) == nil }

// pipeHandleOf is the pipe's inode. It reads the descriptor through
// SyscallConn, which leaves the file's blocking mode alone.
func pipeHandleOf(f *os.File) uint64 {
	rc, err := f.SyscallConn()
	if err != nil {
		return 0
	}
	var st unix.Stat_t
	serr := error(syscall.EINVAL)
	rc.Control(func(fd uintptr) { serr = unix.Fstat(int(fd), &st) })
	if serr != nil || st.Mode&unix.S_IFMT != unix.S_IFIFO {
		return 0
	}
	return st.Ino
}

// allPIDs lists every process but zombies, which hold nothing and cannot be killed again.
func allPIDs() []int {
	entries, err := os.ReadDir("/proc")
	if err != nil {
		return nil
	}
	pids := make([]int, 0, len(entries))
	for _, e := range entries {
		pid, err := strconv.Atoi(e.Name())
		if err != nil || pid <= 0 {
			continue
		}
		if _, state, _, ok := readStat(pid); ok && state != 'Z' && state != 'X' {
			pids = append(pids, pid)
		}
	}
	return pids
}

func pidPath(pid int) string {
	path, err := os.Readlink("/proc/" + strconv.Itoa(pid) + "/exe")
	if err != nil {
		return ""
	}
	return strings.TrimSuffix(path, " (deleted)")
}

func commandLine(pid int) string {
	data, err := os.ReadFile("/proc/" + strconv.Itoa(pid) + "/cmdline")
	if err != nil {
		return ""
	}
	return strings.TrimSpace(strings.ReplaceAll(string(data), "\x00", " "))
}

// Alive reports whether pid is a process that has not exited; a zombie has.
func Alive(pid int) bool {
	_, state, _, ok := readStat(pid)
	return ok && state != 'Z' && state != 'X'
}

// webHelpers are the programs WebKitGTK starts for a web view: its web,
// network and GPU processes, and the sandbox around them. The kernel cuts a
// command name to 15 bytes, so the name check compares that much.
var webHelpers = []string{"WebKitWebProcess", "WebKitNetworkProcess", "WebKitGPUProcess", "bwrap", "xdg-dbus-proxy"}

// trustedHelperDir reports whether fullPath is in a system directory where
// WebKitGTK, bubblewrap and xdg-dbus-proxy install, or under $HOME/.wk when a
// Linux test box sets TestMarkerEnv.
func trustedHelperDir(fullPath string) bool {
	for _, p := range []string{"/usr/", "/lib/", "/lib64/", "/bin/"} {
		if strings.HasPrefix(fullPath, p) {
			return true
		}
	}
	if os.Getenv(TestMarkerEnv) != "" {
		if home, err := os.UserHomeDir(); err == nil && home != "" {
			wk := filepath.Clean(home) + "/.wk/"
			if strings.HasPrefix(fullPath, wk) {
				return true
			}
		}
	}
	return false
}

// helperRoot reports whether pid is one of the web view's helpers started as a
// direct child of the window process self. It checks the kernel's /proc/pid/exe
// target and its directory rather than comm or argv[0], so a command that
// renames itself or runs a copy in /tmp never counts as a WebKit helper.
func helperRoot(pid, self int) bool {
	_, _, ppid, ok := readStat(pid)
	if !ok || ppid != self {
		return false
	}
	full := pidPath(pid)
	if !trustedHelperDir(full) {
		return false
	}
	exe := filepath.Base(full)
	for _, h := range webHelpers {
		if exe == h {
			return true
		}
	}
	return false
}

func closeOnExec(fd uintptr) { syscall.CloseOnExec(int(fd)) }

// BecomeSubreaper makes orphaned descendants of this process its own children
// again, so a sweep can find a command that double-forked.
func BecomeSubreaper() error { return unix.Prctl(unix.PR_SET_CHILD_SUBREAPER, 1, 0, 0, 0) }

// ReapOrphans waits for every zombie this process adopted as a subreaper,
// except those skip claims (a run leader whose exec.Cmd waits for it) and the
// web view's helpers, which GLib waits for. It returns how many it reaped.
func ReapOrphans(skip func(pid int) bool) int {
	self := os.Getpid()
	reaped := 0
	entries, err := os.ReadDir("/proc")
	if err != nil {
		return 0
	}
	for _, e := range entries {
		pid, err := strconv.Atoi(e.Name())
		if err != nil || pid <= 1 {
			continue
		}
		comm, state, ppid, ok := readStat(pid)
		if !ok || state != 'Z' || ppid != self || (skip != nil && skip(pid)) {
			continue
		}
		helper := false
		for _, h := range webHelpers {
			helper = helper || comm == h[:min(len(h), 15)]
		}
		if helper {
			continue
		}
		var ws unix.WaitStatus
		if got, _ := unix.Wait4(pid, &ws, unix.WNOHANG, nil); got == pid {
			reaped++
		}
	}
	return reaped
}
