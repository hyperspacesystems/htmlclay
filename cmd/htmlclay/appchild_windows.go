//go:build windows

package main

import (
	"os"
	"os/exec"
	"syscall"

	"github.com/panphora/htmlclay/internal/procsweep"
	"golang.org/x/sys/windows"
)

func newAppSession() (*procsweep.Pipe, error) { return nil, nil }

// appChildAttr keeps the window process off the desktop's console without
// hiding its window: CREATE_NO_WINDOW gives it no console at all, while
// HideWindow would pass SW_HIDE to the first window it shows, and the app's
// window would never appear. After releaseOwnConsole freed the host's console,
// os.Stderr holds an invalid handle that DuplicateHandle refuses, so leave
// Stderr nil (NUL) unless os.Stderr is a live file or pipe.
func appChildAttr(cmd *exec.Cmd, _ *procsweep.Pipe) {
	cmd.SysProcAttr = &syscall.SysProcAttr{CreationFlags: windows.CREATE_NO_WINDOW}
	if cmd.Stderr == os.Stderr {
		if t, err := windows.GetFileType(windows.Handle(os.Stderr.Fd())); err != nil || t == windows.FILE_TYPE_UNKNOWN {
			cmd.Stderr = nil
		}
	}
}
