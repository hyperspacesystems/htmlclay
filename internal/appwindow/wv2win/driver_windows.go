//go:build windows

package wv2win

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"sync"
	"syscall"
	"unsafe"

	"github.com/panphora/htmlclay/internal/appwindow/winapi"
	"github.com/panphora/htmlclay/internal/htmlfileapps"
	"github.com/wailsapp/go-webview2/pkg/edge"
	"github.com/wailsapp/go-webview2/webviewloader"
	"golang.org/x/sys/windows"
)

// exitNoWebView is appwindow.ExitNoWebView, which this package cannot import:
// it is the window process's way of saying the computer has no web view.
const exitNoWebView = 3

// activeMu guards active, the driver the window procedure belongs to: Windows
// calls wndProc on the UI thread, which is the thread that built it.
var (
	activeMu sync.Mutex
	active   *driver
)

// driver is one app window: a Win32 window with WebView2 inside it, its menus,
// its find bar and its tray icon. Every method may be called from any
// goroutine; the work that must run on the UI thread is posted there.
type driver struct {
	id string

	mu        sync.Mutex
	spec      winapi.Spec
	ev        winapi.Events
	queue     []func()
	embedding bool
	quitPend  *int
	exitCode  int

	hwnd       windows.HWND
	chromium   *edge.Chromium
	wv         *edge.ICoreWebView2
	controller *edge.ICoreWebView2Controller
	handlers   []*comHandler

	origin       string
	docPath      string
	bridgeSecret string
	navURI       string
	gotResponse  bool
	respURI      string
	respServed   string
	commitHeld   bool
	commitURI    string
	heldMsgs     []heldMessage

	dpi     uint32
	bounds  winapi.Rect
	url     string
	visible bool

	icon     windows.Handle
	iconPath string
	showing  bool

	menus      []winapi.Menu
	menuItems  []menuItem
	nextMenuID uint32

	accels    []acceleratorEntry
	hotkeys   map[int]string
	timers    map[uintptr]func()
	nextTimer uintptr
	onTop     bool
	tray      *trayIcon
	find      *findBar
	findUp    bool
	bar       *hostBar
	barUp     bool
	question  *questionDialog
	uiThread  uint32
}

// heldMessage is one clay.postMessage that arrived before its page's load was
// reported to the controller.
type heldMessage struct {
	body  string
	user  bool
	reply func(string)
}

// New builds one app window's driver with its window already made, though not
// shown, so Alert and Pick work before Open. The caller has locked this
// goroutine to its thread: every window call must stay on it.
func New(id string) (winapi.Driver, error) {
	if !htmlfileapps.ValidID(id) {
		return nil, fmt.Errorf("wv2win: bad install id %q", id)
	}
	version, err := webviewloader.GetAvailableCoreWebView2BrowserVersionString("")
	if err != nil || version == "" {
		return nil, errNoWebView
	}
	procSetProcessDpiCtx.Call(dpiPerMonitorV2)
	if idp := utf16(htmlfileapps.WindowsAppID(id)); idp != nil {
		procSetAppUserModelID.Call(uintptr(unsafe.Pointer(idp)))
		runtime.KeepAlive(idp)
	}
	if err := windows.CoInitializeEx(0, windows.COINIT_APARTMENTTHREADED); err != nil && err != windows.Errno(1) {
		return nil, fmt.Errorf("wv2win: %w", err)
	}
	d := &driver{id: id, hotkeys: map[int]string{}, timers: map[uintptr]func(){}, dpi: 96, uiThread: windows.GetCurrentThreadId()}
	if err := d.createWindow(); err != nil {
		return nil, err
	}
	activeMu.Lock()
	active = d
	activeMu.Unlock()
	return d, nil
}

// createWindow makes the window every method uses, hidden until Show.
func (d *driver) createWindow() error {
	class := utf16("HTMLClayAppWindow")
	var instance windows.Handle
	if err := windows.GetModuleHandleEx(0, nil, &instance); err != nil {
		return fmt.Errorf("wv2win: %w", err)
	}
	cursor, _, _ := procLoadCursorW.Call(0, idcArrow)
	wc := wndClassEx{
		WndProc:   syscall.NewCallback(wndProc),
		Instance:  instance,
		Cursor:    windows.Handle(cursor),
		ClassName: class,
	}
	wc.Size = uint32(unsafe.Sizeof(wc))
	if r, _, err := procRegisterClassExW.Call(uintptr(unsafe.Pointer(&wc))); r == 0 {
		if errno, ok := err.(syscall.Errno); !ok || errno != 1410 { // ERROR_CLASS_ALREADY_EXISTS
			return fmt.Errorf("wv2win: RegisterClassExW: %v", err)
		}
	}
	style := uintptr(wsOverlappedWindow | wsClipChildren | wsClipSiblings)
	winTitle := utf16("Hyperclay Desktop App")
	h, _, err := procCreateWindowExW.Call(wsExAppWindow, uintptr(unsafe.Pointer(class)), uintptr(unsafe.Pointer(winTitle)),
		style, cwUseDefault, cwUseDefault, 800, 600, 0, 0, uintptr(instance), 0)
	runtime.KeepAlive(class)
	runtime.KeepAlive(winTitle)
	if h == 0 {
		return fmt.Errorf("wv2win: CreateWindowExW: %v", err)
	}
	d.hwnd = windows.HWND(h)
	return nil
}

// Post runs fn on the UI thread, in order, and never blocks. A closure posted
// while WebView2 is starting waits in the queue, because nothing may touch the
// web view before it exists.
func (d *driver) Post(fn func()) {
	d.mu.Lock()
	d.queue = append(d.queue, fn)
	kindling := d.embedding || d.hwnd == 0
	hwnd := d.hwnd
	d.mu.Unlock()
	if kindling {
		return
	}
	procPostMessageW.Call(uintptr(hwnd), wmAppRun, 0, 0)
}

