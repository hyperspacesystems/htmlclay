package htmlfileapps

import (
	"os"
	"path/filepath"
	"slices"
	"testing"
)

// LaunchersIn finds an app's launchers by the install id written inside them,
// whatever the person renamed them to, and nothing else. Bugs that fail it:
// matching by file name, which loses a renamed shortcut (2.2.1 on Windows and
// Linux), or listing another app's launcher, a text file or a folder that
// merely ends in .desktop.
func TestLaunchersInFindsRenamedLaunchers(t *testing.T) {
	folder := t.TempDir()
	const other = "fedcba9876543210"
	write := func(name string, data []byte) string {
		t.Helper()
		p := filepath.Join(folder, name)
		if err := os.WriteFile(p, data, 0o644); err != nil {
			t.Fatal(err)
		}
		return p
	}
	entry := func(id string) []byte {
		t.Helper()
		data, err := DesktopEntry(LauncherInfo{ID: id, Name: "Notes"}, filepath.Join(folder, "bin", "htmlclay"))
		if err != nil {
			t.Fatal(err)
		}
		return data
	}
	shortcut := func(id string) []byte {
		t.Helper()
		data, err := BuildLNK(LNKSpec{Target: `C:\Hyperclay Desktop\htmlclay.exe`, Arguments: "--app " + id, AppUserModel: WindowsAppID(id)})
		if err != nil {
			t.Fatal(err)
		}
		return data
	}
	want := []string{
		write("my notes.desktop", entry(lnkTestID)),
		write("Notes (mine).lnk", shortcut(lnkTestID)),
	}
	write(DesktopID(other)+".desktop", entry(other))
	write("Other.lnk", shortcut(other))
	write("notes.txt", entry(lnkTestID))
	if err := os.Mkdir(filepath.Join(folder, "trap.desktop"), 0o755); err != nil {
		t.Fatal(err)
	}
	got := LaunchersIn(folder, lnkTestID)
	slices.Sort(got)
	slices.Sort(want)
	if !slices.Equal(got, want) {
		t.Fatalf("LaunchersIn = %q, want %q", got, want)
	}
	if got := LaunchersIn(filepath.Join(folder, "gone"), lnkTestID); got != nil {
		t.Fatalf("a missing folder = %q, want none", got)
	}
	if got := LaunchersIn(folder, "../notes"); got != nil {
		t.Fatalf("an invalid id = %q, want none", got)
	}
}
