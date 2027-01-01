//go:build linux

package gtkwin

import (
	"os"
	"strings"

	"github.com/panphora/htmlclay/internal/appwindow/winapi"
	"github.com/panphora/htmlclay/internal/pagename"
)

const keyEscape = 0xff1b

type alert struct {
	win    uintptr
	cancel int
	done   func(int)
}

// parent is the window a dialog belongs to, when it is on screen.
func (d *Driver) parent() uintptr {
	if d.win != 0 && gtkWidgetGetVisible(d.win) {
		return d.win
	}
	return 0
}

// Alert shows a small window: a bold title, the lead, and the buttons, with
// Buttons[0] rightmost and focused, as GNOME places the default.
func (d *Driver) Alert(a winapi.Alert, done func(int)) {
	d.next++
	id := d.next
	win := newWindow()
	d.alerts[id] = &alert{win: win, cancel: a.Cancel, done: done}
	if d.name != "" {
		gtkWindowSetTitle(win, d.name)
	}
	gtkWindowSetIconName(win, d.desktopID)
	gtkWindowSetModal(win, true)
	gtkWindowSetResizable(win, false)
	if p := d.parent(); p != 0 {
		gtkWindowSetTransientFor(win, p)
	}
	box := gtkBoxNew(1, 12)
	margins(box, 20)
	boxAppend(box, label("<b>"+takeString(gMarkupEscapeText(a.Title, -1))+"</b>"), false)
	if a.Lead != "" {
		boxAppend(box, label(takeString(gMarkupEscapeText(a.Lead, -1))), false)
	}
	row := gtkBoxNew(0, 8)
	gtkWidgetSetHalign(row, 2) // GTK_ALIGN_END
	gtkWidgetSetMarginTop(row, 8)
	var first uintptr
	for i := len(a.Buttons) - 1; i >= 0; i-- {
		b := gtkButtonNewWithLabel(a.Buttons[i])
		switch {
		case i == a.Destructive:
			addClass(b, "destructive-action")
		case i == 0:
			addClass(b, "suggested-action")
		}
		connect(b, "clicked", cb.alertClick, uintptr(id<<8|i))
		boxAppend(row, b, false)
		if i == 0 {
			first = b
		}
	}
	boxAppend(box, row, false)
	setChild(win, box)
	if gtk4 {
		connect(win, "close-request", cb.alertClose4, uintptr(id))
		keys := gtkEventControllerKeyNew()
		connect(keys, "key-pressed", cb.alertKey4, uintptr(id))
		gtkWidgetAddController(win, keys)
	} else {
		connect(win, "delete-event", cb.alertDelete3, uintptr(id))
		connect(win, "key-press-event", cb.alertKey3, uintptr(id))
		gtkWidgetShowAll(win)
	}
	gtkWindowPresent(win)
	if first != 0 {
		gtkWidgetGrabFocus(first)
	}
}

func label(markup string) uintptr {
	l := gtkLabelNew("")
	gtkLabelSetMarkup(l, markup)
	gtkLabelSetXalign(l, 0)
	gtkLabelSetMaxWidthChars(l, 56)
	if gtk4 {
		gtkLabelSetWrap(l, true)
	} else {
		gtkLabelSetLineWrap(l, true)
	}
	return l
}

// answerAlert closes the alert once and gives done the button. From the
// close handler GTK destroys the window itself.
func (d *Driver) answerAlert(id, button int, destroyIt bool) {
	a := d.alerts[id]
	if a == nil {
		return
	}
	delete(d.alerts, id)
	if destroyIt {
		destroy(a.win)
	}
	a.done(button)
}

func onAlertClick(button, data uintptr) uintptr {
	cur.answerAlert(int(data>>8), int(data&0xff), true)
	return 0
}

func onAlertClose4(win, data uintptr) uintptr {
	d := cur
	if a := d.alerts[int(data)]; a != nil {
		d.answerAlert(int(data), a.cancel, false)
	}
	return 0
}

