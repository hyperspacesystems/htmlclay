//go:build windows

package wv2win

import (
	"errors"
	"fmt"
	"runtime"
	"sync"
	"sync/atomic"
	"syscall"
	"unsafe"

	"golang.org/x/sys/windows"
)

var (
	user32   = windows.NewLazySystemDLL("user32.dll")
	shell32  = windows.NewLazySystemDLL("shell32.dll")
	comctl32 = windows.NewLazySystemDLL("comctl32.dll")
	ole32    = windows.NewLazySystemDLL("ole32.dll")
	gdi32    = windows.NewLazySystemDLL("gdi32.dll")
	kernel32 = windows.NewLazySystemDLL("kernel32.dll")

	procRegisterClassExW            = user32.NewProc("RegisterClassExW")
	procCreateWindowExW             = user32.NewProc("CreateWindowExW")
	procDefWindowProcW              = user32.NewProc("DefWindowProcW")
	procGetMessageW                 = user32.NewProc("GetMessageW")
	procTranslateMessage            = user32.NewProc("TranslateMessage")
	procDispatchMessageW            = user32.NewProc("DispatchMessageW")
	procPostMessageW                = user32.NewProc("PostMessageW")
	procPostQuitMessage             = user32.NewProc("PostQuitMessage")
	procSendMessageW                = user32.NewProc("SendMessageW")
	procShowWindow                  = user32.NewProc("ShowWindow")
	procIsWindowVisible             = user32.NewProc("IsWindowVisible")
	procIsIconic                    = user32.NewProc("IsIconic")
	procIsZoomed                    = user32.NewProc("IsZoomed")
	procSetForegroundWindow         = user32.NewProc("SetForegroundWindow")
	procAllowSetForeground          = user32.NewProc("AllowSetForegroundWindow")
	procGetForegroundWindow         = user32.NewProc("GetForegroundWindow")
	procSetWindowTextW              = user32.NewProc("SetWindowTextW")
	procGetWindowTextW              = user32.NewProc("GetWindowTextW")
	procGetClientRect               = user32.NewProc("GetClientRect")
	procGetWindowRect               = user32.NewProc("GetWindowRect")
	procSetWindowLongPtrW           = user32.NewProc("SetWindowLongPtrW")
	procGetWindowLongPtrW           = user32.NewProc("GetWindowLongPtrW")
	procSetWindowPos                = user32.NewProc("SetWindowPos")
	procDestroyWindow               = user32.NewProc("DestroyWindow")
	procGetDpiForWindow             = user32.NewProc("GetDpiForWindow")
	procLoadImageW                  = user32.NewProc("LoadImageW")
	procDestroyIcon                 = user32.NewProc("DestroyIcon")
	procFlashWindowEx               = user32.NewProc("FlashWindowEx")
	procOpenClipboard               = user32.NewProc("OpenClipboard")
	procCloseClipboard              = user32.NewProc("CloseClipboard")
	procEmptyClipboard              = user32.NewProc("EmptyClipboard")
	procSetClipboardData            = user32.NewProc("SetClipboardData")
	procGetClipboardData            = user32.NewProc("GetClipboardData")
	procRegisterHotKey              = user32.NewProc("RegisterHotKey")
	procUnregisterHotKey            = user32.NewProc("UnregisterHotKey")
	procMessageBoxW                 = user32.NewProc("MessageBoxW")
	procGetSystemMetrics            = user32.NewProc("GetSystemMetrics")
	procLoadCursorW                 = user32.NewProc("LoadCursorW")
	procLoadIconW                   = user32.NewProc("LoadIconW")
	procGetKeyState                 = user32.NewProc("GetKeyState")
	procSetFocus                    = user32.NewProc("SetFocus")
	procGetFocus                    = user32.NewProc("GetFocus")
	procIsWindowEnabled             = user32.NewProc("IsWindowEnabled")
	procMonitorFromWindow           = user32.NewProc("MonitorFromWindow")
	procGetMonitorInfoW             = user32.NewProc("GetMonitorInfoW")
	procEnableWindow                = user32.NewProc("EnableWindow")
	procSetActiveWindow             = user32.NewProc("SetActiveWindow")
	procIsChild                     = user32.NewProc("IsChild")
	procIsDialogMessageW            = user32.NewProc("IsDialogMessageW")
	procSetTimer                    = user32.NewProc("SetTimer")
	procKillTimer                   = user32.NewProc("KillTimer")
	procGetSysColorBrush            = user32.NewProc("GetSysColorBrush")
	procCreateFontW                 = gdi32.NewProc("CreateFontW")
	procGetStockObject              = gdi32.NewProc("GetStockObject")
	procCreateMenu                  = user32.NewProc("CreateMenu")
	procCreatePopupMenu             = user32.NewProc("CreatePopupMenu")
	procAppendMenuW                 = user32.NewProc("AppendMenuW")
	procGetMenu                     = user32.NewProc("GetMenu")
	procSetMenu                     = user32.NewProc("SetMenu")
	procDrawMenuBar                 = user32.NewProc("DrawMenuBar")
	procTrackPopupMenuEx            = user32.NewProc("TrackPopupMenuEx")
	procDestroyMenu                 = user32.NewProc("DestroyMenu")
	procGetCursorPos                = user32.NewProc("GetCursorPos")
	procDrawTextW                   = user32.NewProc("DrawTextW")
	procSetBkMode                   = gdi32.NewProc("SetBkMode")
	procSetTextColor                = gdi32.NewProc("SetTextColor")
	procCreateDIBSection            = gdi32.NewProc("CreateDIBSection")
	procCreateCompatibleDC          = gdi32.NewProc("CreateCompatibleDC")
	procDeleteDC                    = gdi32.NewProc("DeleteDC")
	procDeleteObject                = gdi32.NewProc("DeleteObject")
	procSelectObject                = gdi32.NewProc("SelectObject")
	procCreateSolidBrush            = gdi32.NewProc("CreateSolidBrush")
	procEllipse                     = gdi32.NewProc("Ellipse")
	procCreateBitmap                = gdi32.NewProc("CreateBitmap")
	procSetProcessDpiCtx            = user32.NewProc("SetProcessDpiAwarenessContext")
	procSetAppUserModelID           = shell32.NewProc("SetCurrentProcessExplicitAppUserModelID")
	procAdjustWindowRectEx          = user32.NewProc("AdjustWindowRectEx")
	procAdjustWindowRectExForDpi    = user32.NewProc("AdjustWindowRectExForDpi")
	procShellNotifyIconW            = shell32.NewProc("Shell_NotifyIconW")
	procTaskDialogIndirect          = comctl32.NewProc("TaskDialogIndirect")
	procCoCreateInstance            = ole32.NewProc("CoCreateInstance")
	procSHCreateItemFromParsingName = shell32.NewProc("SHCreateItemFromParsingName")
	procCreateIconIndirect          = user32.NewProc("CreateIconIndirect")
	procGlobalAlloc                 = kernel32.NewProc("GlobalAlloc")
	procGlobalFree                  = kernel32.NewProc("GlobalFree")
	procGlobalLock                  = kernel32.NewProc("GlobalLock")
	procGlobalUnlock                = kernel32.NewProc("GlobalUnlock")
)