// drain runs what was posted, one closure at a time, so a closure that posts
// another runs it too.
func (d *driver) drain() {
	for {
		d.mu.Lock()
		if len(d.queue) == 0 || d.embedding {
			d.mu.Unlock()
			return
		}
		fn := d.queue[0]
		d.queue = d.queue[1:]
		d.mu.Unlock()
		fn()
	}
}

// Run shows the window and runs its message loop until Quit, then returns the
// exit code.
func (d *driver) Run() int {
	var m msg
	for {
		r, _, _ := procGetMessageW.Call(uintptr(unsafe.Pointer(&m)), 0, 0, 0)
		if int32(r) <= 0 {
			break
		}
		if d.questionKey(&m) {
			continue
		}
		if d.findKey(&m) {
			continue
		}
		procTranslateMessage.Call(uintptr(unsafe.Pointer(&m)))
		procDispatchMessageW.Call(uintptr(unsafe.Pointer(&m)))
	}
	d.shutdown()
	d.mu.Lock()
	code := d.exitCode
	d.mu.Unlock()
	return code
}

// Quit ends the window with code, once it is safe to: during WebView2's start
// the code is kept and the loop ends as soon as the web view is up.
func (d *driver) Quit(code int) {
	d.mu.Lock()
	if d.embedding {
		d.quitPend = &code
		d.mu.Unlock()
		return
	}
	d.mu.Unlock()
	d.Post(func() {
		d.mu.Lock()
		d.exitCode = code
		d.mu.Unlock()
		procPostQuitMessage.Call(uintptr(code))
	})
}

// Open builds the window's web view, loads spec.URL and reports every event to
// ev through the UI thread.
func (d *driver) Open(spec winapi.Spec, ev winapi.Events) error {
	d.mu.Lock()
	d.spec = spec
	d.ev = ev
	d.origin = spec.Origin
	d.url = spec.URL
	if u, err := url.Parse(spec.URL); err == nil {
		d.docPath = winapi.CleanDocumentPath(u.Path)
	}
	if secret, err := randomSecret(); err == nil {
		d.bridgeSecret = secret
	}
	d.bounds = winapi.Rect{Width: spec.Width, Height: spec.Height}
	d.mu.Unlock()

	d.mu.Lock()
	d.dpi = d.windowDPI()
	d.mu.Unlock()
	if spec.Name != "" {
		if title := utf16(spec.Name); title != nil {
			procSetWindowTextW.Call(uintptr(d.hwnd), uintptr(unsafe.Pointer(title)))
			runtime.KeepAlive(title)
		}
	}
	if !spec.Resizable {
		style, _, _ := procGetWindowLongPtrW.Call(uintptr(d.hwnd), gwlStyle)
		style &^= wsThickFrame | wsMaximizeBox
		procSetWindowLongPtrW.Call(uintptr(d.hwnd), gwlStyle, style)
	}
	d.loadIcon(filepath.Join(spec.DataDir, "app.ico"))

	d.chromium = edge.NewChromium()
	d.chromium.SetErrorCallback(d.webViewError)
	d.chromium.MessageCallback = d.webViewMessage
	d.chromium.ProcessFailedCallback = func(*edge.ICoreWebView2, *edge.ICoreWebView2ProcessFailedEventArgs) {
		d.Post(func() { d.ev.Crashed() })
	}

	d.mu.Lock()
	d.embedding = true
	d.mu.Unlock()
	ok := d.embedWebView(spec)
	d.mu.Lock()
	d.embedding = false
	pending := d.quitPend
	d.quitPend = nil
	d.mu.Unlock()
	if !ok {
		return errNoWebView
	}
	if err := d.afterEmbed(); err != nil {
		return err
	}
	if pending != nil {
		d.Quit(*pending)
		return nil
	}
	d.Post(func() {}) // let the queue run now that the web view is up
	return nil
}

type webviewEnvCompleted struct {
	fn func(webviewloader.HRESULT, *webviewloader.ICoreWebView2Environment) webviewloader.HRESULT
}

func (h *webviewEnvCompleted) EnvironmentCompleted(res webviewloader.HRESULT, env *webviewloader.ICoreWebView2Environment) webviewloader.HRESULT {
	return h.fn(res, env)
}

