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

	// Verify QueryInterface accepts IUnknown, IAgileObject and the handler's own
	// IID, while refusing IMarshal so COM never calls vtable slots past Invoke.
	iidMarshal := mustGUID("{00000003-0000-0000-C000-000000000046}")
	probe := newComHandler(iidNavStartingHandler, func(this, a, b uintptr) uintptr { return a + b })
	defer releaseComHandler(probe)
	probePtr := uintptr(unsafe.Pointer(probe))
	for _, want := range []*windows.GUID{&iidUnknown, &iidAgileObject, &iidNavStartingHandler} {
		var out uintptr
		hr := comCall(probePtr, 0, uintptr(unsafe.Pointer(want)), uintptr(unsafe.Pointer(&out)))
		if hr != 0 || out != probePtr {
			t.Fatalf("QueryInterface(%v) = hr %#x, out %#x; want S_OK, %#x", want, hr, out, probePtr)
		}
		comCall(probePtr, 2) // Release
	}
	nonZero := uintptr(0xdeadbeef)
	hr := comCall(probePtr, 0, uintptr(unsafe.Pointer(&iidMarshal)), uintptr(unsafe.Pointer(&nonZero)))
	if uint32(hr) != eNoInterface || nonZero != 0 {
		t.Fatalf("QueryInterface(IMarshal) = hr %#x, out %#x; want E_NOINTERFACE, 0", hr, nonZero)
	}

	// Verify one-shot handlers stay live across Invoke and release on final Release.
	var invoked uintptr
	oneShot := newOneShotComHandler(iidDevToolsCompletedHandler, func(this, a, b uintptr) uintptr {
		invoked = a + b
		return 0
	})
	oneShotPtr := uintptr(unsafe.Pointer(oneShot))
	comCall(oneShotPtr, 1) // simulate WebView2's AddRef
	comCall(oneShotPtr, 2) // caller hands ownership to WebView2
	if _, ok := comHandlers.Load(oneShot.id); !ok {
		t.Fatalf("one-shot handler deleted before WebView2 Release")
	}
	comCall(oneShotPtr, 3, 19, 23) // Invoke
	if invoked != 42 {
		t.Fatalf("one-shot Invoke = %d, want 42", invoked)
	}
	comCall(oneShotPtr, 2) // simulate WebView2's final Release
	if _, ok := comHandlers.Load(oneShot.id); ok {
		t.Fatalf("one-shot handler leaked after final Release")
	}
	runtime.KeepAlive(probe)
	runtime.KeepAlive(oneShot)

	// Verify 2,500 one-shot COM handlers never exhaust Go's 2,000-slot callback cap.
	for i := 0; i < 2500; i++ {
		h := newComHandler(iidUnknown, func(this, a, b uintptr) uintptr { return a + b })
		releaseComHandler(h)
	}

	// Verify the four WebView2 profile COM IIDs are distinct non-zero GUIDs and
	// ControllerCompletedHandler answers QueryInterface on its own IID.
	profileIIDs := []windows.GUID{iidEnvironment10, iidControllerCompletedHandler, iidCoreWebView2_13, iidCoreWebView2Profile8}
	for i, g := range profileIIDs {
		if g == (windows.GUID{}) {
			t.Fatalf("profile IID[%d] is zero", i)
		}
		for j := i + 1; j < len(profileIIDs); j++ {
			if g == profileIIDs[j] {
				t.Fatalf("profile IID[%d] duplicates IID[%d]: %v", i, j, g)
			}
		}
	}
	ctrlDone := newOneShotComHandler(iidControllerCompletedHandler, func(this, code, ptr uintptr) uintptr { return 0 })
	ctrlDonePtr := uintptr(unsafe.Pointer(ctrlDone))
	var qiOut uintptr
	if hr := comCall(ctrlDonePtr, 0, uintptr(unsafe.Pointer(&iidControllerCompletedHandler)), uintptr(unsafe.Pointer(&qiOut))); hr != 0 || qiOut != ctrlDonePtr {
		t.Fatalf("ControllerCompletedHandler QueryInterface = hr %#x, out %#x", hr, qiOut)
	}
	comCall(ctrlDonePtr, 2)
	comCall(ctrlDonePtr, 2)
	runtime.KeepAlive(ctrlDone)
}