// Window messages and styles this driver uses.
const (
	wmCreate         = 0x0001
	wmDestroy        = 0x0002
	wmMove           = 0x0003
	wmClose          = 0x0010
	wmQuit           = 0x0012
	wmSize           = 0x0005
	wmActivate       = 0x0006
	wmGetMinMaxInfo  = 0x0024
	wmKeyDown        = 0x0100
	wmCommand        = 0x0111
	wmTimer          = 0x0113
	wmCtlColorStatic = 0x0138
	wmSetFocus       = 0x0007
	wmHotKey         = 0x0312
	wmSetIcon        = 0x0080
	wmDpiChanged     = 0x02E0
	wmAppRun         = 0x8000 + 1
	wmTrayIcon       = 0x8000 + 2

	vkReturn = 0x0D
	vkEscape = 0x1B
	enChange = 0x0300

	wsOverlapped       = 0x00000000
	wsPopup            = 0x80000000
	wsCaption          = 0x00C00000
	wsDlgFrame         = 0x00400000
	wsVScroll          = 0x00200000
	wsSysMenu          = 0x00080000
	wsThickFrame       = 0x00040000
	wsMinimizeBox      = 0x00020000
	wsMaximizeBox      = 0x00010000
	wsClipChildren     = 0x02000000
	wsClipSiblings     = 0x04000000
	wsVisible          = 0x10000000
	wsChild            = 0x40000000
	wsOverlappedWindow = wsCaption | wsSysMenu | wsThickFrame | wsMinimizeBox | wsMaximizeBox

	wsExDlgModalFrame = 0x00000001
	wsExTopMost       = 0x00000008
	wsExAppWindow     = 0x00040000

	ssNoPrefix              = 0x0080
	ssLeftNoWordWrap        = 0x000C
	ssEndEllipsis           = 0x4000
	esMultiline             = 0x0004
	esAutoVScroll           = 0x0040
	esReadOnly              = 0x0800
	bsDefPushButton         = 0x0001
	dtWordBreak             = 0x0010
	dtCalcRect              = 0x0400
	dtNoPrefix              = 0x0800
	colorWindow             = 5
	bkTransparent           = 1
	monitorDefaultToNearest = 2
	waInactive              = 0

	swHide    = 0
	swShow    = 5
	swRestore = 9

	swpNoZOrder     = 0x0004
	swpNoActivate   = 0x0010
	swpShowWindow   = 0x0040
	swpFrameChanged = 0x0020

	gwlStyle = ^uintptr(16) // GWL_STYLE as a signed -16 index

	iconSmall      = 0
	iconBig        = 1
	imageIcon      = 1
	lrLoadFromFile = 0x00000010
	lrDefaultSize  = 0x00000040

	swShowNormal = 1

	idcArrow       = 32512
	idiApplication = 32512
	defaultGuiFont = 17

	// dpiPerMonitorV2 is DPI_AWARENESS_CONTEXT_PER_MONITOR_AWARE_V2, the handle
	// -4 Windows spells as a pointer.
	dpiPerMonitorV2 = ^uintptr(3)

	cwUseDefault = 0x80000000

	cfUnicodeText = 13
	gmemMoveable  = 0x0002

	hwndTopMost   = ^uintptr(0) // (HWND)-1
	hwndNoTopMost = ^uintptr(1) // (HWND)-2

	asfwAny = ^uintptr(0)

	flaswAll       = 0x00000003
	flaswTimernofg = 0x0000000C
)

