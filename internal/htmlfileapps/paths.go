package htmlfileapps

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
)

// MaxRelBytes is the longest relative path a page may send.
const MaxRelBytes = 1024

// ErrPathRefused is a picked path or a relative path an app may not use.
var ErrPathRefused = errors.New("htmlfileapps: path refused")

// SafeRel reports whether rel may name something inside a picked folder:
// relative, at most MaxRelBytes, no NUL, and no empty, "." or ".." component
// and no component starting with "." (dot folders such as .ssh and .git, and
// dot files). The worker still refuses links, so this is the first of two checks.
func SafeRel(rel string) bool {
	if rel == "" || len(rel) > MaxRelBytes || filepath.IsAbs(rel) || strings.ContainsRune(rel, 0) || strings.Contains(rel, "\\") {
		return false
	}
	for _, c := range strings.Split(rel, "/") {
		if c == "" || strings.HasPrefix(c, ".") {
			return false
		}
	}
	return true
}

// Pick kinds RootAllowed checks.
const (
	PickFolder = "directory"
	PickFile   = "file"
	PickSave   = "save"
)

// RootAllowed checks a path the person picked in a system panel and returns
// its real path. A folder must be a folder, a file a regular file, and a save
// target a name (that may not exist yet) in an existing folder. The real path
// may not have a component starting with ".", and may not be HTML Clay's config
// folder or inside it, judged by file identity because macOS file names ignore
// case. It may not be ~/Library, a folder above it, or inside it outside its
// cloud folders (libraryRefused).
func RootAllowed(path, kind, configDir string) (string, error) {
	if !filepath.IsAbs(path) || strings.ContainsRune(path, 0) {
		return "", ErrPathRefused
	}
	target := path
	if kind == PickSave {
		target = filepath.Dir(path)
	}
	real, err := filepath.EvalSymlinks(target)
	if err != nil {
		return "", err
	}
	info, err := os.Stat(real)
	if err != nil {
		return "", err
	}
	switch kind {
	case PickFolder, PickSave:
		if !info.IsDir() {
			return "", ErrPathRefused
		}
	case PickFile:
		if !info.Mode().IsRegular() {
			return "", ErrPathRefused
		}
	default:
		return "", ErrPathRefused
	}
	if kind == PickSave {
		name := filepath.Base(path)
		if name == "" || name == "." || name == ".." || strings.HasPrefix(name, ".") {
			return "", ErrPathRefused
		}
		if existing, err := os.Lstat(filepath.Join(real, name)); err == nil && !existing.Mode().IsRegular() {
			return "", ErrPathRefused
		}
		real = filepath.Join(real, name)
	}
	for _, c := range strings.Split(real, string(filepath.Separator)) {
		if strings.HasPrefix(c, ".") {
			return "", ErrPathRefused
		}
	}
	if InsideConfig(real, configDir) || libraryRefused(real) {
		return "", ErrPathRefused
	}
	return real, nil
}

// homeLibrary is the person's ~/Library folder. Tests replace it.
var homeLibrary = func() string {
	home, err := os.UserHomeDir()
	if err != nil {
		return ""
	}
	return filepath.Join(home, "Library")
}

// libraryCloudFolders are the folders inside ~/Library that hold the person's
// own files: iCloud Drive, and the folders Dropbox, Google Drive and OneDrive
// keep through File Provider.
var libraryCloudFolders = []string{"Mobile Documents", "CloudStorage"}

// libraryRefused reports whether real may not be picked because of ~/Library,
// comparing file identity because macOS file names ignore case. ~/Library holds
// what runs at login, browser profiles, keychains and every other app's data,
// so a pick may be neither ~/Library nor a folder above it (the home folder,
// /Users, /), nor inside it except inside its cloud folders. A computer with no
// ~/Library (a Linux test box) refuses nothing here.
func libraryRefused(real string) bool {
	lib := homeLibrary()
	if lib == "" {
		return false
	}
	libInfo, err := os.Stat(lib)
	if err != nil {
		return false
	}
	var clouds []os.FileInfo
	for _, name := range libraryCloudFolders {
		if info, err := os.Stat(filepath.Join(lib, name)); err == nil {
			clouds = append(clouds, info)
		}
	}
	for p := real; ; p = filepath.Dir(p) {
		if info, err := os.Stat(p); err == nil {
			for _, cloud := range clouds {
				if os.SameFile(info, cloud) {
					return false
				}
			}
			if os.SameFile(info, libInfo) {
				return true
			}
		}
		if parent := filepath.Dir(p); parent == p {
			break
		}
	}
	realInfo, err := os.Stat(real)
	if err != nil {
		return false // a save target not made yet contains nothing
	}
	for p := lib; ; p = filepath.Dir(p) {
		if info, err := os.Stat(p); err == nil && os.SameFile(info, realInfo) {
			return true
		}
		if parent := filepath.Dir(p); parent == p {
			return false
		}
	}
}

// InsideConfig reports whether path, or any folder above it, is the config
// folder, comparing file identity rather than names. When the config folder
// itself cannot be read, everything counts as inside, so a failed check refuses.
func InsideConfig(path, configDir string) bool {
	config, err := os.Stat(configDir)
	if err != nil {
		return true
	}
	for p := path; ; p = filepath.Dir(p) {
		if info, err := os.Stat(p); err == nil && os.SameFile(info, config) {
			return true
		}
		if parent := filepath.Dir(p); parent == p {
			return false
		}
	}
}
