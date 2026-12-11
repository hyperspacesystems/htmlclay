//go:build windows

package wv2win

import (
	"runtime"
	"sync"
	"syscall"
	"time"
	"unsafe"

	"github.com/panphora/htmlclay/internal/appwindow/winapi"
	"golang.org/x/sys/windows"
)

const (
	qIDToggle      = 2001
	qIDPhrase      = 2002
	qIDChanges     = 2003
	qIDFirstButton = 2100

	fwNormal       = 400
	fwSemibold     = 600
	defaultCharSet = 1
	cleartypeQual  = 5
)

var questionClassOnce struct {
	mu   sync.Mutex
	done bool
	err  error
}

type questionDialog struct {
	d          *driver
	hwnd       windows.HWND
	q          winapi.Question
	dpi        uint32
	expanded   bool
	opening    bool
	updating   bool
	onTyped    func(string)
	onActivate func(bool)
	answer     func(string, string)
	lastFocus  windows.HWND

	counterLbl  windows.HWND
	titleLbl    windows.HWND
	lineLbls    []windows.HWND
	toggleBtn   windows.HWND
	changesEdit windows.HWND
	promptLbl   windows.HWND
	phraseEdit  windows.HWND
	buttons     []windows.HWND

	uiFont   windows.Handle
	boldFont windows.Handle
	monoFont windows.Handle
	ownUI    bool
	ownBold  bool
	ownMono  bool
}

// After schedules fn on the UI thread after delay using a one-shot Win32 timer.
func (d *driver) After(delay time.Duration, fn func()) func() {
	var (
		mu        sync.Mutex
		id        uintptr
		cancelled bool
	)
	ms := uint32(max(delay.Milliseconds(), 1))
	schedule := func() {
		mu.Lock()
		if cancelled || d.hwnd == 0 {
			mu.Unlock()
			return
		}
		d.nextTimer++
		if d.nextTimer == 0 {
			d.nextTimer = 1
		}
		id = d.nextTimer
		d.timers[id] = fn
		mu.Unlock()
		procSetTimer.Call(uintptr(d.hwnd), id, uintptr(ms), 0)
	}
	if d.onUIThread() {
		schedule()
	} else {
		d.Post(schedule)
	}
	return func() {
		cancel := func() {
			mu.Lock()
			cancelled = true
			tid := id
			id = 0
			mu.Unlock()
			if tid != 0 {
				if _, ok := d.timers[tid]; ok {
					delete(d.timers, tid)
					procKillTimer.Call(uintptr(d.hwnd), tid)
				}
			}
		}
		if d.onUIThread() {
			cancel()
		} else {
			d.Post(cancel)
		}
	}
}

func (d *driver) fireTimer(id uintptr) {
	procKillTimer.Call(uintptr(d.hwnd), id)
	fn := d.timers[id]
	delete(d.timers, id)
	if fn != nil {
		fn()
	}
}

func registerQuestionClass() error {
	questionClassOnce.mu.Lock()
	defer questionClassOnce.mu.Unlock()
	if questionClassOnce.done {
		return questionClassOnce.err
	}
	var instance windows.Handle
	if err := windows.GetModuleHandleEx(0, nil, &instance); err != nil {
		questionClassOnce.err = err
		return err
	}
	class := utf16("HTMLClayQuestionDialog")
	cursor, _, _ := procLoadCursorW.Call(0, idcArrow)
	bg, _, _ := procGetSysColorBrush.Call(colorWindow)
	wc := wndClassEx{
		WndProc:    syscall.NewCallback(questionWndProc),
		Instance:   instance,
		Cursor:     windows.Handle(cursor),
		Background: windows.Handle(bg),
		ClassName:  class,
	}
	wc.Size = uint32(unsafe.Sizeof(wc))
	r, _, err := procRegisterClassExW.Call(uintptr(unsafe.Pointer(&wc)))
	runtime.KeepAlive(class)
	if r == 0 {
		if errno, ok := err.(syscall.Errno); !ok || errno != 1410 {
			questionClassOnce.err = err
			return err
		}
	}
	questionClassOnce.done = true
	return nil
}

