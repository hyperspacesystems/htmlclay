//go:build !windows

package main

import (
	"os"
	"os/exec"
	"syscall"

	"github.com/panphora/htmlclay/internal/procsweep"
)

// newAppSession is the pipe every command of one window process holds (fd 4 in
// a command, fd 3 in the window process), so Hyperclay Desktop can stop what a crashed
// window left running.
func newAppSession() (*procsweep.Pipe, error) { return procsweep.NewPipe() }

// appChildAttr puts the window process in its own process group, so Ctrl+C in
// Hyperclay Desktop's terminal does not reach app windows, and hands it the session pipe as fd 3.
func appChildAttr(cmd *exec.Cmd, session *procsweep.Pipe) {
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	if session != nil {
		cmd.ExtraFiles = []*os.File{session.Write}
	}
}
