//go:build darwin

package procsweep

/*
#include <dlfcn.h>
#include <libproc.h>
#include <stdlib.h>
#include <sys/proc_info.h>

typedef pid_t (*responsible_fn)(pid_t);
static responsible_fn responsible;
static int responsible_loaded;

static int responsible_available(void) {
	if (!responsible_loaded) {
		responsible_loaded = 1;
		void *h = dlopen("/usr/lib/system/libquarantine.dylib", RTLD_LAZY);
		if (h) responsible = (responsible_fn)dlsym(h, "responsibility_get_pid_responsible_for_pid");
	}
	return responsible != NULL;
}

static pid_t responsible_for(pid_t pid) { return responsible_available() ? responsible(pid) : -1; }

// PROC_PIDCOALITIONINFO is private (xnu bsd/sys/proc_info_private.h): flavor 20.
struct clay_coalitioninfo { uint64_t coalition_id[2]; uint64_t reserved1, reserved2, reserved3; };

static uint64_t coalition_of(pid_t pid) {
	struct clay_coalitioninfo info;
	if (proc_pidinfo(pid, 20, 0, &info, sizeof(info)) != sizeof(info)) return 0;
	return info.coalition_id[0];
}

static pid_t parent_of(pid_t pid) {
	struct proc_bsdinfo info;
	if (proc_pidinfo(pid, PROC_PIDTBSDINFO, 0, &info, sizeof(info)) != sizeof(info)) return -1;
	return (pid_t)info.pbi_ppid;
}

static uint64_t pipe_handle(pid_t pid, int fd) {
	struct pipe_fdinfo info;
	if (proc_pidfdinfo(pid, fd, PROC_PIDFDPIPEINFO, &info, sizeof(info)) != sizeof(info)) return 0;
	return info.pipeinfo.pipe_handle;
}

static int holds_pipe(pid_t pid, uint64_t handle) {
	int bytes = proc_pidinfo(pid, PROC_PIDLISTFDS, 0, NULL, 0);
	if (bytes <= 0) return 0;
	struct proc_fdinfo *fds = malloc(bytes);
	if (!fds) return 0;
	int n = proc_pidinfo(pid, PROC_PIDLISTFDS, 0, fds, bytes) / (int)sizeof(struct proc_fdinfo);
	int found = 0;
	for (int i = 0; i < n && !found; i++)
		if (fds[i].proc_fdtype == PROX_FDTYPE_PIPE && pipe_handle(pid, fds[i].proc_fd) == handle) found = 1;
	free(fds);
	return found;
}
*/
import "C"

import (
	"os"
	"os/exec"
	"strconv"
	"strings"
	"syscall"
	"unsafe"
)

func responsibilityAvailable() bool    { return C.responsible_available() != 0 }
func responsibleFor(pid int) int       { return int(C.responsible_for(C.pid_t(pid))) }
func coalitionOf(pid int) uint64       { return uint64(C.coalition_of(C.pid_t(pid))) }
func parentOf(pid int) int             { return int(C.parent_of(C.pid_t(pid))) }
func holdsPipe(pid int, h uint64) bool { return C.holds_pipe(C.pid_t(pid), C.uint64_t(h)) != 0 }
func killPID(pid int) bool             { return syscall.Kill(pid, syscall.SIGKILL) == nil }

// Alive reports whether a process with this ID still exists.
func Alive(pid int) bool { return syscall.Kill(pid, 0) == nil }

func pipeHandleOf(f *os.File) uint64 {
	return uint64(C.pipe_handle(C.pid_t(os.Getpid()), C.int(f.Fd())))
}

// commandLine is a process's whole command line, as ps shows it. It runs only
// while TestMarkerEnv is set.
func commandLine(pid int) string {
	out, err := exec.Command("/bin/ps", "-o", "command=", "-p", strconv.Itoa(pid)).Output()
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(out))
}

const descendantsAvailable = false

// BecomeSubreaper makes orphaned descendants of this process its own children
// again, so a sweep can find a command that double-forked. Linux only;
// elsewhere it does nothing.
func BecomeSubreaper() error { return nil }

// ReapOrphans waits for every zombie this process adopted as a subreaper,
// except those skip claims (a run leader whose exec.Cmd waits for it). It
// returns how many it reaped.
func ReapOrphans(skip func(pid int) bool) int { return 0 }

func helperRoot(pid, self int) bool { return false }
func closeOnExec(fd uintptr)        { syscall.CloseOnExec(int(fd)) }

func allPIDs() []int {
	n := int(C.proc_listallpids(nil, 0))
	if n <= 0 {
		return nil
	}
	buf := make([]C.pid_t, n+256)
	got := int(C.proc_listallpids(unsafe.Pointer(&buf[0]), C.int(len(buf)*int(unsafe.Sizeof(buf[0])))))
	got = min(max(got, 0), len(buf))
	out := make([]int, 0, got)
	for _, p := range buf[:got] {
		if p > 0 {
			out = append(out, int(p))
		}
	}
	return out
}

func pidPath(pid int) string {
	buf := make([]byte, 4096)
	n := C.proc_pidpath(C.int(pid), unsafe.Pointer(&buf[0]), C.uint32_t(len(buf)))
	if n <= 0 {
		return ""
	}
	return string(buf[:n])
}