// The WebView2 vtable slots this driver calls, counted on the interface each
// one belongs to, with IUnknown at 0, 1 and 2.
const (
	slotGetSettings                         = 3
	slotGetSource                           = 4
	slotAddNavigationStarting               = 7
	slotAddContentLoading                   = 9
	slotAddSourceChanged                    = 11
	slotAddNavigationCompleted              = 15
	slotAddFrameNavigationStarting          = 17
	slotAddPermissionRequested              = 23
	slotAddScriptToExecuteOnDocumentCreated = 27
	slotExecuteScript                       = 29
	slotReload                              = 31
	slotPostWebMessageAsJSON                = 32
	slotCallDevToolsProtocolMethod          = 36
	slotAddNewWindowRequested               = 44
	slotAddWebResourceResponseReceived      = 61
	slotGetCookieManager                    = 66

	slotControllerAddAcceleratorKeyPressed = 19
	slotControllerClose                    = 24

	slotNavPutCancel             = 8
	slotNewWindowPutHandled      = 6
	slotNewWindowIsUserInitiated = 8
	slotPermGetKind              = 4
	slotPermPutState             = 7

	slotCookieMgrCreateCookie = 3
	slotCookieMgrAddOrUpdate  = 6
	slotCookiePutIsHttpOnly   = 11

	slotSettingsGetUserAgent           = 21
	slotSettingsPutAreBrowserAccelKeys = 24

	slotInvoke = 3
)

