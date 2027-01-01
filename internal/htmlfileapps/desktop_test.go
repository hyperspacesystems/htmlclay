//go:build !windows

package htmlfileapps

import (
	"bytes"
	"image/png"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// The launcher runs the app through Hyperclay Desktop and carries its install id.
// Bug that fails it: Exec naming the HTML file instead of --app <id>.
func TestDesktopEntryRunsTheAppAndNamesItsInstall(t *testing.T) {
	id := NewID()
	text, err := DesktopEntry(LauncherInfo{ID: id, Name: "Focus Timer"}, "/home/sam/.local/bin/htmlclay")
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		"Name=Focus Timer\n",
		`Exec="/home/sam/.local/bin/htmlclay" --app ` + id + "\n",
		"Icon=htmlclay-htmlfileapp-" + id + "\n",
		"StartupWMClass=htmlclay-htmlfileapp-" + id + "\n",
		"X-HTMLClay-InstallID=" + id + "\n",
	} {
		if !strings.Contains(string(text), want) {
			t.Errorf("missing %q in\n%s", want, text)
		}
	}
}

// Exec quoting follows the spec's two layers. Bug that fails it: escaping a
// backslash once, which the string escape eats before the quoting rule runs.
func TestExecQuoteEscapesWhatTheSpecReserves(t *testing.T) {
	got := execQuote(`/opt/My "Clay"/$x/50%/a\b`)
	want := `"/opt/My \\"Clay\\"/\\$x/50%%/a\\\\b"`
	if got != want {
		t.Fatalf("execQuote = %s, want %s", got, want)
	}
}

// Building writes the desktop file, a 256 px icon beside the launchers
// folder, and a seal whose identity names the install. Bug that fails it:
// LauncherOf still demanding a folder, so the new launcher never counts.
func TestBuildDesktopLauncherWritesTheFileAndItsIcon(t *testing.T) {
	share := filepath.Join(t.TempDir(), "share")
	folder := filepath.Join(share, "applications")
	icon, err := Monogram("Notes")
	if err != nil {
		t.Fatal(err)
	}
	icns, err := ICNS(icon)
	if err != nil {
		t.Fatal(err)
	}
	id := NewID()
	seal, err := BuildDesktopLauncher(folder, LauncherInfo{ID: id, Name: "Notes"}, "/usr/bin/htmlclay", icns)
	if err != nil {
		t.Fatal(err)
	}
	if seal.LauncherPath != filepath.Join(folder, "htmlclay-htmlfileapp-"+id+".desktop") || seal.BundleID != "htmlclay-htmlfileapp-"+id {
		t.Fatalf("seal = %+v", seal)
	}
	if !LauncherOf(seal.LauncherPath, id) || InstallIDOf(seal.LauncherPath) != id {
		t.Fatal("the new launcher does not count as this app's")
	}
	data, err := os.ReadFile(filepath.Join(share, "icons", "hicolor", "256x256", "apps", "htmlclay-htmlfileapp-"+id+".png"))
	if err != nil {
		t.Fatal(err)
	}
	img, err := png.Decode(bytes.NewReader(data))
	if err != nil || img.Bounds().Dx() != 256 {
		t.Fatalf("icon: %v, %v", err, img)
	}
}

// Only the [Desktop Entry] group names the install, and only a regular file
// counts. Bug that fails it: reading the key from any group.
func TestADesktopFileOnlyCountsWhereTheSpecSays(t *testing.T) {
	dir := t.TempDir()
	id := NewID()
	other := filepath.Join(dir, "a.desktop")
	os.WriteFile(other, []byte("[Desktop Entry]\nName=A\n[Desktop Action x]\nX-HTMLClay-InstallID="+id+"\n"), 0o644)
	if InstallIDOf(other) != "" {
		t.Fatal("a key outside [Desktop Entry] named the install")
	}
	folder := filepath.Join(dir, "b.desktop")
	os.Mkdir(folder, 0o755)
	if LauncherPresent(folder) {
		t.Fatal("a folder named .desktop counted as a launcher")
	}
	trashed := filepath.Join(dir, "Trash", "files", "c.desktop")
	os.MkdirAll(filepath.Dir(trashed), 0o755)
	os.WriteFile(trashed, []byte("[Desktop Entry]\nX-HTMLClay-InstallID="+id+"\n"), 0o644)
	if LauncherPresent(trashed) {
		t.Fatal("a launcher in the Trash counted")
	}
}

// A Linux app's data is its two WebKitGTK folders and its icon, under the XDG
// folders. Bug that fails it: AppDataPaths answering nil for a Linux ID, which
// leaves the app's cookies behind after Uninstall.
func TestAppDataPathsForALinuxApp(t *testing.T) {
	t.Setenv("XDG_DATA_HOME", "/x/data")
	t.Setenv("XDG_CACHE_HOME", "/x/cache")
	id := NewID()
	got := AppDataPaths("/home/sam", DesktopID(id))
	want := []string{"/x/data/htmlclay-apps/" + id, "/x/cache/htmlclay-apps/" + id, "/x/data/icons/hicolor/256x256/apps/htmlclay-htmlfileapp-" + id + ".png"}
	if strings.Join(got, "|") != strings.Join(want, "|") {
		t.Fatalf("AppDataPaths = %q", got)
	}
	if AppDataPaths("/home/sam", "htmlclay-htmlfileapp-nothex") != nil {
		t.Fatal("a malformed ID named folders")
	}
}

