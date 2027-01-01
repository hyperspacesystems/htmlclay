// Package winapi is the one drawing surface an app window's controller uses.
// A Driver draws, loads and reports; it decides nothing about what the app may
// do, which the controller and Hyperclay Desktop check first. Windows and Linux build
// their own driver on it (WebView2 and WebKitGTK); this package only names the
// types, so it is pure Go and builds everywhere.
//
// Three rules the controller relies on:
//
// Alert and Pick work before Open, when there is no window yet: a missing
// HTML file and a refused launcher are answered before any web view exists.
//
// Eval's script is the body of an async function, so it may await and return a
// value; on WebKitGTK it runs through
// webkit_web_view_call_async_javascript_function, and the Windows driver wraps
// it for WebView2.
//
// Deliver never builds script text from the data except as one JSON string
// literal handed to JSON.parse.
package winapi

import (
	"time"

	"github.com/panphora/htmlclay/internal/htmlfileapps"
)

// Driver is one app window's native side.
type Driver interface {
	// Post runs fn on the UI thread, in order, and never blocks.
	Post(fn func())
	// After schedules fn on the UI thread after delay and returns a cancel
	// function that stops it if it has not yet run.
	After(delay time.Duration, fn func()) (cancel func())
	// Run runs the window until Quit and returns its exit code.
	Run() int
	// Quit ends the window with code.
	Quit(code int)
	// Open builds and shows nothing yet: it loads spec.URL and calls back into
	// ev from the UI thread. It works before any window is visible.
	Open(spec Spec, ev Events) error
	// Show brings the window forward, with the desktop's activation token when
	// there is one.
	Show(token string)
	Hide()
	// Visible reports whether the window is on screen.
	Visible() bool
	// Active reports whether the window is the one the person is using.
	Active() bool
	// RequestAttention flashes the window without taking the keyboard.
	RequestAttention()
	Load(url string)
	Reload()
	// URL is the window's current address.
	URL() string
	// SetDocumentPath updates the document URL path after Hyperclay Desktop reports moved.
	SetDocumentPath(oldPath, newPath string)
	// Eval runs script as the body of an async function and calls done with its
	// JSON answer.
	Eval(script string, done func(result string, err error))
	// Deliver dispatches a clayapp event to the top frame with detail, one JSON
	// object, as the event's detail.
	Deliver(detail string)
	SetTitle(title string)
	Bounds() Rect
	SetBounds(r Rect)
	SetZoom(z float64)
	Print()
	ShowFind(show bool)
	SetFindText(text string)
	FindNext(backwards bool)
	SetMenus(menus []Menu)
	// Alert shows a question and calls done with the button pressed.
	Alert(a Alert, done func(button int))
	// ShowHostBar shows a bar across the top of the window with text and one
	// button; pressed runs on the UI thread when the person presses it. A
	// second call replaces the text and the action.
	ShowHostBar(text, button string, pressed func())
	// HideHostBar takes the bar away.
	HideHostBar()
	// ShowQuestion opens or updates the window's modal native permission or code
	// question. onTyped runs when the typed-phrase box changes, onActivate with
	// true when the dialog becomes the active window and with false when it stops
	// being active (also right after opening when it did not get activated), and
	// answer when the person picks a choice or cancels. It returns false only when
	// the desktop cannot create the dialog at all.
	ShowQuestion(q Question, onTyped func(text string), onActivate func(active bool), answer func(choice, text string)) bool
	// SetQuestionButtons updates the enabled state of the open question's
	// buttons in place without rebuilding the dialog or disturbing focus.
	SetQuestionButtons(buttons []QuestionButton)
	// CloseQuestion closes any open question dialog without calling answer.
	CloseQuestion()
	// Pick shows a file panel and calls done with the chosen path, or "".
	Pick(p Pick, done func(path string))
	SetBadge(text string)
	Close()
	// Notify posts a notification. A non-empty code says the desktop cannot.
	Notify(n Notification) (code, message string)
	WriteClipboard(text string)
	ReadClipboard(done func(text string))
	// RegisterShortcut claims a global key combination. A non-empty code says
	// the desktop cannot.
	RegisterShortcut(id string, a htmlfileapps.Accelerator) (code, message string)
	UnregisterShortcut(id string)
	SetAlwaysOnTop(on bool)
	// SetStatusItem shows, updates or (nil) removes the menu bar item.
	SetStatusItem(s *StatusItem)
	// DeleteProfile deletes this app's shared-engine profile before an
	// uninstalling window closes; drivers without shared profiles do nothing.
	DeleteProfile()
	// Lacks reports a power this desktop cannot give at all.
	Lacks(power string) bool
}

