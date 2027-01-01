//go:build linux

package gtkwin

import (
	"sync"
	"time"

	"github.com/ebitengine/purego"
	"github.com/panphora/htmlclay/internal/appwindow/linuxbus"
	"github.com/panphora/htmlclay/internal/appwindow/winapi"
	"github.com/panphora/htmlclay/internal/appwindow/xkeys"
	"github.com/panphora/htmlclay/internal/htmlfileapps"
)

// Driver is the one window of this process.
type Driver struct {
	id, desktopID, name string
	ev                  winapi.Events
	loop                uintptr
	code                int

	qmu       sync.Mutex
	queue     []func()
	scheduled bool

	win, box, menubar, find, view, ucm, root, cookies uintptr
	bar, barLabel, barButton                          uintptr
	barPressed                                        func()
	pendingLoad                                       string
	handler, token, settle                            string
	gestureAt                                         time.Time
	gen                                               int
	actions                                           []actionTarget
	accels                                            map[accel]string
	x11                                               bool
	bus                                               *linuxbus.Bus
	keys                                              *xkeys.Keys
	shortcuts                                         map[string]bool
	above                                             bool // always on top, applied again whenever GTK 4 maps the window on X11

	next     int
	alerts   map[int]*alert
	picks    map[int]func(string)
	evals    map[int]func(string, error)
	clips    map[int]func(string)
	timers   map[int]gtkTimer
	question *gtkQuestion
}

var cur *Driver

var _ winapi.Driver = (*Driver)(nil)

// New loads WebKitGTK, starts GTK and returns the window's driver. The window
// itself is built by Open, once Hyperclay Desktop answered.
func New(id string) (*Driver, error) {
	if err := load(); err != nil {
		return nil, err
	}
	desktopID := htmlfileapps.DesktopID(id)
	// The program name is the window's X11 class and Wayland app id, which
	// the desktop matches to the app's desktop file.
	gSetPrgname(desktopID)
	if !gtk4 {
		gdkSetProgramClass(desktopID)
	}
	// Global shortcuts use a second X connection on their own thread, so Xlib
	// is made thread-safe before GTK opens the first one.
	xkeys.Prepare()
	ok := false
	if gtk4 {
		ok = gtkInitCheck4()
	} else {
		ok = gtkInitCheck3(0, 0)
	}
	if !ok {
		return nil, ErrNoDisplay
	}
	makeCallbacks()
	d := &Driver{id: id, desktopID: desktopID, accels: map[accel]string{}, shortcuts: map[string]bool{},
		alerts: map[int]*alert{}, picks: map[int]func(string){}, evals: map[int]func(string, error){}, clips: map[int]func(string){},
		timers: map[int]gtkTimer{}}
	cur = d
	d.loop = gMainLoopNew(0, false)
	d.x11 = gTypeNameFromInstance(gdkDisplayGetDefault()) == "GdkX11Display"
	d.bus = linuxbus.Connect(desktopID, d.Post)
	if d.bus != nil {
		d.bus.OnNotificationClick(func(tag, token string) {
			if d.ev != nil {
				d.ev.NotificationClicked(tag, token)
			}
		})
		d.bus.OnTray(func(id string) {
			if d.ev != nil {
				d.ev.StatusPicked(id)
			}
		}, func(token string) {
			if d.ev != nil {
				d.ev.StatusActivated(token)
			}
		})
	}
	if d.x11 {
		d.keys = xkeys.Start(d.Post, func(id string) {
			if d.ev != nil {
				d.ev.Shortcut(id)
			}
		})
	}
	return d, nil
}

// cb holds every C callback, made once per process.
var cb struct {
	once                                                        sync.Once
	idle, activate, reply, loadChanged, loadFailed, decide      uintptr
	crashed, permission, cookie                                 uintptr
	close4, delete3, key4, key3                                 uintptr
	alertClick, alertClose4, alertDelete3, alertKey4, alertKey3 uintptr
	pick, eval, clip4, clip3                                    uintptr
	findChanged, findActivate, findStop, printDone, mapped      uintptr
	hostBar                                                     uintptr
	timer, questionClick, questionClose4, questionDelete3       uintptr
	questionKey4, questionKey3, questionChanged                 uintptr
	questionExpanded, questionActive                            uintptr
}

