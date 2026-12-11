//go:build linux

package gtkwin

// ShowHostBar fills the bar above the page with text and one button and shows it.
func (d *Driver) ShowHostBar(text, button string, pressed func()) {
	d.Post(func() {
		if d.bar == 0 {
			return
		}
		d.barPressed = pressed
		if d.barLabel == 0 {
			d.barLabel = gtkLabelNew(text)
			gtkLabelSetXalign(d.barLabel, 0)
			gtkLabelSetMaxWidthChars(d.barLabel, 56)
			if gtk4 {
				gtkLabelSetWrap(d.barLabel, true)
			} else {
				gtkLabelSetLineWrap(d.barLabel, true)
			}
			gtkWidgetSetHexpand(d.barLabel, true)
			d.barButton = gtkButtonNewWithLabel(button)
			connect(d.barButton, "clicked", cb.hostBar, 0)
			boxAppend(d.bar, d.barLabel, true)
			boxAppend(d.bar, d.barButton, false)
			if !gtk4 {
				gtkWidgetShowAll(d.bar)
			}
		} else {
			gtkLabelSetMarkup(d.barLabel, takeString(gMarkupEscapeText(text, -1)))
			gtkButtonSetLabel(d.barButton, button)
		}
		gtkWidgetSetVisible(d.bar, true)
	})
}

// HideHostBar hides the bar.
func (d *Driver) HideHostBar() {
	d.Post(func() {
		if d.bar != 0 {
			gtkWidgetSetVisible(d.bar, false)
		}
	})
}

func onHostBar(button, data uintptr) uintptr {
	if d := cur; d != nil && d.barPressed != nil {
		d.barPressed()
	}
	return 0
}