// ShowQuestion opens or replaces the modal Win32 question dialog owned by the
// app window.
func (d *driver) ShowQuestion(q winapi.Question, onTyped func(string), onActivate func(bool), answer func(string, string)) bool {
	if d.onUIThread() {
		return d.showQuestionNow(q, onTyped, onActivate, answer)
	}
	done := make(chan bool, 1)
	d.Post(func() {
		done <- d.showQuestionNow(q, onTyped, onActivate, answer)
	})
	return <-done
}

func (d *driver) showQuestionNow(q winapi.Question, onTyped func(string), onActivate func(bool), answer func(string, string)) bool {
	if err := registerQuestionClass(); err != nil {
		return false
	}
	prevTyped := ""
	prevExpanded := false
	if d.question != nil && d.question.hwnd != 0 {
		if d.question.q.ID == q.ID && d.question.q.Revision == q.Revision && d.question.phraseEdit != 0 {
			prevTyped = windowText(d.question.phraseEdit)
			prevExpanded = d.question.expanded
		}
		// Re-enable the app window before the old dialog goes, or Windows
		// activates another program and the app drops behind it.
		d.destroyQuestionControls(true)
	}

	if d.hwnd != 0 {
		if iconic, _, _ := procIsIconic.Call(uintptr(d.hwnd)); iconic != 0 {
			procShowWindow.Call(uintptr(d.hwnd), swRestore)
		}
		// A hidden (tray) window comes back before the dialog is placed over it.
		if vis, _, _ := procIsWindowVisible.Call(uintptr(d.hwnd)); vis == 0 {
			procShowWindow.Call(uintptr(d.hwnd), swShow)
			d.mu.Lock()
			d.visible = true
			d.mu.Unlock()
		}
	}

	var instance windows.Handle
	_ = windows.GetModuleHandleEx(0, nil, &instance)
	dpi := d.windowDPI()
	dlg := &questionDialog{
		d:          d,
		q:          q,
		dpi:        dpi,
		expanded:   prevExpanded && len(q.Changes) > 0,
		opening:    true,
		onTyped:    onTyped,
		onActivate: onActivate,
		answer:     answer,
	}
	dlg.makeFonts(dpi)

	exStyle := uintptr(wsExDlgModalFrame)
	if d.onTop {
		exStyle |= wsExTopMost
	}
	style := uintptr(wsPopup | wsCaption | wsSysMenu | wsDlgFrame | wsClipChildren)
	class := utf16("HTMLClayQuestionDialog")
	title := utf16(q.WindowTitle)
	h, _, _ := procCreateWindowExW.Call(
		exStyle,
		uintptr(unsafe.Pointer(class)),
		uintptr(unsafe.Pointer(title)),
		style,
		cwUseDefault, cwUseDefault, 480, 260,
		uintptr(d.hwnd),
		0,
		uintptr(instance),
		0,
	)
	runtime.KeepAlive(class)
	runtime.KeepAlive(title)
	if h == 0 {
		dlg.freeFonts()
		if d.hwnd != 0 {
			procEnableWindow.Call(uintptr(d.hwnd), 1)
		}
		return false
	}
	dlg.hwnd = windows.HWND(h)
	d.question = dlg

	if d.icon != 0 {
		procSendMessageW.Call(h, wmSetIcon, iconBig, uintptr(d.icon))
		procSendMessageW.Call(h, wmSetIcon, iconSmall, uintptr(d.icon))
	}

	dlg.buildControls(prevTyped)
	dlg.relayout(true)

	if d.hwnd != 0 {
		procEnableWindow.Call(uintptr(d.hwnd), 0)
	}
	procShowWindow.Call(h, swShow)
	if d.onTop {
		procSetWindowPos.Call(h, hwndTopMost, 0, 0, 0, 0, swpNoMove|swpNoSize)
	}
	procSetForegroundWindow.Call(h)
	dlg.focusInitial()
	dlg.opening = false
	// Windows may refuse the foreground to a background app: the dialog then
	// waits, disarmed, until the person activates it.
	if fg, _, _ := procGetForegroundWindow.Call(); windows.HWND(fg) != dlg.hwnd && onActivate != nil {
		onActivate(false)
	}
	return true
}