func makeCallbacks() {
	cb.once.Do(func() {
		cb.idle = purego.NewCallback(onIdle)
		cb.activate = purego.NewCallback(onActivate)
		cb.reply = purego.NewCallback(onReply)
		cb.loadChanged = purego.NewCallback(onLoadChanged)
		cb.loadFailed = purego.NewCallback(onLoadFailed)
		cb.decide = purego.NewCallback(onDecide)
		cb.crashed = purego.NewCallback(onCrashed)
		cb.permission = purego.NewCallback(onPermission)
		cb.cookie = purego.NewCallback(onCookieAdded)
		cb.close4 = purego.NewCallback(onClose4)
		cb.delete3 = purego.NewCallback(onDelete3)
		cb.key4 = purego.NewCallback(onKey4)
		cb.key3 = purego.NewCallback(onKey3)
		cb.alertClick = purego.NewCallback(onAlertClick)
		cb.alertClose4 = purego.NewCallback(onAlertClose4)
		cb.alertDelete3 = purego.NewCallback(onAlertDelete3)
		cb.alertKey4 = purego.NewCallback(onAlertKey4)
		cb.alertKey3 = purego.NewCallback(onAlertKey3)
		cb.pick = purego.NewCallback(onPick)
		cb.eval = purego.NewCallback(onEval)
		cb.clip4 = purego.NewCallback(onClip4)
		cb.clip3 = purego.NewCallback(onClip3)
		cb.findChanged = purego.NewCallback(onFindChanged)
		cb.findActivate = purego.NewCallback(onFindActivate)
		cb.findStop = purego.NewCallback(onFindStop)
		cb.hostBar = purego.NewCallback(onHostBar)
		cb.printDone = purego.NewCallback(onPrintDone)
		cb.mapped = purego.NewCallback(onMapped)
		cb.timer = purego.NewCallback(onTimer)
		cb.questionClick = purego.NewCallback(onQuestionClick)
		cb.questionClose4 = purego.NewCallback(onQuestionClose4)
		cb.questionDelete3 = purego.NewCallback(onQuestionDelete3)
		cb.questionKey4 = purego.NewCallback(onQuestionKey4)
		cb.questionKey3 = purego.NewCallback(onQuestionKey3)
		cb.questionChanged = purego.NewCallback(onQuestionChanged)
		cb.questionExpanded = purego.NewCallback(onQuestionExpanded)
		cb.questionActive = purego.NewCallback(onQuestionActive)
	})
}

func connect(inst uintptr, signal string, fn, data uintptr) {
	gSignalConnectData(inst, signal, fn, data, 0, 0)
}

func gbool(b bool) uintptr {
	if b {
		return 1
	}
	return 0
}

// Post queues fn for the UI thread. g_idle_add is safe from any thread.
func (d *Driver) Post(fn func()) {
	d.qmu.Lock()
	d.queue = append(d.queue, fn)
	schedule := !d.scheduled
	d.scheduled = true
	d.qmu.Unlock()
	if schedule {
		gIdleAdd(cb.idle, 0)
	}
}

func onIdle(uintptr) uintptr {
	d := cur
	d.qmu.Lock()
	queue := d.queue
	d.queue, d.scheduled = nil, false
	d.qmu.Unlock()
	for _, fn := range queue {
		fn()
	}
	return 0
}

func (d *Driver) Run() int {
	gMainLoopRun(d.loop)
	return d.code
}

func (d *Driver) Quit(code int) {
	d.code = code
	gMainLoopQuit(d.loop)
}

func newWindow() uintptr {
	if gtk4 {
		return gtkWindowNew4()
	}
	return gtkWindowNew3(0)
}

func setChild(win, child uintptr) {
	if gtk4 {
		gtkWindowSetChild(win, child)
	} else {
		gtkContainerAdd(win, child)
	}
}

func boxAppend(box, child uintptr, expand bool) {
	if gtk4 {
		gtkBoxAppend(box, child)
	} else {
		gtkBoxPackStart(box, child, expand, expand, 0)
	}
}

