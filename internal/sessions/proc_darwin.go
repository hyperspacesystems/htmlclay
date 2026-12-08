//go:build darwin

package sessions

import (
	"errors"

	"golang.org/x/sys/unix"
)

func pidMatches(pid int, procStart int64) bool {
	if pid <= 0 {
		return false
	}
	err := unix.Kill(pid, 0)
	alive := err == nil || errors.Is(err, unix.EPERM)
	if !alive {
		return false
	}
	if procStart <= 0 {
		return true
	}
	wantSec := procStart
	switch {
	case wantSec > 1e12:
		wantSec /= 1000
	case wantSec > 1e9:
	default:
		return true
	}
	kp, err := unix.SysctlKinfoProc("kern.proc.pid", pid)
	if err != nil {
		return true
	}
	startSec := kp.Proc.P_starttime.Sec
	drift := startSec - wantSec
	if drift < 0 {
		drift = -drift
	}
	return drift <= 5
}
