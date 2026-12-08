//go:build !windows

package svcrun

import (
	"os/exec"
	"syscall"
)

// isolate puts the worker in its own process group, so a stop kills it and
// everything it started.
func isolate(cmd *exec.Cmd) {
	if cmd.SysProcAttr == nil {
		cmd.SysProcAttr = &syscall.SysProcAttr{}
	}
	cmd.SysProcAttr.Setpgid = true
}

// attach adds no more containment off Windows: the process group is enough.
func attach(cmd *exec.Cmd) (func(), error) { return nil, nil }

// killTree kills the worker's whole process group.
func killTree(cmd *exec.Cmd) {
	if cmd.Process == nil {
		return
	}
	_ = syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
	_ = cmd.Process.Kill()
}
