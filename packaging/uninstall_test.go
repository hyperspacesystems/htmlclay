package packaging

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"testing"
)

// uninstall.sh removes the program with the link at its old name, and every
// installed HTML file app's desktop file, renamed ones too, and its icon. It
// leaves other programs' desktop files alone.
// Bugs that fail it: an uninstall that removes only htmlclay.desktop (2.2.1,
// where each app stayed in the app grid after Hyperclay Desktop was removed and opened
// nothing), or one that removes desktop files Hyperclay Desktop did not write.
func TestUninstallRemovesHTMLFileAppLaunchers(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("uninstall.sh is the Linux uninstaller")
	}
	for _, name := range []string{"hyperclay", "htmlclay"} {
		if _, err := os.Lstat("/usr/local/bin/" + name); err == nil {
			t.Skipf("a real %s is in /usr/local/bin, which uninstall.sh would remove", name)
		}
	}
	home := t.TempDir()
	data := filepath.Join(home, ".local", "share")
	apps := filepath.Join(data, "applications")
	icons := filepath.Join(data, "icons", "hicolor", "256x256", "apps")
	bin := filepath.Join(home, ".local", "bin")
	for _, dir := range []string{apps, icons, bin} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	write := func(path, text string) string {
		t.Helper()
		if err := os.WriteFile(path, []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
		return path
	}
	gone := []string{
		write(filepath.Join(apps, "htmlclay-htmlfileapp-0123456789abcdef.desktop"), "[Desktop Entry]\nName=Notes\nX-HTMLClay-InstallID=0123456789abcdef\n"),
		write(filepath.Join(apps, "my timer.desktop"), "[Desktop Entry]\nName=Timer\nX-HTMLClay-InstallID=fedcba9876543210\n"),
		write(filepath.Join(icons, "htmlclay-htmlfileapp-0123456789abcdef.png"), "png"),
		write(filepath.Join(bin, "hyperclay"), "#!/bin/sh\n"),
		filepath.Join(bin, "htmlclay"),
	}
	if err := os.Symlink("hyperclay", filepath.Join(bin, "htmlclay")); err != nil {
		t.Fatal(err)
	}
	kept := write(filepath.Join(apps, "firefox.desktop"), "[Desktop Entry]\nName=Firefox\n")
	cmd := exec.Command("bash", "linux/uninstall.sh")
	cmd.Env = append(os.Environ(), "HOME="+home, "XDG_DATA_HOME="+data, "XDG_CONFIG_HOME="+filepath.Join(home, ".config"), "BIN_DIR="+bin)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("uninstall.sh: %v\n%s", err, out)
	}
	for _, p := range gone {
		if _, err := os.Lstat(p); !errors.Is(err, os.ErrNotExist) {
			t.Errorf("%s is still there", p)
		}
	}
	if _, err := os.Stat(kept); err != nil {
		t.Errorf("uninstall.sh removed another program's desktop file: %v", err)
	}
}
