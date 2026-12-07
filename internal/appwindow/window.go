package appwindow

import (
	"encoding/json"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"github.com/panphora/htmlclay/internal/appwindow/winapi"
	"github.com/panphora/htmlclay/internal/htmlfileapps"
	"github.com/panphora/htmlclay/internal/procsweep"
)

const (
	stateHello = iota
	stateMissing
	stateOpen
	stateRefused
)

const flushBody = `if (!window.clay || !window.clay.save || typeof window.clay.save.flush !== "function") return true;
try { await window.clay.save.flush({ timeoutMs: 4000 }); return true; } catch (e) { return false; }`

var zoomSteps = []float64{0.5, 0.67, 0.75, 0.8, 0.9, 1, 1.1, 1.25, 1.5, 1.75, 2, 2.5, 3}

// window is one app window's controller. It runs on the UI thread.
type window struct {
	id      string
	home    string
	goos    string
	d       Driver
	link    *link
	session *procsweep.Pipe
	b       *bridge
	store   *windowStore
	token   string

	state       int
	name        string
	origin      string
	docPath     string // the URL path of the HTML file
	launch      string // the URL HTML Clay launched
	filePath    string // the HTML file on disk, for messages
	owner       string
	address     string
	reach       []string
	askingOpen  bool
	asked       string // "locate" or "uninstall": what the last refusal answers
	hostGone    bool
	closing     bool // decided: the next close or quit goes through
	deciding    bool // a close or quit question is up
	uninstalled bool
	lastCrash   time.Time
	lastGesture time.Time
	zoom        float64
	questions   questionQueue
}

func newWindow(id, home string, d Driver, l *link, session *procsweep.Pipe) *window {
	w := &window{id: id, home: home, goos: runtime.GOOS, d: d, link: l, session: session, name: words.defaultName, zoom: 1}
	w.b = newBridge(w)
	data, _ := htmlfileapps.WindowDataDirs(home, id)
	w.store = openWindowStore(data)
	return w
}

func (w *window) run(secret string) int {
	if !w.send(htmlfileapps.Hello{Type: "hello", V: htmlfileapps.ProtocolVersion, ID: w.id, PID: os.Getpid(), Secret: secret, Questions: !w.d.Lacks("questions")}) {
		return 1
	}
	go w.link.listen(w.d.Post, w.heard)
	return w.d.Run()
}

func (w *window) send(v any) bool            { return w.link.send(v) }
func (w *window) connected() bool            { return !w.hostGone && !w.link.gone.Load() }
func (w *window) sweeper() procsweep.Sweeper { return procsweep.ForWindow() }

// heard is every line HTML Clay sends, and nil once its pipe closed.
func (w *window) heard(f *hostLine) {
	if f == nil {
		w.lostHost()
		return
	}
	switch w.state {
	case stateHello:
		w.answered(f)
		return
	case stateMissing:
		w.missingAnswer(f)
		return
	case stateRefused:
		return
	}
	if w.b.heard(f) {
		return
	}
	switch {
	case f.Type == "push" && f.Name == "flush":
		w.flushed(func(ok bool) { w.send(htmlfileapps.Frame{Type: "flushed", OK: ok}) })
	case f.Type == "push" && f.Name == "quit":
		// Stop in Running now: save first, as Quit does.
		w.quit()
	case f.Type == "push" && f.Name == "focus":
		w.showWindow(f.Message)
	case f.Type == "moved" && f.Path != "":
		if f.File != "" {
			w.filePath = f.File
		}
		w.moved(f.Path)
	case f.Type == "question":
		w.heardQuestion(f.Data)
	case f.Type == "question-close":
		w.heardQuestionClose(f.ID)
	case f.Type == "done":
		w.uninstalled = true
		w.closing = true
		w.d.DeleteProfile()
		w.finish(0)
	case f.Type == "refuse":
		w.notice(words.uninstallFailed)
	}
}

