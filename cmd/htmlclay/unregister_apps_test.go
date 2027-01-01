package main

import (
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/panphora/htmlclay/internal/htmlfileapps"
)

// --unregister removes the Start menu shortcuts of installed HTML file apps,
// renamed ones too, and nothing else, then the Hyperclay Desktop Apps folder once it
// is empty. Bugs that fail it: leaving the shortcuts (2.2.1, where each app
// stayed in Start after Hyperclay Desktop was removed and opened nothing), or deleting
// a shortcut the person put there that is not an app's.
func TestRemoveAppShortcutsRemovesOnlyAppShortcuts(t *testing.T) {
	folder := filepath.Join(t.TempDir(), "Hyperclay Desktop Apps")
	if err := os.MkdirAll(folder, 0o755); err != nil {
		t.Fatal(err)
	}
	write := func(name string, spec htmlfileapps.LNKSpec) string {
		t.Helper()
		data, err := htmlfileapps.BuildLNK(spec)
		if err != nil {
			t.Fatal(err)
		}
		p := filepath.Join(folder, name)
		if err := os.WriteFile(p, data, 0o644); err != nil {
			t.Fatal(err)
		}
		return p
	}
	app := func(name, id string) string {
		return write(name, htmlfileapps.LNKSpec{Target: `C:\Hyperclay Desktop\htmlclay.exe`, Arguments: "--app " + id, AppUserModel: htmlfileapps.WindowsAppID(id)})
	}
	apps := []string{app("Notes.lnk", "0123456789abcdef"), app("My timer.lnk", "fedcba9876543210")}
	mine := write("Notepad.lnk", htmlfileapps.LNKSpec{Target: `C:\Windows\notepad.exe`})
	if n := removeAppShortcuts(folder); n != 2 {
		t.Fatalf("removed %d shortcuts, want 2", n)
	}
	for _, p := range apps {
		if _, err := os.Stat(p); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("%s is still there", p)
		}
	}
	if _, err := os.Stat(mine); err != nil {
		t.Fatalf("removed a shortcut that is not an app's: %v", err)
	}
	if err := os.Remove(mine); err != nil {
		t.Fatal(err)
	}
	removeAppShortcuts(folder)
	if _, err := os.Stat(folder); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("the empty Hyperclay Desktop Apps folder is still there")
	}
}
