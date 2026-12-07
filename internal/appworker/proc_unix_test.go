//go:build !windows

package appworker

import "syscall"

// testProcessAlive reports whether pid still runs: signal 0 checks for it and
// sends nothing.
func testProcessAlive(pid int) bool { return syscall.Kill(pid, 0) == nil }

// testKillProcess ends pid so a failure cannot leave it running.
func testKillProcess(pid int) { syscall.Kill(pid, syscall.SIGKILL) }