// embedWebView opens WebView2 in the shared user-data folder under
// spec.WebViewProfile when set, or in spec.DataDir when opening a pre-W3 app's
// existing folder (or falling back on an older WebView2 runtime that lacks
// ICoreWebView2Environment10).
func (d *driver) embedWebView(spec winapi.Spec) bool {
	dataDir := spec.WebViewDataDir
	if dataDir == "" {
		dataDir = spec.DataDir
	}
	if spec.WebViewProfile == "" {
		d.chromium.DataPath = dataDir
		return d.chromium.Embed(uintptr(d.hwnd))
	}
	if !ValidWebViewProfileName(spec.WebViewProfile) {
		return false
	}
	_ = os.MkdirAll(dataDir, 0o700)
	var (
		done     bool
		failed   bool
		fallback bool
	)
	wake := func() {
		procPostMessageW.Call(uintptr(d.hwnd), wmAppRun, 0, 0)
	}
	err := webviewloader.CreateCoreWebView2EnvironmentWithOptions(
		&webviewEnvCompleted{fn: func(res webviewloader.HRESULT, env *webviewloader.ICoreWebView2Environment) webviewloader.HRESULT {
			if res < 0 || env == nil {
				failed = true
				done = true
				wake()
				return res
			}
			handler := newOneShotComHandler(iidControllerCompletedHandler, func(this, code, controllerPtr uintptr) uintptr {
				if comFailed(code) || controllerPtr == 0 {
					failed = true
					done = true
					wake()
					return 0
				}
				d.chromium.CreateCoreWebView2ControllerCompleted(
					code,
					(*edge.ICoreWebView2Controller)(pointerFromWord(controllerPtr)),
				)
				done = true
				wake()
				return 0
			})
			started, needLegacy := CreateControllerWithProfile(
				winProfileCOM{},
				uintptr(unsafe.Pointer(env)),
				uintptr(d.hwnd),
				spec.WebViewProfile,
				uintptr(unsafe.Pointer(handler)),
			)
			comCall(uintptr(unsafe.Pointer(handler)), 2) // hand ownership to WebView2's AddRef, or release on failure
			runtime.KeepAlive(handler)
			if needLegacy {
				fallback = true
				done = true
				wake()
				return 0
			}
			if !started {
				failed = true
				done = true
				wake()
			}
			return 0
		}},
		webviewloader.WithUserDataFolder(dataDir),
	)
	if err != nil {
		return false
	}
	var m msg
	for !done {
		r, _, _ := procGetMessageW.Call(uintptr(unsafe.Pointer(&m)), 0, 0, 0)
		if int32(r) <= 0 {
			if int32(r) == 0 {
				procPostQuitMessage.Call(m.WParam)
			}
			return false
		}
		procTranslateMessage.Call(uintptr(unsafe.Pointer(&m)))
		procDispatchMessageW.Call(uintptr(unsafe.Pointer(&m)))
	}
	if fallback {
		d.chromium.DataPath = spec.DataDir
		return d.chromium.Embed(uintptr(d.hwnd))
	}
	if failed || d.chromium.GetController() == nil {
		return false
	}
	d.chromium.Init("window.external={invoke:s=>window.chrome.webview.postMessage(s)}")
	return true
}

// DeleteProfile asks WebView2 to delete this app's profile from the shared
// user-data folder before the window closes on uninstall. Pre-W3 apps on their
// own per-app folder use Default and are deleted whole after the process exits.
func (d *driver) DeleteProfile() {
	d.Post(func() {
		d.mu.Lock()
		profile := d.spec.WebViewProfile
		wv := d.wv
		d.mu.Unlock()
		if profile == "" || wv == nil {
			return
		}
		DeleteWebViewProfile(winProfileCOM{}, uintptr(unsafe.Pointer(wv)))
	})
}

// afterEmbed finishes what WebView2 needs once its controller exists: settings,
// events, the bridge's script, the window's size and the first load.
func (d *driver) afterEmbed() error {
	controller := d.chromium.GetController()
	if controller == nil {
		return errNoWebView
	}
	d.controller = controller
	if controller3 := controller.GetICoreWebView2Controller3(); controller3 != nil {
		// go-webview2 turns monitor scale tracking off, because it draws in raw
		// pixels; this driver scales the grants itself, so it is turned back on.
		_ = controller3.PutShouldDetectMonitorScaleChanges(true)
	}
	wv, err := controller.GetCoreWebView2()
	if err != nil {
		return errNoWebView
	}
	d.wv = wv

	d.mu.Lock()
	spec := d.spec
	secret := d.bridgeSecret
	d.mu.Unlock()

	if spec.WebViewProfile != "" && spec.DataDir != "" && spec.WebViewDataDir != "" {
		if profilePath := ReadWebViewProfilePath(winProfileCOM{}, uintptr(unsafe.Pointer(wv))); profilePath != "" {
			_ = htmlfileapps.WindowsRecordProfilePath(spec.DataDir, spec.WebViewDataDir, d.id, profilePath)
		}
	}

	if settings, err := d.chromium.GetSettings(); err == nil {
		_ = settings.PutIsStatusBarEnabled(false)
		_ = settings.PutIsZoomControlEnabled(false)
		if settings2 := settings.GetICoreWebView2Settings2(); settings2 != nil && spec.UserAgent != "" {
			// Without the app's own name on the end of the user agent, Hyperclay Desktop's
			// server does not mint X-Clay-Served for the load, and the page gets
			// no powers at all. go-webview2 v1.0.23 passes nil instead of &_userAgent
			// in GetUserAgent, so read slot 21 directly.
			if agent := outString(uintptr(unsafe.Pointer(settings2)), slotSettingsGetUserAgent); agent != "" {
				_ = settings2.PutUserAgent(agent + " " + spec.UserAgent)
			} else {
				_ = settings2.PutUserAgent(spec.UserAgent)
			}
		}
		if settings3 := settings.GetICoreWebView2Settings3(); settings3 != nil {
			// go-webview2 v1.0.23 passes &enabled (always non-zero) instead of 0
			// in PutAreBrowserAcceleratorKeysEnabled, so call slot 24 directly.
			comCall(uintptr(unsafe.Pointer(settings3)), slotSettingsPutAreBrowserAccelKeys, 0)
		}
	}

	d.hookWebView()
	d.hookAccelerators()
	for _, s := range DocumentScripts(bridgeShim(secret), spec.DisableWebRTC) {
		d.addDocumentScript(s)
	}
	d.setWindowCookie(spec.URL, spec.WindowKey)
	d.layout()
	if spec.Zoom > 0 {
		d.chromium.PutZoomFactor(spec.Zoom)
	}
	if spec.Width > 0 && spec.Height > 0 {
		d.centerWindow(spec.Width, spec.Height)
	}
	d.layout()
	d.load(spec.URL)
	return nil
}

