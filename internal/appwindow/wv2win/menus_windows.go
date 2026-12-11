//go:build windows

package wv2win

import (
	"encoding/json"
	"runtime"
	"strings"
	"unsafe"

	"github.com/panphora/htmlclay/internal/appwindow/winapi"
	"github.com/panphora/htmlclay/internal/htmlfileapps"
	"github.com/wailsapp/go-webview2/pkg/edge"
)

// Menu flags and virtual keys.
const (
	mfString    = 0x0000
	mfPopup     = 0x0010
	mfSeparator = 0x0800
	mfChecked   = 0x0008
	mfGrayed    = 0x0001

	vkShift   = 0x10
	vkControl = 0x11
	vkMenu    = 0x12

	keyEventDown       = 0
	keyEventSystemDown = 2
)

// menuItem is one row of the window's own menu bar, with the command number
// Windows reports when the person clicks it.
type menuItem struct {
	command uint32
	item    winapi.MenuItem
}

// acceleratorEntry is one key combination the window answers itself, and what to
// do when it is pressed: an edit command, or a menu row the controller knows.
type acceleratorEntry struct {
	vk     uint32
	mods   uint32
	action string
}

// editCommands maps the driver's editing command names to the page's.
var editCommands = map[string]string{
	"Undo":      "undo",
	"Redo":      "redo",
	"Cut":       "cut",
	"Copy":      "copy",
	"Paste":     "paste",
	"SelectAll": "selectAll",
}

// SetMenus gives the window its menu bar: the controller's own menus, then the
// page's. Each row's shortcut becomes both the label Windows shows and the key
// combination this window answers.
func (d *driver) SetMenus(menus []winapi.Menu) {
	d.Post(func() { d.buildMenus(menus) })
}

func (d *driver) buildMenus(menus []winapi.Menu) {
	bar, _, _ := procCreateMenu.Call()
	if bar == 0 {
		return
	}
	d.mu.Lock()
	d.menus = menus
	d.menuItems = nil
	d.accels = nil
	d.nextMenuID = 100
	d.mu.Unlock()

	for _, menu := range menus {
		popup, _, _ := procCreatePopupMenu.Call()
		if popup == 0 {
			continue
		}
		for _, item := range menu.Items {
			action := item.ID
			// Built-in editing keys (Ctrl+C, Ctrl+V, Ctrl+Z, Ctrl+A) stay with
			// WebView2 so native paste events, rich content and undo work directly;
			// clicking the menu bar row still runs d.edit.
			if item.Accelerator != "" && item.Edit == "" && action != "" {
				if acc, ok := htmlfileapps.ParseAccelerator(item.Accelerator); ok {
					if mods, vk, ok := ToWin32Shortcut(acc); ok {
						d.mu.Lock()
						d.accels = append(d.accels, acceleratorEntry{vk: vk, mods: mods &^ ModNoRepeat, action: action})
						d.mu.Unlock()
					}
				}
			}
			if item.Hidden {
				// Only its key combination works; the row itself never shows.
				continue
			}
			if item.Separator {
				procAppendMenuW.Call(popup, mfSeparator, 0, 0)
				continue
			}
			label := EscapeWin32MenuLabel(item.Label)
			if item.Accelerator != "" {
				if acc, ok := htmlfileapps.ParseAccelerator(item.Accelerator); ok {
					label += "\t" + FormatWin32Label(acc)
				}
			}
			d.mu.Lock()
			command := d.nextMenuID
			d.nextMenuID++
			d.menuItems = append(d.menuItems, menuItem{command: command, item: item})
			d.mu.Unlock()
			flags := uintptr(mfString)
			if item.Checked != nil && *item.Checked {
				flags |= mfChecked
			}
			if item.Disabled {
				flags |= mfGrayed
			}
			itemLabel := utf16(label)
			procAppendMenuW.Call(popup, flags, uintptr(command), uintptr(unsafe.Pointer(itemLabel)))
			runtime.KeepAlive(itemLabel)
		}
		menuLabel := utf16(EscapeWin32MenuLabel(menu.Label))
		procAppendMenuW.Call(bar, mfPopup, popup, uintptr(unsafe.Pointer(menuLabel)))
		runtime.KeepAlive(menuLabel)
	}
	old, _, _ := procGetMenu.Call(uintptr(d.hwnd))
	procSetMenu.Call(uintptr(d.hwnd), bar)
	if old != 0 {
		procDestroyMenu.Call(old)
	}
	procDrawMenuBar.Call(uintptr(d.hwnd))
	d.noteSize()
	d.layout()
}