func (d *driver) SetQuestionButtons(buttons []winapi.QuestionButton) {
	apply := func() {
		dlg := d.question
		if dlg == nil || dlg.hwnd == 0 {
			return
		}
		dlg.q.Buttons = append([]winapi.QuestionButton(nil), buttons...)
		for i, h := range dlg.buttons {
			if h == 0 || i >= len(buttons) {
				continue
			}
			en := uintptr(0)
			if buttons[i].Enabled {
				en = 1
			}
			procEnableWindow.Call(uintptr(h), en)
		}
	}
	if d.onUIThread() {
		apply()
	} else {
		d.Post(apply)
	}
}

func (d *driver) CloseQuestion() {
	if d.onUIThread() {
		d.closeQuestionNow()
	} else {
		d.Post(d.closeQuestionNow)
	}
}

func (d *driver) closeQuestionNow() {
	d.destroyQuestionControls(true)
}

// destroyQuestionControls tears down the active question dialog. When
// restoreOwner is true, d.hwnd is re-enabled BEFORE DestroyWindow so Windows
// returns focus to the app window instead of activating a background program.
func (d *driver) destroyQuestionControls(restoreOwner bool) {
	dlg := d.question
	if dlg == nil {
		return
	}
	d.question = nil
	if restoreOwner && d.hwnd != 0 {
		procEnableWindow.Call(uintptr(d.hwnd), 1)
	}
	if dlg.hwnd != 0 {
		h := dlg.hwnd
		dlg.hwnd = 0
		procDestroyWindow.Call(uintptr(h))
	}
	dlg.freeFonts()
	if restoreOwner && d.hwnd != 0 && d.visible {
		procSetActiveWindow.Call(uintptr(d.hwnd))
	}
}

func (dlg *questionDialog) makeFonts(dpi uint32) {
	if dpi == 0 {
		dpi = 96
	}
	mk := func(pt int32, weight uintptr, face string) (windows.Handle, bool) {
		h := -int(int64(pt) * int64(dpi) / 72)
		name := utf16(face)
		f, _, _ := procCreateFontW.Call(
			uintptr(h), 0, 0, 0, weight,
			0, 0, 0, defaultCharSet, 0, 0, cleartypeQual, 0,
			uintptr(unsafe.Pointer(name)),
		)
		runtime.KeepAlive(name)
		if f != 0 {
			return windows.Handle(f), true
		}
		return defaultFont(), false
	}
	dlg.uiFont, dlg.ownUI = mk(10, fwNormal, "Segoe UI")
	dlg.boldFont, dlg.ownBold = mk(11, fwSemibold, "Segoe UI")
	dlg.monoFont, dlg.ownMono = mk(9, fwNormal, "Consolas")
}

func (dlg *questionDialog) freeFonts() {
	if dlg.ownUI && dlg.uiFont != 0 {
		procDeleteObject.Call(uintptr(dlg.uiFont))
	}
	if dlg.ownBold && dlg.boldFont != 0 {
		procDeleteObject.Call(uintptr(dlg.boldFont))
	}
	if dlg.ownMono && dlg.monoFont != 0 {
		procDeleteObject.Call(uintptr(dlg.monoFont))
	}
	dlg.uiFont, dlg.boldFont, dlg.monoFont = 0, 0, 0
	dlg.ownUI, dlg.ownBold, dlg.ownMono = false, false, false
}