// hookWebView registers the events the controller needs: every navigation, the
// main frame's response, and a window a page asks for.
func (d *driver) hookWebView() {
	wv := uintptr(unsafe.Pointer(d.wv))
	var token int64

	starting := d.keep(newComHandler(iidNavStartingHandler, func(this, sender, args uintptr) uintptr {
		uri, cancel := navStarting(args)
		gesture := outInt32(args, 4) != 0
		d.mu.Lock()
		ev := d.ev
		d.mu.Unlock()
		if !ev.Navigate(uri, true, gesture) {
			cancel()
			return 0
		}
		d.mu.Lock()
		d.navURI = withoutFragment(uri)
		d.gotResponse = false
		d.commitHeld = false
		d.commitURI = ""
		d.heldMsgs = nil
		d.mu.Unlock()
		return 0
	}))
	comCall(wv, slotAddNavigationStarting, uintptr(unsafe.Pointer(starting)), uintptr(unsafe.Pointer(&token)))
	runtime.KeepAlive(starting)

	frameStarting := d.keep(newComHandler(iidNavStartingHandler, func(this, sender, args uintptr) uintptr {
		uri, cancel := navStarting(args)
		gesture := outInt32(args, 4) != 0
		d.mu.Lock()
		ev, origin, docPath := d.ev, d.origin, d.docPath
		d.mu.Unlock()
		if SameOriginOtherPath(uri, origin, docPath) || !ev.Navigate(uri, false, gesture) {
			cancel()
		}
		return 0
	}))
	comCall(wv, slotAddFrameNavigationStarting, uintptr(unsafe.Pointer(frameStarting)), uintptr(unsafe.Pointer(&token)))
	runtime.KeepAlive(frameStarting)

	sourceChanged := d.keep(newComHandler(iidSourceChangedHandler, func(this, sender, args uintptr) uintptr {
		if s := d.source(); s != "" {
			d.mu.Lock()
			d.url = s
			d.mu.Unlock()
		}
		return 0
	}))
	comCall(wv, slotAddSourceChanged, uintptr(unsafe.Pointer(sourceChanged)), uintptr(unsafe.Pointer(&token)))
	runtime.KeepAlive(sourceChanged)

	permission := d.keep(newComHandler(iidPermissionRequestedHandler, func(this, sender, args uintptr) uintptr {
		if state, ok := PermissionDecision(outInt32(args, slotPermGetKind)); ok {
			comCall(args, slotPermPutState, uintptr(state))
		}
		return 0
	}))
	comCall(wv, slotAddPermissionRequested, uintptr(unsafe.Pointer(permission)), uintptr(unsafe.Pointer(&token)))
	runtime.KeepAlive(permission)

	loading := d.keep(newComHandler(iidContentLoadingHandler, func(this, sender, args uintptr) uintptr {
		d.contentLoading()
		return 0
	}))
	comCall(wv, slotAddContentLoading, uintptr(unsafe.Pointer(loading)), uintptr(unsafe.Pointer(&token)))
	runtime.KeepAlive(loading)

	completed := d.keep(newComHandler(iidNavCompletedHandler, func(this, sender, args uintptr) uintptr {
		d.navigationCompleted()
		return 0
	}))
	comCall(wv, slotAddNavigationCompleted, uintptr(unsafe.Pointer(completed)), uintptr(unsafe.Pointer(&token)))
	runtime.KeepAlive(completed)

	newWindow := d.keep(newComHandler(iidNewWindowHandler, func(this, sender, args uintptr) uintptr {
		uri := outString(args, 3)
		gesture := outInt32(args, slotNewWindowIsUserInitiated) != 0
		comCall(args, slotNewWindowPutHandled, 1) // handled: the app has no second window
		d.Post(func() {
			d.mu.Lock()
			ev := d.ev
			d.mu.Unlock()
			ev.Navigate(uri, true, gesture)
		})
		return 0
	}))
	comCall(wv, slotAddNewWindowRequested, uintptr(unsafe.Pointer(newWindow)), uintptr(unsafe.Pointer(&token)))
	runtime.KeepAlive(newWindow)

	view, err := d.wv.QueryInterface2()
	if err != nil {
		return
	}
	defer view.Release()
	response := d.keep(newComHandler(iidResponseReceivedHandler, func(this, sender, args uintptr) uintptr {
		uri, served := responseOf(args)
		d.responseReceived(uri, served)
		return 0
	}))
	comCall(uintptr(unsafe.Pointer(view)), slotAddWebResourceResponseReceived, uintptr(unsafe.Pointer(response)), uintptr(unsafe.Pointer(&token)))
	runtime.KeepAlive(response)
}

// keep holds a COM handler for as long as the driver lives.
func (d *driver) keep(h *comHandler) *comHandler {
	d.mu.Lock()
	d.handlers = append(d.handlers, h)
	d.mu.Unlock()
	return h
}

// contentLoading starts a main frame load: the page's commit waits for the
// response that carries X-Clay-Served, so the controller judges the page with
// its nonce already known.
func (d *driver) contentLoading() {
	source := d.source()
	d.mu.Lock()
	d.url = source
	if !d.gotResponse {
		d.commitHeld = true
		d.commitURI = source
		d.mu.Unlock()
		return
	}
	uri, served := d.respURI, d.respServed
	d.mu.Unlock()
	d.Post(func() {
		d.ev.Response(uri, served)
		d.ev.Committed(source)
	})
}

// responseReceived records the main frame's response, and lets a held commit go
// once the page has one.
func (d *driver) responseReceived(uri, served string) {
	d.mu.Lock()
	if d.gotResponse || !MatchesMainFrame(uri, d.navURI) {
		d.mu.Unlock()
		return
	}
	d.gotResponse = true
	d.respURI, d.respServed = uri, served
	held, commitURI, msgs := d.commitHeld, d.commitURI, d.heldMsgs
	if held {
		d.commitHeld = false
		d.commitURI = ""
		d.heldMsgs = nil
	}
	d.mu.Unlock()
	if !held {
		return
	}
	d.Post(func() {
		d.ev.Response(uri, served)
		d.ev.Committed(commitURI)
		d.releaseHeld(msgs)
	})
}