// answered is HTML Clay's answer to the hello.
func (w *window) answered(f *hostLine) {
	if f.Title != "" {
		w.name = f.Title
	}
	switch {
	case f.Type == "refuse" && f.Code == htmlfileapps.RefuseMissing:
		w.filePath = f.Path
		w.state = stateMissing
		w.askMissing()
	case f.Type == "launch" && f.URL != "":
		w.started(f)
	default:
		w.state = stateRefused
		w.refuse(f.Code, f.Path)
	}
}

func (w *window) started(f *hostLine) {
	u, err := url.Parse(f.URL)
	if err != nil {
		w.state = stateRefused
		w.refuse(htmlfileapps.RefuseFailed, "")
		return
	}
	w.state = stateOpen
	w.launch, w.origin, w.docPath, w.filePath = f.URL, f.Origin, winapi.CleanDocumentPath(u.Path), f.Path
	w.owner, w.address, w.reach = f.Owner, f.Address, append([]string(nil), f.Reach...)
	if err := w.d.Open(w.spec(f), w); err != nil {
		w.finish(ExitNoWebView)
		return
	}
	w.applyMenus()
	w.d.Show(w.token)
	w.token = ""
}

// spec is the window to build. A declared size applies only while the window
// has no size of its own saved, each side on its own; the minimum and the
// resizable rule always apply.
func (w *window) spec(f *hostLine) Spec {
	data, cache := htmlfileapps.WindowDataDirs(w.home, w.id)
	s := Spec{ID: w.id, Name: w.name, URL: f.URL, Origin: f.Origin, DataDir: data, CacheDir: cache,
		UserAgent: userAgentName + "/" + userAgentVersion, Resizable: true, Width: w.store.Width, Height: w.store.Height,
		DisableWebRTC: f.Owner == string(htmlfileapps.OwnerElsewhere), WindowKey: f.WindowKey}
	if w.goos == "windows" {
		s.WebViewDataDir, s.WebViewProfile, _ = htmlfileapps.WindowsWebViewTarget(w.home, w.id)
	}
	if ws := f.Window; ws != nil {
		if ws.MinWidth > 0 || ws.MinHeight > 0 {
			s.MinWidth, s.MinHeight = max(ws.MinWidth, 200), max(ws.MinHeight, 200)
		}
		if ws.Resizable != nil && !*ws.Resizable {
			s.Resizable = false
		}
		if w.store.Width == 0 {
			s.Width, s.Height = ws.Width, ws.Height
		}
	}
	if w.store.Zoom > 0 {
		w.zoom = w.store.Zoom
	}
	s.Zoom = w.zoom
	return s
}

func (w *window) refuse(code, path string) {
	title, lead := refusal(code, w.name, path)
	w.d.Alert(Alert{Title: title, Lead: lead, Buttons: []string{words.ok}, Destructive: -1}, func(int) { w.finish(1) })
}

// askMissing: the app's HTML file is gone. Say where it was, and let the
// person point the app at the file, uninstall the app, or quit.
func (w *window) askMissing() {
	title, lead := refusal(htmlfileapps.RefuseMissing, w.name, w.filePath)
	w.d.Alert(Alert{Title: title, Lead: lead, Buttons: []string{words.locateFile, words.uninstallApp, words.quit}, Destructive: -1, Cancel: 2}, func(button int) {
		switch button {
		case 0:
			w.pickFile(Pick{Kind: "html", Folder: existingDir(filepath.Dir(w.filePath))}, func(path string) {
				if path == "" {
					w.askMissing()
					return
				}
				w.asked = "locate"
				if !w.send(htmlfileapps.Frame{Type: "locate", Path: path}) {
					w.state = stateRefused
					w.refuse(htmlfileapps.RefuseFailed, "")
				}
			})
		case 1:
			w.confirmUninstall(func(yes bool) {
				if !yes {
					w.askMissing()
					return
				}
				w.asked = "uninstall"
				if !w.send(htmlfileapps.Frame{Type: "uninstall"}) {
					w.notice(words.uninstallFailed, w.askMissing)
				}
			})
		default:
			w.finish(0)
		}
	})
}