// Events is what a driver reports to the controller.
type Events interface {
	// CloseRequested is the window's close button.
	CloseRequested()
	// Message is one clay.postMessage from the top frame; reply answers the
	// page's promise. user is the shim's mark that a click or key press started
	// the call.
	Message(body string, user bool, reply func(string))
	// Response is the main frame's response: its URL and the nonce Hyperclay Desktop
	// served it with.
	Response(url, served string)
	// Committed is a main frame commit.
	Committed(url string)
	// Shortcut is a global shortcut the person pressed.
	Shortcut(id string)
	// NotificationClicked is the person clicking a notification.
	NotificationClicked(tag, token string)
	// StatusPicked is one of the menu bar item's menu rows clicked.
	StatusPicked(id string)
	// StatusActivated is the menu bar item clicked, with the activation token.
	StatusActivated(token string)
	// Crashed is the web process stopping.
	Crashed()
	// Navigate asks whether the window may load url.
	Navigate(url string, mainFrame, gesture bool) bool
	// Menu is one of the window's own menu rows or its accelerator.
	Menu(id string)
}

// Spec is the window to build.
type Spec struct {
	ID             string
	Name           string
	URL            string
	Origin         string
	DataDir        string
	CacheDir       string
	WebViewDataDir string
	WebViewProfile string
	UserAgent      string
	Resizable      bool
	Width          int
	Height         int
	MinWidth       int
	MinHeight      int
	Zoom           float64
	DisableWebRTC  bool
	WindowKey      string
}

// Rect is a window's place and size on screen.
type Rect struct {
	X      int
	Y      int
	Width  int
	Height int
}

// MenuItem is one row of a menu. A Separator draws a line and has nothing else.
type MenuItem struct {
	ID          string
	Label       string
	Accelerator string
	// Edit is the built-in editing command the row runs (Undo, Redo, Cut, Copy,
	// Paste, SelectAll).
	Edit      string
	Separator bool
	Disabled  bool
	Checked   *bool
	Hidden    bool // the row never shows; only its accelerator works (Ctrl+Shift+= for Zoom In)
}

// Menu is one menu of the window's menu bar.
type Menu struct {
	Label string
	Items []MenuItem
}

// Alert is a question: title, an optional longer lead, and its buttons. Cancel
// is the button Escape presses, Destructive the one a driver may mark red; -1
// means none.
type Alert struct {
	Title       string
	Lead        string
	Buttons     []string
	Destructive int
	Cancel      int
}

// Pick is a file panel.
type Pick struct {
	// Kind is "folder", "file", "save" or "html".
	Kind       string
	Title      string
	Name       string
	Extensions []string
	Folder     string
}

// StatusItem is the app's menu bar item.
type StatusItem struct {
	Title   string
	Tooltip string
	Items   []MenuItem
}

// Notification is one notification.
type Notification struct {
	Title string
	Body  string
	Tag   string
}

// QuestionRole names how a native dialog styles and guards one button of a
// Question: QuestionRefuse works at once and is safe on Escape and Return;
// QuestionSecondary and QuestionPrimary wait for the arming delay when Delayed.
type QuestionRole int

const (
	QuestionRefuse QuestionRole = iota
	QuestionSecondary
	QuestionPrimary
)

// QuestionButton is one finished choice on a Question dialog. Drivers draw
// Label and Enabled and report Answer; they decide nothing about wording.
type QuestionButton struct {
	Answer     string
	Label      string
	Role       QuestionRole
	Delayed    bool
	NeedsTyped bool
	Enabled    bool
}

// Question is a finished native permission or code question ready for a
// platform driver to draw. Go builds every sentence once.
type Question struct {
	ID           string
	Revision     uint64
	WindowTitle  string
	Counter      string
	Title        string
	Lines        []string
	ShowChanges  string
	HideChanges  string
	Changes      []string
	TypedPrompt  string
	TypedPhrase  string
	CancelAnswer string
	DefaultFocus int
	// ReturnCancels is true on the dangerous questions, where Return presses
	// CancelAnswer. Elsewhere Return presses nothing.
	ReturnCancels bool
	Buttons       []QuestionButton
}