// navigationCompleted is the load's end: a commit still held here is let go,
// because a load that answered nothing serves no nonce.
func (d *driver) navigationCompleted() {
	source := d.source()
	d.mu.Lock()
	d.url = source
	held, commitURI, msgs := d.commitHeld, d.commitURI, d.heldMsgs
	got, uri, served := d.gotResponse, d.respURI, d.respServed
	if held {
		d.commitHeld = false
		d.commitURI = ""
		d.heldMsgs = nil
	}
	d.mu.Unlock()
	if !held {
		return
	}
	d.Post(func() {
		if got {
			d.ev.Response(uri, served)
		}
		d.ev.Committed(commitURI)
		d.releaseHeld(msgs)
	})
}

// releaseHeld delivers the messages that arrived before the page's commit.
func (d *driver) releaseHeld(msgs []heldMessage) {
	for _, m := range msgs {
		d.ev.Message(m.body, m.user, m.reply)
	}
}

// webViewMessage is one message from the page. Only the app's own document,
// holding the closure's secret, may speak for it.
func (d *driver) webViewMessage(message string, sender *edge.ICoreWebView2, args *edge.ICoreWebView2WebMessageReceivedEventArgs) {
	d.mu.Lock()
	secret, origin, docPath := d.bridgeSecret, d.origin, d.docPath
	d.mu.Unlock()
	call, body, user, ok := UnwrapBridgeMessage(message, secret)
	if !ok {
		return
	}
	source, err := args.GetSource()
	if err != nil || !MatchesAppDocument(source, origin, docPath) {
		d.Post(func() { d.postReply(call, `{"ok":false,"code":"permission_denied"}`) })
		return
	}
	reply := func(text string) {
		d.Post(func() { d.postReply(call, text) })
	}
	d.enqueueMessage(body, user, reply)
}

// enqueueMessage hands one message to the controller, or holds it while the
// page's load is not reported yet.
func (d *driver) enqueueMessage(body string, user bool, reply func(string)) {
	d.mu.Lock()
	if d.commitHeld {
		d.heldMsgs = append(d.heldMsgs, heldMessage{body: body, user: user, reply: reply})
		d.mu.Unlock()
		return
	}
	d.mu.Unlock()
	d.Post(func() { d.ev.Message(body, user, reply) })
}

// postReply answers the page's promise: { c: <call>, r: <answer> }.
func (d *driver) postReply(call json.RawMessage, text string) {
	if d.wv == nil || len(call) == 0 {
		return
	}
	payload, err := json.Marshal(struct {
		Call  json.RawMessage `json:"c"`
		Reply json.RawMessage `json:"r"`
	}{Call: call, Reply: json.RawMessage(text)})
	if err != nil {
		return
	}
	if p := utf16(string(payload)); p != nil {
		comCall(uintptr(unsafe.Pointer(d.wv)), slotPostWebMessageAsJSON, uintptr(unsafe.Pointer(p)))
		runtime.KeepAlive(p)
	}
}

// webViewError is WebView2's own error report. Before the web view exists the
// window cannot go on, so the process ends with ExitNoWebView.
func (d *driver) webViewError(err error) {
	if err == nil {
		return
	}
	d.mu.Lock()
	kindling := d.embedding
	d.mu.Unlock()
	if kindling {
		fmt.Fprintf(os.Stderr, "app window: %v\n", err)
		os.Exit(exitNoWebView)
	}
	fmt.Fprintf(os.Stderr, "app window: %v\n", err)
}

// source is the web view's current address.
func (d *driver) source() string {
	if d.wv == nil {
		return ""
	}
	s, err := d.wv.GetSource()
	if err != nil {
		return ""
	}
	return s
}

// load points the web view at url.
func (d *driver) load(url string) {
	if d.chromium != nil && d.wv != nil {
		d.chromium.Navigate(url)
	}
}

// Load points the window at url.
func (d *driver) Load(url string) { d.Post(func() { d.load(url) }) }

// Reload loads the page again.
func (d *driver) Reload() {
	d.Post(func() {
		if d.wv != nil {
			comCall(uintptr(unsafe.Pointer(d.wv)), slotReload)
		}
	})
}

// URL is the window's current address.
func (d *driver) URL() string {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.url
}

// SetDocumentPath updates the driver's document path and rewrites the page's
// location in place when Hyperclay Desktop reports moved.
func (d *driver) SetDocumentPath(oldPath, newPath string) {
	cleanNew := winapi.CleanDocumentPath(newPath)
	d.mu.Lock()
	d.docPath = cleanNew
	if u, ok := winapi.RewriteDocumentURL(d.url, d.origin, oldPath, cleanNew); ok {
		d.url = u
	}
	d.mu.Unlock()
	script := winapi.ReplacePathScript(oldPath, cleanNew)
	d.Post(func() { d.executeScript(script) })
}

