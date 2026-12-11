//go:build linux

package gtkwin

import (
	"sync"
	"time"

	"github.com/panphora/htmlclay/internal/appwindow/winapi"
)

type gtkTimer struct {
	src uint32
	fn  func()
}

var timerMu sync.Mutex

type gtkQuestion struct {
	id         int
	win        uintptr
	q          winapi.Question
	expander   uintptr
	textView   uintptr
	entry      uintptr
	buttons    []uintptr
	opening    bool
	updating   bool
	wasActive  bool
	onTyped    func(string)
	onActivate func(bool)
	answer     func(string, string)
}

// After schedules fn on the GTK main loop after delay using g_timeout_add.
func (d *Driver) After(delay time.Duration, fn func()) func() {
	ms := uint32(max(delay.Milliseconds(), 1))
	timerMu.Lock()
	d.next++
	id := d.next
	src := gTimeoutAdd(ms, cb.timer, uintptr(id))
	d.timers[id] = gtkTimer{src: src, fn: fn}
	timerMu.Unlock()
	return func() {
		timerMu.Lock()
		entry, ok := d.timers[id]
		if ok {
			delete(d.timers, id)
		}
		timerMu.Unlock()
		if ok && entry.src != 0 {
			gSourceRemove(entry.src)
		}
	}
}

func onTimer(data uintptr) uintptr {
	d := cur
	if d == nil {
		return 0
	}
	id := int(data)
	timerMu.Lock()
	entry, ok := d.timers[id]
	if ok {
		delete(d.timers, id)
	}
	timerMu.Unlock()
	if ok && entry.fn != nil {
		entry.fn()
	}
	return 0 // G_SOURCE_REMOVE
}

func newScrolledWindow() uintptr {
	if gtk4 {
		return gtkScrolledWindowNew4()
	}
	return gtkScrolledWindowNew3(0, 0)
}

func setScrolledChild(sw, child uintptr) {
	if gtk4 {
		gtkScrolledWindowSetChild(sw, child)
	} else {
		gtkContainerAdd(sw, child)
	}
}

func setExpanderChild(exp, child uintptr) {
	if gtk4 {
		gtkExpanderSetChild(exp, child)
	} else {
		gtkContainerAdd(exp, child)
	}
}

func removeClass(w uintptr, class string) {
	if gtk4 {
		gtkWidgetRemoveCSSClass(w, class)
	} else {
		gtkStyleContextRemoveClass(gtkWidgetGetStyleContext(w), class)
	}
}

func entryText(e uintptr) string {
	if e == 0 {
		return ""
	}
	if gtk4 {
		return gtkEditableGetText(e)
	}
	return gtkEntryGetText(e)
}

func setEntryText(e uintptr, text string) {
	if e == 0 {
		return
	}
	if gtk4 {
		gtkEditableSetText(e, text)
	} else {
		gtkEntrySetText(e, text)
	}
}

