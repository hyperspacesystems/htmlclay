//go:build windows

package main

import (
	"os/exec"
	"syscall"

	"github.com/panphora/htmlclay/internal/procsweep"
	"golang.org/x/sys/windows"
)

func newAppSession() (*procsweep.Pipe, error) { return nil, nil }

// appChildAttr keeps the window process off the desktop's console without
// hiding its window: CREATE_NO_WINDOW gives it no console at all, while
// HideWindow would pass SW_HIDE to the first window it shows, and the app's
// window would never appear.
func appChildAttr(cmd *exec.Cmd, _ *procsweep.Pipe) {
	cmd.SysProcAttr = &syscall.SysProcAttr{CreationFlags: windows.CREATE_NO_WINDOW}
}