// setWindowCookie sets the HttpOnly host-only clay-window cookie before the
// first load when WindowKey is non-empty.
func (d *driver) setWindowCookie(rawURL, windowKey string) {
	cs, ok := WindowCookieSpec(rawURL, windowKey)
	if !ok || d.wv == nil {
		return
	}
	view, err := d.wv.QueryInterface2()
	if err != nil || view == nil {
		return
	}
	defer view.Release()
	mgr := comOut(uintptr(unsafe.Pointer(view)), slotGetCookieManager)
	if mgr == 0 {
		return
	}
	defer comCall(mgr, 2)
	name, val, dom, p := utf16(cs.Name), utf16(cs.Value), utf16(cs.Domain), utf16(cs.Path)
	if name == nil || val == nil || dom == nil || p == nil {
		return
	}
	var cookie uintptr
	hr := comCall(mgr, slotCookieMgrCreateCookie,
		uintptr(unsafe.Pointer(name)), uintptr(unsafe.Pointer(val)),
		uintptr(unsafe.Pointer(dom)), uintptr(unsafe.Pointer(p)),
		uintptr(unsafe.Pointer(&cookie)))
	runtime.KeepAlive(name)
	runtime.KeepAlive(val)
	runtime.KeepAlive(dom)
	runtime.KeepAlive(p)
	if comFailed(hr) || cookie == 0 {
		return
	}
	defer comCall(cookie, 2)
	if cs.HTTPOnly {
		comCall(cookie, slotCookiePutIsHttpOnly, 1)
	}
	comCall(mgr, slotCookieMgrAddOrUpdate, cookie)
}

// SetTitle renames the window.
func (d *driver) SetTitle(title string) {
	d.Post(func() {
		if p := utf16(title); p != nil {
			procSetWindowTextW.Call(uintptr(d.hwnd), uintptr(unsafe.Pointer(p)))
			runtime.KeepAlive(p)
		}
	})
}

// Bounds is the window's place and size in the page's own pixels.
func (d *driver) Bounds() winapi.Rect {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.bounds
}

// SetBounds moves and resizes the window, in the page's own pixels.
func (d *driver) SetBounds(r winapi.Rect) {
	d.Post(func() {
		d.mu.Lock()
		d.dpi = d.windowDPI()
		dpi := d.dpi
		d.mu.Unlock()
		phys := physicalRect(r, dpi)
		style, _, _ := procGetWindowLongPtrW.Call(uintptr(d.hwnd), gwlStyle)
		menu, _, _ := procGetMenu.Call(uintptr(d.hwnd))
		hasMenu := uintptr(0)
		if menu != 0 {
			hasMenu = 1
		}
		adjusted := rect{Right: phys.Right - phys.Left, Bottom: phys.Bottom - phys.Top}
		procAdjustWindowRectEx.Call(uintptr(unsafe.Pointer(&adjusted)), style, hasMenu, wsExAppWindow)
		procSetWindowPos.Call(uintptr(d.hwnd), 0, uintptr(phys.Left), uintptr(phys.Top),
			uintptr(adjusted.Right-adjusted.Left), uintptr(adjusted.Bottom-adjusted.Top), swpNoZOrder|swpNoActivate)
		d.noteSize()
		d.layout()
	})
}

// SetZoom scales the page.
func (d *driver) SetZoom(z float64) {
	d.Post(func() {
		if d.chromium != nil && d.wv != nil {
			d.chromium.PutZoomFactor(z)
		}
	})
}

// Print asks the page to print itself.
func (d *driver) Print() { d.Eval("window.print(); return null;", func(string, error) {}) }

// Close asks the window to close, which the controller may refuse to let it do
// until the page has saved.
func (d *driver) Close() { procPostMessageW.Call(uintptr(d.hwnd), wmClose, 0, 0) }

// Eval runs script as the body of an async function and calls done with its
// JSON answer.
func (d *driver) Eval(script string, done func(string, error)) {
	params, err := json.Marshal(map[string]any{
		"expression":    "(async () => {\n" + script + "\n})()",
		"awaitPromise":  true,
		"returnByValue": true,
	})
	if err != nil {
		if done != nil {
			done("null", err)
		}
		return
	}
	d.Post(func() { d.evalNow(string(params), done) })
}

// evalNow asks the DevTools protocol to run one expression, which is the only
// way WebView2 answers a script's value.
func (d *driver) evalNow(params string, done func(string, error)) {
	if d.wv == nil {
		if done != nil {
			done("null", errNoWebView)
		}
		return
	}
	method, p := utf16("Runtime.evaluate"), utf16(params)
	if method == nil || p == nil {
		if done != nil {
			done("null", errors.New("wv2win: a script cannot be sent"))
		}
		return
	}
	handler := newOneShotComHandler(iidDevToolsCompletedHandler, func(this, code, jsonPtr uintptr) uintptr {
		failed := code != 0
		answer := borrowString((*uint16)(pointerFromWord(jsonPtr)))
		d.Post(func() {
			if done == nil {
				return
			}
			if failed {
				done("null", fmt.Errorf("wv2win: the browser answered %#x", code))
				return
			}
			value, err := ParseRuntimeEvaluateResult(answer)
			done(value, err)
		})
		return 0
	})
	hr := comCall(uintptr(unsafe.Pointer(d.wv)), slotCallDevToolsProtocolMethod, uintptr(unsafe.Pointer(method)), uintptr(unsafe.Pointer(p)), uintptr(unsafe.Pointer(handler)))
	comCall(uintptr(unsafe.Pointer(handler)), 2) // hand ownership to WebView2's AddRef, or release on failure
	runtime.KeepAlive(method)
	runtime.KeepAlive(p)
	runtime.KeepAlive(handler)
	if comFailed(hr) && done != nil {
		d.Post(func() { done("null", fmt.Errorf("wv2win: Runtime.evaluate failed %#x", hr)) })
	}
}

// executeScript runs script in the page and forgets its answer.
func (d *driver) executeScript(script string) {
	if d.wv == nil {
		return
	}
	_ = d.wv.ExecuteScript(script, nil)
}

// addDocumentScript runs script in every document the web view loads.
func (d *driver) addDocumentScript(script string) {
	if d.wv == nil {
		return
	}
	_ = d.wv.AddScriptToExecuteOnDocumentCreated(script, nil)
}