// command runs one menu row the person clicked, or a find bar edit change.
func (d *driver) command(command, notify uint16) {
	if d.findCommand(command, notify) {
		return
	}
	if d.hostBarCommand(command) {
		return
	}
	d.mu.Lock()
	var found winapi.MenuItem
	for _, item := range d.menuItems {
		if item.command == uint32(command) {
			found = item.item
			break
		}
	}
	d.mu.Unlock()
	if found.ID == "" && found.Edit == "" {
		return
	}
	d.runAction(actionOf(found))
}

// actionOf is what a menu row does: an editing command, or the row's id.
func actionOf(item winapi.MenuItem) string {
	if item.Edit != "" {
		return "edit:" + item.Edit
	}
	return item.ID
}

// runAction runs one menu row's or one shortcut's action, on the UI thread.
func (d *driver) runAction(action string) {
	if command, isEdit := strings.CutPrefix(action, "edit:"); isEdit {
		d.edit(command)
		return
	}
	if action != "" && d.ev != nil {
		d.ev.Menu(action)
	}
}

// edit runs one editing command in the page. Paste reads the clipboard here and
// inserts it as text, because a page may not read the clipboard itself.
func (d *driver) edit(command string) {
	name, known := editCommands[command]
	if !known {
		return
	}
	if name == "paste" {
		d.ReadClipboard(func(text string) {
			if text == "" {
				return
			}
			quoted, err := json.Marshal(text)
			if err != nil {
				return
			}
			d.Post(func() {
				d.executeScript("document.execCommand(\"insertText\", false, " + string(quoted) + ")")
			})
		})
		return
	}
	d.executeScript("document.execCommand(\"" + name + "\")")
}

// hookAccelerators hears the key combinations this window answers itself. It is
// hooked to ICoreWebView2Controller slot 19 directly rather than through
// go-webview2's wrapper, whose last word on every key is that it was not
// handled, so the browser would run its own action instead.
func (d *driver) hookAccelerators() {
	if d.controller == nil {
		return
	}
	handler := d.keep(newComHandler(iidAccelKeyPressedHandler, func(this, sender, args uintptr) uintptr {
		eventArgs := (*edge.ICoreWebView2AcceleratorKeyPressedEventArgs)(pointerFromWord(args))
		if eventArgs == nil {
			return 0
		}
		kind, err := eventArgs.GetKeyEventKind()
		if err != nil || (uint32(kind) != keyEventDown && uint32(kind) != keyEventSystemDown) {
			return 0
		}
		vk, err := eventArgs.GetVirtualKey()
		if err != nil {
			return 0
		}
		action, matched := d.acceleratorFor(uint32(vk), keyModifiers())
		if !matched {
			return 0
		}
		_ = eventArgs.PutHandled(true)
		d.Post(func() { d.runAction(action) })
		return 0
	}))
	var token int64
	comCall(uintptr(unsafe.Pointer(d.controller)), slotControllerAddAcceleratorKeyPressed,
		uintptr(unsafe.Pointer(handler)), uintptr(unsafe.Pointer(&token)))
	runtime.KeepAlive(handler)
}

// acceleratorFor is the action the key combination runs, if the window has one.
func (d *driver) acceleratorFor(vk, mods uint32) (string, bool) {
	d.mu.Lock()
	defer d.mu.Unlock()
	for _, entry := range d.accels {
		if entry.vk == vk && entry.mods == mods {
			return entry.action, true
		}
	}
	return "", false
}

// keyModifiers is the Control, Shift and Alt state the person is holding.
func keyModifiers() uint32 {
	var mods uint32
	if keyDown(vkControl) {
		mods |= ModControl
	}
	if keyDown(vkShift) {
		mods |= ModShift
	}
	if keyDown(vkMenu) {
		mods |= ModAlt
	}
	return mods
}

// keyDown reports whether one key is held, as Windows sees it now.
func keyDown(vk uintptr) bool {
	state, _, _ := procGetKeyState.Call(vk)
	return int16(state) < 0
}
