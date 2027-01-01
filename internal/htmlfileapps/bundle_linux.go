//go:build linux

package htmlfileapps

import (
	"context"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"time"
)

// AppsFolder is where launchers go on this OS.
func AppsFolder(home string) string { return DesktopAppsFolder(home) }

// launcherExecutable is the binary a desktop file runs: this one, with links
// resolved, so a launcher keeps working when the person's PATH changes, or the
// AppImage file Hyperclay Desktop runs from.
var launcherExecutable = func() (string, error) {
	exe, err := os.Executable()
	if err != nil {
		return "", err
	}
	if exe, err = filepath.EvalSymlinks(exe); err != nil {
		return "", err
	}
	return HostProgram(exe), nil
}

// BuildLauncher writes the desktop file and icon. template is the Mac's
// launcher binary and means nothing here.
func BuildLauncher(folder, template string, info LauncherInfo, icns []byte) (Seal, error) {
	exe, err := launcherExecutable()
	if err != nil {
		return Seal{}, err
	}
	return BuildDesktopLauncher(folder, info, exe, icns)
}

// RepairLauncher points the app's desktop file at path to the program running
// now, when it runs another.
func RepairLauncher(path string, info LauncherInfo) (bool, error) {
	exe, err := launcherExecutable()
	if err != nil {
		return false, err
	}
	return RepairDesktopLauncher(path, info, exe)
}

// Register asks the desktop to read its launchers and icons again. Both tools
// are optional: most desktops watch the folders on their own.
func Register(path string) error {
	refreshDesktop(filepath.Dir(path))
	return nil
}

// Unregister removes the launcher's icon and asks the desktop to read again.
// The desktop file itself goes to the Trash with the app (trashPath).
func Unregister(path string) error {
	if id := desktopIDOf(path); id != "" {
		_ = os.Remove(desktopIconFor(filepath.Dir(path), id))
	}
	refreshDesktop(filepath.Dir(path))
	return nil
}

func refreshDesktop(folder string) {
	run := func(name string, args ...string) {
		path, err := exec.LookPath(name)
		if err != nil {
			return
		}
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		_ = exec.CommandContext(ctx, path, args...).Run()
	}
	run("update-desktop-database", folder)
	run("gtk-update-icon-cache", "--quiet", "--ignore-theme-index", filepath.Join(filepath.Dir(folder), "icons", "hicolor"))
}

// VerifyPeer refuses every socket peer: on Linux Hyperclay Desktop starts every app
// window itself and checks its secret instead (ServeChild).
func VerifyPeer(conn net.Conn, want string) error { return ErrPeerRefused }