// At start, a Linux launcher is pointed at the program running now: the
// AppImage file when Hyperclay Desktop runs from one. Only the desktop file changes;
// its icon and the app's data stay, a second start writes nothing, and another
// app's file is never rewritten. Bugs that fail it: comparing nothing and never
// rewriting, rewriting a file that names another install, or a launcher that
// runs the AppImage's mount, which is gone once Hyperclay Desktop quits, or trusting an
// $APPIMAGE that another AppImage program passed down to a Hyperclay Desktop outside it.
func TestRepairDesktopLauncherPointsAtTheRunningProgram(t *testing.T) {
	home := t.TempDir()
	folder := filepath.Join(home, "share", "applications")
	icon, err := Monogram("Notes")
	if err != nil {
		t.Fatal(err)
	}
	icns, err := ICNS(icon)
	if err != nil {
		t.Fatal(err)
	}
	info := LauncherInfo{ID: NewID(), Name: "Notes"}
	seal, err := BuildDesktopLauncher(folder, info, "/tmp/.mount_HTMLClxyz/usr/bin/htmlclay", icns)
	if err != nil {
		t.Fatal(err)
	}
	iconPath := desktopIconFor(folder, info.ID)
	iconBefore, err := os.ReadFile(iconPath)
	if err != nil {
		t.Fatal(err)
	}
	data, _ := WindowDataDirs(home, info.ID)
	if err := os.MkdirAll(data, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(data, "localstorage"), []byte("kept"), 0o644); err != nil {
		t.Fatal(err)
	}
	appImage := filepath.Join(home, "Applications", "Hyperclay Desktop.AppImage")
	if err := os.MkdirAll(filepath.Dir(appImage), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(appImage, []byte("ELF"), 0o755); err != nil {
		t.Fatal(err)
	}
	exe := appImageOr(appImage, "/tmp/.mount_HTMLClabc", "/tmp/.mount_HTMLClabc/usr/bin/htmlclay")
	changed, err := RepairDesktopLauncher(seal.LauncherPath, info, exe)
	if err != nil || !changed {
		t.Fatalf("repair = %v, %v, want a rewrite", changed, err)
	}
	if got, want := desktopValue(seal.LauncherPath, "Exec"), desktopExec(appImage, info.ID); got != want {
		t.Fatalf("Exec = %q, want %q", got, want)
	}
	if InstallIDOf(seal.LauncherPath) != info.ID {
		t.Fatal("the repaired launcher no longer names its install")
	}
	if after, err := os.ReadFile(iconPath); err != nil || !bytes.Equal(after, iconBefore) {
		t.Fatalf("the icon changed: %v", err)
	}
	if kept, err := os.ReadFile(filepath.Join(data, "localstorage")); err != nil || string(kept) != "kept" {
		t.Fatalf("the app's data changed: %q, %v", kept, err)
	}
	if changed, err := RepairDesktopLauncher(seal.LauncherPath, info, exe); err != nil || changed {
		t.Fatalf("second repair = %v, %v, want nothing to do", changed, err)
	}
	other := LauncherInfo{ID: NewID(), Name: "Other"}
	before, _ := os.ReadFile(seal.LauncherPath)
	if _, err := RepairDesktopLauncher(seal.LauncherPath, other, exe); err == nil {
		t.Fatal("repaired a desktop file that names another install")
	}
	if after, _ := os.ReadFile(seal.LauncherPath); !bytes.Equal(before, after) {
		t.Fatal("another install's repair rewrote the file")
	}
	mounted := "/tmp/.mount_HTMLClabc/usr/bin/htmlclay"
	for _, tc := range []struct{ appImage, appDir, exe, want string }{
		{"", "/tmp/.mount_HTMLClabc", mounted, mounted},
		{"Hyperclay Desktop.AppImage", "/tmp/.mount_HTMLClabc", mounted, mounted},
		{filepath.Join(home, "missing.AppImage"), "/tmp/.mount_HTMLClabc", mounted, mounted},
		{filepath.Dir(appImage), "/tmp/.mount_HTMLClabc", mounted, mounted},
		{appImage, "/tmp/.mount_HTMLClabc", mounted, appImage},
		{appImage, "/tmp/.mount_OtherApp", "/usr/bin/htmlclay", "/usr/bin/htmlclay"},
		{appImage, "", "/usr/bin/htmlclay", "/usr/bin/htmlclay"},
		{appImage, "/tmp/.mount_HTMLCl", mounted, mounted},
	} {
		if got := appImageOr(tc.appImage, tc.appDir, tc.exe); got != tc.want {
			t.Errorf("appImageOr(%q, %q, %q) = %q, want %q", tc.appImage, tc.appDir, tc.exe, got, tc.want)
		}
	}
}
