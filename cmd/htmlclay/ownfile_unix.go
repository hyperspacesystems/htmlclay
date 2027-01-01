//go:build !windows

package main

import (
	"os"
	"path/filepath"
	"strings"
	"syscall"

	"github.com/panphora/htmlclay/internal/ownfile"
)

// execProgram replaces this process; tests replace it.
var execProgram = syscall.Exec

// runRenamed leaves a link at the old path and becomes the program at the new
// one, in the same process, so a terminal or a service manager that started it
// still has it. It returns only when that failed, with the link gone.
func (a *app) runRenamed(exe, target string, args []string) error {
	if err := ownfile.LeaveLink(exe, target); err != nil {
		return err
	}
	// Nothing to wait for: this process and its lock are what go on.
	args = args[1:]
	a.rt.si.Unlock()
	err := execProgram(target, append([]string{target}, args...), os.Environ())
	if err == nil {
		return nil
	}
	os.Remove(exe)
	if primary, lockErr := a.rt.si.TryLock(); lockErr != nil || !primary {
		fatal("Could not start %s: %v", target, err)
	}
	return err
}

// settleNewName removes what the updater kept beside the old name.
func (a *app) settleNewName() {
	exe, err := ownProgram()
	if err != nil || filepath.Base(exe) != ownfile.NewProgram {
		return
	}
	old := filepath.Join(filepath.Dir(exe), ownfile.OldProgram)
	if to, err := os.Readlink(old); err != nil || strings.TrimPrefix(to, filepath.Dir(exe)+"/") != ownfile.NewProgram {
		return
	}
	for _, left := range []string{".prev", ".new"} {
		os.Remove(filepath.Join(filepath.Dir(exe), "."+ownfile.OldProgram+left))
	}
}

// moveToOlderPlace is for a program opened inside its zip, which only Explorer does.
func (a *app) moveToOlderPlace() bool { return false }

// olderAppHolds is a Windows question: install.sh and the Mac app replace the
// old file themselves.
func olderAppHolds() bool { return false }