// ShowQuestion opens or replaces the modal GTK question window transient for
// the app window.
func (d *Driver) ShowQuestion(q winapi.Question, onTyped func(string), onActivate func(bool), answer func(string, string)) bool {
	if d.win != 0 {
		gtkWindowUnfullscreen(d.win)
		// A minimized app window comes back first: a window manager does not
		// show a dialog whose parent is minimized.
		if gtkWidgetGetVisible(d.win) {
			gtkWindowPresent(d.win)
		}
	}
	prevTyped := ""
	prevExpanded := false
	if prev := d.question; prev != nil && prev.win != 0 {
		if prev.q.ID == q.ID && prev.q.Revision == q.Revision {
			prevTyped = entryText(prev.entry)
			if prev.expander != 0 {
				prevExpanded = gtkExpanderGetExpanded(prev.expander)
			}
		}
		d.CloseQuestion()
	}

	win := newWindow()
	if win == 0 {
		return false
	}
	d.next++
	dlg := &gtkQuestion{
		id:         d.next,
		win:        win,
		q:          q,
		opening:    true,
		onTyped:    onTyped,
		onActivate: onActivate,
		answer:     answer,
	}
	d.question = dlg

	title := q.WindowTitle
	if title == "" {
		title = d.name
	}
	if title != "" {
		gtkWindowSetTitle(win, title)
	}
	gtkWindowSetIconName(win, d.desktopID)
	gtkWindowSetModal(win, true)
	gtkWindowSetResizable(win, false)
	if p := d.parent(); p != 0 {
		gtkWindowSetTransientFor(win, p)
	}
	if !gtk4 && d.above {
		gtkWindowSetKeepAbove(win, true)
	}

	box := gtkBoxNew(1, 10)
	margins(box, 20)

	if q.Counter != "" {
		cnt := label(takeString(gMarkupEscapeText(q.Counter, -1)))
		gtkWidgetSetHalign(cnt, 2) // GTK_ALIGN_END
		boxAppend(box, cnt, false)
	}

	boxAppend(box, label("<b>"+takeString(gMarkupEscapeText(q.Title, -1))+"</b>"), false)
	for _, line := range q.Lines {
		boxAppend(box, label(takeString(gMarkupEscapeText(line, -1))), false)
	}

	if len(q.Changes) > 0 {
		expLabel := q.ShowChanges
		if prevExpanded && q.HideChanges != "" {
			expLabel = q.HideChanges
		}
		exp := gtkExpanderNew(expLabel)
		gtkExpanderSetExpanded(exp, prevExpanded)
		sw := newScrolledWindow()
		gtkScrolledWindowSetMinContentHeight(sw, 160)
		gtkWidgetSetSizeRequest(sw, 440, 180)
		gtkWidgetSetHexpand(sw, true)
		tv := gtkTextViewNew()
		gtkTextViewSetEditable(tv, false)
		gtkTextViewSetCursorVisible(tv, false)
		gtkTextViewSetMonospace(tv, true)
		buf := gtkTextViewGetBuffer(tv)
		gtkTextBufferSetText(buf, joinGTKChangesText(q.Changes), -1)
		setScrolledChild(sw, tv)
		setExpanderChild(exp, sw)
		connect(exp, "notify::expanded", cb.questionExpanded, uintptr(dlg.id))
		boxAppend(box, exp, false)
		dlg.expander = exp
		dlg.textView = tv
	}

	if q.TypedPrompt != "" {
		prompt := label(takeString(gMarkupEscapeText(q.TypedPrompt, -1)))
		gtkWidgetSetMarginTop(prompt, 4)
		boxAppend(box, prompt, false)
		entry := gtkEntryNew()
		gtkWidgetSetHexpand(entry, true)
		if prevTyped != "" {
			dlg.updating = true
			setEntryText(entry, prevTyped)
			dlg.updating = false
		}
		connect(entry, "changed", cb.questionChanged, uintptr(dlg.id))
		boxAppend(box, entry, false)
		dlg.entry = entry
	}

	row := gtkBoxNew(0, 8)
	gtkWidgetSetHalign(row, 2) // GTK_ALIGN_END
	gtkWidgetSetMarginTop(row, 8)
	dlg.buttons = make([]uintptr, len(q.Buttons))
	for i, btn := range q.Buttons {
		b := gtkButtonNewWithLabel(btn.Label)
		gtkWidgetSetSensitive(b, btn.Enabled)
		if btn.Role == winapi.QuestionPrimary && btn.Enabled {
			addClass(b, "suggested-action")
		}
		connect(b, "clicked", cb.questionClick, uintptr(dlg.id<<8|i))
		boxAppend(row, b, false)
		dlg.buttons[i] = b
	}
	boxAppend(box, row, false)
	setChild(win, box)

	connect(win, "notify::is-active", cb.questionActive, uintptr(dlg.id))
	if gtk4 {
		connect(win, "close-request", cb.questionClose4, uintptr(dlg.id))
		if d.x11 {
			connect(win, "map", cb.mapped, 0)
		}
		keys := gtkEventControllerKeyNew()
		gtkEventControllerSetPropagationPhase(keys, 1) // GTK_PHASE_CAPTURE
		connect(keys, "key-pressed", cb.questionKey4, uintptr(dlg.id))
		gtkWidgetAddController(win, keys)
	} else {
		connect(win, "delete-event", cb.questionDelete3, uintptr(dlg.id))
		connect(win, "key-press-event", cb.questionKey3, uintptr(dlg.id))
		gtkWidgetShowAll(win)
	}
	gtkWindowPresent(win)

	if q.DefaultFocus >= 0 && q.DefaultFocus < len(dlg.buttons) && dlg.buttons[q.DefaultFocus] != 0 {
		gtkWidgetGrabFocus(dlg.buttons[q.DefaultFocus])
	} else if dlg.entry != 0 {
		gtkWidgetGrabFocus(dlg.entry)
	}
	dlg.wasActive = gtkWindowIsActive(win)
	dlg.opening = false
	if !dlg.wasActive && onActivate != nil {
		onActivate(false)
	}
	return true
}

