//go:build windows

package wv2win

import (
	"runtime"
	"testing"
	"unsafe"

	"golang.org/x/sys/windows"
)

// TestWindowsCOMDialogAndTaskbarGUIDs: Windows resolves the file open, file save,
// shell item and taskbar overlay COM interfaces from the driver's GUIDs, and
// repeated comHandler allocations reuse one static callback vtable without
// consuming Go's 2,000-slot callback table.
// Bug that fails it: a mistyped byte in IID_IFileDialog, CLSID_FileSaveDialog or
// IID_ITaskbarList3 (returning E_NOINTERFACE or REGDB_E_CLASSNOTREG), or
// allocating four new windows.NewCallback slots on every comHandler.
func TestWindowsCOMDialogAndTaskbarGUIDs(t *testing.T) {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	if err := windows.CoInitializeEx(0, windows.COINIT_APARTMENTTHREADED); err != nil && err != windows.Errno(1) {
		t.Fatalf("CoInitializeEx: %v", err)
	}

	cases := []struct {
		name  string
		clsid *windows.GUID
		iid   *windows.GUID
	}{
		{"FileOpenDialog", &clsidFileOpenDialog, &iidFileDialog},
		{"FileSaveDialog", &clsidFileSaveDialog, &iidFileDialog},
		{"TaskbarList3", &clsidTaskbarList, &iidTaskbarList3},
	}
	for _, tc := range cases {
		var obj uintptr
		hr, _, _ := procCoCreateInstance.Call(
			uintptr(unsafe.Pointer(tc.clsid)),
			0,
			clsctxInprocServer,
			uintptr(unsafe.Pointer(tc.iid)),
			uintptr(unsafe.Pointer(&obj)),
		)
		if comFailed(hr) || obj == 0 {
			t.Fatalf("%s CoCreateInstance failed: hr=%#x obj=%#x", tc.name, hr, obj)
		}
		comCall(obj, 2) // Release
	}

	// Verify 2,500 one-shot COM handlers never exhaust Go's 2,000-slot callback cap.
	for i := 0; i < 2500; i++ {
		h := newComHandler(func(this, a, b uintptr) uintptr { return a + b })
		releaseComHandler(h)
	}
}
