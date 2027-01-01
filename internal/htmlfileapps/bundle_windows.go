//go:build windows

package htmlfileapps

import (
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"runtime"
	"unsafe"

	"golang.org/x/sys/windows"
)

func init() {
	shell32 := windows.NewLazySystemDLL("shell32.dll")
	shChangeNotify = shell32.NewProc("SHChangeNotify")
	shParseDisplayName = shell32.NewProc("SHParseDisplayName")
}

// shChangeNotify is SHChangeNotify, which tells Explorer its icons changed.
// shParseDisplayName builds the LinkTargetIDList Explorer and Start Menu need
// to resolve and launch a .lnk shortcut on Windows 10 and 11.
var (
	shChangeNotify     *windows.LazyProc
	shParseDisplayName *windows.LazyProc
)

func pidlBytes(path string) []byte {
	if shParseDisplayName.Find() != nil {
		return nil
	}
	if err := windows.CoInitializeEx(0, windows.COINIT_APARTMENTTHREADED); err == nil || err == windows.Errno(1) {
		defer windows.CoUninitialize()
	}
	p, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return nil
	}
	var pidl uintptr
	hr, _, _ := shParseDisplayName.Call(uintptr(unsafe.Pointer(p)), 0, uintptr(unsafe.Pointer(&pidl)), 0, 0)
	runtime.KeepAlive(p)
	if int32(hr) < 0 || pidl == 0 {
		return nil
	}
	base := *(*unsafe.Pointer)(unsafe.Pointer(&pidl))
	defer windows.CoTaskMemFree(base)
	total := 0
	for total < 64<<10 {
		hdr := unsafe.Slice((*byte)(unsafe.Add(base, total)), 2)
		cb := int(uint16(hdr[0]) | uint16(hdr[1])<<8)
		if cb == 0 {
			total += 2
			out := make([]byte, total)
			copy(out, unsafe.Slice((*byte)(base), total))
			return out
		}
		if cb < 2 {
			return nil
		}
		total += cb
	}
	return nil
}

// AppsFolder is where shortcuts go on Windows: the Start Menu's Programs folder.
func AppsFolder(home string) string { return WindowsAppsFolder(home) }

// freeLNKPath is the first free shortcut name in folder: baseName, then
// "baseName 2", "baseName 3" and so on. A rename that changes only letter case
// builds a second shortcut because NTFS still holds the first one; the host
// moves it onto the wanted name once the old one is gone.
func freeLNKPath(folder, baseName string) (string, error) {
	for n := 1; n < 1000; n++ {
		label := baseName
		if n > 1 {
			label = fmt.Sprintf("%s %d", baseName, n)
		}
		path := filepath.Join(folder, label+".lnk")
		if _, err := os.Lstat(path); errors.Is(err, os.ErrNotExist) {
			return path, nil
		}
	}
	return "", fmt.Errorf("htmlfileapps: no free name for %s", baseName)
}

// launcherExecutable is the binary a shortcut runs: this one, with links
// resolved, so a shortcut keeps working when the person's install moves.
func launcherExecutable() (string, error) {
	exe, err := os.Executable()
	if err != nil {
		return "", err
	}
	return filepath.EvalSymlinks(exe)
}

// BuildLauncher writes the app's icon under its own data folder and a Start Menu
// shortcut that runs this binary with --app <id>, carrying the app's
// AppUserModelID so Windows groups its taskbar button and its notifications.
// template is the Mac's launcher binary and means nothing here.
func BuildLauncher(folder, template string, info LauncherInfo, icns []byte) (Seal, error) {
	if !ValidID(info.ID) {
		return Seal{}, fmt.Errorf("htmlfileapps: bad id %q", info.ID)
	}
	exe, err := launcherExecutable()
	if err != nil {
		return Seal{}, err
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return Seal{}, err
	}
	picture, err := PNGFromICNS(icns, "ic08")
	if err != nil {
		return Seal{}, err
	}
	icon, err := BuildICO(picture)
	if err != nil {
		return Seal{}, err
	}
	iconPath := WindowsIconPath(home, info.ID)
	if err := writeFileAtomic(iconPath, icon, 0o644); err != nil {
		return Seal{}, err
	}
	if err := os.MkdirAll(folder, 0o755); err != nil {
		return Seal{}, err
	}
	lnkPath, err := freeLNKPath(folder, WindowsShortcutName(info.Name))
	if err != nil {
		return Seal{}, err
	}
	data, err := BuildLNK(shortcutSpec(info, exe, iconPath))
	if err != nil {
		return Seal{}, err
	}
	if err := writeFileAtomic(lnkPath, data, 0o644); err != nil {
		return Seal{}, err
	}
	return Seal{LauncherPath: lnkPath, BundleID: WindowsAppID(info.ID)}, nil
}

// shortcutSpec is the shortcut of an installed app: this program with
// --app <id>, its AppUserModelID and its icon.
func shortcutSpec(info LauncherInfo, exe, iconPath string) LNKSpec {
	return LNKSpec{
		Target:       exe,
		Arguments:    "--app " + info.ID,
		WorkingDir:   filepath.Dir(exe),
		Name:         info.Name,
		IconLocation: iconPath,
		AppUserModel: WindowsAppID(info.ID),
		IDList:       pidlBytes(exe),
	}
}

// RepairLauncher points the app's shortcut at path to the program running
// now, when it runs another.
func RepairLauncher(path string, info LauncherInfo) (bool, error) {
	exe, err := launcherExecutable()
	if err != nil {
		return false, err
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return false, err
	}
	return RepairLNK(path, shortcutSpec(info, exe, WindowsIconPath(home, info.ID)), info.ID)
}

// Register asks Explorer to read its icons and associations again, so a new
// shortcut shows at once.
func Register(string) error { return refreshShell() }

// Unregister asks Explorer to read again. It leaves app.ico alone: a rename
// unregisters the old shortcut of the same app, whose icon the new shortcut
// uses, and an uninstall removes the app's whole data folder.
func Unregister(string) error { return refreshShell() }

// refreshShell is SHChangeNotify(SHCNE_ASSOCCHANGED), best effort: Explorer not
// listening means only that the icon takes longer to appear.
func refreshShell() error {
	if shChangeNotify.Find() != nil {
		return nil
	}
	const shcneAssocChanged = 0x08000000
	const shcnfIDList = 0x0000
	shChangeNotify.Call(shcneAssocChanged, shcnfIDList, 0, 0)
	return nil
}

// VerifyPeer refuses every socket peer: on Windows Hyperclay Desktop starts every app
// window itself and checks its secret instead (ServeChild).
func VerifyPeer(conn net.Conn, want string) error { return ErrPeerRefused }
