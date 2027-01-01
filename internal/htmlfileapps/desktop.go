package htmlfileapps

import (
	"encoding/binary"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
)

// DesktopIDPrefix starts a Linux launcher's desktop file name, icon name and
// window class. The install id ends it.
const DesktopIDPrefix = "htmlclay-htmlfileapp-"

// DesktopInstallKey is the desktop file key naming the install.
const DesktopInstallKey = "X-HTMLClay-InstallID"

// DesktopID is an app's desktop identity: htmlclay-htmlfileapp-<id>.
func DesktopID(id string) string { return DesktopIDPrefix + id }

var desktopBundleID = regexp.MustCompile(`^` + regexp.QuoteMeta(DesktopIDPrefix) + `([0-9a-f]{16})$`)

func xdgDir(env, home, fallback string) string {
	if v := os.Getenv(env); filepath.IsAbs(v) {
		return v
	}
	return filepath.Join(home, fallback)
}

// DataHome and CacheHome are the XDG base folders for home.
func DataHome(home string) string {
	return xdgDir("XDG_DATA_HOME", home, filepath.Join(".local", "share"))
}
func CacheHome(home string) string { return xdgDir("XDG_CACHE_HOME", home, ".cache") }

// DesktopAppsFolder is where a Linux launcher goes.
func DesktopAppsFolder(home string) string { return filepath.Join(DataHome(home), "applications") }

// desktopIconFor is the 256 px icon beside the launchers folder, in the
// person's own hicolor theme.
func desktopIconFor(folder, id string) string {
	return filepath.Join(filepath.Dir(folder), "icons", "hicolor", "256x256", "apps", DesktopID(id)+".png")
}

// DesktopIconPath is a Linux launcher's icon.
func DesktopIconPath(home, id string) string { return desktopIconFor(DesktopAppsFolder(home), id) }

// WindowDataDirs are the data and cache folders of one app's window: WebKitGTK's
// under XDG's folders, and on Windows the app's own folder under local AppData
// (its icon, window state and any pre-W3 WebView2 data; post-W3 WebView2
// profiles live under WindowsWebViewSharedDir).
func WindowDataDirs(home, id string) (data, cache string) {
	if runtime.GOOS == "windows" {
		dir := WindowsAppDataDir(home, id)
		return dir, filepath.Join(dir, "cache")
	}
	return filepath.Join(DataHome(home), "htmlclay-apps", id), filepath.Join(CacheHome(home), "htmlclay-apps", id)
}

// DesktopEntry is the text of a Linux launcher that runs exe --app <id>.
func DesktopEntry(info LauncherInfo, exe string) ([]byte, error) {
	if !ValidID(info.ID) {
		return nil, fmt.Errorf("htmlfileapps: invalid install id %q", info.ID)
	}
	if !filepath.IsAbs(exe) || strings.ContainsAny(exe, "\x00\n\r") {
		return nil, fmt.Errorf("htmlfileapps: a desktop file cannot run %q", exe)
	}
	name := desktopString(info.Name)
	if name == "" {
		return nil, errors.New("htmlfileapps: empty app name")
	}
	id := DesktopID(info.ID)
	var b strings.Builder
	b.WriteString("[Desktop Entry]\nType=Application\nVersion=1.5\n")
	fmt.Fprintf(&b, "Name=%s\n", name)
	fmt.Fprintf(&b, "Exec=%s\n", desktopExec(exe, info.ID))
	fmt.Fprintf(&b, "Icon=%s\n", id)
	fmt.Fprintf(&b, "StartupWMClass=%s\n", id)
	b.WriteString("StartupNotify=true\nTerminal=false\nNoDisplay=false\nCategories=Utility;\n")
	fmt.Fprintf(&b, "%s=%s\n", DesktopInstallKey, info.ID)
	return []byte(b.String()), nil
}

// desktopExec is the Exec value of a launcher that runs exe --app <id>.
func desktopExec(exe, id string) string { return execQuote(exe) + " --app " + id }