func addClass(w uintptr, class string) {
	if gtk4 {
		gtkWidgetAddCSSClass(w, class)
	} else {
		gtkStyleContextAddClass(gtkWidgetGetStyleContext(w), class)
	}
}

func destroy(w uintptr) {
	if gtk4 {
		gtkWindowDestroy(w)
	} else {
		gtkWidgetDestroy(w)
	}
}

func margins(w uintptr, m int32) {
	gtkWidgetSetMarginStart(w, m)
	gtkWidgetSetMarginEnd(w, m)
	gtkWidgetSetMarginTop(w, m)
	gtkWidgetSetMarginBottom(w, m)
}

// Open builds the window around a new web view, still hidden, and loads the
// HTML file. Layout: the menu bar, the host bar (hidden), the find bar (hidden), the page.
func (d *Driver) Open(s winapi.Spec, ev winapi.Events) error {
	d.ev, d.name = ev, s.Name
	if err := d.newView(s); err != nil {
		return err
	}
	d.win = newWindow()
	gtkWindowSetTitle(d.win, s.Name)
	gtkWindowSetIconName(d.win, d.desktopID)
	width, height := s.Width, s.Height
	if width <= 0 {
		width = 1100
	}
	if height <= 0 {
		height = 760
	}
	gtkWindowSetDefaultSize(d.win, int32(width), int32(height))
	gtkWindowSetResizable(d.win, s.Resizable)
	d.box = gtkBoxNew(1, 0)
	d.root = gMenuNew()
	if gtk4 {
		d.menubar = gtkPopoverMenuBarNewFromModel(d.root)
	} else {
		d.menubar = gtkMenuBarNewFromModel(d.root)
	}
	d.find = gtkSearchEntryNew()
	margins(d.find, 6)
	gtkWidgetSetVexpand(d.view, true)
	gtkWidgetSetHexpand(d.view, true)
	if s.MinWidth > 0 || s.MinHeight > 0 {
		gtkWidgetSetSizeRequest(d.view, int32(s.MinWidth), int32(s.MinHeight))
	}
	boxAppend(d.box, d.menubar, false)
	d.bar = gtkBoxNew(0, 8)
	margins(d.bar, 6)
	boxAppend(d.box, d.bar, false)
	boxAppend(d.box, d.find, false)
	boxAppend(d.box, d.view, true)
	setChild(d.win, d.box)
	if !gtk4 {
		gtkWidgetShowAll(d.box)
	}
	gtkWidgetSetVisible(d.find, false)
	gtkWidgetSetVisible(d.bar, false)
	connect(d.find, "search-changed", cb.findChanged, 0)
	connect(d.find, "activate", cb.findActivate, 0)
	connect(d.find, "stop-search", cb.findStop, 0)
	if gtk4 {
		connect(d.win, "close-request", cb.close4, 0)
		if d.x11 {
			connect(d.win, "map", cb.mapped, 0)
		}
		keys := gtkEventControllerKeyNew()
		gtkEventControllerSetPropagationPhase(keys, 1) // GTK_PHASE_CAPTURE: before the page sees the key
		connect(keys, "key-pressed", cb.key4, 0)
		gtkWidgetAddController(d.win, keys)
	} else {
		connect(d.win, "delete-event", cb.delete3, 0)
		connect(d.win, "key-press-event", cb.key3, 0)
	}
	d.loadInitial(s.URL, s.WindowKey)
	return nil
}

func onClose4(win, data uintptr) uintptr {
	if d := cur; d.ev != nil {
		d.ev.CloseRequested()
	}
	return 1
}

func onDelete3(win, event, data uintptr) uintptr { return onClose4(win, data) }

func (d *Driver) Show(token string) {
	if d.win == 0 {
		return
	}
	if token != "" {
		gtkWindowSetStartupID(d.win, token)
	}
	gtkWindowPresent(d.win)
	if d.question != nil && d.question.win != 0 {
		gtkWindowPresent(d.question.win)
	}
}

func (d *Driver) Hide() {
	if d.win != 0 {
		gtkWidgetSetVisible(d.win, false)
	}
}

func (d *Driver) Visible() bool { return d.win != 0 && gtkWidgetGetVisible(d.win) }
func (d *Driver) Active() bool  { return d.win != 0 && gtkWindowIsActive(d.win) }