func (dlg *questionDialog) applyFonts() {
	set := func(h windows.HWND, font windows.Handle) {
		if h != 0 && font != 0 {
			procSendMessageW.Call(uintptr(h), wmSetFont, uintptr(font), 1)
		}
	}
	set(dlg.counterLbl, dlg.uiFont)
	set(dlg.titleLbl, dlg.boldFont)
	for _, h := range dlg.lineLbls {
		set(h, dlg.uiFont)
	}
	set(dlg.toggleBtn, dlg.uiFont)
	set(dlg.changesEdit, dlg.monoFont)
	set(dlg.promptLbl, dlg.uiFont)
	set(dlg.phraseEdit, dlg.uiFont)
	for _, h := range dlg.buttons {
		set(h, dlg.uiFont)
	}
}

func (dlg *questionDialog) makeChild(class, text string, style, id uintptr) windows.HWND {
	cls := utf16(class)
	txt := utf16(text)
	h, _, _ := procCreateWindowExW.Call(
		0,
		uintptr(unsafe.Pointer(cls)),
		uintptr(unsafe.Pointer(txt)),
		wsChild|style,
		0, 0, 0, 0,
		uintptr(dlg.hwnd),
		id,
		0,
		0,
	)
	runtime.KeepAlive(cls)
	runtime.KeepAlive(txt)
	return windows.HWND(h)
}

func (dlg *questionDialog) buildControls(initialTyped string) {
	if dlg.q.Counter != "" {
		dlg.counterLbl = dlg.makeChild("STATIC", dlg.q.Counter, wsVisible|ssNoPrefix, 0)
	}
	dlg.titleLbl = dlg.makeChild("STATIC", dlg.q.Title, wsVisible|ssNoPrefix, 0)
	dlg.lineLbls = make([]windows.HWND, len(dlg.q.Lines))
	for i, line := range dlg.q.Lines {
		dlg.lineLbls[i] = dlg.makeChild("STATIC", line, wsVisible|ssNoPrefix, 0)
	}

	if len(dlg.q.Changes) > 0 {
		toggleText := dlg.q.ShowChanges
		if dlg.expanded && dlg.q.HideChanges != "" {
			toggleText = dlg.q.HideChanges
		}
		dlg.toggleBtn = dlg.makeChild("BUTTON", EscapeWin32MenuLabel(toggleText), wsVisible|wsTabStop, qIDToggle)
		vis := uintptr(0)
		if dlg.expanded {
			vis = wsVisible
		}
		dlg.changesEdit = dlg.makeChild("EDIT", Win32ChangesText(dlg.q.Changes),
			vis|wsBorder|wsTabStop|wsVScroll|esMultiline|esAutoVScroll|esReadOnly, qIDChanges)
	}

	if dlg.q.TypedPrompt != "" {
		dlg.promptLbl = dlg.makeChild("STATIC", dlg.q.TypedPrompt, wsVisible|ssNoPrefix, 0)
		dlg.updating = true
		dlg.phraseEdit = dlg.makeChild("EDIT", initialTyped, wsVisible|wsBorder|wsTabStop|esAutoHScroll, qIDPhrase)
		dlg.updating = false
	}

	dlg.buttons = make([]windows.HWND, len(dlg.q.Buttons))
	for i, b := range dlg.q.Buttons {
		style := uintptr(wsVisible | wsTabStop)
		if i == dlg.q.DefaultFocus && dlg.q.ReturnCancels {
			style |= bsDefPushButton
		}
		h := dlg.makeChild("BUTTON", EscapeWin32MenuLabel(b.Label), style, uintptr(qIDFirstButton+i))
		if !b.Enabled {
			procEnableWindow.Call(uintptr(h), 0)
		}
		dlg.buttons[i] = h
	}
	dlg.applyFonts()
}

func (dlg *questionDialog) measureText(text string, width int32, bold bool) int32 {
	if text == "" || width <= 0 {
		return 0
	}
	dc, _, _ := procCreateCompatibleDC.Call(0)
	if dc == 0 {
		return 0
	}
	defer procDeleteDC.Call(dc)
	font := dlg.uiFont
	if bold && dlg.boldFont != 0 {
		font = dlg.boldFont
	}
	if font != 0 {
		procSelectObject.Call(dc, uintptr(font))
	}
	r := rect{Right: width}
	p := utf16(text)
	procDrawTextW.Call(dc, uintptr(unsafe.Pointer(p)), ^uintptr(0), uintptr(unsafe.Pointer(&r)), dtCalcRect|dtWordBreak|dtNoPrefix)
	runtime.KeepAlive(p)
	if r.Bottom <= r.Top {
		return 0
	}
	return r.Bottom - r.Top + int32(int64(4)*int64(dlg.dpi)/96)
}

