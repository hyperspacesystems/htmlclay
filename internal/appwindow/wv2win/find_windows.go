//go:build windows

package wv2win

import (
	"encoding/json"
	"runtime"
	"unsafe"

	"golang.org/x/sys/windows"
)

// The find bar's controls and its height in the window's own pixels.
const (
	findHeight96 = 36
	buttonPrev   = 1001
	buttonNext   = 1002
	buttonDone   = 1003
	editFind     = 1004

	esAutoHScroll = 0x0080

	wsBorder  = 0x00800000
	wsTabStop = 0x00010000
)

// findBar is the docked bar the person types a search into, drawn as Win32
// children of the window so it never needs a second window.
type findBar struct {
	hwnd  windows.HWND
	edit  windows.HWND
	prev  windows.HWND
	next  windows.HWND
	done  windows.HWND
	font  windows.Handle
	shown bool
}

// ShowFind shows or hides the find bar.
func (d *driver) ShowFind(show bool) {
	d.mu.Lock()
	d.findUp = show
	d.mu.Unlock()
	d.Post(func() {
		if d.find == nil {
			d.find = &findBar{}
		}
		if show {
			d.mu.Lock()
			dpi := d.dpi
			d.mu.Unlock()
			d.find.show(d)
			d.find.layout(dpi)
		} else {
			d.find.hide(d)
		}
		d.layout()
	})
}

// findHeight is the bar's height while it shows, in the window's pixels.
func (d *driver) findHeight() int {
	d.mu.Lock()
	dpi, up := d.dpi, d.findUp
	d.mu.Unlock()
	if !up {
		return 0
	}
	return int(int64(findHeight96) * int64(dpi) / 96)
}

// SetFindText puts text in the find bar without searching for it.
func (d *driver) SetFindText(text string) {
	d.Post(func() {
		if d.find == nil || d.find.edit == 0 {
			return
		}
		if p := utf16(text); p != nil {
			procSetWindowTextW.Call(uintptr(d.find.edit), uintptr(unsafe.Pointer(p)))
			runtime.KeepAlive(p)
		}
	})
}

// FindNext searches forward or backward from where the page is.
func (d *driver) FindNext(backwards bool) {
	d.Post(func() { d.findNow(backwards) })
}

// findNow runs the page's own search, which needs no panel of its own.
func (d *driver) findNow(backwards bool) {
	text := ""
	if d.find != nil && d.find.edit != 0 {
		text = windowText(d.find.edit)
	}
	if text == "" {
		return
	}
	quoted, err := json.Marshal(text)
	if err != nil {
		return
	}
	back := "false"
	if backwards {
		back = "true"
	}
	d.executeScript("window.find(" + string(quoted) + ", false, " + back + ", true);")
}

// show draws the bar's controls and makes them visible.
func (f *findBar) show(d *driver) {
	if f.hwnd == 0 {
		f.build(d)
	}
	for _, h := range []windows.HWND{f.edit, f.prev, f.next, f.done} {
		procShowWindow.Call(uintptr(h), swShow)
	}
	f.shown = true
	procSetFocus.Call(uintptr(f.edit))
}

// hide takes the bar away, giving the web view its whole height back.
func (f *findBar) hide(d *driver) {
	if f.hwnd == 0 {
		return
	}
	f.shown = false
	for _, h := range []windows.HWND{f.edit, f.prev, f.next, f.done} {
		procShowWindow.Call(uintptr(h), swHide)
	}
	if d.wv != nil {
		d.chromium.Focus()
	}
}

// build makes the bar's child windows, once.
func (f *findBar) build(d *driver) {
	f.hwnd = d.hwnd
	editClass := utf16("EDIT")
	edit, _, _ := procCreateWindowExW.Call(0, uintptr(unsafe.Pointer(editClass)), 0,
		wsChild|wsVisible|wsBorder|wsTabStop|esAutoHScroll, 0, 0, 0, 0,
		uintptr(d.hwnd), editFind, 0, 0)
	runtime.KeepAlive(editClass)
	f.edit = windows.HWND(edit)
	f.prev = f.button(d, "Prev", buttonPrev)
	f.next = f.button(d, "Next", buttonNext)
	f.done = f.button(d, "Done", buttonDone)
	f.font = defaultFont()
	for _, h := range []windows.HWND{f.edit, f.prev, f.next, f.done} {
		if f.font != 0 {
			procSendMessageW.Call(uintptr(h), wmSetFont, uintptr(f.font), 1)
		}
	}
}