func (d *Driver) RequestAttention() {
	switch {
	case d.win == 0:
	case !gtk4:
		gtkWindowSetUrgencyHint(d.win, true)
	case d.x11:
		d.netWMState(true, "_NET_WM_STATE_DEMANDS_ATTENTION")
	}
}

func (d *Driver) Load(url string) {
	d.pendingLoad = ""
	wkLoadURI(d.view, url)
}
func (d *Driver) Reload() { wkReload(d.view) }

func (d *Driver) URL() string {
	if d.view == 0 {
		return ""
	}
	return wkGetURI(d.view)
}

func (d *Driver) SetDocumentPath(oldPath, newPath string) {
	if d.view == 0 {
		return
	}
	script := winapi.ReplacePathScript(oldPath, newPath)
	wkEvaluateJavascript(d.view, script, -1, 0, 0, 0, 0, 0)
}

func (d *Driver) SetTitle(title string) {
	if d.win != 0 {
		gtkWindowSetTitle(d.win, title)
	}
}

// Bounds: GTK 4 never tells a window where it is, so X and Y stay 0 there.
func (d *Driver) Bounds() winapi.Rect {
	if d.win == 0 {
		return winapi.Rect{}
	}
	if gtk4 {
		return winapi.Rect{Width: int(gtkWidgetGetWidth(d.win)), Height: int(gtkWidgetGetHeight(d.win))}
	}
	var x, y, w, h int32
	gtkWindowGetPosition(d.win, &x, &y)
	gtkWindowGetSize(d.win, &w, &h)
	return winapi.Rect{X: int(x), Y: int(y), Width: int(w), Height: int(h)}
}

// SetBounds: GTK 4 can only change the size.
func (d *Driver) SetBounds(r winapi.Rect) {
	if d.win == 0 {
		return
	}
	if gtk4 {
		gtkWindowSetDefaultSize(d.win, int32(r.Width), int32(r.Height))
		return
	}
	gtkWindowMove(d.win, int32(r.X), int32(r.Y))
	gtkWindowResize(d.win, int32(r.Width), int32(r.Height))
}

func (d *Driver) SetZoom(z float64) {
	if d.view != 0 && z > 0 {
		wkSetZoomLevel(d.view, z)
	}
}

func (d *Driver) Print() {
	op := wkPrintOperationNew(d.view)
	connect(op, "finished", cb.printDone, 0)
	wkPrintOperationRunDialog(op, d.win)
}

func onPrintDone(op, data uintptr) uintptr {
	gObjectUnref(op)
	return 0
}

const (
	findCaseInsensitive = 1 << 0
	findWrapAround      = 1 << 4
)

func (d *Driver) findText() string {
	if gtk4 {
		return gtkEditableGetText(d.find)
	}
	return gtkEntryGetText(d.find)
}

func (d *Driver) ShowFind(show bool) {
	if d.find == 0 {
		return
	}
	gtkWidgetSetVisible(d.find, show)
	if show {
		gtkWidgetGrabFocus(d.find)
		return
	}
	wkFindControllerSearchFinish(wkGetFindController(d.view))
	gtkWidgetGrabFocus(d.view)
}

func (d *Driver) SetFindText(text string) {
	if gtk4 {
		gtkEditableSetText(d.find, text)
	} else {
		gtkEntrySetText(d.find, text)
	}
}

func (d *Driver) FindNext(backwards bool) {
	if d.findText() == "" {
		d.ShowFind(true)
		return
	}
	if backwards {
		wkFindControllerSearchPrevious(wkGetFindController(d.view))
	} else {
		wkFindControllerSearchNext(wkGetFindController(d.view))
	}
}

func onFindChanged(entry, data uintptr) uintptr {
	d := cur
	fc := wkGetFindController(d.view)
	if text := d.findText(); text != "" {
		wkFindControllerSearch(fc, text, findCaseInsensitive|findWrapAround, 1000)
	} else {
		wkFindControllerSearchFinish(fc)
	}
	return 0
}

func onFindActivate(entry, data uintptr) uintptr {
	cur.FindNext(false)
	return 0
}

