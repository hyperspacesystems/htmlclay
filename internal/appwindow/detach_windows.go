//go:build windows

package appwindow

import (
	"os/exec"
	"syscall"
)

// detach starts Hyperclay Desktop with no console and, when breakaway is true, outside
// any job this window runs in, so it outlives the window.
func detach(cmd *exec.Cmd, breakaway bool) {
	flags := uint32(0x00000008) // DETACHED_PROCESS
	if breakaway {
		flags |= 0x01000000 // CREATE_BREAKAWAY_FROM_JOB
	}
	cmd.SysProcAttr = &syscall.SysProcAttr{CreationFlags: flags}
}
