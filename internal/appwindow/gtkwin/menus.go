//go:build linux

package gtkwin

import (
	"strconv"
	"strings"

	"github.com/panphora/htmlclay/internal/appwindow/winapi"
)

// actionTarget is what one menu row does: a controller menu id, or a web view
// editing command the driver runs itself.
type actionTarget struct{ id, edit string }

func mnemonicSafe(label string) string { return strings.ReplaceAll(label, "_", "__") }

// SetMenus rebuilds the menu bar. Each rebuild gets a new generation, so an
// activation from a row of an older menu does nothing. Accelerators of
// editing rows only show beside the row: the web view handles those keys
// itself, so typing in the page works as in a browser. Every other accelerator
// is caught before the page sees the key (onKey4, onKey3).
func (d *Driver) SetMenus(menus []winapi.Menu) {
	if d.win == 0 || d.root == 0 {
		return
	}
	d.gen = (d.gen + 1) & 0x7fff
	d.actions = d.actions[:0]
	clear(d.accels)
	group := gSimpleActionGroupNew()
	gMenuRemoveAll(d.root)
	for _, m := range menus {
		sub := gMenuNew()
		section, rows := gMenuNew(), 0
		for _, it := range m.Items {
			if !it.Separator {
				rows += d.addItem(group, section, it)
				continue
			}
			if rows > 0 {
				gMenuAppendSection(sub, 0, section)
				gObjectUnref(section)
				section, rows = gMenuNew(), 0
			}
		}
		if rows > 0 {
			gMenuAppendSection(sub, 0, section)
		}
		gObjectUnref(section)
		gMenuAppendSubmenu(d.root, mnemonicSafe(m.Label), sub)
		gObjectUnref(sub)
	}
	gtkWidgetInsertActionGroup(d.win, "win", group)
	gObjectUnref(group)
}

// addItem adds one row and returns 1 when it shows. A hidden row only lends
// its accelerator to its id; a disabled row's accelerator does nothing.
func (d *Driver) addItem(group, section uintptr, it winapi.MenuItem) int {
	n := len(d.actions)
	d.actions = append(d.actions, actionTarget{id: it.ID, edit: it.Edit})
	k, label, hasKey := accelOf(it.Accelerator)
	if hasKey && it.Edit == "" && it.ID != "" && !it.Disabled {
		if _, taken := d.accels[k]; !taken {
			d.accels[k] = it.ID
		}
	}
	if it.Hidden {
		return 0
	}
	name := "a" + strconv.Itoa(n)
	var action uintptr
	if it.Checked != nil {
		action = gSimpleActionNewStateful(name, 0, gVariantNewBoolean(*it.Checked))
	} else {
		action = gSimpleActionNew(name, 0)
	}
	gSimpleActionSetEnabled(action, !it.Disabled && (it.ID != "" || it.Edit != ""))
	connect(action, "activate", cb.activate, uintptr(d.gen<<16|n))
	gActionMapAddAction(group, action)
	gObjectUnref(action)
	item := gMenuItemNew(mnemonicSafe(it.Label), "win."+name)
	if hasKey {
		gMenuItemSetAttributeValue(item, "accel", gVariantNewString(label))
	}
	gMenuAppendItem(section, item)
	gObjectUnref(item)
	return 1
}

// onActivate is a menu row picked with the pointer or the keyboard, or, on
// GTK 4, an editing row's accelerator the page did not take.
func onActivate(action, param, data uintptr) uintptr {
	d := cur
	if int(data>>16) != d.gen || int(data&0xffff) >= len(d.actions) {
		return 0
	}
	t := d.actions[data&0xffff]
	switch {
	case t.edit != "":
		wkExecuteEditingCommand(d.view, t.edit)
	case t.id != "" && d.ev != nil:
		d.ev.Menu(t.id)
	}
	return 0
}

// pressed runs the menu row a key press is and reports whether it took the key.
func (d *Driver) pressed(keyval, state uint32) bool {
	id, ok := match(d.accels, keyval, state)
	if !ok || d.ev == nil {
		return false
	}
	d.ev.Menu(id)
	return true
}

// onKey4 is GTK 4's key controller in the capture phase: the window sees the
// key before the page, the find bar, or GTK's own menu shortcuts.
func onKey4(controller, keyval, keycode, state, data uintptr) uintptr {
	return gbool(cur.pressed(uint32(keyval), uint32(state)))
}

// onKey3 is GTK 3's key-press-event on the window, which runs before the
// window hands the key to the focused widget.
func onKey3(widget, event, data uintptr) uintptr {
	var keyval, state uint32
	if !gdkEventGetKeyval(event, &keyval) || !gdkEventGetState(event, &state) {
		return 0
	}
	return gbool(cur.pressed(keyval, state))
}