// structs this driver passes to Windows.
type msg struct {
	Hwnd    windows.HWND
	Message uint32
	WParam  uintptr
	LParam  uintptr
	Time    uint32
	X, Y    int32
}

type wndClassEx struct {
	Size       uint32
	Style      uint32
	WndProc    uintptr
	ClsExtra   int32
	WndExtra   int32
	Instance   windows.Handle
	Icon       windows.Handle
	Cursor     windows.Handle
	Background windows.Handle
	MenuName   *uint16
	ClassName  *uint16
	IconSm     windows.Handle
}

type rect struct {
	Left, Top, Right, Bottom int32
}

type minMaxInfo struct {
	Reserved     [5]int32
	MaxSize      [2]int32
	MaxPosition  [2]int32
	MinTrackSize [2]int32
	MaxTrackSize [2]int32
}

type flashInfo struct {
	Size    uint32
	Hwnd    windows.HWND
	Flags   uint32
	Count   uint32
	Timeout uint32
}

type point struct{ X, Y int32 }

const (
	eNoInterface = 0x80004002
	ePointer     = 0x80004003
)

var (
	iidUnknown                    = mustGUID("{00000000-0000-0000-C000-000000000046}")
	iidAgileObject                = mustGUID("{94EA2B94-E9CC-49E0-C0FF-EE64CA8F5B90}")
	iidNavStartingHandler         = mustGUID("{9ADBE429-F36D-432B-9DDC-F8881FBD76E3}")
	iidContentLoadingHandler      = mustGUID("{364471E7-F2BE-4910-BDBA-D72077D51C4B}")
	iidSourceChangedHandler       = mustGUID("{3C067F9F-5388-4772-8B48-79F7EF1AB37C}")
	iidNavCompletedHandler        = mustGUID("{D33A35BF-1C49-4F98-93AB-006E0533FE1C}")
	iidPermissionRequestedHandler = mustGUID("{15E1C6A3-C72A-4DF3-91D7-D097FBEC6BFD}")
	iidNewWindowHandler           = mustGUID("{D4C185FE-C81C-4989-97AF-2D3FA7AB5651}")
	iidResponseReceivedHandler    = mustGUID("{7DE9898A-24F5-40C3-A2DE-D4F458E69828}")
	iidAccelKeyPressedHandler     = mustGUID("{B29C7E28-FA79-41A8-8E44-65811C76DCB2}")
	iidDevToolsCompletedHandler   = mustGUID("{5C4889F0-5EF6-4C5A-952C-D8F1B92D0574}")
	iidEnvironment10              = mustGUID(IIDEnvironment10)
	iidControllerCompletedHandler = mustGUID(IIDControllerCompletedHandler)
	iidCoreWebView2_13            = mustGUID(IIDCoreWebView2_13)
	iidCoreWebView2Profile8       = mustGUID(IIDCoreWebView2Profile8)

	headerClayServed = utf16("X-Clay-Served")
)

type winProfileCOM struct{}

func (winProfileCOM) QueryInterface(obj uintptr, iidText string) (uintptr, bool) {
	var iid windows.GUID
	switch iidText {
	case IIDEnvironment10:
		iid = iidEnvironment10
	case IIDCoreWebView2_13:
		iid = iidCoreWebView2_13
	case IIDCoreWebView2Profile8:
		iid = iidCoreWebView2Profile8
	default:
		g, err := windows.GUIDFromString(iidText)
		if err != nil {
			return 0, false
		}
		iid = g
	}
	var out uintptr
	hr := comCall(obj, 0, uintptr(unsafe.Pointer(&iid)), uintptr(unsafe.Pointer(&out)))
	if comFailed(hr) || out == 0 {
		return 0, false
	}
	return out, true
}

func (winProfileCOM) Release(obj uintptr) {
	if obj != 0 {
		comCall(obj, 2)
	}
}

func (winProfileCOM) OutPtr(obj uintptr, slot int) (uintptr, bool) {
	v := comOut(obj, slot)
	return v, v != 0
}

