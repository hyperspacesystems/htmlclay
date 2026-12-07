//go:build windows

package wv2win

import (
	"time"
	"unsafe"

	"github.com/panphora/htmlclay/internal/appwindow/winapi"
	"github.com/panphora/htmlclay/internal/htmlfileapps"
	"golang.org/x/sys/windows"
)

// Tray icon, notification and taskbar constants.
const (
	nimAdd    = 0
	nimModify = 1
	nimDelete = 2

	nifMessage = 0x00000001
	nifIcon    = 0x00000002
	nifTip     = 0x00000004
	nifInfo    = 0x00000010

	niifInfo = 0x00000001

	wmLButtonUp         = 0x0202
	wmRButtonUp         = 0x0205
	nlnBalloonUserClick = 0x0400 + 5

	notifyIconID = 1

	tpmRightButton = 0x0002
	tpmReturnCmd   = 0x0100

	swpNoSize = 0x0001
	swpNoMove = 0x0002
)

// Tray menu rows, which window.go's StatusPicked knows by name.
const (
	statusOpen = "status-open"
	statusQuit = "status-quit"
)

// notifyIconData is NOTIFYICONDATAW through dwInfoFlags, the size every
// Windows since XP accepts.
type notifyIconData struct {
	size             uint32
	hwnd             windows.HWND
	id               uint32
	flags            uint32
	callbackMessage  uint32
	icon             windows.Handle
	tip              [128]uint16
	state            uint32
	stateMask        uint32
	info             [256]uint16
	timeoutOrVersion uint32
	infoTitle        [64]uint16
	infoFlags        uint32
}

// trayIcon is the app's tray icon and its menu.
type trayIcon struct {
	item  *winapi.StatusItem
	tag   string
	menus []trayMenuRow
	added bool
}

// trayMenuRow is one row of the tray icon's menu.
type trayMenuRow struct {
	command uint32
	action  string
}

// Show brings the window forward, restoring it when it is minimized.
func (d *driver) Show(token string) {
	d.Post(func() {
		command := uintptr(swShow)
		if iconic, _, _ := procIsIconic.Call(uintptr(d.hwnd)); iconic != 0 {
			command = swRestore
		}
		procShowWindow.Call(uintptr(d.hwnd), command)
		// Windows lets the window the person just used pass the foreground on.
		procAllowSetForeground.Call(asfwAny)
		procSetForegroundWindow.Call(uintptr(d.hwnd))
		d.mu.Lock()
		d.visible = true
		d.mu.Unlock()
		if d.chromium != nil && d.wv != nil {
			_ = d.chromium.Show()
			d.chromium.Focus()
		}
		d.layout()
	})
}

// Hide takes the window off the screen without closing its page.
func (d *driver) Hide() {
	d.Post(func() {
		if d.chromium != nil && d.wv != nil {
			_ = d.chromium.Hide()
		}
		procShowWindow.Call(uintptr(d.hwnd), swHide)
		d.mu.Lock()
		d.visible = false
		d.mu.Unlock()
	})
}

// Visible reports whether the window is on screen.
func (d *driver) Visible() bool {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.visible
}

// Active reports whether the window is the one the person is using.
func (d *driver) Active() bool {
	foreground, _, _ := procGetForegroundWindow.Call()
	return windows.HWND(foreground) == d.hwnd
}

// RequestAttention flashes the window's taskbar button without taking the
// keyboard.
func (d *driver) RequestAttention() {
	d.Post(func() {
		flash := flashInfo{Size: uint32(unsafe.Sizeof(flashInfo{})), Hwnd: d.hwnd, Flags: flaswAll | flaswTimernofg, Count: 3}
		procFlashWindowEx.Call(uintptr(unsafe.Pointer(&flash)))
	})
}

// SetAlwaysOnTop keeps the window above the others, or lets it go.
func (d *driver) SetAlwaysOnTop(on bool) {
	d.Post(func() {
		insertAfter := hwndNoTopMost
		if on {
			insertAfter = hwndTopMost
		}
		procSetWindowPos.Call(uintptr(d.hwnd), insertAfter, 0, 0, 0, 0, swpNoMove|swpNoSize|swpNoActivate)
	})
}