// Deliver dispatches a clayapp event to the top frame with detail as its one
// JSON detail.
func (d *driver) Deliver(detail string) {
	quoted, err := json.Marshal(detail)
	if err != nil {
		return
	}
	script := "if (window === window.top) window.dispatchEvent(new CustomEvent(\"clayapp\", { detail: JSON.parse(" + string(quoted) + ") }));"
	d.Post(func() { d.executeScript(script) })
}

// layout gives the web view the window's client area, below the find bar when
// it shows, in the physical pixels WebView2 draws in. SetSize dispatches
// PutBounds with the right calling convention on both amd64 and arm64.
func (d *driver) layout() {
	if d.chromium == nil || d.controller == nil {
		return
	}
	client := clientRect(d.hwnd)
	top := int32(d.findHeight())
	d.layoutHostBar(client.Top + top)
	top += int32(d.hostBarHeight())
	client.Top += top
	d.chromium.SetSize(edge.Rect{
		Left:   client.Left,
		Top:    client.Top,
		Right:  client.Right,
		Bottom: client.Bottom,
	})
}

// clientRect is a window's client area in its own pixels.
func clientRect(h windows.HWND) rect {
	var client rect
	procGetClientRect.Call(uintptr(h), uintptr(unsafe.Pointer(&client)))
	return client
}

// noteSize records the window's place on screen and its client size as the page
// sees it, for getBounds and for the size saved when it closes.
func (d *driver) noteSize() {
	if iconic, _, _ := procIsIconic.Call(uintptr(d.hwnd)); iconic != 0 {
		return
	}
	var outer rect
	procGetWindowRect.Call(uintptr(d.hwnd), uintptr(unsafe.Pointer(&outer)))
	client := clientRect(d.hwnd)
	d.mu.Lock()
	d.bounds = cssRect(rect{
		Left:   outer.Left,
		Top:    outer.Top,
		Right:  outer.Left + (client.Right - client.Left),
		Bottom: outer.Top + (client.Bottom - client.Top),
	}, d.dpi)
	d.mu.Unlock()
}

// centerWindow places the window in the middle of the screen at the size the
// person or the page asked for, in the page's own pixels.
func (d *driver) centerWindow(width, height int) {
	d.mu.Lock()
	bounds := physicalRect(winapi.Rect{Width: width, Height: height}, d.dpi)
	style, _, _ := procGetWindowLongPtrW.Call(uintptr(d.hwnd), gwlStyle)
	adjusted := rect{Right: int32(bounds.Right - bounds.Left), Bottom: int32(bounds.Bottom - bounds.Top)}
	procAdjustWindowRectEx.Call(uintptr(unsafe.Pointer(&adjusted)), style, 1, wsExAppWindow)
	screenX, _, _ := procGetSystemMetrics.Call(0)
	screenY, _, _ := procGetSystemMetrics.Call(1)
	x := (int(screenX) - int(adjusted.Right-adjusted.Left)) / 2
	y := (int(screenY) - int(adjusted.Bottom-adjusted.Top)) / 3
	d.mu.Unlock()
	procSetWindowPos.Call(uintptr(d.hwnd), 0, uintptr(x), uintptr(y),
		uintptr(adjusted.Right-adjusted.Left), uintptr(adjusted.Bottom-adjusted.Top), swpNoZOrder|swpNoActivate)
	d.noteSize()
}

// windowDPI is the window's dots per inch, 96 when Windows cannot say.
func (d *driver) windowDPI() uint32 {
	if dpi, _, _ := procGetDpiForWindow.Call(uintptr(d.hwnd)); dpi != 0 {
		return uint32(dpi)
	}
	return 96
}

// physicalRect converts a rectangle in the page's pixels to the window's.
func physicalRect(r winapi.Rect, dpi uint32) rect {
	if dpi == 0 {
		dpi = 96
	}
	scaled := func(v int) int32 { return int32(int64(v) * int64(dpi) / 96) }
	return rect{
		Left:   scaled(r.X),
		Top:    scaled(r.Y),
		Right:  scaled(r.X + r.Width),
		Bottom: scaled(r.Y + r.Height),
	}
}

// cssRect converts the window's pixels back to the page's.
func cssRect(r rect, dpi uint32) winapi.Rect {
	if dpi == 0 {
		dpi = 96
	}
	unscaled := func(v int32) int { return int(int64(v) * 96 / int64(dpi)) }
	return winapi.Rect{
		X:      unscaled(r.Left),
		Y:      unscaled(r.Top),
		Width:  unscaled(r.Right - r.Left),
		Height: unscaled(r.Bottom - r.Top),
	}
}

// loadIcon puts the app's own icon on the window and its taskbar button.
func (d *driver) loadIcon(path string) {
	if path == "" {
		return
	}
	p := utf16(path)
	if p == nil {
		return
	}
	big, _, _ := procLoadImageW.Call(0, uintptr(unsafe.Pointer(p)), imageIcon, 0, 0, lrLoadFromFile|lrDefaultSize)
	if big == 0 {
		runtime.KeepAlive(p)
		return
	}
	small, _, _ := procLoadImageW.Call(0, uintptr(unsafe.Pointer(p)), imageIcon, 16, 16, lrLoadFromFile)
	runtime.KeepAlive(p)
	if small == 0 {
		small = big
	}
	procSendMessageW.Call(uintptr(d.hwnd), wmSetIcon, iconBig, big)
	procSendMessageW.Call(uintptr(d.hwnd), wmSetIcon, iconSmall, small)
	d.icon = windows.Handle(big)
	d.iconPath = path
}