// button makes one of the bar's buttons.
func (f *findBar) button(d *driver, label string, id uintptr) windows.HWND {
	btnClass := utf16("BUTTON")
	btnLabel := utf16(label)
	h, _, _ := procCreateWindowExW.Call(0, uintptr(unsafe.Pointer(btnClass)), uintptr(unsafe.Pointer(btnLabel)),
		wsChild|wsVisible|wsTabStop, 0, 0, 0, 0, uintptr(d.hwnd), id, 0, 0)
	runtime.KeepAlive(btnClass)
	runtime.KeepAlive(btnLabel)
	return windows.HWND(h)
}

// layout places the bar's controls across the top of the window, scaled to dpi.
func (f *findBar) layout(dpi uint32) {
	if f.hwnd == 0 || !f.shown {
		return
	}
	if dpi == 0 {
		dpi = 96
	}
	scale := func(v int32) int32 { return int32(int64(v) * int64(dpi) / 96) }
	var client rect
	if ok, _, _ := procGetClientRect.Call(uintptr(f.hwnd), uintptr(unsafe.Pointer(&client))); ok == 0 {
		return
	}
	width := client.Right - client.Left
	buttonWidth := scale(64)
	margin := scale(6)
	height := scale(findHeight96 - 10)
	place := func(h windows.HWND, x, w int32) {
		procSetWindowPos.Call(uintptr(h), 0, uintptr(x), uintptr(margin/2), uintptr(w), uintptr(height), swpNoZOrder|swpShowWindow)
	}
	place(f.done, width-margin-buttonWidth, buttonWidth)
	place(f.next, width-margin-2*buttonWidth, buttonWidth)
	place(f.prev, width-margin-3*buttonWidth, buttonWidth)
	editWidth := width - margin*2 - 3*buttonWidth
	if editWidth < scale(40) {
		editWidth = scale(40)
	}
	place(f.edit, margin, editWidth)
}

// findKey handles Enter, Shift+Enter, Escape, Ctrl+G and Ctrl+F while the find
// box holds focus so Enter searches instead of beeping and Escape closes the bar.
func (d *driver) findKey(m *msg) bool {
	if d.find == nil || !d.find.shown || m.Hwnd != d.find.edit || m.Message != wmKeyDown {
		return false
	}
	switch m.WParam {
	case vkReturn:
		d.findNow(keyDown(vkShift))
		return true
	case vkEscape:
		d.ShowFind(false)
		return true
	case 'G':
		if keyDown(vkControl) {
			d.findNow(keyDown(vkShift))
			return true
		}
	case 'F':
		if keyDown(vkControl) {
			return true
		}
	}
	return false
}

// windowText is a window's text.
func windowText(h windows.HWND) string {
	buf := make([]uint16, 512)
	procGetWindowTextW.Call(uintptr(h), uintptr(unsafe.Pointer(&buf[0])), uintptr(len(buf)))
	return windows.UTF16ToString(buf)
}

// findCommand runs the find bar's own button presses and incremental typing.
func (d *driver) findCommand(command, notify uint16) bool {
	switch command {
	case editFind:
		if notify == enChange {
			d.findNow(false)
		}
		return true
	case buttonPrev:
		d.findNow(true)
		return true
	case buttonNext:
		d.findNow(false)
		return true
	case buttonDone:
		d.ShowFind(false)
		return true
	}
	return false
}

// wmSetFont is WM_SETFONT.
const wmSetFont = 0x0030

// defaultFont is the interface font Windows uses for its own dialogs.
var defaultFont = func() func() windows.Handle {
	var once bool
	var font windows.Handle
	return func() windows.Handle {
		if once {
			return font
		}
		once = true
		h, _, _ := procGetStockObject.Call(defaultGuiFont)
		font = windows.Handle(h)
		return font
	}
}()
