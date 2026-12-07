//go:build windows

package htmlfileapps

import (
	"runtime"
	"strings"
	"syscall"
	"testing"
	"unsafe"

	"golang.org/x/sys/windows"
)

// TestWindowsShellLinkResolvesTargetAndArgs: Windows' own CLSID_ShellLink COM
// implementation loads a shortcut BuildLauncher wrote and resolves its target
// executable, its --app arguments and SW_SHOWMINNOACTIVE.
// Bug that fails it: omitting LinkTargetIDList (HasLinkTargetIDList) in
// BuildLauncher, so ParseLNK passes while Windows Explorer and Start Menu read
// an empty target path and silently do nothing when the person clicks the app.
func TestWindowsShellLinkResolvesTargetAndArgs(t *testing.T) {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	if err := windows.CoInitializeEx(0, windows.COINIT_APARTMENTTHREADED); err != nil && err != windows.Errno(1) {
		t.Fatalf("CoInitializeEx: %v", err)
	}

	home := t.TempDir()
	t.Setenv("USERPROFILE", home)
	t.Setenv("APPDATA", home+`\AppData\Roaming`)
	t.Setenv("LOCALAPPDATA", home+`\AppData\Local`)

	iconImg, err := Monogram("Win Check")
	if err != nil {
		t.Fatalf("Monogram: %v", err)
	}
	icns, err := ICNS(iconImg)
	if err != nil {
		t.Fatalf("ICNS: %v", err)
	}
	seal, err := BuildLauncher(WindowsAppsFolder(home), "", LauncherInfo{ID: lnkTestID, Name: "Win Check"}, icns)
	if err != nil {
		t.Fatalf("BuildLauncher: %v", err)
	}

	ole32 := windows.NewLazySystemDLL("ole32.dll")
	coCreate := ole32.NewProc("CoCreateInstance")
	clsidShellLink, _ := windows.GUIDFromString("{00021401-0000-0000-C000-000000000046}")
	iidShellLinkW, _ := windows.GUIDFromString("{000214F9-0000-0000-C000-000000000046}")
	iidPersistFile, _ := windows.GUIDFromString("{0000010B-0000-0000-C000-000000000046}")

	callSlot := func(obj uintptr, slot int, args ...uintptr) uintptr {
		vtbl := *(*unsafe.Pointer)(*(*unsafe.Pointer)(unsafe.Pointer(&obj)))
		fn := *(*uintptr)(unsafe.Add(vtbl, uintptr(slot)*unsafe.Sizeof(uintptr(0))))
		r, _, _ := syscall.SyscallN(fn, append([]uintptr{obj}, args...)...)
		return r
	}

	var sl uintptr
	hr, _, _ := coCreate.Call(
		uintptr(unsafe.Pointer(&clsidShellLink)),
		0,
		1, // CLSCTX_INPROC_SERVER
		uintptr(unsafe.Pointer(&iidShellLinkW)),
		uintptr(unsafe.Pointer(&sl)),
	)
	if int32(hr) < 0 || sl == 0 {
		t.Fatalf("CoCreateInstance(ShellLink): hr=%#x", hr)
	}
	defer callSlot(sl, 2)

	var pf uintptr
	hr = callSlot(sl, 0, uintptr(unsafe.Pointer(&iidPersistFile)), uintptr(unsafe.Pointer(&pf)))
	if int32(hr) < 0 || pf == 0 {
		t.Fatalf("QueryInterface(IPersistFile): hr=%#x", hr)
	}
	defer callSlot(pf, 2)

	lnkUTF16, err := windows.UTF16PtrFromString(seal.LauncherPath)
	if err != nil {
		t.Fatal(err)
	}
	hr = callSlot(pf, 5, uintptr(unsafe.Pointer(lnkUTF16)), 0)
	runtime.KeepAlive(lnkUTF16)
	if int32(hr) < 0 {
		t.Fatalf("IPersistFile.Load(%s): hr=%#x", seal.LauncherPath, hr)
	}

	var pathBuf [windows.MAX_PATH]uint16
	var wfd [592]byte
	hr = callSlot(sl, 3, uintptr(unsafe.Pointer(&pathBuf[0])), uintptr(len(pathBuf)), uintptr(unsafe.Pointer(&wfd[0])), 0)
	if int32(hr) != 0 { // S_FALSE (1) means empty target!
		t.Fatalf("IShellLinkW.GetPath returned hr=%#x (path=%q)", hr, windows.UTF16ToString(pathBuf[:]))
	}
	gotTarget := windows.UTF16ToString(pathBuf[:])
	wantTarget, err := launcherExecutable()
	if err != nil {
		t.Fatal(err)
	}
	if !strings.EqualFold(gotTarget, wantTarget) {
		t.Fatalf("IShellLinkW.GetPath = %q, want %q", gotTarget, wantTarget)
	}

	var argBuf [256]uint16
	hr = callSlot(sl, 10, uintptr(unsafe.Pointer(&argBuf[0])), uintptr(len(argBuf)))
	if int32(hr) < 0 {
		t.Fatalf("IShellLinkW.GetArguments: hr=%#x", hr)
	}
	if gotArgs := windows.UTF16ToString(argBuf[:]); gotArgs != "--app "+lnkTestID {
		t.Fatalf("IShellLinkW.GetArguments = %q, want %q", gotArgs, "--app "+lnkTestID)
	}

	var showCmd int32
	hr = callSlot(sl, 14, uintptr(unsafe.Pointer(&showCmd)))
	if int32(hr) < 0 || showCmd != 7 {
		t.Fatalf("IShellLinkW.GetShowCmd = %d (hr=%#x), want 7", showCmd, hr)
	}
}