func onFindStop(entry, data uintptr) uintptr {
	cur.ShowFind(false)
	return 0
}

// SetBadge shows a number on the launcher where the desktop supports Unity's
// launcher entry (Ubuntu's dock, KDE, Plank). Other text shows nothing there.
func (d *Driver) SetBadge(text string) {
	if d.bus != nil {
		d.bus.SetBadge(text)
	}
}

func (d *Driver) Close() {
	d.CloseQuestion()
	if d.win != 0 {
		destroy(d.win)
		d.win = 0
	}
}

func (d *Driver) Notify(n winapi.Notification) (code, message string) {
	if d.bus == nil {
		return "unavailable", ""
	}
	if err := d.bus.Notify(d.name, n.Title, n.Body, n.Tag); err != nil {
		return "io_error", ""
	}
	return "", ""
}

func (d *Driver) WriteClipboard(text string) {
	if gtk4 {
		gdkClipboardSetText(gdkDisplayGetClipboard(gdkDisplayGetDefault()), text)
		return
	}
	gtkClipboardSetText(gtkClipboardGet(gdkAtomIntern("CLIPBOARD", false)), text, -1)
}

func (d *Driver) ReadClipboard(done func(string)) {
	d.next++
	id := d.next
	d.clips[id] = done
	if gtk4 {
		c := gdkDisplayGetClipboard(gdkDisplayGetDefault())
		gdkClipboardReadTextAsync(c, 0, cb.clip4, uintptr(id))
		return
	}
	gtkClipboardRequestText(gtkClipboardGet(gdkAtomIntern("CLIPBOARD", false)), cb.clip3, uintptr(id))
}

func (d *Driver) clipDone(id int, text string) {
	if done := d.clips[id]; done != nil {
		delete(d.clips, id)
		done(text)
	}
}

func onClip4(source, result, data uintptr) uintptr {
	var gerr uintptr
	text := takeString(gdkClipboardReadTextFinish(source, result, &gerr))
	errorMessage(gerr)
	cur.clipDone(int(data), text)
	return 0
}

// onClip3: GTK 3 hands over text it still owns.
func onClip3(clipboard, text, data uintptr) uintptr {
	cur.clipDone(int(data), cString(text))
	return 0
}

func (d *Driver) RegisterShortcut(id string, a htmlfileapps.Accelerator) (code, message string) {
	if d.keys == nil {
		return "unavailable", ""
	}
	if !d.keys.Register(id, a) {
		return "unavailable", shortcutTakenMessage
	}
	d.shortcuts[id] = true
	return "", ""
}

// shortcutTakenMessage repeats the controller's sentence for a taken shortcut
// (appwindow's words.shortcutTaken), which this package cannot import.
const shortcutTakenMessage = "Another app already uses this shortcut, so choose a different key combination."

func (d *Driver) UnregisterShortcut(id string) {
	if d.keys != nil && d.shortcuts[id] {
		d.keys.Unregister(id)
		delete(d.shortcuts, id)
	}
}

func (d *Driver) SetAlwaysOnTop(on bool) {
	d.above = on
	switch {
	case d.win == 0:
	case !gtk4:
		gtkWindowSetKeepAbove(d.win, on)
		if d.question != nil && d.question.win != 0 {
			gtkWindowSetKeepAbove(d.question.win, on)
		}
	case d.x11:
		d.netWMState(on, "_NET_WM_STATE_ABOVE")
		if d.question != nil && d.question.win != 0 {
			netWMStateWindow(d.question.win, on, "_NET_WM_STATE_ABOVE")
		}
	}
}

func (d *Driver) SetStatusItem(item *winapi.StatusItem) {
	if d.bus != nil {
		d.bus.SetTray(d.name, item)
	}
}

func (d *Driver) DeleteProfile() {}

// Lacks: what this desktop cannot give at all, asked each time because a
// panel or a notification service can start after the window.
func (d *Driver) Lacks(power string) bool {
	switch power {
	case "menu-bar":
		return d.bus == nil || !d.bus.TrayAvailable()
	case "notifications":
		return d.bus == nil || !d.bus.NotificationsAvailable()
	case "shortcuts":
		return d.keys == nil
	case "always-on-top":
		return !d.x11
	}
	return false
}