func (dlg *questionDialog) relayout(recenter bool) {
	if dlg.hwnd == 0 {
		return
	}
	lay := ComputeQuestionLayout(dlg.q, dlg.dpi, dlg.expanded, dlg.measureText)
	place := func(h windows.HWND, r QuestionControlRect, visible bool) {
		if h == 0 {
			return
		}
		if !visible {
			procShowWindow.Call(uintptr(h), swHide)
			return
		}
		procSetWindowPos.Call(uintptr(h), 0, uintptr(r.X), uintptr(r.Y), uintptr(r.W), uintptr(r.H), swpNoZOrder|swpNoActivate|swpShowWindow)
	}
	place(dlg.counterLbl, lay.Counter, dlg.q.Counter != "")
	place(dlg.titleLbl, lay.Title, true)
	for i, h := range dlg.lineLbls {
		place(h, lay.Lines[i], true)
	}
	if dlg.toggleBtn != 0 {
		place(dlg.toggleBtn, lay.Toggle, true)
		place(dlg.changesEdit, lay.Changes, dlg.expanded)
	}
	if dlg.promptLbl != 0 {
		place(dlg.promptLbl, lay.TypedPrompt, true)
		place(dlg.phraseEdit, lay.TypedEdit, true)
	}
	for i, h := range dlg.buttons {
		place(h, lay.Buttons[i], true)
	}

	style, _, _ := procGetWindowLongPtrW.Call(uintptr(dlg.hwnd), gwlStyle)
	exStyle := uintptr(wsExDlgModalFrame)
	if dlg.d.onTop {
		exStyle |= wsExTopMost
	}
	// AdjustWindowRectEx sizes the title bar and frame for 96 DPI, which left
	// the buttons cut in half at 160% scaling (Windows VM pass).
	outer := rect{Right: lay.ClientW, Bottom: lay.ClientH}
	if procAdjustWindowRectExForDpi.Find() == nil {
		procAdjustWindowRectExForDpi.Call(uintptr(unsafe.Pointer(&outer)), style, 0, exStyle, uintptr(dlg.dpi))
	} else {
		procAdjustWindowRectEx.Call(uintptr(unsafe.Pointer(&outer)), style, 0, exStyle)
	}
	winW := outer.Right - outer.Left
	winH := outer.Bottom - outer.Top

	var curRect rect
	procGetWindowRect.Call(uintptr(dlg.hwnd), uintptr(unsafe.Pointer(&curRect)))
	x, y := curRect.Left, curRect.Top
	work := dlg.workArea()
	if recenter {
		var ownerRect winapi.Rect
		hasOwner := false
		if dlg.d.hwnd != 0 {
			if vis, _, _ := procIsWindowVisible.Call(uintptr(dlg.d.hwnd)); vis != 0 {
				var ow rect
				procGetWindowRect.Call(uintptr(dlg.d.hwnd), uintptr(unsafe.Pointer(&ow)))
				ownerRect = winapi.Rect{X: int(ow.Left), Y: int(ow.Top), Width: int(ow.Right - ow.Left), Height: int(ow.Bottom - ow.Top)}
				hasOwner = ownerRect.Width > 0 && ownerRect.Height > 0
			}
		}
		x, y = PlaceQuestionWindow(winW, winH, ownerRect, work, hasOwner)
	} else {
		x, y = ClampQuestionWindow(x, y, winW, winH, work)
	}
	procSetWindowPos.Call(uintptr(dlg.hwnd), 0, uintptr(x), uintptr(y), uintptr(winW), uintptr(winH), swpNoZOrder|swpNoActivate)
	// Whatever the frame turned out to be, the client area must hold the layout.
	var client rect
	if ok, _, _ := procGetClientRect.Call(uintptr(dlg.hwnd), uintptr(unsafe.Pointer(&client))); ok != 0 {
		if w, h, grow := GrowToHoldClient(winW, winH, client.Right-client.Left, client.Bottom-client.Top, lay.ClientW, lay.ClientH); grow {
			x, y = ClampQuestionWindow(x, y, w, h, work)
			procSetWindowPos.Call(uintptr(dlg.hwnd), 0, uintptr(x), uintptr(y), uintptr(w), uintptr(h), swpNoZOrder|swpNoActivate)
		}
	}
}