func (w *window) missingAnswer(f *hostLine) {
	switch {
	case f.Type == "launch" && f.URL != "":
		w.started(f)
	case f.Type == "done":
		w.uninstalled = true
		w.finish(0)
	case f.Type == "refuse" && f.Code == htmlfileapps.RefuseNotHTML:
		w.notice(words.locateNotHTML, w.askMissing)
	case f.Type == "refuse" && f.Code == htmlfileapps.RefuseMissing:
		if f.Path != "" {
			w.filePath = f.Path
		}
		w.askMissing()
	case f.Type == "refuse" && w.asked == "uninstall":
		w.notice(words.uninstallFailed, w.askMissing)
	case f.Type == "refuse":
		w.notice(words.locateFailed, w.askMissing)
	}
}

func existingDir(dir string) string {
	if info, err := os.Stat(dir); err == nil && info.IsDir() {
		return dir
	}
	return ""
}

// lostHost: HTML Clay's pipe closed. Commands stop and the page saves once. A
// window with nothing at risk closes; one whose commands stopped or whose last
// changes could not be saved stays open and says why.
func (w *window) lostHost() {
	if w.hostGone {
		return
	}
	w.hostGone = true
	w.closeAllQuestions()
	if w.state != stateOpen {
		w.finish(1)
		return
	}
	w.b.hostLost(func(hadCommands bool) {
		w.flushedWithin(2*time.Second, func(saved bool) {
			switch {
			case saved && !hadCommands:
				w.closing = true
				w.finish(0)
			case hadCommands:
				w.notice(words.commandsStopped)
			default:
				w.notice(words.hostStoppedUnsaved)
			}
		})
	})
}

// flushLimit bounds every save before a close, reload or uninstall. ClayJS
// gives up on its own after 4 seconds; a page that never answers at all (its
// script context gone in a navigation, seen on Windows after a code change and
// the placeholder's Open) must not leave a window nothing can close.
const flushLimit = 6 * time.Second

// flushed asks ClayJS to save what is pending. A page without ClayJS, or with
// nothing pending, answers true at once; a page the web view cannot reach, or
// one that has not answered within flushLimit, answers false, so the person is
// asked.
func (w *window) flushed(done func(bool)) { w.flushedWithin(flushLimit, done) }

// flushedWithin is flushed with its own limit, shorter for a host that may be gone.
func (w *window) flushedWithin(limit time.Duration, done func(bool)) {
	if w.state != stateOpen || w.d.URL() == "" {
		done(true)
		return
	}
	answered := false
	once := func(ok bool) {
		if !answered {
			answered = true
			done(ok)
		}
	}
	stop := w.d.After(limit, func() { once(false) })
	w.d.Eval(flushBody, func(result string, err error) {
		stop()
		once(err == nil && result == "true")
	})
}

// readyToReload saves, or asks before losing what could not be saved.
func (w *window) readyToReload(done func(bool)) {
	w.flushed(func(ok bool) {
		if ok {
			done(true)
			return
		}
		w.askLoseChanges(words.reloadLead, words.reloadAnyway, done)
	})
}

func (w *window) askLoseChanges(lead, button string, done func(bool)) {
	// A menu bar app's hidden window comes back, so the person sees what they would lose.
	if w.b.powers.hiddenInMenuBar {
		w.showWindow("")
	}
	w.d.Alert(Alert{Title: words.unsavedTitle, Lead: lead, Buttons: []string{words.keepOpen, button}, Destructive: 1, Cancel: 0}, func(b int) { done(b == 1) })
}

// CloseRequested is the window's close button. A menu bar app saves and hides.
func (w *window) CloseRequested() {
	if w.closing {
		w.finish(0)
		return
	}
	if w.b.powers.keepRunning {
		w.flushed(func(bool) {
			w.b.powers.hiddenInMenuBar = true
			w.saveSize()
			w.d.Hide()
		})
		return
	}
	w.quit()
}

// quit is Quit, Ctrl+Q, the menu bar item's Quit, and push quit: save, or ask
// before losing what could not be saved, then end.
func (w *window) quit() {
	if w.state != stateOpen || w.closing {
		w.finish(0)
		return
	}
	if w.deciding {
		return
	}
	w.deciding = true
	w.flushed(func(ok bool) {
		if ok {
			w.deciding, w.closing = false, true
			w.finish(0)
			return
		}
		w.askLoseChanges(words.unsavedLead, words.closeAnyway, func(lose bool) {
			w.deciding = false
			if lose {
				w.closing = true
				w.finish(0)
			}
		})
	})
}

