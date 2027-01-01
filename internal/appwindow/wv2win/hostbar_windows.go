//go:build windows

package wv2win

import (
	"runtime"
	"unsafe"

	"golang.org/x/sys/windows"
)

// The bar an app window shows after Hyperclay Desktop stops: a line of text and one
// button across the top, drawn as Win32 children like the find bar.
const (
	hostBarHeight96 = 36
	hostBarText     = 1011
	hostBarButton   = 1012
)

type hostBar struct {
	text    windows.HWND
	button  windows.HWND
	shown   bool
	pressed func()
}

// ShowHostBar shows the bar with text and button.
func (d *driver) ShowHostBar(text, button string, pressed func()) {
	d.Post(func() {
		if d.bar == nil {
			d.bar = &hostBar{}
		}
		b := d.bar
		if b.text == 0 {
			b.text = d.barChild("STATIC", text, wsChild|wsVisible|ssNoPrefix|ssLeftNoWordWrap|ssEndEllipsis, hostBarText)
			b.button = d.barChild("BUTTON", EscapeWin32MenuLabel(button), wsChild|wsVisible|wsTabStop, hostBarButton)
			if font := defaultFont(); font != 0 {
				for _, h := range []windows.HWND{b.text, b.button} {
					procSendMessageW.Call(uintptr(h), wmSetFont, uintptr(font), 1)
				}
			}
		} else {
			setWindowText(b.text, text)
			setWindowText(b.button, EscapeWin32MenuLabel(button))
		}
		b.pressed = pressed
		b.shown = true
		procShowWindow.Call(uintptr(b.text), swShow)
		procShowWindow.Call(uintptr(b.button), swShow)
		d.mu.Lock()
		d.barUp = true
		d.mu.Unlock()
		d.layout()
	})
}

// HideHostBar takes the bar away and gives the page its height back.
func (d *driver) HideHostBar() {
	d.Post(func() {
		if d.bar == nil || !d.bar.shown {
			return
		}
		d.bar.shown = false
		procShowWindow.Call(uintptr(d.bar.text), swHide)
		procShowWindow.Call(uintptr(d.bar.button), swHide)
		d.mu.Lock()
		d.barUp = false
		d.mu.Unlock()
		d.layout()
	})
}

// hostBarHeight is the bar's height while it shows, in the window's pixels.
func (d *driver) hostBarHeight() int {
	d.mu.Lock()
	dpi, up := d.dpi, d.barUp
	d.mu.Unlock()
	if !up {
		return 0
	}
	return int(int64(hostBarHeight96) * int64(dpi) / 96)
}

// layoutHostBar places the bar's text and button with its top at top.
func (d *driver) layoutHostBar(top int32) {
	b := d.bar
	if b == nil || !b.shown {
		return
	}
	d.mu.Lock()
	dpi := d.dpi
	d.mu.Unlock()
	if dpi == 0 {
		dpi = 96
	}
	scale := func(v int32) int32 { return int32(int64(v) * int64(dpi) / 96) }
	client := clientRect(d.hwnd)
	width := client.Right - client.Left
	margin, buttonWidth, height := scale(6), scale(140), scale(hostBarHeight96-10)
	buttonX := max(width-margin-buttonWidth, margin)
	textWidth := max(width-3*margin-buttonWidth, 0)
	procSetWindowPos.Call(uintptr(b.button), 0, uintptr(buttonX), uintptr(top+margin/2), uintptr(buttonWidth), uintptr(height), swpNoZOrder|swpShowWindow)
	procSetWindowPos.Call(uintptr(b.text), 0, uintptr(margin), uintptr(top+margin/2+scale(5)), uintptr(textWidth), uintptr(height-scale(5)), swpNoZOrder|swpShowWindow)
}

// hostBarCommand runs the bar's button.
func (d *driver) hostBarCommand(command uint16) bool {
	if command != hostBarButton || d.bar == nil || d.bar.pressed == nil {
		return false
	}
	d.bar.pressed()
	return true
}

func (d *driver) barChild(class, text string, style, id uintptr) windows.HWND {
	c, t := utf16(class), utf16(text)
	h, _, _ := procCreateWindowExW.Call(0, uintptr(unsafe.Pointer(c)), uintptr(unsafe.Pointer(t)), style, 0, 0, 0, 0, uintptr(d.hwnd), id, 0, 0)
	runtime.KeepAlive(c)
	runtime.KeepAlive(t)
	return windows.HWND(h)
}

func setWindowText(h windows.HWND, text string) {
	if p := utf16(text); p != nil {
		procSetWindowTextW.Call(uintptr(h), uintptr(unsafe.Pointer(p)))
		runtime.KeepAlive(p)
	}
}
