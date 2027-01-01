package htmlfileapps

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestSafeRel(t *testing.T) {
	for rel, want := range map[string]bool{
		"notes/a.md":                    true,
		"a b/ünï.txt":                   true,
		"":                              false,
		"/etc/hosts":                    false,
		"../x":                          false,
		"notes/../../x":                 false,
		"notes/./a":                     false,
		"notes//a":                      false,
		"notes/":                        false,
		".ssh/id_ed25519":               false,
		"notes/.git/config":             false,
		"notes/.env":                    false,
		"a\x00b":                        false,
		`notes\a`:                       false,
		strings.Repeat("a", 1025):       false,
		strings.Repeat("a/", 511) + "b": true,
	} {
		if got := SafeRel(rel); got != want {
			t.Errorf("SafeRel(%q) = %v, want %v", rel, got, want)
		}
	}
}

func TestRootAllowed(t *testing.T) {
	saved := homeLibrary
	homeLibrary = func() string { return "" }
	t.Cleanup(func() { homeLibrary = saved })
	base, _ := filepath.EvalSymlinks(t.TempDir())
	home := filepath.Join(base, "home")
	config := filepath.Join(home, "Library", "Application Support", "htmlclay")
	for _, d := range []string{"Notes", ".ssh", "Library/Application Support/htmlclay/apps"} {
		os.MkdirAll(filepath.Join(home, d), 0o755)
	}
	os.WriteFile(filepath.Join(home, "Notes", "a.md"), []byte("x"), 0o644)
	os.Symlink(filepath.Join(home, "Notes"), filepath.Join(base, "notes-link"))
	os.Symlink(filepath.Join(home, ".ssh"), filepath.Join(base, "ssh-link"))

	ok := []struct{ path, kind, real string }{
		{filepath.Join(home, "Notes"), PickFolder, filepath.Join(home, "Notes")},
		{filepath.Join(base, "notes-link"), PickFolder, filepath.Join(home, "Notes")},
		{home, PickFolder, home},
		{filepath.Join(home, "Notes", "a.md"), PickFile, filepath.Join(home, "Notes", "a.md")},
		{filepath.Join(home, "Notes", "new.md"), PickSave, filepath.Join(home, "Notes", "new.md")},
	}
	for _, c := range ok {
		real, err := RootAllowed(c.path, c.kind, config)
		if err != nil || real != c.real {
			t.Errorf("RootAllowed(%s, %s) = %q, %v; want %q", c.path, c.kind, real, err, c.real)
		}
	}
	refused := []struct{ name, path, kind string }{
		{"a dot folder", filepath.Join(home, ".ssh"), PickFolder},
		{"a link to a dot folder", filepath.Join(base, "ssh-link"), PickFolder},
		{"the config folder", config, PickFolder},
		{"inside the config folder", filepath.Join(config, "apps"), PickFolder},
		{"inside the config folder in another case", filepath.Join(home, "LIBRARY", "application support", "HTMLClay", "apps"), PickFolder},
		{"a file picked as a folder", filepath.Join(home, "Notes", "a.md"), PickFolder},
		{"a folder picked as a file", filepath.Join(home, "Notes"), PickFile},
		{"saving a dot file", filepath.Join(home, "Notes", ".env"), PickSave},
		{"saving over a folder", filepath.Join(home, "Notes"), PickSave},
		{"a relative path", "Notes", PickFolder},
		{"an unknown kind", filepath.Join(home, "Notes"), "volume"},
	}
	for _, c := range refused {
		if real, err := RootAllowed(c.path, c.kind, config); err == nil {
			t.Errorf("%s: allowed as %q", c.name, real)
		}
	}
	if _, err := RootAllowed(filepath.Join(home, "gone"), PickFolder, config); err == nil || errors.Is(err, ErrPathRefused) {
		t.Errorf("a missing folder: %v, want a not-found error", err)
	}
}

