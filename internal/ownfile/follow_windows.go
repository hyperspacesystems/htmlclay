package ownfile

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
	"unsafe"

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/registry"
)

// Follow points what the person set up for the program at oldExe at newExe: the
// shortcuts they made, and their PATH. The file types, the login entry and the
// shortcuts of installed apps follow at every start already.
func Follow(oldExe, newExe string) error {
	return errors.Join(followShortcuts(shortcutFolders(), oldExe, newExe), followUserPath(oldExe, newExe))
}

// shortcutFolders are where a person's shortcuts to a program are: the desktop,
// the Start menu with its Startup folder, and the pins of the taskbar.
func shortcutFolders() []string {
	var folders []string
	for _, id := range []*windows.KNOWNFOLDERID{windows.FOLDERID_Desktop, windows.FOLDERID_Programs, windows.FOLDERID_Startup} {
		if dir, err := windows.KnownFolderPath(id, 0); err == nil {
			folders = append(folders, dir)
		}
	}
	if roaming := os.Getenv("APPDATA"); roaming != "" {
		folders = append(folders, filepath.Join(roaming, "Microsoft", "Internet Explorer", "Quick Launch"))
	}
	return folders
}

// followShortcuts asks Windows itself where each shortcut points. The file alone
// can hold the path in the account's own code page, which is how Windows writes a
// user folder such as C:\Users\José, or as %LOCALAPPDATA%.
func followShortcuts(folders []string, oldExe, newExe string) error {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	if err := windows.CoInitializeEx(0, windows.COINIT_APARTMENTTHREADED); err == nil || err == windows.Errno(1) {
		defer windows.CoUninitialize()
	}
	var errs []error
	for _, root := range folders {
		filepath.WalkDir(root, func(path string, entry fs.DirEntry, err error) error {
			if err != nil || entry.IsDir() || !strings.EqualFold(filepath.Ext(path), ".lnk") {
				return nil
			}
			info, err := entry.Info()
			if err != nil || !info.Mode().IsRegular() || info.Size() > 1<<20 {
				return nil
			}
			link, err := openShortcut(path)
			if err != nil {
				return nil
			}
			defer link.close()
			if !strings.EqualFold(link.target(), oldExe) {
				return nil
			}
			if err := link.retarget(oldExe, newExe); err != nil {
				errs = append(errs, fmt.Errorf("%s: %w", path, err))
			}
			return nil
		})
	}
	return errors.Join(errs...)
}

var (
	coCreateInstance = windows.NewLazySystemDLL("ole32.dll").NewProc("CoCreateInstance")
	comID            = [8]byte{0xC0, 0, 0, 0, 0, 0, 0, 0x46}
	clsidShellLink   = windows.GUID{Data1: 0x00021401, Data4: comID}
	iidShellLinkW    = windows.GUID{Data1: 0x000214F9, Data4: comID}
	iidPersistFile   = windows.GUID{Data1: 0x0000010B, Data4: comID}
)

// Slots in the tables of IUnknown, IShellLinkW and IPersistFile.
const (
	slotQueryInterface      = 0
	slotRelease             = 2
	slotLinkGetPath         = 3
	slotLinkGetWorkingDir   = 8
	slotLinkSetWorkingDir   = 9
	slotLinkGetIconLocation = 16
	slotLinkSetIconLocation = 17
	slotLinkSetPath         = 20
	slotFileLoad            = 5
	slotFileSave            = 6
)

type comObject struct{ table *[21]uintptr }

func (o *comObject) call(slot int, args ...uintptr) error {
	hr, _, _ := syscall.SyscallN(o.table[slot], append([]uintptr{uintptr(unsafe.Pointer(o))}, args...)...)
	if int32(hr) < 0 {
		return fmt.Errorf("shell link call %d: %#x", slot, uint32(hr))
	}
	return nil
}

type shortcut struct {
	path       string
	link, file *comObject
}

func openShortcut(path string) (*shortcut, error) {
	s := &shortcut{path: path}
	const inprocServer = 1
	if hr, _, _ := coCreateInstance.Call(uintptr(unsafe.Pointer(&clsidShellLink)), 0, inprocServer, uintptr(unsafe.Pointer(&iidShellLinkW)), uintptr(unsafe.Pointer(&s.link))); int32(hr) < 0 {
		return nil, fmt.Errorf("shell link: %#x", uint32(hr))
	}
	if err := s.link.call(slotQueryInterface, uintptr(unsafe.Pointer(&iidPersistFile)), uintptr(unsafe.Pointer(&s.file))); err != nil {
		s.file = nil
		s.close()
		return nil, err
	}
	const read = 0
	if err := s.load(read); err != nil {
		s.close()
		return nil, err
	}
	return s, nil
}

func (s *shortcut) close() {
	if s.file != nil {
		s.file.call(slotRelease)
	}
	s.link.call(slotRelease)
}

func (s *shortcut) load(mode uintptr) error {
	at, err := windows.UTF16PtrFromString(s.path)
	if err != nil {
		return err
	}
	err = s.file.call(slotFileLoad, uintptr(unsafe.Pointer(at)), mode)
	runtime.KeepAlive(at)
	return err
}

