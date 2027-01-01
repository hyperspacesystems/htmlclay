package main

import (
	"os"
	"path/filepath"
	"strings"

	"github.com/panphora/htmlclay/internal/ownfile"
	"github.com/panphora/htmlclay/internal/platform"
	"github.com/panphora/htmlclay/internal/update"
)

// runRenamed starts the program at its new path. Windows keeps reporting the
// old path to a program that renamed itself, so everything that stores the path
// is left to the new process.
func (a *app) runRenamed(_, target string, args []string) error {
	_, err := update.StartDetached(target, args...)
	return err
}

// settleNewName finishes a rename at the start after it: the shortcuts and the
// PATH that named the old program follow, and what is left of it goes. A program
// that was downloaded beside an older one puts the older one in the Recycle Bin
// first.
func (a *app) settleNewName() {
	exe, err := ownProgram()
	if err != nil || updateChannel == "" || !strings.EqualFold(filepath.Base(exe), ownfile.NewProgram+".exe") ||
		update.InProgress(update.UpdatesDir(a.rt.configDir)) {
		return
	}
	from := a.renamedFrom()
	if from == "" {
		from = a.recycleOlderProgram(exe)
	}
	go func() {
		if from != "" {
			if err := ownfile.Follow(from, exe); err != nil {
				a.rt.logger.Printf("Some shortcuts still name the old program: %v", err)
			}
			a.dropRenamedFrom()
			clearOldProgramFolder(filepath.Dir(from))
		}
		clearOldProgramFolder(filepath.Dir(exe))
		if older := filepath.Join(filepath.Dir(filepath.Dir(exe)), "HTMLClay"); ownfile.InstallerFolder(older) {
			clearOldProgramFolder(older)
		}
	}()
}

// recycleOlderProgram puts the older program that opened .htmlclay files until
// now in the Recycle Bin, and answers its path. It leaves a program that is
// newer, or not ours, or that is this one.
func (a *app) recycleOlderProgram(exe string) string {
	old := olderProgram(exe)
	if old == "" {
		return ""
	}
	a.noteRenamedFrom(old)
	if err := moveToRecycleBin(old); err != nil {
		a.dropRenamedFrom()
		a.rt.logger.Printf("Could not put the older %s in the Recycle Bin: %v", old, err)
		return ""
	}
	a.rt.logger.Printf("Put the older %s in the Recycle Bin", old)
	return old
}

func olderProgram(exe string) string {
	old := platform.RegisteredProgram()
	if !strings.EqualFold(filepath.Base(old), ownfile.OldProgram+".exe") || strings.EqualFold(old, exe) {
		return ""
	}
	has := ownfile.ReleaseVersion(old)
	if has == "" || (&update.Release{Version: has}).Newer(version) {
		return ""
	}
	return old
}

// olderAppHolds reports whether the copy already running is an older program
// beside this one, which this one replaces once it is closed.
func olderAppHolds() bool {
	exe, err := ownProgram()
	return err == nil && updateChannel != "" && strings.EqualFold(filepath.Base(exe), ownfile.NewProgram+".exe") && olderProgram(exe) != ""
}

// clearOldProgramFolder removes what the updater and install.ps1 left in the old
// program's folder, and the folder itself when install.ps1 made it and nothing
// of the person's is in it. A file still in use goes at a later start.
func clearOldProgramFolder(dir string) {
	if _, err := os.Stat(filepath.Join(dir, ownfile.OldProgram+".exe")); err == nil {
		return
	}
	for _, left := range []string{".exe.old", ".exe.new"} {
		os.Remove(filepath.Join(dir, ownfile.OldProgram+left))
	}
	if ownfile.InstallerFolder(dir) {
		os.Remove(filepath.Join(dir, "README.txt"))
		os.Remove(filepath.Join(dir, "register.bat"))
		os.Remove(dir)
	}
}
