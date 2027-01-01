package main

import (
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"

	"github.com/panphora/htmlclay/internal/htmlfileapps"
)

// textUnregisteredApps is the line --unregister prints after it removed the
// Start menu shortcuts of installed HTML file apps; %d is how many.
const textUnregisteredApps = "Removed %d Start menu shortcuts for installed HTML file apps. App settings stay with the rest of Hyperclay Desktop's settings."

// unregisterAppShortcuts is --unregister's part for HTML file apps on Windows:
// it removes their Start menu shortcuts, which would otherwise stay in Start
// and open nothing once hyperclay.exe is deleted. The apps' records and data stay
// with the rest of the config folder. Linux has uninstall.sh, and a Mac app is
// a bundle the person throws away.
func unregisterAppShortcuts(stderr io.Writer) {
	if runtime.GOOS != "windows" {
		return
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return
	}
	folder := htmlfileapps.WindowsAppsFolder(home)
	if n := removeAppShortcuts(folder) + removeAppShortcuts(htmlfileapps.OldAppsFolder(folder)); n > 0 {
		_ = htmlfileapps.Unregister(folder)
		fmt.Fprintf(stderr, "[htmlclay] "+textUnregisteredApps+"\n", n)
	}
}

// removeAppShortcuts deletes the shortcuts in folder that name an install id,
// whatever the person renamed them to, and then the folder once it is empty.
// It reports how many it deleted. A shortcut the person put there that is not
// an app's stays.
func removeAppShortcuts(folder string) int {
	entries, err := os.ReadDir(folder)
	if err != nil {
		return 0
	}
	n := 0
	for _, e := range entries {
		if !strings.EqualFold(filepath.Ext(e.Name()), ".lnk") || !e.Type().IsRegular() {
			continue
		}
		p := filepath.Join(folder, e.Name())
		if htmlfileapps.InstallIDOf(p) == "" {
			continue
		}
		if os.Remove(p) == nil {
			n++
		}
	}
	_ = os.Remove(folder)
	return n
}