// finish ends the window process; the worker and every command stop first.
func (w *window) finish(code int) {
	w.closeAllQuestions()
	w.saveSize()
	w.b.stopWorker()
	w.d.Quit(code)
}

func (w *window) saveSize() {
	if w.state != stateOpen || w.uninstalled || w.b.powers.hiddenInMenuBar {
		return
	}
	if r := w.d.Bounds(); r.Width >= 200 && r.Height >= 200 {
		w.store.Width, w.store.Height = r.Width, r.Height
		w.store.save()
	}
}

func (w *window) showWindow(token string) {
	w.b.powers.hiddenInMenuBar = false
	w.d.Show(token)
}

func (w *window) notice(text string, then ...func()) {
	w.d.Alert(Alert{Title: text, Buttons: []string{words.ok}, Destructive: -1}, func(int) {
		for _, f := range then {
			f()
		}
	})
}

func (w *window) confirmUninstall(done func(bool)) {
	w.d.Alert(Alert{Title: uninstallTitle(w.name), Lead: words.uninstallLead, Buttons: []string{words.uninstallConfirm, words.uninstallCancel}, Destructive: 0, Cancel: 1}, func(b int) { done(b == 0) })
}

func (w *window) uninstall() {
	w.confirmUninstall(func(yes bool) {
		if !yes {
			return
		}
		if !w.connected() {
			w.notice(words.uninstallFailed)
			return
		}
		ask := func() {
			w.asked = "uninstall"
			if !w.send(htmlfileapps.Frame{Type: "uninstall"}) {
				w.notice(words.uninstallFailed)
			}
		}
		w.flushed(func(ok bool) {
			if ok {
				ask()
				return
			}
			w.askLoseChanges(words.unsavedLead, words.closeAnyway, func(lose bool) {
				if lose {
					ask()
				}
			})
		})
	})
}

func (w *window) setZoom(z float64) {
	w.zoom = z
	w.d.SetZoom(z)
	w.store.Zoom = z
	w.store.save()
}

func nextZoom(now float64, up bool) float64 {
	if up {
		for _, z := range zoomSteps {
			if z > now+0.001 {
				return z
			}
		}
		return zoomSteps[len(zoomSteps)-1]
	}
	for i := len(zoomSteps) - 1; i >= 0; i-- {
		if zoomSteps[i] < now-0.001 {
			return zoomSteps[i]
		}
	}
	return zoomSteps[0]
}

// Events.

func (w *window) Message(body string, reply func(string)) { w.b.message(body, reply) }
func (w *window) Response(u, served string)               { w.b.response(u, served) }
func (w *window) Committed(u string)                      { w.b.committed(u) }
func (w *window) Shortcut(id string) {
	w.lastGesture = w.b.now()
	w.b.signal("shortcut", id)
}
func (w *window) StatusActivated(token string) { w.showWindow(token) }

func (w *window) NotificationClicked(tag, token string) {
	w.showWindow(token)
	w.b.signal("notification", tag)
}

func (w *window) StatusPicked(id string) {
	switch id {
	case "status-open":
		w.showWindow("")
	case "status-quit":
		w.quit()
	default:
		if rest, ok := strings.CutPrefix(id, "status:"); ok {
			w.lastGesture = w.b.now()
			w.b.signal("menu-bar", rest)
		}
	}
}

func (w *window) consumeGesture() bool {
	if w.lastGesture.IsZero() || w.b.now().Sub(w.lastGesture) >= 2*time.Second {
		return false
	}
	w.lastGesture = time.Time{}
	return true
}