// SetBadge draws text on a small overlay on the window's taskbar button, or
// clears it when text is empty.
func (d *driver) SetBadge(text string) {
	d.Post(func() { d.setBadge(text) })
}

// setBadge makes the overlay icon and gives it to the taskbar.
func (d *driver) setBadge(text string) {
	bar := d.taskbar()
	if bar == 0 {
		return
	}
	defer comCall(bar, 2)
	comCall(bar, 3) // HrInit
	if text == "" {
		comCall(bar, slotTaskbarSetOverlayIcon, uintptr(d.hwnd), 0, uintptr(unsafe.Pointer(utf16(""))))
		return
	}
	icon := badgeIcon(text)
	if icon == 0 {
		return
	}
	comCall(bar, slotTaskbarSetOverlayIcon, uintptr(d.hwnd), uintptr(icon), uintptr(unsafe.Pointer(utf16(text))))
	procDestroyIcon.Call(uintptr(icon))
}

// taskbar is the taskbar's ITaskbarList3, or 0 when Windows cannot make one.
func (d *driver) taskbar() uintptr {
	var bar uintptr
	hr, _, _ := procCoCreateInstance.Call(uintptr(unsafe.Pointer(&clsidTaskbarList)), 0, clsctxInprocServer,
		uintptr(unsafe.Pointer(&iidTaskbarList3)), uintptr(unsafe.Pointer(&bar)))
	if comFailed(hr) {
		return 0
	}
	return bar
}

// Notify posts a notification about the app, and reports whether the desktop
// took it.
func (d *driver) Notify(n winapi.Notification) (code, message string) {
	d.mu.Lock()
	tray := d.tray
	if tray == nil {
		tray = &trayIcon{}
		d.tray = tray
	}
	tray.tag = n.Tag
	d.mu.Unlock()
	d.Post(func() { d.notifyNow(n) })
	return "", ""
}

// notifyNow shows one notification as the tray icon's balloon.
func (d *driver) notifyNow(n winapi.Notification) {
	data := d.trayData()
	if data == nil {
		return
	}
	d.mu.Lock()
	added := d.tray != nil && d.tray.added
	d.mu.Unlock()
	if !added {
		if r, _, _ := procShellNotifyIconW.Call(nimAdd, uintptr(unsafe.Pointer(data))); r == 0 {
			return
		}
		d.mu.Lock()
		d.tray.added = true
		d.mu.Unlock()
	}
	data.flags |= nifInfo
	copyUTF16(data.infoTitle[:], n.Title)
	copyUTF16(data.info[:], n.Body)
	data.infoFlags = niifInfo
	procShellNotifyIconW.Call(nimModify, uintptr(unsafe.Pointer(data)))
}

// SetStatusItem shows, updates or (nil) removes the tray icon and its menu.
func (d *driver) SetStatusItem(s *winapi.StatusItem) {
	d.Post(func() {
		d.mu.Lock()
		if d.tray == nil {
			d.tray = &trayIcon{}
		}
		tray := d.tray
		tray.item = s
		d.mu.Unlock()
		if s == nil {
			d.removeTray()
			return
		}
		data := d.trayData()
		if data == nil {
			return
		}
		copyUTF16(data.tip[:], s.Tooltip)
		if s.Title != "" {
			copyUTF16(data.tip[:], s.Title)
		}
		if !tray.added {
			if r, _, _ := procShellNotifyIconW.Call(nimAdd, uintptr(unsafe.Pointer(data))); r == 0 {
				return
			}
			d.mu.Lock()
			tray.added = true
			d.mu.Unlock()
			return
		}
		procShellNotifyIconW.Call(nimModify, uintptr(unsafe.Pointer(data)))
	})
}

// removeTray takes the tray icon away.
func (d *driver) removeTray() {
	d.mu.Lock()
	tray := d.tray
	if tray == nil || !tray.added {
		d.mu.Unlock()
		return
	}
	tray.added = false
	d.mu.Unlock()
	data := notifyIconData{size: uint32(unsafe.Sizeof(notifyIconData{})), hwnd: d.hwnd, id: notifyIconID}
	procShellNotifyIconW.Call(nimDelete, uintptr(unsafe.Pointer(&data)))
}

