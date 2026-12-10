//go:build !windows

package svcrun

import "syscall"

func pidAlive(pid int) bool {
	return pid > 0 && syscall.Kill(pid, 0) == nil
}