// Crashed reloads a page whose web process stopped, once. A second stop within
// a minute asks instead, so a page that crashes on load never loops.
func (w *window) Crashed() {
	now := time.Now()
	last := w.lastCrash
	w.lastCrash = now
	if last.IsZero() || now.Sub(last) >= time.Minute {
		w.reload()
		return
	}
	w.d.Alert(Alert{Title: crashedTitle(w.name), Lead: words.crashedLead, Buttons: []string{words.reload, words.close}, Destructive: -1, Cancel: 1}, func(b int) {
		if b == 0 {
			w.reload()
			return
		}
		w.closing = true
		w.finish(0)
	})
}

// Navigate applies the shared four-way navigation rule: only the app's own
// HTML file (including pushState sub-paths) and about:blank stay in the main
// frame, subframes never load a sibling on the app's origin or an unlisted
// origin in an app from elsewhere, and outside addresses open in the browser
// only after a click (asking first when an app from elsewhere clicks an
// address outside Reach).
func (w *window) Navigate(raw string, mainFrame, gesture bool) bool {
	var target *url.URL
	if raw != "" {
		if u, err := url.Parse(raw); err == nil {
			target = u
		}
	}
	switch Navigate(NavRequest{
		Origin:       w.origin,
		DocumentPath: w.docPath,
		Owner:        w.owner,
		Reach:        w.reach,
		Target:       target,
		MainFrame:    mainFrame,
		Gesture:      gesture,
	}) {
	case AllowInWindow:
		return true
	case OpenInBrowser:
		w.send(htmlfileapps.Frame{Type: "open", URL: raw})
		return false
	case AskOpenInBrowser:
		w.askOpenInBrowser(raw)
		return false
	default:
		return false
	}
}

func (w *window) askOpenInBrowser(raw string) {
	if w.askingOpen {
		return
	}
	w.askingOpen = true
	w.d.Alert(Alert{
		Title:       words.askOpenTitle,
		Lead:        askOpenLead(w.name, raw),
		Buttons:     []string{words.cancel, words.askOpenConfirm},
		Destructive: -1,
		Cancel:      0,
	}, func(button int) {
		w.askingOpen = false
		if button == 1 {
			w.send(htmlfileapps.Frame{Type: "open", URL: raw})
		}
	})
}

// reload reloads the page, or loads the HTML file itself when the page is on a
// pushState route, which the server has no file for.
func (w *window) reload() {
	if u, err := url.Parse(w.d.URL()); w.launch != "" && (err != nil || winapi.CleanDocumentPath(u.Path) != w.docPath) {
		w.d.Load(w.launch)
		return
	}
	w.d.Reload()
}

func (w *window) moved(nextPath string) {
	oldPath := w.docPath
	newPath := winapi.CleanDocumentPath(nextPath)
	w.docPath = newPath
	if rewritten, ok := winapi.RewriteDocumentURL(w.launch, w.origin, oldPath, newPath); ok {
		w.launch = rewritten
	}
	w.d.SetDocumentPath(oldPath, newPath)
}

func (w *window) isDocument(raw string) bool {
	return winapi.MatchesDocumentURL(raw, w.origin, w.docPath)
}

// Menu is a menu row or its accelerator.
func (w *window) Menu(id string) {
	if rest, ok := strings.CutPrefix(id, "page:"); ok {
		w.b.signal("menu", rest)
		return
	}
	switch id {
	case "open-in-browser":
		target := w.d.URL()
		if target == "" {
			target = w.launch
		}
		w.send(htmlfileapps.Frame{Type: "open", URL: target})
	case "show-in-folder":
		w.send(htmlfileapps.Frame{Type: "reveal"})
	case "print":
		w.d.Print()
	case "reload":
		w.readyToReload(func(ok bool) {
			if ok {
				w.reload()
			}
		})
	case "close":
		w.CloseRequested()
	case "uninstall":
		w.uninstall()
	case "quit":
		w.quit()
	case "find":
		w.d.ShowFind(true)
	case "find-next":
		w.d.FindNext(false)
	case "find-previous":
		w.d.FindNext(true)
	case "find-selection":
		w.d.Eval(`return String(window.getSelection())`, func(result string, err error) {
			var text string
			if err != nil || json.Unmarshal([]byte(result), &text) != nil || text == "" {
				return
			}
			w.d.SetFindText(text)
			w.d.ShowFind(true)
			w.d.FindNext(false)
		})
	case "zoom-in":
		w.setZoom(nextZoom(w.zoom, true))
	case "zoom-out":
		w.setZoom(nextZoom(w.zoom, false))
	case "zoom-reset":
		w.setZoom(1)
	}
}

