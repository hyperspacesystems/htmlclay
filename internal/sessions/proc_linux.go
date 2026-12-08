//go:build linux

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
	return err == nil || errors.Is(err, unix.EPERM)
}