// trayData is the icon's NOTIFYICONDATAW: the app's icon, its tip and the
// window's tray message.
func (d *driver) trayData() *notifyIconData {
	d.mu.Lock()
	tray := d.tray
	icon := d.icon
	d.mu.Unlock()
	if tray == nil {
		return nil
	}
	if icon == 0 {
		// A computer where app.ico could not be read still gets an icon.
		if fallback, _, _ := procLoadIconW.Call(0, idiApplication); fallback != 0 {
			icon = windows.Handle(fallback)
		}
	}
	if icon == 0 {
		return nil
	}
	data := &notifyIconData{
		size:            uint32(unsafe.Sizeof(notifyIconData{})),
		hwnd:            d.hwnd,
		id:              notifyIconID,
		flags:           nifMessage | nifIcon | nifTip,
		callbackMessage: wmTrayIcon,
		icon:            icon,
	}
	if tray.item != nil {
		copyUTF16(data.tip[:], tray.item.Tooltip)
		if tray.item.Title != "" {
			copyUTF16(data.tip[:], tray.item.Title)
		}
	}
	return data
}

// trayMessage answers a click on the tray icon: its menu, or the window.
func (d *driver) trayMessage(lParam uintptr) {
	switch uint32(lParam & 0xffff) {
	case nlnBalloonUserClick:
		d.mu.Lock()
		tag := ""
		if d.tray != nil {
			tag = d.tray.tag
		}
		d.mu.Unlock()
		d.Post(func() { d.ev.NotificationClicked(tag, "") })
	case wmLButtonUp:
		d.Post(func() { d.ev.StatusActivated("") })
	case wmRButtonUp:
		d.showTrayMenu()
	}
}

// showTrayMenu opens the tray icon's menu where the mouse is.
func (d *driver) showTrayMenu() {
	menu, _, _ := procCreatePopupMenu.Call()
	if menu == 0 {
		return
	}
	defer procDestroyMenu.Call(menu)
	rows := []trayMenuRow{{command: 1, action: statusOpen}}
	name := "Open"
	d.mu.Lock()
	item := d.tray != nil && d.tray.item != nil
	var rowsFromItem []winapi.MenuItem
	if item {
		name = d.tray.item.Title
		rowsFromItem = d.tray.item.Items
	}
	d.mu.Unlock()
	if name == "" {
		name = "Open"
	}
	procAppendMenuW.Call(menu, mfString, uintptr(1), uintptr(unsafe.Pointer(utf16(name))))
	command := uint32(2)
	for _, row := range rowsFromItem {
		if row.Separator {
			procAppendMenuW.Call(menu, mfSeparator, 0, 0)
			continue
		}
		if row.Hidden {
			continue
		}
		procAppendMenuW.Call(menu, mfString, uintptr(command), uintptr(unsafe.Pointer(utf16(row.Label))))
		rows = append(rows, trayMenuRow{command: command, action: "status:" + row.ID})
		command++
	}
	procAppendMenuW.Call(menu, mfSeparator, 0, 0)
	procAppendMenuW.Call(menu, mfString, uintptr(command), uintptr(unsafe.Pointer(utf16("Quit"))))
	rows = append(rows, trayMenuRow{command: command, action: statusQuit})

	var cursor point
	procGetCursorPos.Call(uintptr(unsafe.Pointer(&cursor)))
	chosen, _, _ := procTrackPopupMenuEx.Call(menu, tpmRightButton|tpmReturnCmd,
		uintptr(cursor.X), uintptr(cursor.Y), uintptr(d.hwnd), 0)
	for _, row := range rows {
		if uintptr(row.command) == chosen {
			d.Post(func() { d.ev.StatusPicked(row.action) })
			return
		}
	}
}

// WriteClipboard puts text on the clipboard.
func (d *driver) WriteClipboard(text string) {
	d.Post(func() { writeClipboard(d.hwnd, text) })
}

