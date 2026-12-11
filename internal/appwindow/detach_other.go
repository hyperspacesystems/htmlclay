//go:build !windows

package appwindow

import (
	"os/exec"
	"syscall"
)

// detach gives HTML Clay its own session, so it outlives this window.
func detach(cmd *exec.Cmd, _ bool) { cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true} }