// target is the full path of what the shortcut opens, or empty.
func (s *shortcut) target() string {
	buf := make([]uint16, 1024)
	if s.link.call(slotLinkGetPath, uintptr(unsafe.Pointer(&buf[0])), uintptr(len(buf)), 0, 0) != nil {
		return ""
	}
	return windows.UTF16ToString(buf)
}

// retarget changes only what names the old program: the target, the working
// folder and the icon. Windows' own code writes the file, so a hot key, a
// description and arguments of the person's stay.
func (s *shortcut) retarget(oldExe, newExe string) error {
	const readWrite = 2
	if err := s.load(readWrite); err != nil {
		return err
	}
	target, err := windows.UTF16PtrFromString(newExe)
	if err != nil {
		return err
	}
	if err := s.link.call(slotLinkSetPath, uintptr(unsafe.Pointer(target))); err != nil {
		return err
	}
	buf := make([]uint16, 1024)
	if s.link.call(slotLinkGetWorkingDir, uintptr(unsafe.Pointer(&buf[0])), uintptr(len(buf))) == nil &&
		strings.EqualFold(windows.UTF16ToString(buf), filepath.Dir(oldExe)) {
		dir, err := windows.UTF16PtrFromString(filepath.Dir(newExe))
		if err != nil {
			return err
		}
		if err := s.link.call(slotLinkSetWorkingDir, uintptr(unsafe.Pointer(dir))); err != nil {
			return err
		}
		runtime.KeepAlive(dir)
	}
	var index int32
	if s.link.call(slotLinkGetIconLocation, uintptr(unsafe.Pointer(&buf[0])), uintptr(len(buf)), uintptr(unsafe.Pointer(&index))) == nil &&
		strings.EqualFold(windows.UTF16ToString(buf), oldExe) {
		if err := s.link.call(slotLinkSetIconLocation, uintptr(unsafe.Pointer(target)), uintptr(index)); err != nil {
			return err
		}
	}
	runtime.KeepAlive(target)
	return s.save()
}

func (s *shortcut) save() error {
	at, err := windows.UTF16PtrFromString(s.path)
	if err != nil {
		return err
	}
	err = s.file.call(slotFileSave, uintptr(unsafe.Pointer(at)), 1)
	runtime.KeepAlive(at)
	return err
}

// followUserPath changes this account's PATH when it names the old folder. The
// command had the old name there, so a small script of that name goes with it.
func followUserPath(oldExe, newExe string) error {
	key, err := registry.OpenKey(registry.CURRENT_USER, "Environment", registry.QUERY_VALUE|registry.SET_VALUE)
	if err != nil {
		return nil
	}
	defer key.Close()
	value, kind, err := key.GetStringValue("Path")
	if err != nil {
		return nil
	}
	oldDir, newDir := filepath.Dir(oldExe), filepath.Dir(newExe)
	expand := func(s string) string {
		if full, err := registry.ExpandString(s); err == nil {
			return full
		}
		return s
	}
	updated, named := followPath(value, oldDir, newDir, expand)
	if !named {
		return nil
	}
	script := "@\"%~dp0" + NewProgram + ".exe\" %*\r\n"
	if err := os.WriteFile(filepath.Join(newDir, OldProgram+".cmd"), []byte(script), 0o644); err != nil {
		return err
	}
	if updated == value {
		return nil
	}
	if kind == registry.EXPAND_SZ {
		err = key.SetExpandStringValue("Path", updated)
	} else {
		err = key.SetStringValue("Path", updated)
	}
	if err != nil {
		return err
	}
	tellEnvironmentChanged()
	return nil
}

// tellEnvironmentChanged lets Explorer hand the new PATH to what it starts next.
func tellEnvironmentChanged() {
	send := windows.NewLazySystemDLL("user32.dll").NewProc("SendMessageTimeoutW")
	name, err := windows.UTF16PtrFromString("Environment")
	if err != nil || send.Find() != nil {
		return
	}
	const broadcast, settingChange, abortIfHung = 0xFFFF, 0x001A, 0x0002
	send.Call(broadcast, settingChange, 0, uintptr(unsafe.Pointer(name)), abortIfHung, 1000, 0)
	runtime.KeepAlive(name)
}

// ReleaseVersion is the version of our program at path, X.Y.Z, or empty when
// the file is not ours.
func ReleaseVersion(path string) string {
	size, err := windows.GetFileVersionInfoSize(path, nil)
	if err != nil || size == 0 {
		return ""
	}
	data := make([]byte, size)
	if windows.GetFileVersionInfo(path, 0, size, unsafe.Pointer(&data[0])) != nil {
		return ""
	}
	var company *uint16
	var n uint32
	if windows.VerQueryValue(unsafe.Pointer(&data[0]), `\StringFileInfo\040904b0\CompanyName`, unsafe.Pointer(&company), &n) != nil || n == 0 {
		return ""
	}
	if windows.UTF16PtrToString(company) != "Hyperspace Systems LLC" {
		return ""
	}
	var fixed *windows.VS_FIXEDFILEINFO
	if windows.VerQueryValue(unsafe.Pointer(&data[0]), `\`, unsafe.Pointer(&fixed), &n) != nil || n == 0 {
		return ""
	}
	return fmt.Sprintf("%d.%d.%d", fixed.FileVersionMS>>16, fixed.FileVersionMS&0xFFFF, fixed.FileVersionLS>>16)
}