func (winProfileCOM) OutString(obj uintptr, slot int) (string, bool) {
	var p *uint16
	if comFailed(comCall(obj, slot, uintptr(unsafe.Pointer(&p)))) {
		return "", false
	}
	return takeString(p), true
}

func (winProfileCOM) PutString(obj uintptr, slot int, value string) bool {
	p := utf16(value)
	if p == nil {
		return false
	}
	hr := comCall(obj, slot, uintptr(unsafe.Pointer(p)))
	runtime.KeepAlive(p)
	return !comFailed(hr)
}

func (winProfileCOM) Call(obj uintptr, slot int, args ...uintptr) bool {
	return !comFailed(comCall(obj, slot, args...))
}

// comHandler is one COM event handler: a shared IUnknown vtable whose Invoke
// dispatches by handler id, so creating handlers never allocates new
// windows.NewCallback slots past the first four. QueryInterface answers only
// IUnknown, IAgileObject and the handler's own WebView2 interface, refusing
// IMarshal and other interfaces that have methods past slot 3.
type comHandler struct {
	vtbl        *[4]uintptr
	id          uint64
	iid         windows.GUID
	refs        atomic.Int32
	autoRelease bool
}

type comHandlerEntry struct {
	handler *comHandler
	invoke  func(this, first, second uintptr) uintptr
}

var (
	comHandlerOnce sync.Once
	comHandlerVtbl [4]uintptr
	comHandlerSeq  atomic.Uint64
	comHandlers    sync.Map // uint64 -> *comHandlerEntry
)

func initComHandlerVtbl() {
	comHandlerVtbl = [4]uintptr{
		windows.NewCallback(func(this, riid, obj uintptr) uintptr {
			if obj == 0 {
				return ePointer
			}
			if this == 0 || riid == 0 {
				*(*uintptr)(pointerFromWord(obj)) = 0
				return eNoInterface
			}
			h := (*comHandler)(pointerFromWord(this))
			want := *(*windows.GUID)(pointerFromWord(riid))
			if want == iidUnknown || want == iidAgileObject || (h.iid != (windows.GUID{}) && want == h.iid) {
				h.refs.Add(1)
				*(*uintptr)(pointerFromWord(obj)) = this
				return 0
			}
			*(*uintptr)(pointerFromWord(obj)) = 0
			return eNoInterface
		}),
		windows.NewCallback(func(this uintptr) uintptr {
			if this == 0 {
				return 0
			}
			h := (*comHandler)(pointerFromWord(this))
			return uintptr(h.refs.Add(1))
		}),
		windows.NewCallback(func(this uintptr) uintptr {
			if this == 0 {
				return 0
			}
			h := (*comHandler)(pointerFromWord(this))
			n := h.refs.Add(-1)
			if n <= 0 && h.autoRelease {
				comHandlers.Delete(h.id)
			}
			if n < 0 {
				return 0
			}
			return uintptr(n)
		}),
		windows.NewCallback(func(this, first, second uintptr) uintptr {
			if this == 0 {
				return 0
			}
			h := (*comHandler)(pointerFromWord(this))
			if v, ok := comHandlers.Load(h.id); ok {
				return v.(*comHandlerEntry).invoke(this, first, second)
			}
			return 0
		}),
	}
}

func newComHandler(iid windows.GUID, invoke func(this, first, second uintptr) uintptr) *comHandler {
	return allocComHandler(iid, false, invoke)
}

func newOneShotComHandler(iid windows.GUID, invoke func(this, first, second uintptr) uintptr) *comHandler {
	return allocComHandler(iid, true, invoke)
}

func allocComHandler(iid windows.GUID, autoRelease bool, invoke func(this, first, second uintptr) uintptr) *comHandler {
	comHandlerOnce.Do(initComHandlerVtbl)
	id := comHandlerSeq.Add(1)
	h := &comHandler{vtbl: &comHandlerVtbl, id: id, iid: iid, autoRelease: autoRelease}
	h.refs.Store(1)
	comHandlers.Store(id, &comHandlerEntry{handler: h, invoke: invoke})
	return h
}

func releaseComHandler(h *comHandler) {
	if h != nil {
		comHandlers.Delete(h.id)
	}
}

