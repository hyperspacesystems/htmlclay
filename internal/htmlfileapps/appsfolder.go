package htmlfileapps

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
)

// AppsFolderName is the folder launchers go in: in ~/Applications on a Mac, in
// the Start menu on Windows.
const AppsFolderName = "Hyperclay Desktop Apps"

// oldAppsFolderName is that folder's name before the app was called Hyperclay Desktop.
const oldAppsFolderName = "HTML Clay Apps"

// OldAppsFolder is where an app from before the rename kept folder's launchers,
// or empty where the folder does not carry the app's name (Linux).
func OldAppsFolder(folder string) string {
	if filepath.Base(folder) != AppsFolderName {
		return ""
	}
	return filepath.Join(filepath.Dir(folder), oldAppsFolderName)
}

// MoveAppsFolder gives old the name folder. It renames the folder itself, so
// everything in it, and a Dock or Finder item that points at it, comes along.
// When folder already holds something, or the system refuses the rename, it
// moves each launcher on its own and leaves whatever else the person keeps in
// old, with the folder, where it is. A missing old is nothing to do.
func MoveAppsFolder(old, folder string) error {
	if info, err := os.Stat(old); errors.Is(err, fs.ErrNotExist) {
		return nil
	} else if err != nil {
		return err
	} else if !info.IsDir() {
		return nil
	}
	if info, err := os.Lstat(folder); err == nil && info.IsDir() {
		_ = os.Remove(folder) // goes only when it is empty
	}
	if _, err := os.Lstat(folder); errors.Is(err, fs.ErrNotExist) && os.Rename(old, folder) == nil {
		return nil
	}
	if err := os.MkdirAll(folder, 0o755); err != nil {
		return err
	}
	entries, err := os.ReadDir(old)
	if err != nil {
		return err
	}
	left := 0
	for _, e := range entries {
		from := filepath.Join(old, e.Name())
		if InstallIDOf(from) == "" {
			if e.Name() != ".DS_Store" {
				left++
			}
			continue
		}
		to, ferr := freeLauncherPath(folder, e.Name())
		if ferr == nil {
			ferr = os.Rename(from, to)
		}
		if ferr != nil {
			err = errors.Join(err, ferr)
			left++
		}
	}
	if left == 0 {
		_ = os.Remove(filepath.Join(old, ".DS_Store"))
		_ = os.Remove(old)
	}
	return err
}

// LauncherAfterMove is where the launcher recorded at path is now, when
// MoveAppsFolder carried it into folder: at the same place, also inside a folder
// the person made, or under a name that was free. It is empty for a launcher
// that is still at path or never was in the old folder.
func LauncherAfterMove(path, id, folder string) string {
	old := OldAppsFolder(folder)
	if old == "" || LauncherOf(path, id) {
		return ""
	}
	rel, err := filepath.Rel(old, path)
	if err != nil || !filepath.IsLocal(rel) {
		return ""
	}
	if same := filepath.Join(folder, rel); LauncherOf(same, id) {
		return same
	}
	if found := LaunchersIn(folder, id); len(found) > 0 {
		return found[0]
	}
	return ""
}

// freeLauncherPath is the first free path in folder for a launcher file called
// name: "Notes.app", then "Notes 2.app", "Notes 3.app" and so on. A rename that
// changes only letter case gets the second one, because the disk still holds
// the first; the host moves it onto the wanted name once the old one is gone.
func freeLauncherPath(folder, name string) (string, error) {
	ext := filepath.Ext(name)
	base := strings.TrimSuffix(name, ext)
	for n := 1; n < 1000; n++ {
		label := base
		if n > 1 {
			label = fmt.Sprintf("%s %d", base, n)
		}
		path := filepath.Join(folder, label+ext)
		if _, err := os.Lstat(path); errors.Is(err, fs.ErrNotExist) {
			return path, nil
		}
	}
	return "", fmt.Errorf("htmlfileapps: no free name for %s", base)
}