// ReadClipboard reads the clipboard's text and calls done with it, on the UI
// thread's behalf.
func (d *driver) ReadClipboard(done func(string)) {
	d.Post(func() {
		text := readClipboard(d.hwnd)
		d.Post(func() { done(text) })
	})
}

// RegisterShortcut claims a global key combination. A non-empty code says the
// desktop cannot give it.
func (d *driver) RegisterShortcut(id string, acc htmlfileapps.Accelerator) (code, message string) {
	mods, vk, ok := ToWin32Shortcut(acc)
	if !ok {
		return "unsupported", "that key combination cannot be a global shortcut"
	}
	register := func() (string, string) {
		for n := 1; n < 0xBFFF; n++ {
			if _, taken := d.hotkeys[n]; taken {
				continue
			}
			r, _, _ := procRegisterHotKey.Call(uintptr(d.hwnd), uintptr(n), uintptr(mods), uintptr(vk))
			if r == 0 {
				return "taken", "another program is already using that key combination"
			}
			d.hotkeys[n] = id
			return "", ""
		}
		return "taken", "another program is already using that key combination"
	}
	if d.onUIThread() {
		return register()
	}
	type answer struct{ code, message string }
	answered := make(chan answer, 1)
	d.Post(func() {
		c, m := register()
		answered <- answer{c, m}
	})
	select {
	case a := <-answered:
		return a.code, a.message
	case <-time.After(3 * time.Second):
		return "unavailable", "the window did not answer"
	}
}

// UnregisterShortcut gives a global key combination back.
func (d *driver) UnregisterShortcut(id string) {
	d.Post(func() {
		for number, held := range d.hotkeys {
			if held != id {
				continue
			}
			procUnregisterHotKey.Call(uintptr(d.hwnd), uintptr(number))
			delete(d.hotkeys, number)
		}
	})
}

// hotkey reports a global shortcut the person pressed.
func (d *driver) hotkey(number int) {
	d.mu.Lock()
	id, held := d.hotkeys[number]
	d.mu.Unlock()
	if held && d.ev != nil {
		d.Post(func() { d.ev.Shortcut(id) })
	}
}

// Lacks reports a power this window cannot give at all; Windows gives them all.
func (d *driver) Lacks(power string) bool { return false }

// onUIThread reports whether this goroutine is the window's own thread.
func (d *driver) onUIThread() bool {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.uiThread == windows.GetCurrentThreadId()
}

// writeClipboard puts text on the clipboard, retrying while another program
// holds it.
func writeClipboard(hwnd windows.HWND, text string) {
	if !openClipboard(hwnd) {
		return
	}
	defer procCloseClipboard.Call()
	procEmptyClipboard.Call()
	units := append(windows.StringToUTF16(text), 0)
	mem, _, _ := procGlobalAlloc.Call(gmemMoveable, uintptr(len(units)*2))
	if mem == 0 {
		return
	}
	ptr, _, _ := procGlobalLock.Call(mem)
	if ptr == 0 {
		procGlobalFree.Call(mem)
		return
	}
	copy(unsafe.Slice((*uint16)(pointerFromWord(ptr)), len(units)), units)
	procGlobalUnlock.Call(mem)
	if r, _, _ := procSetClipboardData.Call(cfUnicodeText, mem); r == 0 {
		procGlobalFree.Call(mem)
	}
}

// readClipboard is the clipboard's text.
func readClipboard(hwnd windows.HWND) string {
	if !openClipboard(hwnd) {
		return ""
	}
	defer procCloseClipboard.Call()
	handle, _, _ := procGetClipboardData.Call(cfUnicodeText)
	if handle == 0 {
		return ""
	}
	ptr, _, _ := procGlobalLock.Call(handle)
	if ptr == 0 {
		return ""
	}
	defer procGlobalUnlock.Call(handle)
	return windows.UTF16PtrToString((*uint16)(pointerFromWord(ptr)))
}

// openClipboard takes the clipboard, waiting a moment for whoever holds it.
func openClipboard(hwnd windows.HWND) bool {
	for i := 0; i < 5; i++ {
		if r, _, _ := procOpenClipboard.Call(uintptr(hwnd)); r != 0 {
			return true
		}
		time.Sleep(10 * time.Millisecond)
	}
	return false
}