func mustGUID(text string) windows.GUID {
	g, err := windows.GUIDFromString(text)
	if err != nil {
		panic(fmt.Sprintf("wv2win: bad GUID %q: %v", text, err))
	}
	return g
}

// pointerFromWord is the pointer Windows handed over as a word: a callback
// parameter, or an address a method wrote through a pointer. The conversion goes
// through memory because the Go toolchain cannot prove such a word still points
// at anything.
func pointerFromWord(word uintptr) unsafe.Pointer {
	return *(*unsafe.Pointer)(unsafe.Pointer(&word))
}

// comSlot is the address of one method in a COM object's vtable.
func comSlot(obj uintptr, index int) uintptr {
	vtbl := *(*unsafe.Pointer)(pointerFromWord(obj))
	return *(*uintptr)(unsafe.Add(vtbl, uintptr(index)*unsafe.Sizeof(uintptr(0))))
}

// comCall calls one vtable method.
func comCall(obj uintptr, index int, args ...uintptr) uintptr {
	all := append([]uintptr{obj}, args...)
	r, _, _ := syscall.SyscallN(comSlot(obj, index), all...)
	return r
}

// comFailed reports whether a COM result is an error.
func comFailed(hr uintptr) bool { return int32(hr) < 0 }

// takeString reads a string COM allocated and frees it.
func takeString(p *uint16) string {
	if p == nil {
		return ""
	}
	s := windows.UTF16PtrToString(p)
	windows.CoTaskMemFree(unsafe.Pointer(p))
	return s
}

// borrowString reads a string WebView2 lends to a callback. The browser still
// owns it and frees it after the callback returns, so it is never freed here.
func borrowString(p *uint16) string {
	if p == nil {
		return ""
	}
	return windows.UTF16PtrToString(p)
}

// outString reads a string a vtable method wrote through a pointer.
func outString(obj uintptr, index int, args ...uintptr) string {
	var p *uint16
	if comFailed(comCall(obj, index, append(args, uintptr(unsafe.Pointer(&p)))...)) {
		return ""
	}
	return takeString(p)
}

// outInt32 reads an int32 a vtable method wrote through a pointer.
func outInt32(obj uintptr, index int) int32 {
	var v int32
	comCall(obj, index, uintptr(unsafe.Pointer(&v)))
	return v
}

// comOut reads a pointer a vtable method wrote through a pointer.
func comOut(obj uintptr, index int) uintptr {
	var v uintptr
	if comFailed(comCall(obj, index, uintptr(unsafe.Pointer(&v)))) {
		return 0
	}
	return v
}

// utf16 is s as a NUL-terminated UTF-16 string, or nil when s cannot be one.
func utf16(s string) *uint16 {
	p, err := windows.UTF16PtrFromString(s)
	if err != nil {
		return nil
	}
	return p
}

// navStarting is one NavigationStarting or FrameNavigationStarting event's
// pieces: its address and the put_Cancel slot (8 on ICoreWebView2NavigationStartingEventArgs).
func navStarting(args uintptr) (uri string, cancel func()) {
	uri = outString(args, 3)
	return uri, func() { comCall(args, slotNavPutCancel, 1) }
}

// responseOf reads the address and X-Clay-Served of one
// WebResourceResponseReceived event, and releases what it opens.
func responseOf(args uintptr) (uri, served string) {
	request := comOut(args, 3)
	if request == 0 {
		return "", ""
	}
	defer comCall(request, 2)
	uri = outString(request, 3)
	response := comOut(args, 4)
	if response == 0 {
		return uri, ""
	}
	defer comCall(response, 2)
	headers := comOut(response, 3)
	if headers == 0 {
		return uri, ""
	}
	defer comCall(headers, 2)
	if headerClayServed == nil {
		return uri, ""
	}
	served = outString(headers, 5, uintptr(unsafe.Pointer(headerClayServed)))
	runtime.KeepAlive(headerClayServed)
	return uri, served
}

// errNoWebView is WebView2 missing or failing to start.
var errNoWebView = errors.New("wv2win: WebView2 did not start")
