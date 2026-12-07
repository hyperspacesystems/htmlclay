//go:build windows

package browser

import (
	"errors"
	"os/exec"
	"syscall"

	"golang.org/x/sys/windows"
)

func OpenURL(url string) error {
	cmd := exec.Command("cmd", "/c", "start", "", url)
	cmd.SysProcAttr = &syscall.SysProcAttr{CreationFlags: windows.CREATE_NO_WINDOW}
	return cmd.Run()
}

// Reveal opens Explorer with path selected. Explorer exits with status 1 even
// when it succeeded, so an exit status is not a failure here.
func Reveal(path string) error {
	cmd := exec.Command("explorer")
	cmd.SysProcAttr = &syscall.SysProcAttr{CreationFlags: windows.CREATE_NO_WINDOW, CmdLine: revealCommandLine(path)}
	err := cmd.Run()
	var exitErr *exec.ExitError
	if err != nil && !errors.As(err, &exitErr) {
		return err
	}
	return nil
}

// OpenFolder opens dir in Explorer.
func OpenFolder(dir string) error { return shellOpen(dir) }

// OpenDocument opens a document file in its default app.
func OpenDocument(path string) error { return shellOpen(path) }

// shellOpen asks the shell to open path with its default handler. It never goes
// through cmd, which reads & and ^ in a file name as commands.
func shellOpen(path string) error {
	verb, err := windows.UTF16PtrFromString("open")
	if err != nil {
		return err
	}
	file, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return err
	}
	return windows.ShellExecute(0, verb, file, nil, nil, windows.SW_SHOWNORMAL)
}