// applyMenus gives the driver the window's menus and the page's after them.
// A page accelerator that one of the window's own uses is dropped, so Ctrl+Q
// always quits and Ctrl+W always closes.
func (w *window) applyMenus() {
	own := w.ownMenus()
	taken := map[accelKey]bool{}
	for _, m := range own {
		for _, it := range m.Items {
			if k, ok := keyOf(it.Accelerator); ok {
				taken[k] = true
			}
		}
	}
	menus := own
	for _, m := range w.b.powers.pageMenus {
		page := Menu{Label: m.Label}
		for _, it := range m.Items {
			if k, ok := keyOf(it.Accelerator); ok && taken[k] {
				it.Accelerator = ""
			}
			page.Items = append(page.Items, it)
		}
		menus = append(menus, page)
	}
	w.d.SetMenus(menus)
}

// accelKey is an accelerator as Windows and Linux press it: Cmd and Ctrl are
// both the Control key there.
type accelKey struct {
	ctrl, alt, shift bool
	key              string
}

func keyOf(text string) (accelKey, bool) {
	if text == "" {
		return accelKey{}, false
	}
	a, ok := htmlfileapps.ParseAccelerator(text)
	if !ok {
		return accelKey{}, false
	}
	return accelKey{a.Ctrl || a.Cmd, a.Alt, a.Shift, a.Key}, true
}

func (w *window) ownMenus() []Menu {
	return []Menu{
		{Label: words.fileMenu, Items: []MenuItem{
			{ID: "open-in-browser", Label: words.openInBrowser},
			{ID: "show-in-folder", Label: words.showInFolder},
			{Separator: true},
			{ID: "print", Label: words.print, Accelerator: "CmdOrCtrl+P"},
			{Separator: true},
			{ID: "close", Label: words.close, Accelerator: "CmdOrCtrl+W"},
			{Separator: true},
			{ID: "uninstall", Label: uninstallMenu(w.name)},
			{Separator: true},
			{ID: "quit", Label: quitApp(w.name), Accelerator: "CmdOrCtrl+Q"},
		}},
		{Label: words.editMenu, Items: []MenuItem{
			{Label: words.undo, Accelerator: "CmdOrCtrl+Z", Edit: "Undo"},
			{Label: words.redo, Accelerator: "CmdOrCtrl+Shift+Z", Edit: "Redo"},
			{Separator: true},
			{Label: words.cut, Accelerator: "CmdOrCtrl+X", Edit: "Cut"},
			{Label: words.copy, Accelerator: "CmdOrCtrl+C", Edit: "Copy"},
			{Label: words.paste, Accelerator: "CmdOrCtrl+V", Edit: "Paste"},
			{Label: words.selectAll, Accelerator: "CmdOrCtrl+A", Edit: "SelectAll"},
			{Separator: true},
			{ID: "find", Label: words.findShow, Accelerator: "CmdOrCtrl+F"},
			{ID: "find-next", Label: words.findNext, Accelerator: "CmdOrCtrl+G"},
			{ID: "find-previous", Label: words.findPrevious, Accelerator: "CmdOrCtrl+Shift+G"},
			{ID: "find-selection", Label: words.findUseSelection, Accelerator: "CmdOrCtrl+E"},
		}},
		{Label: words.viewMenu, Items: []MenuItem{
			{ID: "zoom-reset", Label: words.actualSize, Accelerator: "CmdOrCtrl+0"},
			{ID: "zoom-in", Label: words.zoomIn, Accelerator: "CmdOrCtrl+="},
			{ID: "zoom-in", Accelerator: "CmdOrCtrl+Shift+=", Hidden: true},
			{ID: "zoom-out", Label: words.zoomOut, Accelerator: "CmdOrCtrl+-"},
			{Separator: true},
			{ID: "reload", Label: words.reload, Accelerator: "CmdOrCtrl+R"},
		}},
	}
}