// TestAPickNeverReachesLibrary: a picked folder can never be ~/Library, a
// folder above it, or a folder inside it other than the cloud folders, so an app
// given the home folder cannot write a LaunchAgent that runs at login or read
// browser profiles. Bug that fails it: libraryRefused checking only inside
// ~/Library, so picking the home folder is allowed.
func TestAPickNeverReachesLibrary(t *testing.T) {
	base, _ := filepath.EvalSymlinks(t.TempDir())
	home := filepath.Join(base, "home")
	lib := filepath.Join(home, "Library")
	for _, d := range []string{"Notes", "Library/LaunchAgents", "Library/Mobile Documents/com~apple~CloudDocs/Notes", "Library/CloudStorage/Dropbox/Notes"} {
		if err := os.MkdirAll(filepath.Join(home, d), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	config := filepath.Join(base, "config")
	if err := os.MkdirAll(config, 0o755); err != nil {
		t.Fatal(err)
	}
	saved := homeLibrary
	homeLibrary = func() string { return lib }
	t.Cleanup(func() { homeLibrary = saved })

	for _, c := range []struct{ path, kind string }{
		{filepath.Join(home, "Notes"), PickFolder},
		{filepath.Join(lib, "Mobile Documents", "com~apple~CloudDocs", "Notes"), PickFolder},
		{filepath.Join(lib, "CloudStorage", "Dropbox", "Notes"), PickFolder},
		{filepath.Join(lib, "CloudStorage", "Dropbox", "Notes", "new.md"), PickSave},
	} {
		if _, err := RootAllowed(c.path, c.kind, config); err != nil {
			t.Errorf("RootAllowed(%s, %s) = %v, want allowed", c.path, c.kind, err)
		}
	}
	for _, c := range []struct{ name, path, kind string }{
		{"the home folder", home, PickFolder},
		{"a folder above the home folder", base, PickFolder},
		{"~/Library", lib, PickFolder},
		{"LaunchAgents", filepath.Join(lib, "LaunchAgents"), PickFolder},
		{"saving into LaunchAgents", filepath.Join(lib, "LaunchAgents", "x.plist"), PickSave},
		{"LaunchAgents in another case", filepath.Join(home, "LIBRARY", "launchagents"), PickFolder},
	} {
		if real, err := RootAllowed(c.path, c.kind, config); err == nil {
			t.Errorf("%s: allowed as %q", c.name, real)
		}
	}
}

// TestRootAllowedSaysWhy: a refused pick says why, so the panel can name what
// to pick instead, and the home folder and ~/Library get different reasons.
// Guards D40. Bug that fails it: libraryRefused answering library for the home
// folder, which would tell the person the wrong reason.
func TestRootAllowedSaysWhy(t *testing.T) {
	base, _ := filepath.EvalSymlinks(t.TempDir())
	home := filepath.Join(base, "home")
	lib := filepath.Join(home, "Library")
	for _, d := range []string{"Library/Mobile Documents/notes", "Library/Preferences", ".ssh", "Documents"} {
		if err := os.MkdirAll(filepath.Join(home, d), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	config := filepath.Join(base, "config")
	if err := os.MkdirAll(config, 0o755); err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(home, "Documents", "notes.txt")
	if err := os.WriteFile(file, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	saved := homeLibrary
	homeLibrary = func() string { return lib }
	t.Cleanup(func() { homeLibrary = saved })

	for _, c := range []struct{ name, path, kind, reason string }{
		{"the home folder", home, PickFolder, RefusedHome},
		{"a folder above the home folder", base, PickFolder, RefusedHome},
		{"~/Library", lib, PickFolder, RefusedLibrary},
		{"a folder inside ~/Library", filepath.Join(lib, "Preferences"), PickFolder, RefusedLibrary},
		{"a hidden folder", filepath.Join(home, ".ssh"), PickFolder, RefusedHidden},
		{"Hyperclay Desktop's settings folder", config, PickFolder, RefusedConfig},
		{"a file picked as a folder", file, PickFolder, RefusedKind},
	} {
		_, err := RootAllowed(c.path, c.kind, config)
		var why *PathRefusal
		if !errors.As(err, &why) {
			t.Errorf("%s: RootAllowed = %v, want a refusal that says why", c.name, err)
			continue
		}
		if why.Reason != c.reason {
			t.Errorf("%s: refusal reason = %q, want %q", c.name, why.Reason, c.reason)
		}
		if !errors.Is(err, ErrPathRefused) {
			t.Errorf("%s: errors.Is(err, ErrPathRefused) = false", c.name)
		}
	}
	if _, err := RootAllowed(filepath.Join(lib, "Mobile Documents", "notes"), PickFolder, config); err != nil {
		t.Errorf("an iCloud Drive folder = %v, want allowed", err)
	}
}

// TestAPickNeverReachesHomeWithoutLibrary: on Linux there is no ~/Library
// folder, and RootAllowed still refuses the home folder and any folder above
// it while allowing folders inside the home folder. Bug that fails it:
// libraryRefused returning "" when os.Stat(lib) fails.
func TestAPickNeverReachesHomeWithoutLibrary(t *testing.T) {
	base, _ := filepath.EvalSymlinks(t.TempDir())
	home := filepath.Join(base, "home")
	if err := os.MkdirAll(filepath.Join(home, "Notes"), 0o755); err != nil {
		t.Fatal(err)
	}
	config := filepath.Join(base, "config")
	if err := os.MkdirAll(config, 0o755); err != nil {
		t.Fatal(err)
	}
	saved := homeLibrary
	homeLibrary = func() string { return filepath.Join(home, "Library") }
	t.Cleanup(func() { homeLibrary = saved })

	if _, err := RootAllowed(filepath.Join(home, "Notes"), PickFolder, config); err != nil {
		t.Fatalf("Notes inside home = %v, want allowed", err)
	}
	for _, c := range []struct{ name, path string }{
		{"the home folder", home},
		{"a folder above the home folder", base},
	} {
		_, err := RootAllowed(c.path, PickFolder, config)
		var why *PathRefusal
		if !errors.As(err, &why) || why.Reason != RefusedHome {
			t.Errorf("%s: RootAllowed = %v, want RefusedHome", c.name, err)
		}
	}

	// Symlinked home (/home -> /var/home on atomic Linux desktops): /var above
	// the resolved home must also be refused as RefusedHome.
	varHome := filepath.Join(base, "var", "home", "sam")
	if err := os.MkdirAll(filepath.Join(varHome, "Notes"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(base, "var", "home"), filepath.Join(base, "symhome")); err != nil {
		t.Fatal(err)
	}
	homeLibrary = func() string { return filepath.Join(base, "symhome", "sam", "Library") }
	if _, err := RootAllowed(filepath.Join(base, "var"), PickFolder, config); err == nil {
		t.Fatal("folder above a symlinked home was allowed")
	} else {
		var why *PathRefusal
		if !errors.As(err, &why) || why.Reason != RefusedHome {
			t.Fatalf("folder above a symlinked home = %v, want RefusedHome", err)
		}
	}
}