func (d *Driver) SetQuestionButtons(buttons []winapi.QuestionButton) {
	dlg := d.question
	if dlg == nil || dlg.win == 0 {
		return
	}
	dlg.q.Buttons = append([]winapi.QuestionButton(nil), buttons...)
	for i, b := range dlg.buttons {
		if b == 0 || i >= len(buttons) {
			continue
		}
		gtkWidgetSetSensitive(b, buttons[i].Enabled)
		if buttons[i].Role == winapi.QuestionPrimary {
			if buttons[i].Enabled {
				addClass(b, "suggested-action")
			} else {
				removeClass(b, "suggested-action")
			}
		}
	}
}

func (d *Driver) CloseQuestion() {
	dlg := d.question
	if dlg == nil {
		return
	}
	d.question = nil
	if dlg.win != 0 {
		w := dlg.win
		dlg.win = 0
		destroy(w)
	}
}

func activeQuestion(id int) *gtkQuestion {
	d := cur
	if d == nil || d.question == nil || d.question.id != id || d.question.win == 0 {
		return nil
	}
	return d.question
}

func (dlg *gtkQuestion) submitCancel() {
	if dlg.q.CancelAnswer == "" || dlg.answer == nil {
		return
	}
	dlg.answer(dlg.q.CancelAnswer, entryText(dlg.entry))
}

func onQuestionClick(button, data uintptr) uintptr {
	dlg := activeQuestion(int(data >> 8))
	if dlg == nil {
		return 0
	}
	idx := int(data & 0xff)
	if idx < 0 || idx >= len(dlg.q.Buttons) {
		return 0
	}
	btn := dlg.q.Buttons[idx]
	if btn.Enabled && dlg.answer != nil {
		dlg.answer(btn.Answer, entryText(dlg.entry))
	}
	return 0
}

func onQuestionClose4(win, data uintptr) uintptr {
	if dlg := activeQuestion(int(data)); dlg != nil {
		dlg.submitCancel()
	}
	return 1 // GDK_EVENT_STOP: CloseQuestion owns destruction
}

func onQuestionDelete3(win, event, data uintptr) uintptr {
	return onQuestionClose4(win, data)
}

func handleQuestionKeyval(id int, keyval uint32) uintptr {
	dlg := activeQuestion(id)
	if dlg == nil {
		return 0
	}
	focus := gtkWindowGetFocus(dlg.win)
	// GTK 4 focuses a widget inside the GtkEntry (and may inside the other
	// controls), not the control itself.
	for _, c := range []uintptr{dlg.entry, dlg.textView} {
		if focus != 0 && c != 0 && focus != c && gtkWidgetIsAncestor(focus, c) {
			focus = c
		}
	}
	kind := classifyGTKQuestionFocus(focus, dlg.win, dlg.entry, dlg.textView, dlg.buttons, dlg.expander != 0)
	act := decideGTKQuestionKey(keyval, kind, dlg.q.CancelAnswer, dlg.q.ReturnCancels)
	if act.Cancel {
		dlg.submitCancel()
		return 1
	}
	if act.Consume {
		return 1
	}
	return 0
}

func onQuestionKey4(controller, keyval, keycode, state, data uintptr) uintptr {
	return handleQuestionKeyval(int(data), uint32(keyval))
}

func onQuestionKey3(widget, event, data uintptr) uintptr {
	var keyval uint32
	if !gdkEventGetKeyval(event, &keyval) {
		return 0
	}
	return handleQuestionKeyval(int(data), keyval)
}

func onQuestionChanged(editable, data uintptr) uintptr {
	dlg := activeQuestion(int(data))
	if dlg == nil || dlg.updating || dlg.onTyped == nil {
		return 0
	}
	dlg.onTyped(entryText(dlg.entry))
	return 0
}

func onQuestionExpanded(expander, pspec, data uintptr) uintptr {
	dlg := activeQuestion(int(data))
	if dlg == nil || dlg.expander == 0 {
		return 0
	}
	label := dlg.q.ShowChanges
	if gtkExpanderGetExpanded(dlg.expander) && dlg.q.HideChanges != "" {
		label = dlg.q.HideChanges
	}
	if label != "" {
		gtkExpanderSetLabel(dlg.expander, label)
	}
	return 0
}

func onQuestionActive(win, pspec, data uintptr) uintptr {
	dlg := activeQuestion(int(data))
	if dlg == nil || dlg.opening {
		return 0
	}
	now := gtkWindowIsActive(dlg.win)
	if now != dlg.wasActive {
		dlg.wasActive = now
		if dlg.onActivate != nil {
			dlg.onActivate(now)
		}
	}
	return 0
}
