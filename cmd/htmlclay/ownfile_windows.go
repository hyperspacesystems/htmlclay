package main

import (
	"os"
	"path/filepath"
	"slices"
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
	a.recycleOlderPrograms(exe)
	from := a.renamedFrom()
	go func() {
		for _, old := range from {
			if err := ownfile.Follow(old, exe); err != nil {
				a.rt.logger.Printf("Some shortcuts still name %s: %v", old, err)
			}
			clearOldProgramFolder(filepath.Dir(old))
		}
		a.dropRenamedFrom()
		clearOldProgramFolder(filepath.Dir(exe))
		if older := filepath.Join(filepath.Dir(filepath.Dir(exe)), "HTMLClay"); ownfile.InstallerFolder(older) {
			clearOldProgramFolder(older)
		}
	}()
}

// recycleOlderPrograms puts older copies of the program in the Recycle Bin and
// notes their paths, so their shortcuts follow.
func (a *app) recycleOlderPrograms(exe string) {
	for _, old := range olderPrograms(exe) {
		if err := trashPath(old); err != nil {
			a.rt.logger.Printf("Could not put the older %s in the Recycle Bin: %v", old, err)
			continue
		}
		a.noteRenamedFrom(old)
		a.rt.logger.Printf("Put the older %s in the Recycle Bin", old)
	}
}

// olderPrograms are the copies with the old name that this program replaces: the
// one .htmlclay files open with, one in the same folder, and the one install.ps1
// made. A program that is newer, or not ours, stays.
func olderPrograms(exe string) []string {
	const name = ownfile.OldProgram + ".exe"
	dir := filepath.Dir(exe)
	candidates := []string{platform.RegisteredProgram(), filepath.Join(dir, name)}
	if older := filepath.Join(filepath.Dir(dir), "HTMLClay"); ownfile.InstallerFolder(older) {
		candidates = append(candidates, filepath.Join(older, name))
	}
	var found []string
	for _, old := range candidates {
		if !strings.EqualFold(filepath.Base(old), name) || slices.ContainsFunc(found, func(have string) bool { return strings.EqualFold(have, old) }) {
			continue
		}
		if has := ownfile.ReleaseVersion(old); has != "" && !(&update.Release{Version: has}).Newer(version) {
			found = append(found, old)
		}
	}
	return found
}

// olderAppHolds reports whether the copy already running is an older program
// beside this one, which this one replaces once it is closed.
func olderAppHolds() bool {
	exe, err := ownProgram()
	return err == nil && updateChannel != "" && strings.EqualFold(filepath.Base(exe), ownfile.NewProgram+".exe") && len(olderPrograms(exe)) > 0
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