func onAlertDelete3(win, event, data uintptr) uintptr { return onAlertClose4(win, data) }

func escapeAlert(data uintptr) uintptr {
	d := cur
	if a := d.alerts[int(data)]; a != nil {
		d.answerAlert(int(data), a.cancel, true)
	}
	return 1
}

func onAlertKey4(controller, keyval, keycode, state, data uintptr) uintptr {
	if uint32(keyval) != keyEscape {
		return 0
	}
	return escapeAlert(data)
}

func onAlertKey3(widget, event, data uintptr) uintptr {
	var keyval uint32
	if !gdkEventGetKeyval(event, &keyval) || keyval != keyEscape {
		return 0
	}
	return escapeAlert(data)
}

// Pick shows the desktop's own file panel. GtkFileChooserNative goes through
// the file chooser portal where there is one, so GNOME and KDE each show
// their own.
func (d *Driver) Pick(p winapi.Pick, done func(string)) {
	action := int32(0) // GTK_FILE_CHOOSER_ACTION_OPEN
	switch p.Kind {
	case "save":
		action = 1
	case "folder":
		action = 2
	}
	native := gtkFileChooserNativeNew(p.Title, d.parent(), action, 0, 0)
	if p.Kind == "save" {
		if p.Name != "" {
			gtkFileChooserSetCurrentName(native, p.Name)
		}
		if !gtk4 {
			gtkFileChooserSetOverwriteConfirm(native, true)
		}
	}
	if p.Folder != "" {
		if fi, err := os.Stat(p.Folder); err == nil && fi.IsDir() {
			if gtk4 {
				f := gFileNewForPath(p.Folder)
				gtkFileChooserSetCurrentFolder4(native, f, 0)
				gObjectUnref(f)
			} else {
				gtkFileChooserSetCurrentFolder3(native, p.Folder)
			}
		}
	}
	switch {
	case p.Kind == "html":
		addFilter(native, pagename.Choosable())
	case p.Kind == "file" && len(p.Extensions) > 0:
		addFilter(native, p.Extensions)
	}
	d.next++
	id := d.next
	d.picks[id] = done
	gtkNativeDialogSetModal(native, true)
	connect(native, "response", cb.pick, uintptr(id))
	gtkNativeDialogShow(native)
}

// addFilter limits the panel to the extensions, in both cases, since GTK 3
// matches patterns by case. An extension with anything but letters, digits,
// "-", "_" or "+" is left out rather than read as a pattern.
func addFilter(chooser uintptr, exts []string) {
	var patterns []string
	for _, e := range exts {
		e = strings.TrimPrefix(e, ".")
		if e == "" || strings.Trim(e, "abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789-_+") != "" {
			continue
		}
		patterns = append(patterns, "*."+strings.ToLower(e), "*."+strings.ToUpper(e))
	}
	if len(patterns) == 0 {
		return
	}
	f := gtkFileFilterNew()
	gtkFileFilterSetName(f, strings.Join(patterns, " "))
	for _, p := range patterns {
		gtkFileFilterAddPattern(f, p)
	}
	gtkFileChooserAddFilter(chooser, f)
	if gtk4 {
		gObjectUnref(f) // GTK 4's filter is a plain object the chooser now holds; GTK 3's floating one was sunk
	}
}

func onPick(native, response, data uintptr) uintptr {
	d := cur
	path := ""
	if int32(uint32(response)) == -3 { // GTK_RESPONSE_ACCEPT
		if gtk4 {
			if f := gtkFileChooserGetFile(native); f != 0 {
				path = takeString(gFileGetPath(f))
				gObjectUnref(f)
			}
		} else {
			path = takeString(gtkFileChooserGetFilename(native))
		}
	}
	gObjectUnref(native) // GObject holds its own reference while the signal runs
	if done := d.picks[int(data)]; done != nil {
		delete(d.picks, int(data))
		done(path)
	}
	return 0
}