// copyUTF16 puts text at the start of a fixed Windows character array.
func copyUTF16(dst []uint16, text string) {
	if text == "" {
		return
	}
	for i, r := range text {
		if i >= len(dst)-1 {
			break
		}
		dst[i] = uint16(r)
	}
}

// badgeIcon draws text on a small round overlay and returns its icon, or 0.
func badgeIcon(text string) uintptr {
	const size = 32
	var info bitmapInfo
	info.header.size = uint32(unsafe.Sizeof(info.header))
	info.header.width = size
	info.header.height = size
	info.header.planes = 1
	info.header.bitCount = 32
	var bits unsafe.Pointer
	dib, _, _ := procCreateDIBSection.Call(0, uintptr(unsafe.Pointer(&info)), 0, uintptr(unsafe.Pointer(&bits)), 0, 0)
	if dib == 0 {
		return 0
	}
	defer procDeleteObject.Call(dib)
	memory, _, _ := procCreateCompatibleDC.Call(0)
	if memory == 0 {
		return 0
	}
	defer procDeleteDC.Call(memory)
	procSelectObject.Call(memory, dib)
	brush, _, _ := procCreateSolidBrush.Call(0x002020D0) // red
	if brush != 0 {
		procSelectObject.Call(memory, brush)
		procEllipse.Call(memory, 0, 0, size, size)
		procDeleteObject.Call(brush)
	}
	procSetBkMode.Call(memory, 1) // transparent
	procSetTextColor.Call(memory, 0x00FFFFFF)
	text16 := utf16(text)
	area := rect{Right: size, Bottom: size}
	procDrawTextW.Call(memory, uintptr(unsafe.Pointer(text16)), ^uintptr(0),
		uintptr(unsafe.Pointer(&area)), dtCenter|dtVCenter|dtSingleLine)
	maskBits := make([]byte, ((size+15)/16)*2*size)
	mask, _, _ := procCreateBitmap.Call(size, size, 1, 1, uintptr(unsafe.Pointer(&maskBits[0])))
	if mask == 0 {
		return 0
	}
	defer procDeleteObject.Call(mask)
	icon := iconInfo{hotspotX: 0, hotspotY: 0, mask: windows.Handle(mask), color: windows.Handle(dib)}
	handle, _, _ := procCreateIconIndirect.Call(uintptr(unsafe.Pointer(&icon)))
	return handle
}

// DrawTextW flags.
const (
	dtCenter     = 0x00000001
	dtVCenter    = 0x00000004
	dtSingleLine = 0x00000020
)

// bitmapInfoHeader and bitmapInfo are BITMAPINFOHEADER and BITMAPINFO: a
// 32-bit top-down image Windows copies into a device context.
type bitmapInfoHeader struct {
	size          uint32
	width         int32
	height        int32
	planes        uint16
	bitCount      uint16
	compression   uint32
	imageSize     uint32
	xPelsPerMeter int32
	yPelsPerMeter int32
	colorsUsed    uint32
	colorsNeeded  uint32
}

type bitmapInfo struct {
	header bitmapInfoHeader
	colors [1]uint32
}

// iconInfo is ICONINFO.
type iconInfo struct {
	icon     int32
	hotspotX uint32
	hotspotY uint32
	mask     windows.Handle
	color    windows.Handle
}

// slotTaskbarSetOverlayIcon is where SetOverlayIcon sits in ITaskbarList3's
// vtable: after ITaskbarList and ITaskbarList2.
const slotTaskbarSetOverlayIcon = 18

var (
	clsidTaskbarList = windows.GUID{Data1: 0x56FDF344, Data2: 0xFD6D, Data3: 0x11D0, Data4: [8]byte{0x95, 0x8A, 0x00, 0x60, 0x97, 0xC9, 0xA0, 0x90}}
	iidTaskbarList3  = windows.GUID{Data1: 0xEA1AFB91, Data2: 0x9E28, Data3: 0x4B86, Data4: [8]byte{0x90, 0xE9, 0x9E, 0x9F, 0x8A, 0x5E, 0xEA, 0x84}}
)
