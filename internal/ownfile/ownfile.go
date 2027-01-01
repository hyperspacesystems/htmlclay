// Package ownfile gives the app's own file the name the app has now. Versions up
// to 2.4.0 were HTMLClay.app, htmlclay.exe and htmlclay. An update always
// installs at the path the app already has, so a new version renames itself, at
// its first start after the update's verdict.
package ownfile

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

const (
	OldBundle  = "HTMLClay.app"
	NewBundle  = "Hyperclay Desktop.app"
	OldProgram = "htmlclay"
	NewProgram = "hyperclay"

	oldWindowsFolder = "HTMLClay"
	newWindowsFolder = "Hyperclay Desktop"
)

// ErrTaken means something else has the new name already.
var ErrTaken = errors.New("something else has the new name")

// Target is where file belongs under the new name: the .app on macOS, the
// program elsewhere. It answers false for a file that has the new name, and for
// one the person named themselves. On Windows the folder install.ps1 makes gets
// the new name too; a folder of the person's own keeps its name.
func Target(goos, file string) (string, bool) {
	switch goos {
	case "darwin":
		if filepath.Base(file) == OldBundle {
			return filepath.Join(filepath.Dir(file), NewBundle), true
		}
	case "windows":
		dir, base := splitWindows(file)
		if strings.EqualFold(base, OldProgram+".exe") {
			if InstallerFolder(dir) {
				parent, _ := splitWindows(dir)
				dir = parent + `\` + newWindowsFolder
			}
			return dir + `\` + NewProgram + ".exe", true
		}
	case "linux":
		if filepath.Base(file) == OldProgram {
			return filepath.Join(filepath.Dir(file), NewProgram), true
		}
	}
	return "", false
}

// InstallerFolder reports whether dir is Programs\HTMLClay, the folder older
// versions of install.ps1 made for the program.
func InstallerFolder(dir string) bool {
	parent, base := splitWindows(dir)
	_, programs := splitWindows(parent)
	return strings.EqualFold(base, oldWindowsFolder) && strings.EqualFold(programs, "Programs")
}

// MovesFirst reports whether a new Windows program at exe belongs where the older
// copy at old is before that copy goes. Windows empties temp by itself, which is
// where a program opened inside its zip runs, and people clean downloads. The
// shortcuts and the file types must not end up naming a file in either.
func MovesFirst(exe, old, temp, downloads string) bool {
	return staying(exe, temp, downloads) < staying(old, temp, downloads)
}

func staying(file, temp, downloads string) int {
	switch {
	case inWindowsFolder(file, temp):
		return 0
	case inWindowsFolder(file, downloads):
		return 1
	}
	return 2
}

func inWindowsFolder(file, dir string) bool {
	dir = strings.TrimRight(dir, `\`)
	return dir != "" && len(file) > len(dir) && file[len(dir)] == '\\' && strings.EqualFold(file[:len(dir)], dir)
}

func splitWindows(path string) (dir, base string) {
	i := strings.LastIndexAny(path, `\/`)
	if i < 0 {
		return "", path
	}
	return path[:i], path[i+1:]
}

// Take renames file to target. It never replaces anything: a target that exists
// is ErrTaken, and nothing has moved after any error.
func Take(file, target string) error {
	info, err := os.Lstat(file)
	if err != nil {
		return err
	}
	if info.Mode()&os.ModeSymlink != 0 {
		return fmt.Errorf("%s is a link", file)
	}
	if _, err := os.Lstat(target); err == nil {
		return ErrTaken
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	dir := filepath.Dir(target)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	if err := os.Rename(file, target); err != nil {
		if dir != filepath.Dir(file) {
			os.Remove(dir)
		}
		return err
	}
	return nil
}

// LeaveLink puts a link at file, the old name, that opens target. The docs gave
// people and their coding agents the old path to run. Nothing may be at file.
func LeaveLink(file, target string) error {
	to := target
	if filepath.Dir(file) == filepath.Dir(target) {
		to = filepath.Base(target)
	}
	if err := os.Symlink(to, file); err != nil {
		return err
	}
	hideLink(file)
	return nil
}
