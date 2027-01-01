package main

import (
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/panphora/htmlclay/internal/ownfile"
	"github.com/panphora/htmlclay/internal/platform"
	"github.com/panphora/htmlclay/internal/update"
	"golang.org/x/sys/windows"
)

// runRenamed starts the program at its new path. Windows keeps reporting the
// old path to a program that renamed itself, so everything that stores the path
// is left to the new process.
func (a *app) runRenamed(_, target string, args []string) error {
	_, err := update.StartDetached(target, args...)
	return err
}

// moveToOlderPlace copies a program that runs from inside its zip, or from
// Downloads, to where the older copy it replaces is, and starts it there. True
// means the caller exits. The older copy goes at that start.
func (a *app) moveToOlderPlace() bool {
	exe, err := ownProgram()
	if err != nil || a.shell || a.noTray || updateChannel == "" || !strings.EqualFold(filepath.Base(exe), ownfile.NewProgram+".exe") ||
		update.InProgress(update.UpdatesDir(a.rt.configDir)) {
		return false
	}
	for _, old := range olderPrograms(exe) {
		target, ok := ownfile.Target("windows", old)
		if !ok || !movesFirst(exe, old) || !nameFree(old, target) {
			continue
		}
		if err := placeProgram(exe, target); err != nil {
			a.rt.logger.Printf("Could not copy the program to %s: %v", target, err)
			continue
		}
		if err := a.runRenamed(exe, target, renamedArgs(os.Args[1:], os.Getpid())); err != nil {
			os.Remove(target)
			a.rt.logger.Printf("Could not start %s: %v", target, err)
			continue
		}
		a.rt.logger.Printf("Copied the program from %s to %s, where the older one is", exe, target)
		return true
	}
	return false
}

func placeProgram(exe, target string) error {
	if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
		return err
	}
	staged, err := update.Stage(exe, target)
	if err != nil {
		return err
	}
	if err := os.Rename(staged, target); err != nil {
		os.Remove(staged)
		return err
	}
	return nil
}

// movesFirst compares real paths, because the temp folder's name can be the
// short form with a ~ in it.
func movesFirst(exe, old string) bool {
	real := func(path string) string {
		if full, err := filepath.EvalSymlinks(path); err == nil {
			return full
		}
		return path
	}
	downloads, _ := windows.KnownFolderPath(windows.FOLDERID_Downloads, 0)
	return ownfile.MovesFirst(real(exe), real(old), real(os.TempDir()), real(downloads))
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
// notes their paths, so their shortcuts follow. An older copy stays while this
// one runs from a folder that is emptied (moveToOlderPlace could not move it).
func (a *app) recycleOlderPrograms(exe string) {
	for _, old := range olderPrograms(exe) {
		if movesFirst(exe, old) {
			continue
		}
		if err := trashPath(old); err != nil {
			a.rt.logger.Printf("Could not put the older %s in the Recycle Bin: %v", old, err)
			continue
		}
		a.noteRenamedFrom(old)
		a.rt.logger.Printf("Put the older %s in the Recycle Bin", old)
	}
}

// olderPrograms are the copies with the old name that this program replaces: the
// one .hyperclay files open with, one in the same folder, and the one install.ps1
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