// desktopString escapes a string value as the Desktop Entry spec says.
func desktopString(s string) string {
	return strings.NewReplacer(`\`, `\\`, "\n", `\n`, "\t", `\t`, "\r", `\r`).Replace(strings.TrimSpace(s))
}

// execQuote quotes one Exec argument. The spec applies the string escape
// before the quoting rule, so a quoted backslash is four backslashes and a
// quoted ", ` or $ is two backslashes and the character. % doubles because
// Exec reserves field codes.
func execQuote(arg string) string {
	var b strings.Builder
	b.WriteByte('"')
	for _, r := range arg {
		switch r {
		case '"', '`', '$':
			b.WriteString(`\\`)
			b.WriteRune(r)
		case '\\':
			b.WriteString(`\\\\`)
		case '%':
			b.WriteString("%%")
		default:
			b.WriteRune(r)
		}
	}
	b.WriteByte('"')
	return b.String()
}

// desktopInstallID reads X-HTMLClay-InstallID from the [Desktop Entry] group
// of a regular desktop file, or empty.
func desktopInstallID(path string) string {
	if v := desktopValue(path, DesktopInstallKey); ValidID(v) {
		return v
	}
	return ""
}

// desktopValue reads key from the [Desktop Entry] group of a regular desktop
// file, or empty.
func desktopValue(path, key string) string {
	info, err := os.Lstat(path)
	if err != nil || !info.Mode().IsRegular() || info.Size() > 64<<10 {
		return ""
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return ""
	}
	inEntry := false
	for _, line := range strings.Split(string(data), "\n") {
		line = strings.TrimSpace(line)
		if strings.HasPrefix(line, "[") {
			inEntry = line == "[Desktop Entry]"
			continue
		}
		if v, ok := strings.CutPrefix(line, key+"="); ok && inEntry {
			return strings.TrimSpace(v)
		}
	}
	return ""
}

// RepairDesktopLauncher points the desktop file at path, info's own, at exe
// when it runs something else. It rewrites that file and nothing more: the
// icon and the app's data stay as they are.
func RepairDesktopLauncher(path string, info LauncherInfo, exe string) (bool, error) {
	if desktopInstallID(path) != info.ID {
		return false, fmt.Errorf("htmlfileapps: %s is not the launcher of %s", path, info.ID)
	}
	if desktopValue(path, "Exec") == desktopExec(exe, info.ID) {
		return false, nil
	}
	text, err := DesktopEntry(info, exe)
	if err != nil {
		return false, err
	}
	return true, writeFileAtomic(path, text, 0o644)
}

// HostProgram is the program that starts Hyperclay Desktop again for exe, the binary
// running now: the AppImage file when Hyperclay Desktop runs from one, else exe.
func HostProgram(exe string) string {
	return appImageOr(os.Getenv("APPIMAGE"), os.Getenv("APPDIR"), exe)
}

// appImageOr is the program a Linux launcher runs: the AppImage file when Hyperclay
// Desktop runs from one, because the running binary sits in a mount that goes
// away when Hyperclay Desktop quits, else exe. It counts only when exe sits inside
// that AppImage's mount (appDir): another AppImage program that started Hyperclay
// Desktop passes its own $APPIMAGE down, and that one is not Hyperclay Desktop.
func appImageOr(appImage, appDir, exe string) string {
	if !filepath.IsAbs(appImage) || !filepath.IsAbs(appDir) || !strings.HasPrefix(exe, filepath.Clean(appDir)+string(filepath.Separator)) {
		return exe
	}
	if info, err := os.Stat(appImage); err != nil || !info.Mode().IsRegular() {
		return exe
	}
	return appImage
}

// BuildDesktopLauncher writes <folder>/htmlclay-htmlfileapp-<id>.desktop and
// its icon (the 256 px picture inside icns). The name never shows in the path,
// so a rename rewrites the same file.
func BuildDesktopLauncher(folder string, info LauncherInfo, exe string, icns []byte) (Seal, error) {
	text, err := DesktopEntry(info, exe)
	if err != nil {
		return Seal{}, err
	}
	picture, err := PNGFromICNS(icns, "ic08")
	if err != nil {
		return Seal{}, err
	}
	icon := desktopIconFor(folder, info.ID)
	if err := os.MkdirAll(filepath.Dir(icon), 0o755); err != nil {
		return Seal{}, err
	}
	if err := writeFileAtomic(icon, picture, 0o644); err != nil {
		return Seal{}, err
	}
	if err := os.MkdirAll(folder, 0o755); err != nil {
		return Seal{}, err
	}
	path := filepath.Join(folder, DesktopID(info.ID)+".desktop")
	if err := writeFileAtomic(path, text, 0o644); err != nil {
		return Seal{}, err
	}
	return Seal{LauncherPath: path, BundleID: DesktopID(info.ID)}, nil
}

// desktopIDOf is the install id a launcher path names, or empty.
func desktopIDOf(path string) string {
	m := desktopBundleID.FindStringSubmatch(strings.TrimSuffix(filepath.Base(path), ".desktop"))
	if m == nil {
		return ""
	}
	return m[1]
}

// PNGFromICNS returns the PNG of one chunk of an icon ICNS wrote, such as
// "ic08" (256 px).
func PNGFromICNS(icns []byte, kind string) ([]byte, error) {
	if len(icns) < 8 || string(icns[:4]) != "icns" {
		return nil, errors.New("htmlfileapps: not an icns icon")
	}
	total := min(int(binary.BigEndian.Uint32(icns[4:8])), len(icns))
	for at := 8; at+8 <= total; {
		size := int(binary.BigEndian.Uint32(icns[at+4 : at+8]))
		if size < 8 || at+size > total {
			break
		}
		if string(icns[at:at+4]) == kind {
			return icns[at+8 : at+size], nil
		}
		at += size
	}
	return nil, fmt.Errorf("htmlfileapps: the icon has no %s picture", kind)
}