type monitorInfo struct {
	cbSize uint32
	whole  rect
	work   rect
	flags  uint32
}

// workArea is the usable part (without the taskbar) of the monitor the app
// window is on, or of the dialog's own monitor when there is no app window.
func (dlg *questionDialog) workArea() winapi.Rect {
	h := dlg.d.hwnd
	if h == 0 {
		h = dlg.hwnd
	}
	mon, _, _ := procMonitorFromWindow.Call(uintptr(h), monitorDefaultToNearest)
	if mon == 0 {
		return winapi.Rect{}
	}
	mi := monitorInfo{cbSize: uint32(unsafe.Sizeof(monitorInfo{}))}
	if ok, _, _ := procGetMonitorInfoW.Call(mon, uintptr(unsafe.Pointer(&mi))); ok == 0 {
		return winapi.Rect{}
	}
	w := mi.work
	return winapi.Rect{X: int(w.Left), Y: int(w.Top), Width: int(w.Right - w.Left), Height: int(w.Bottom - w.Top)}
}

func (dlg *questionDialog) focusInitial() {
	if dlg.q.DefaultFocus >= 0 && dlg.q.DefaultFocus < len(dlg.buttons) {
		if h := dlg.buttons[dlg.q.DefaultFocus]; h != 0 {
			procSetFocus.Call(uintptr(h))
			return
		}
	}
	if dlg.phraseEdit != 0 {
		procSetFocus.Call(uintptr(dlg.phraseEdit))
	}
}

func (dlg *questionDialog) toggleChanges() {
	if len(dlg.q.Changes) == 0 || dlg.toggleBtn == 0 {
		return
	}
	dlg.expanded = !dlg.expanded
	label := dlg.q.ShowChanges
	if dlg.expanded && dlg.q.HideChanges != "" {
		label = dlg.q.HideChanges
	}
	if p := utf16(EscapeWin32MenuLabel(label)); p != nil {
		procSetWindowTextW.Call(uintptr(dlg.toggleBtn), uintptr(unsafe.Pointer(p)))
		runtime.KeepAlive(p)
	}
	dlg.relayout(false)
}

func (dlg *questionDialog) submitCancel() {
	if dlg.q.CancelAnswer == "" || dlg.answer == nil {
		return
	}
	typed := ""
	if dlg.phraseEdit != 0 {
		typed = windowText(dlg.phraseEdit)
	}
	dlg.answer(dlg.q.CancelAnswer, typed)
}

func (dlg *questionDialog) belongsToDialog(target windows.HWND) bool {
	if dlg.hwnd == 0 || target == 0 {
		return false
	}
	if target == dlg.hwnd {
		return true
	}
	isChild, _, _ := procIsChild.Call(uintptr(dlg.hwnd), uintptr(target))
	return isChild != 0
}

func (dlg *questionDialog) focusKind() string {
	f, _, _ := procGetFocus.Call()
	focus := windows.HWND(f)
	switch {
	case focus != 0 && focus == dlg.toggleBtn:
		return "toggle"
	case focus != 0 && focus == dlg.phraseEdit:
		return "phrase"
	case focus != 0 && focus == dlg.changesEdit:
		return "changes"
	default:
		return "button"
	}
}