// shutdown lets go of everything the window held: its tray icon, its hotkeys,
// its web view and its window class.
func (d *driver) shutdown() {
	d.closeQuestionNow()
	d.removeTray()
	for id := range d.hotkeys {
		procUnregisterHotKey.Call(uintptr(d.hwnd), uintptr(id))
	}
	if d.controller != nil {
		comCall(uintptr(unsafe.Pointer(d.controller)), slotControllerClose)
		d.controller = nil
	}
	if d.icon != 0 {
		procDestroyIcon.Call(uintptr(d.icon))
		d.icon = 0
	}
	activeMu.Lock()
	if active == d {
		active = nil
	}
	activeMu.Unlock()
}

// randomSecret is 256 random bits, in hex: the token only the top frame's own
// script holds.
func randomSecret() (string, error) {
	var b [32]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", err
	}
	return hex.EncodeToString(b[:]), nil
}

// bridgeShim is the script every document runs: it holds the closure's secret
// and turns window.webkit.messageHandlers.clay.postMessage into a promise
// answered by the Go side. WebView2 echoes every message back to the page, so
// anything that is not an answer object is ignored.
func bridgeShim(secret string) string {
	return `(function () {
  if (window !== window.top || !window.chrome || !window.chrome.webview) return;
  var wv = window.chrome.webview;
  var post = wv.postMessage.bind(wv);
  var add = wv.addEventListener.bind(wv);
  var stringify = JSON.stringify;
  var ua = navigator.userActivation;
  var uaGet = null;
  try { uaGet = ua ? Object.getOwnPropertyDescriptor(Object.getPrototypeOf(ua), "isActive").get : null; } catch (_) {}
  var apply = Reflect.apply;
  var started = function () { try { return uaGet ? apply(uaGet, ua, []) === true : false; } catch (_) { return false; } };
  var secret = "` + secret + `";
  var waiting = new Map();
  var next = 0;
  add("message", function (e) {
    var d = e.data;
    if (typeof d !== "object" || d === null || !waiting.has(d.c)) return;
    var done = waiting.get(d.c);
    waiting.delete(d.c);
    done(d.r);
  });
  wv.postMessage = function () {};
  wv.addEventListener = function () {};
  wv.removeEventListener = function () {};
  try { Object.defineProperty(wv, "onmessage", { get: function () { return null; }, set: function () {}, configurable: false }); } catch (_) {}
  try { Object.defineProperty(window.chrome, "webview", { value: undefined, configurable: false, writable: false }); } catch (_) {}
  window.webkit = window.webkit || {};
  window.webkit.messageHandlers = window.webkit.messageHandlers || {};
  Object.defineProperty(window.webkit.messageHandlers, "clay", {
    value: Object.freeze({ postMessage: function (body) {
      return new Promise(function (resolve, reject) {
        var c = ++next;
        var raw;
        try { raw = stringify({ __proto__: null, s: secret, c: c, b: body, u: started() }); } catch (e) { reject(e); return; }
        waiting.set(c, resolve);
        post(raw);
      });
    } }),
    configurable: false, enumerable: true, writable: false
  });
})();`
}

// wndProc is the window's own procedure: it hands every message the driver
// handles to the driver and the rest to Windows.
func wndProc(hwnd windows.HWND, message uint32, wParam, lParam uintptr) uintptr {
	activeMu.Lock()
	d := active
	activeMu.Unlock()
	if d == nil || d.hwnd != hwnd {
		r, _, _ := procDefWindowProcW.Call(uintptr(hwnd), uintptr(message), wParam, lParam)
		return r
	}
	switch message {
	case wmAppRun:
		d.drain()
		return 0
	case wmClose:
		d.Post(func() { d.ev.CloseRequested() })
		return 0
	case wmMove:
		d.noteSize()
		return 0
	case wmSize:
		d.noteSize()
		d.layout()
		if d.find != nil {
			d.mu.Lock()
			dpi := d.dpi
			d.mu.Unlock()
			d.find.layout(dpi)
		}
		return 0
	case wmSetFocus:
		if d.chromium != nil && d.wv != nil {
			d.chromium.Focus()
		}
		return 0
	case wmGetMinMaxInfo:
		d.minSize(lParam)
		return 0
	case wmDpiChanged:
		suggested := (*rect)(pointerFromWord(lParam))
		d.mu.Lock()
		d.dpi = uint32(wParam & 0xffff)
		d.mu.Unlock()
		procSetWindowPos.Call(uintptr(d.hwnd), 0, uintptr(suggested.Left), uintptr(suggested.Top),
			uintptr(suggested.Right-suggested.Left), uintptr(suggested.Bottom-suggested.Top), swpNoZOrder|swpNoActivate)
		d.noteSize()
		d.layout()
		if d.find != nil {
			d.mu.Lock()
			dpi := d.dpi
			d.mu.Unlock()
			d.find.layout(dpi)
		}
		return 0
	case wmCommand:
		d.command(uint16(wParam&0xffff), uint16((wParam>>16)&0xffff))
		return 0
	case wmTimer:
		d.fireTimer(wParam)
		return 0
	case wmHotKey:
		d.hotkey(int(wParam))
		return 0
	case wmTrayIcon:
		d.trayMessage(lParam)
		return 0
	}
	r, _, _ := procDefWindowProcW.Call(uintptr(hwnd), uintptr(message), wParam, lParam)
	return r
}

// minSize applies the size the app declared as its smallest.
func (d *driver) minSize(lParam uintptr) {
	d.mu.Lock()
	minWidth, minHeight, dpi := d.spec.MinWidth, d.spec.MinHeight, d.dpi
	d.mu.Unlock()
	if minWidth <= 0 && minHeight <= 0 {
		return
	}
	info := (*minMaxInfo)(pointerFromWord(lParam))
	if minWidth > 0 {
		info.MinTrackSize[0] = int32(int64(minWidth) * int64(dpi) / 96)
	}
	if minHeight > 0 {
		info.MinTrackSize[1] = int32(int64(minHeight) * int64(dpi) / 96)
	}
}
