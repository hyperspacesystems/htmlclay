package ownfile

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"unsafe"

	"golang.org/x/sys/windows"
)

// makeShortcut writes a shortcut the way Explorer does, through Windows itself.
func makeShortcut(t *testing.T, path, target string) {
	t.Helper()
	s := &shortcut{path: path}
	if hr, _, _ := coCreateInstance.Call(uintptr(unsafe.Pointer(&clsidShellLink)), 0, 1, uintptr(unsafe.Pointer(&iidShellLinkW)), uintptr(unsafe.Pointer(&s.link))); int32(hr) < 0 {
		t.Fatalf("shell link: %#x", uint32(hr))
	}
	defer s.close()
	if err := s.link.call(slotQueryInterface, uintptr(unsafe.Pointer(&iidPersistFile)), uintptr(unsafe.Pointer(&s.file))); err != nil {
		t.Fatal(err)
	}
	to, _ := windows.UTF16PtrFromString(target)
	dir, _ := windows.UTF16PtrFromString(filepath.Dir(target))
	for slot, value := range map[int]*uint16{slotLinkSetPath: to, slotLinkSetWorkingDir: dir} {
		if err := s.link.call(slot, uintptr(unsafe.Pointer(value))); err != nil {
			t.Fatal(err)
		}
	}
	if err := s.save(); err != nil {
		t.Fatal(err)
	}
}

// Windows writes the path of a user folder such as José in the account's code
// page, so a shortcut there must follow too, and no other shortcut may change.
func TestShortcutsFollowTheProgram(t *testing.T) {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	if err := windows.CoInitializeEx(0, windows.COINIT_APARTMENTTHREADED); err == nil || err == windows.Errno(1) {
		defer windows.CoUninitialize()
	}
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	for _, user := range []string{"Ann", "José", "Łukasz 日本"} {
		home := filepath.Join(root, user)
		desktop := filepath.Join(home, "Desktop")
		old, new := filepath.Join(home, "HTMLClay", "htmlclay.exe"), filepath.Join(home, "Hyperclay Desktop", "hyperclay.exe")
		other := filepath.Join(home, "Other", "htmlclay.exe")
		for _, file := range []string{old, new, other} {
			if err := os.MkdirAll(filepath.Dir(file), 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(file, []byte("x"), 0o755); err != nil {
				t.Fatal(err)
			}
		}
		if err := os.MkdirAll(desktop, 0o755); err != nil {
			t.Fatal(err)
		}
		mine, theirs := filepath.Join(desktop, "HTML Clay.lnk"), filepath.Join(desktop, "Other.lnk")
		makeShortcut(t, mine, old)
		makeShortcut(t, theirs, other)
		if err := followShortcuts([]string{desktop}, old, new); err != nil {
			t.Fatal(err)
		}
		for path, want := range map[string]string{mine: new, theirs: other} {
			s, err := openShortcut(path)
			if err != nil {
				t.Fatal(err)
			}
			if got := s.target(); !strings.EqualFold(got, want) {
				t.Errorf("%s: %s opens %q, want %q", user, filepath.Base(path), got, want)
			}
			s.close()
		}
	}
}