func (d *driver) questionKey(m *msg) bool {
	dlg := d.question
	if dlg == nil || dlg.hwnd == 0 || !dlg.belongsToDialog(m.Hwnd) {
		return false
	}
	if m.Message == wmKeyDown {
		out := DecideQuestionKey(m.WParam, dlg.focusKind(), len(dlg.q.Changes) > 0, dlg.q.CancelAnswer, dlg.q.ReturnCancels)
		if out.ToggleChanges {
			dlg.toggleChanges()
			return true
		}
		if out.Cancel {
			dlg.submitCancel()
			return true
		}
		if out.Consume {
			return true
		}
	}
	handled, _, _ := procIsDialogMessageW.Call(uintptr(dlg.hwnd), uintptr(unsafe.Pointer(m)))
	return handled != 0
}

func questionWndProc(hwnd windows.HWND, message uint32, wParam, lParam uintptr) uintptr {
	activeMu.Lock()
	d := active
	activeMu.Unlock()
	if d == nil || d.question == nil || d.question.hwnd != hwnd {
		r, _, _ := procDefWindowProcW.Call(uintptr(hwnd), uintptr(message), wParam, lParam)
		return r
	}
	dlg := d.question
	switch message {
	case wmClose:
		dlg.submitCancel()
		return 0
	case wmActivate:
		if wParam&0xffff == waInactive {
			if f, _, _ := procGetFocus.Call(); dlg.belongsToDialog(windows.HWND(f)) {
				dlg.lastFocus = windows.HWND(f)
			}
			if !dlg.opening && dlg.onActivate != nil {
				dlg.onActivate(false)
			}
			return 0
		}
		if !dlg.opening && dlg.onActivate != nil {
			dlg.onActivate(true)
		}
		// Coming back to the dialog restores its keyboard focus (DefWindowProc
		// would, but this case returns 0), falling back to the first control
		// when the saved one is now disabled by the re-armed delay.
		if dlg.lastFocus != 0 {
			if on, _, _ := procIsWindowEnabled.Call(uintptr(dlg.lastFocus)); on != 0 && dlg.belongsToDialog(dlg.lastFocus) {
				procSetFocus.Call(uintptr(dlg.lastFocus))
				return 0
			}
		}
		if !dlg.opening {
			dlg.focusInitial()
		}
		return 0
	case wmDpiChanged:
		// Take the position Windows suggests for the new scale; relayout then
		// sizes the dialog for it and keeps it on that monitor.
		if lParam != 0 {
			suggested := (*rect)(pointerFromWord(lParam))
			procSetWindowPos.Call(uintptr(hwnd), 0, uintptr(suggested.Left), uintptr(suggested.Top), 0, 0, swpNoZOrder|swpNoActivate|swpNoSize)
		}
		dlg.dpi = uint32(wParam & 0xffff)
		dlg.freeFonts()
		dlg.makeFonts(dlg.dpi)
		dlg.applyFonts()
		dlg.relayout(false)
		return 0
	case wmCtlColorStatic:
		procSetBkMode.Call(wParam, bkTransparent)
		bg, _, _ := procGetSysColorBrush.Call(colorWindow)
		return bg
	case wmCommand:
		id := int(uint16(wParam & 0xffff))
		notify := uint16((wParam >> 16) & 0xffff)
		switch {
		case id == qIDToggle && notify == 0:
			dlg.toggleChanges()
			return 0
		case id == qIDPhrase && notify == enChange:
			if !dlg.updating && dlg.onTyped != nil && dlg.phraseEdit != 0 {
				dlg.onTyped(windowText(dlg.phraseEdit))
			}
			return 0
		case id >= qIDFirstButton && id < qIDFirstButton+len(dlg.q.Buttons) && notify == 0:
			idx := id - qIDFirstButton
			btn := dlg.q.Buttons[idx]
			if btn.Enabled && dlg.answer != nil {
				typed := ""
				if dlg.phraseEdit != 0 {
					typed = windowText(dlg.phraseEdit)
				}
				dlg.answer(btn.Answer, typed)
			}
			return 0
		}
	}
	r, _, _ := procDefWindowProcW.Call(uintptr(hwnd), uintptr(message), wParam, lParam)
	return r
}
