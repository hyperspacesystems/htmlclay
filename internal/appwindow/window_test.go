package appwindow

import (
	"bufio"
	"encoding/json"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/panphora/htmlclay/internal/appwindow/winapi"
	"github.com/panphora/htmlclay/internal/htmlfileapps"
)

// fakeDriver records what the controller asked for. Post runs at once, so a
// test runs on one goroutine.
type fakeDriver struct {
	mu             sync.Mutex
	url            string
	opened         *Spec
	shown          []string
	hidden         int
	reloads        int
	quit           *int
	alerts         []Alert
	answers        []func(int)
	picks          []Pick
	pickPath       string
	evalOut        string
	evalErr        error
	evalHangs      bool
	title          string
	bounds         Rect
	status         *StatusItem
	menus          []Menu
	lacks          map[string]bool
	delivered      []string
	shortcuts      map[string]bool
	onTop          bool
	inactive       bool
	attention      int
	deletedProfile int
	deleteBeforeQ  bool
	barText        string
	barButton      string
	barPressed     func()

	timers           []*fakeTimer
	question         *Question
	questionShows    int
	questionCloses   int
	questionFail     bool
	onQuestionTyped  func(string)
	onQuestionActive func(bool)
	onQuestionAnswer func(string, string)
	evalScripts      []string
}

type fakeTimer struct {
	delay     time.Duration
	fn        func()
	cancelled bool
	fired     bool
}

func newFake() *fakeDriver {
	return &fakeDriver{evalOut: "true", bounds: Rect{Width: 800, Height: 600}, lacks: map[string]bool{}, shortcuts: map[string]bool{}}
}

func (f *fakeDriver) Post(fn func()) { fn() }
func (f *fakeDriver) After(delay time.Duration, fn func()) func() {
	ft := &fakeTimer{delay: delay, fn: fn}
	f.timers = append(f.timers, ft)
	return func() { ft.cancelled = true }
}
func (f *fakeDriver) Run() int { return 0 }

// fireWatch runs the pending Hyperclay Desktop watch timers once, as two seconds passing would.
func (f *fakeDriver) fireWatch() {
	pending := append([]*fakeTimer(nil), f.timers...)
	for _, ft := range pending {
		if ft.delay == hostWatchEvery && !ft.cancelled && !ft.fired {
			ft.fired = true
			ft.fn()
		}
	}
}

func (f *fakeDriver) Quit(code int)                { f.quit = &code }
func (f *fakeDriver) Open(s Spec, ev Events) error { f.opened = &s; f.url = s.URL; return nil }
func (f *fakeDriver) Show(token string)            { f.shown = append(f.shown, token) }
func (f *fakeDriver) Hide()                        { f.hidden++ }
func (f *fakeDriver) Visible() bool                { return true }
func (f *fakeDriver) Active() bool                 { return !f.inactive }
func (f *fakeDriver) RequestAttention()            { f.attention++ }
func (f *fakeDriver) Load(u string)                { f.url = u }
func (f *fakeDriver) Reload()                      { f.reloads++ }
func (f *fakeDriver) URL() string                  { return f.url }
func (f *fakeDriver) SetDocumentPath(oldPath, newPath string) {
	origin := ""
	if f.opened != nil {
		origin = f.opened.Origin
	}
	if u, ok := winapi.RewriteDocumentURL(f.url, origin, oldPath, newPath); ok {
		f.url = u
	}
}
func (f *fakeDriver) Eval(s string, done func(string, error)) {
	f.evalScripts = append(f.evalScripts, s)
	if !f.evalHangs {
		done(f.evalOut, f.evalErr)
	}
}
func (f *fakeDriver) Deliver(d string)  { f.delivered = append(f.delivered, d) }
func (f *fakeDriver) SetTitle(t string) { f.title = t }
func (f *fakeDriver) Bounds() Rect      { return f.bounds }
func (f *fakeDriver) SetBounds(r Rect)  { f.bounds = r }
func (f *fakeDriver) SetZoom(z float64) {}
func (f *fakeDriver) Print()            {}
func (f *fakeDriver) ShowHostBar(text, button string, pressed func()) {
	f.barText, f.barButton, f.barPressed = text, button, pressed
}
func (f *fakeDriver) HideHostBar()       { f.barText, f.barButton, f.barPressed = "", "", nil }
func (f *fakeDriver) ShowFind(bool)      {}
func (f *fakeDriver) SetFindText(string) {}
func (f *fakeDriver) FindNext(bool)      {}
func (f *fakeDriver) SetMenus(m []Menu)  { f.menus = m }
func (f *fakeDriver) Alert(a Alert, done func(int)) {
	f.alerts = append(f.alerts, a)
	f.answers = append(f.answers, done)
}
func (f *fakeDriver) ShowQuestion(q Question, onTyped func(string), onActivate func(bool), answer func(string, string)) bool {
	if f.questionFail {
		return false
	}
	cp := q
	cp.Buttons = append([]QuestionButton(nil), q.Buttons...)
	cp.Lines = append([]string(nil), q.Lines...)
	cp.Changes = append([]string(nil), q.Changes...)
	f.question = &cp
	f.questionShows++
	f.onQuestionTyped = onTyped
	f.onQuestionActive = onActivate
	f.onQuestionAnswer = answer
	return true
}
func (f *fakeDriver) SetQuestionButtons(buttons []QuestionButton) {
	if f.question != nil {
		f.question.Buttons = append([]QuestionButton(nil), buttons...)
	}
}
func (f *fakeDriver) CloseQuestion() {
	f.question = nil
	f.questionCloses++
	f.onQuestionTyped = nil
	f.onQuestionActive = nil
	f.onQuestionAnswer = nil
}
func (f *fakeDriver) fireTimers() {
	pending := append([]*fakeTimer(nil), f.timers...)
	for _, ft := range pending {
		if !ft.cancelled && !ft.fired {
			ft.fired = true
			ft.fn()
		}
	}
}
func (f *fakeDriver) Pick(p Pick, done func(string))       { f.picks = append(f.picks, p); done(f.pickPath) }
func (f *fakeDriver) SetBadge(string)                      {}
func (f *fakeDriver) Close()                               {}
func (f *fakeDriver) Notify(Notification) (string, string) { return "", "" }
func (f *fakeDriver) WriteClipboard(string)                {}
func (f *fakeDriver) ReadClipboard(done func(string))      { done("clip") }
func (f *fakeDriver) RegisterShortcut(id string, a htmlfileapps.Accelerator) (string, string) {
	f.shortcuts[id] = true
	return "", ""
}
func (f *fakeDriver) UnregisterShortcut(id string) { delete(f.shortcuts, id) }
func (f *fakeDriver) SetAlwaysOnTop(on bool)       { f.onTop = on }
func (f *fakeDriver) SetStatusItem(s *StatusItem)  { f.status = s }
func (f *fakeDriver) DeleteProfile() {
	f.deletedProfile++
	if f.quit == nil {
		f.deleteBeforeQ = true
	}
}
func (f *fakeDriver) Lacks(p string) bool { return f.lacks[p] }

// answer clicks button on the oldest open alert.
func (f *fakeDriver) answer(t *testing.T, button int) {
	t.Helper()
	if len(f.answers) == 0 {
		t.Fatal("no alert is open")
	}
	done := f.answers[0]
	f.answers, f.alerts = f.answers[1:], f.alerts[1:]
	done(button)
}

// rig is a window with a fake driver; frames is every line the window sent.
type rig struct {
	t      *testing.T
	d      *fakeDriver
	w      *window
	mu     sync.Mutex
	frames []htmlfileapps.Frame
}

type frameSink struct{ r *rig }

func (s frameSink) Write(p []byte) (int, error) {
	for _, line := range strings.Split(strings.TrimSpace(string(p)), "\n") {
		var f htmlfileapps.Frame
		if json.Unmarshal([]byte(line), &f) == nil {
			s.r.mu.Lock()
			s.r.frames = append(s.r.frames, f)
			s.r.mu.Unlock()
		}
	}
	return len(p), nil
}

const docURL = "http://htmlclay1.localhost:1212/notes.htmlclay"

func newRig(t *testing.T) *rig {
	t.Helper()
	t.Setenv("XDG_DATA_HOME", t.TempDir())
	t.Setenv("XDG_CACHE_HOME", t.TempDir())
	r := &rig{t: t, d: newFake()}
	r.w = newWindow(htmlfileapps.NewID(), t.TempDir(), r.d, &link{r: bufio.NewReader(strings.NewReader("")), out: frameSink{r}}, nil)
	return r
}

// launch answers the hello with a launch and commits the first load.
func (r *rig) launch() {
	r.w.heard(&hostLine{Frame: htmlfileapps.Frame{Type: "launch", URL: docURL, Path: "/home/sam/notes.htmlclay"}, Origin: "http://htmlclay1.localhost:1212", Title: "Notes"})
	r.w.Response(docURL, "n1")
	r.w.Committed(docURL)
}

func (r *rig) sent() []htmlfileapps.Frame {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]htmlfileapps.Frame(nil), r.frames...)
}

func (r *rig) last() htmlfileapps.Frame {
	r.t.Helper()
	all := r.sent()
	if len(all) == 0 {
		r.t.Fatal("the window sent nothing")
	}
	return all[len(all)-1]
}

// post sends one page call and returns what the page got, or "" while pending.
func (r *rig) post(body string) *string {
	got := new(string)
	r.w.Message(body, false, func(a string) { *got = a })
	return got
}

// A call reaches Hyperclay Desktop under its load's key, and Hyperclay Desktop's answer
// reaches the page. Bug that fails it: keying calls by the page's id alone, so
// a stale reply from the last load answers this one.
func TestACallReachesHTMLClayAndItsAnswerReachesThePage(t *testing.T) {
	r := newRig(t)
	r.launch()
	if p := r.last(); p.Type != "page" || p.ID != "1" || p.Served != "n1" {
		t.Fatalf("page frame = %+v", p)
	}
	got := r.post(`{"id":"c1","power":"ai","method":"available","args":{}}`)
	if c := r.last(); c.Type != "call" || c.ID != "1.c1" || c.Power != "ai" {
		t.Fatalf("call frame = %+v", c)
	}
	r.w.heard(&hostLine{Frame: htmlfileapps.Frame{Type: "reply", ID: "1.c1", OK: true, Value: json.RawMessage(`{"yes":1}`)}})
	if *got != `{"ok":true,"value":{"yes":1}}` {
		t.Fatalf("page got %s", *got)
	}
}

// A service power reaches Hyperclay Desktop by its service:<slug> name with up to four
// megabytes of arguments. Bug that fails it: the power shape and the one
// megabyte cap, which refuse every service call before Hyperclay Desktop sees it.
func TestAServicePowerReachesHTMLClay(t *testing.T) {
	r := newRig(t)
	r.launch()
	r.post(`{"id":"s1","power":"service:local-search","method":"describe"}`)
	if c := r.last(); c.Type != "call" || c.Power != "service:local-search" || c.Method != "describe" {
		t.Fatalf("call frame = %+v", c)
	}
	big := `{"id":"s2","power":"service:local-search","method":"invoke","args":{"x":"` + strings.Repeat("a", 2<<20) + `"}}`
	r.post(big)
	if c := r.last(); c.Type != "call" || c.Power != "service:local-search" || c.Method != "invoke" {
		t.Fatalf("big call frame = %+v", c)
	}
}

// A page at another address of the same origin gets permission_denied, and
// shapes, sizes and the in-flight limit hold. Bug that fails it: checking the
// origin and not the path, so a sibling file runs with this app's powers.
func TestTheBridgeChecksBeforeHTMLClayDoes(t *testing.T) {
	r := newRig(t)
	r.launch()
	r.d.url = "http://htmlclay1.localhost:1212/other.htmlclay"
	if got := r.post(`{"id":"a","power":"ai","method":"available"}`); !strings.Contains(*got, "permission_denied") {
		t.Fatalf("sibling got %s", *got)
	}
	r.d.url = docURL
	if got := r.post(`{"id":"bad id","power":"ai","method":"available"}`); !strings.Contains(*got, "invalid") {
		t.Fatalf("bad id got %s", *got)
	}
	big := `{"id":"b","power":"files","method":"read","args":{"x":"` + strings.Repeat("a", 1<<20) + `"}}`
	if got := r.post(big); !strings.Contains(*got, "too_large") {
		t.Fatalf("big args got %.80s", *got)
	}
	for i := 0; i < maxInFlight; i++ {
		r.post(`{"id":"q` + string(rune('a'+i)) + `","power":"ai","method":"available"}`)
	}
	if got := r.post(`{"id":"z","power":"ai","method":"available"}`); !strings.Contains(*got, "busy") {
		t.Fatalf("ninth call got %s", *got)
	}
}

// A commit with no response of its own reloads from Hyperclay Desktop, once in ten
// seconds. Bug that fails it: no time guard, so a host that never names a load
// makes the window reload forever.
func TestABackForwardCommitReloadsOnceInTenSeconds(t *testing.T) {
	r := newRig(t)
	r.launch()
	r.w.Committed(docURL)
	r.w.Committed(docURL)
	if r.d.reloads != 1 {
		t.Fatalf("reloaded %d times", r.d.reloads)
	}
}

// A power the desktop lacks answers unavailable and never reaches Hyperclay Desktop,
// so the person is never asked for it. Bug that fails it: sending the call
// first, which makes Hyperclay Desktop ask about a menu bar item GNOME cannot show.
func TestAPowerTheDesktopLacksIsUnavailable(t *testing.T) {
	r := newRig(t)
	r.launch()
	r.d.lacks["menu-bar"] = true
	before := len(r.sent())
	if got := r.post(`{"id":"u","power":"menu-bar","method":"use"}`); !strings.Contains(*got, `"unavailable"`) {
		t.Fatalf("use got %s", *got)
	}
	if len(r.sent()) != before {
		t.Fatalf("sent %+v", r.sent()[before:])
	}
}

// A native reply runs the method the window recorded: an empty title is the
// app's name and a width under 100 becomes 100. Bug that fails it: acting on
// the method Hyperclay Desktop's line names instead of the recorded one.
func TestNativeWindowMethods(t *testing.T) {
	r := newRig(t)
	r.launch()
	got := r.post(`{"id":"t","power":"app","method":"setTitle","args":{"title":"  "}}`)
	r.w.heard(&hostLine{Frame: htmlfileapps.Frame{Type: "reply", ID: "1.t", Native: true, Method: "setBounds"}})
	if r.d.title != "Notes" || *got != okText {
		t.Fatalf("title %q, page got %s", r.d.title, *got)
	}
	r.post(`{"id":"b","power":"app","method":"setBounds","args":{"width":50,"height":30000}}`)
	r.w.heard(&hostLine{Frame: htmlfileapps.Frame{Type: "reply", ID: "1.b", Native: true}})
	if r.d.bounds.Width != 100 || r.d.bounds.Height != 20000 {
		t.Fatalf("bounds %+v", r.d.bounds)
	}
}

// A refused pick says why, then shows the panel again, and the choice goes
// back to Hyperclay Desktop as a native frame. Bug that fails it: dropping the refusal.
func TestARefusedPickSaysWhyThenAsksAgain(t *testing.T) {
	r := newRig(t)
	r.launch()
	r.d.pickPath = "/home/sam/Notes"
	r.post(`{"id":"p","power":"files","method":"chooseFolder","args":{"keep":true}}`)
	r.w.heard(&hostLine{Frame: htmlfileapps.Frame{Type: "reply", ID: "1.p", Native: true, Message: "That folder holds Hyperclay Desktop's settings."}})
	if len(r.d.alerts) != 1 || !strings.Contains(r.d.alerts[0].Title, "settings") {
		t.Fatalf("alerts %+v", r.d.alerts)
	}
	r.d.answer(t, 0)
	if len(r.d.picks) != 1 || !strings.Contains(r.d.picks[0].Title, "keeps access") {
		t.Fatalf("picks %+v", r.d.picks)
	}
	if f := r.last(); f.Type != "native" || f.ID != "1.p" || string(f.Value) != `{"path":"/home/sam/Notes"}` {
		t.Fatalf("native frame %+v", f)
	}
}

// Revoking the menu bar removes the item and quits a hidden window. Bug that
// fails it: removing the item but leaving the window running with no way back.
func TestRevokingTheMenuBarQuitsAHiddenWindow(t *testing.T) {
	r := newRig(t)
	r.launch()
	r.post(`{"id":"m","power":"menu-bar","method":"set","args":{"title":"25:00","keepRunning":true}}`)
	r.w.heard(&hostLine{Frame: htmlfileapps.Frame{Type: "reply", ID: "1.m", Native: true}})
	if r.d.status == nil || len(r.d.status.Items) != 2 || r.d.status.Items[1].ID != "status-quit" {
		t.Fatalf("status %+v", r.d.status)
	}
	var ev Events = r.w
	ev.StatusPicked("status:tick")
	if len(r.d.delivered) == 0 || !strings.Contains(r.d.delivered[len(r.d.delivered)-1], `"tick"`) {
		t.Fatalf("status pick delivered %q", r.d.delivered)
	}
	r.w.CloseRequested()
	if r.d.hidden != 1 || r.d.quit != nil {
		t.Fatalf("hidden %d, quit %v", r.d.hidden, r.d.quit)
	}
	r.w.heard(&hostLine{Frame: htmlfileapps.Frame{Type: "push", Name: "revoke", Powers: []string{"menu-bar"}}})
	if r.d.status != nil || r.d.quit == nil {
		t.Fatalf("after revoke: status %+v, quit %v", r.d.status, r.d.quit)
	}
}

// Closing saves, and asks before losing what could not be saved. Bug that
// fails it: closing at once when flush answers false.
func TestClosingAsksWhenSavingFails(t *testing.T) {
	r := newRig(t)
	r.launch()
	r.d.evalOut = "false"
	r.w.CloseRequested()
	if r.d.quit != nil || len(r.d.alerts) != 1 || r.d.alerts[0].Title != words.unsavedTitle {
		t.Fatalf("quit %v, alerts %+v", r.d.quit, r.d.alerts)
	}
	r.d.answer(t, 0)
	if r.d.quit != nil {
		t.Fatal("Keep Open closed the window")
	}
	r.w.CloseRequested()
	r.d.answer(t, 1)
	if r.d.quit == nil || *r.d.quit != 0 {
		t.Fatal("Close Anyway did not close")
	}
}

// A page that never answers the save (its script context gone, found in the
// Windows VM pass) still lets the window close: after the limit the person is
// asked, as for a failed save. Bug that fails it: the save before closing with
// no limit, which left X, Alt+F4, Ctrl+W and Quit all ignored.
func TestClosingAsksWhenThePageNeverAnswersTheSave(t *testing.T) {
	r := newRig(t)
	r.launch()
	r.d.evalHangs = true
	r.w.CloseRequested()
	r.w.CloseRequested()
	if r.d.quit != nil || len(r.d.alerts) != 0 {
		t.Fatalf("before the limit: quit %v, alerts %+v", r.d.quit, r.d.alerts)
	}
	fired := false
	for _, ft := range r.d.timers {
		if ft.delay == flushLimit && !ft.cancelled && !ft.fired {
			ft.fired = true
			ft.fn()
			fired = true
		}
	}
	if !fired || len(r.d.alerts) != 1 || r.d.alerts[0].Title != words.unsavedTitle {
		t.Fatalf("after the limit: timer fired %v, alerts %+v", fired, r.d.alerts)
	}
	r.d.answer(t, 1)
	if r.d.quit == nil || *r.d.quit != 0 {
		t.Fatal("Close Anyway did not close a window whose page never answered")
	}
}

// The missing flow: Locate File sends the pick, and Hyperclay Desktop's launch opens
// the window. Bug that fails it: missingAnswer ignoring the launch.
func TestAMissingFileIsLocatedAndOpens(t *testing.T) {
	r := newRig(t)
	r.d.pickPath = "/home/sam/moved.htmlclay"
	r.w.heard(&hostLine{Frame: htmlfileapps.Frame{Type: "refuse", Code: htmlfileapps.RefuseMissing, Path: "/home/sam/notes.htmlclay"}, Title: "Notes"})
	if len(r.d.alerts) != 1 || !strings.Contains(r.d.alerts[0].Lead, "/home/sam/notes.htmlclay") {
		t.Fatalf("alerts %+v", r.d.alerts)
	}
	r.d.answer(t, 0)
	if f := r.last(); f.Type != "locate" || f.Path != "/home/sam/moved.htmlclay" {
		t.Fatalf("sent %+v", f)
	}
	r.w.heard(&hostLine{Frame: htmlfileapps.Frame{Type: "launch", URL: docURL}, Origin: "http://htmlclay1.localhost:1212", Title: "Notes"})
	if r.d.opened == nil || r.d.opened.URL != docURL {
		t.Fatalf("opened %+v", r.d.opened)
	}
}

// TestLosingHTMLClayKeepsTheWindow: when Hyperclay Desktop's pipe closes the window
// stays open with a bar, commands or not, and once Hyperclay Desktop answers it saves,
// asks the new Hyperclay Desktop to open the app and closes. Bug that fails it: the
// window closing on a crash, or handing over before Hyperclay Desktop answers.
func TestLosingHTMLClayKeepsTheWindow(t *testing.T) {
	for _, busy := range []bool{false, true} {
		r := newRig(t)
		r.launch()
		up := false
		var opened []string
		r.w.hostAnswers = func(string) bool { return up }
		r.w.openApp = func(id string) error { opened = append(opened, id); return nil }
		r.w.startHTMLClay = func() error { return nil }
		r.w.async = func(fn func()) { fn() }
		if busy {
			r.w.b.execs["x"] = true
		}
		r.w.heard(nil)
		if r.d.quit != nil || len(r.d.alerts) != 0 {
			t.Fatalf("busy %v: after the crash quit %v, alerts %+v; want the window open with a bar", busy, r.d.quit, r.d.alerts)
		}
		if r.d.barText != words.hostGoneBar || r.d.barPressed == nil {
			t.Fatalf("busy %v: bar %q, want the host bar", busy, r.d.barText)
		}
		r.d.fireWatch()
		if r.d.quit != nil || len(opened) != 0 {
			t.Fatalf("busy %v: handed over before Hyperclay Desktop answered", busy)
		}
		up = true
		r.d.fireWatch()
		if len(opened) != 1 || opened[0] != r.w.id || r.d.quit == nil || *r.d.quit != 0 || r.d.barText != "" {
			t.Fatalf("busy %v: after Hyperclay Desktop answered opened %v, quit %v, bar %q; want the app opened and this window closed", busy, opened, r.d.quit, r.d.barText)
		}
	}
}

// A page menu item may not take the window's own Ctrl+Q. Bug that fails it:
// comparing accelerator text, so "Ctrl+Q" slips past "CmdOrCtrl+Q".
func TestAPageMenuNeverTakesTheWindowsKeys(t *testing.T) {
	r := newRig(t)
	r.launch()
	r.post(`{"id":"s","power":"app","method":"setMenu","args":{"sections":[{"label":"Timer","items":[{"id":"go","label":"Go","accelerator":"Ctrl+Q"},{"id":"k","label":"K","accelerator":"Ctrl+K"}]}]}}`)
	r.w.heard(&hostLine{Frame: htmlfileapps.Frame{Type: "reply", ID: "1.s", Native: true}})
	page := r.d.menus[len(r.d.menus)-1]
	if page.Label != "Timer" || page.Items[0].Accelerator != "" || page.Items[1].Accelerator != "Ctrl+K" {
		t.Fatalf("page menu %+v", page)
	}
}

// push focus shows the window with the desktop's token. Bug that fails it:
// dropping the token, so Wayland only flashes the app instead of raising it.
func TestFocusPushShowsTheWindowWithItsToken(t *testing.T) {
	r := newRig(t)
	r.launch()
	r.w.heard(&hostLine{Frame: htmlfileapps.Frame{Type: "push", Name: "focus", Message: "tok-9"}})
	if got := r.d.shown[len(r.d.shown)-1]; got != "tok-9" {
		t.Fatalf("shown with %q", got)
	}
}

// app.focus from the background asks for attention without taking the keyboard,
// except once right after the person triggered a shortcut or status item on
// this app. Bug that fails it: treating a shortcut's focus call as a timer, so
// Quick Capture bounces in the Dock instead of coming forward.
func TestAppFocusRequestsAttentionUnlessShortcutJustFired(t *testing.T) {
	r := newRig(t)
	r.launch()
	r.d.inactive = true
	shownBefore := len(r.d.shown)

	r.post(`{"id":"f1","power":"app","method":"focus","args":{}}`)
	r.w.heard(&hostLine{Frame: htmlfileapps.Frame{Type: "reply", ID: "1.f1", Native: true}})
	if r.d.attention != 1 || len(r.d.shown) != shownBefore {
		t.Fatalf("timer focus: attention=%d shown=%d, want 1 and %d", r.d.attention, len(r.d.shown), shownBefore)
	}

	r.w.Shortcut("s1")
	r.post(`{"id":"f2","power":"app","method":"focus","args":{}}`)
	r.w.heard(&hostLine{Frame: htmlfileapps.Frame{Type: "reply", ID: "1.f2", Native: true}})
	if r.d.attention != 1 || len(r.d.shown) != shownBefore+1 {
		t.Fatalf("shortcut focus: attention=%d shown=%d, want 1 and %d", r.d.attention, len(r.d.shown), shownBefore+1)
	}

	r.post(`{"id":"f3","power":"app","method":"focus","args":{}}`)
	r.w.heard(&hostLine{Frame: htmlfileapps.Frame{Type: "reply", ID: "1.f3", Native: true}})
	if r.d.attention != 2 || len(r.d.shown) != shownBefore+1 {
		t.Fatalf("second focus without shortcut: attention=%d shown=%d, want 2 and %d", r.d.attention, len(r.d.shown), shownBefore+1)
	}
}

// The launch line's four release-path fields (owner, address, reach, windowKey)
// decode from JSON on the wire, and DisableWebRTC turns on only for apps from
// elsewhere while WindowKey passes through to the driver's Spec. Bugs that fail
// it: hostLine missing any of the four JSON fields, turning WebRTC off for
// yours, or leaving WebRTC on or WindowKey empty for elsewhere.
func TestLaunchLineDecodesOwnerAddressReachAndWindowKey(t *testing.T) {
	elsewhere := newRig(t)
	wire := `{"type":"launch","url":"http://htmlclay-fig.localhost:1212/notes.html","origin":"http://htmlclay-fig.localhost:1212","path":"/home/sam/notes.html","title":"Notes","owner":"elsewhere","address":"htmlclay-fig","reach":["https://api.example.com"],"windowKey":"0123456789abcdef0123456789abcdef"}` + "\n"
	elsewhere.w.link.r = bufio.NewReader(strings.NewReader(wire))
	elsewhere.w.link.listen(elsewhere.d.Post, elsewhere.w.heard)
	if elsewhere.d.opened == nil {
		t.Fatal("elsewhere window did not open")
	}
	if !elsewhere.d.opened.DisableWebRTC {
		t.Fatal("DisableWebRTC = false for owner elsewhere, want true")
	}
	if elsewhere.d.opened.WindowKey != "0123456789abcdef0123456789abcdef" {
		t.Fatalf("WindowKey = %q", elsewhere.d.opened.WindowKey)
	}
	if elsewhere.w.owner != "elsewhere" || elsewhere.w.address != "htmlclay-fig" || len(elsewhere.w.reach) != 1 || elsewhere.w.reach[0] != "https://api.example.com" {
		t.Fatalf("decoded owner=%q address=%q reach=%v", elsewhere.w.owner, elsewhere.w.address, elsewhere.w.reach)
	}

	yours := newRig(t)
	yoursWire := `{"type":"launch","url":"http://htmlclay-oak.localhost:1212/mine.html","origin":"http://htmlclay-oak.localhost:1212","path":"/home/sam/mine.html","title":"Mine","owner":"yours","address":"htmlclay-oak","windowKey":"fedcba9876543210fedcba9876543210"}` + "\n"
	yours.w.link.r = bufio.NewReader(strings.NewReader(yoursWire))
	yours.w.link.listen(yours.d.Post, yours.w.heard)
	if yours.d.opened == nil || yours.d.opened.DisableWebRTC {
		t.Fatalf("yours opened=%+v, want DisableWebRTC false", yours.d.opened)
	}
	if yours.d.opened.WindowKey != "fedcba9876543210fedcba9876543210" {
		t.Fatalf("yours WindowKey = %q", yours.d.opened.WindowKey)
	}
}

// An app from elsewhere opens a clicked address in Reach right away, and asks
// with a COPY prompt before opening an unlisted address, sending open only if
// the person confirms. Bugs that fail it: opening an unlisted address without
// asking, opening on Cancel, or asking even when the origin is in Reach.
func TestAskOpenInBrowserPromptsBeforeOpeningUnlistedAddress(t *testing.T) {
	r := newRig(t)
	r.w.heard(&hostLine{
		Frame:   htmlfileapps.Frame{Type: "launch", URL: docURL, Path: "/home/sam/notes.htmlclay"},
		Origin:  "http://htmlclay1.localhost:1212",
		Title:   "Notes",
		Owner:   "elsewhere",
		Reach:   []string{"https://api.example.com"},
		Address: "htmlclay1",
	})
	r.w.Response(docURL, "n1")
	r.w.Committed(docURL)

	if r.w.Navigate("https://api.example.com/docs", true, true) {
		t.Fatal("Navigate allowed an outside URL inside the window")
	}
	if len(r.d.alerts) != 0 {
		t.Fatalf("listed Reach URL raised an alert: %+v", r.d.alerts)
	}
	if f := r.last(); f.Type != "open" || f.URL != "https://api.example.com/docs" {
		t.Fatalf("listed Reach click sent %+v, want open", f)
	}

	before := len(r.sent())
	if r.w.Navigate("https://unlisted.example.com/out", true, true) {
		t.Fatal("Navigate allowed unlisted URL inside the window")
	}
	if len(r.sent()) != before {
		t.Fatal("unlisted URL sent open before the person answered")
	}
	if len(r.d.alerts) != 1 || r.d.alerts[0].Title != "Open this address in your browser?" || !strings.Contains(r.d.alerts[0].Lead, "https://unlisted.example.com/out") {
		t.Fatalf("alerts = %+v", r.d.alerts)
	}
	// A duplicate click while the alert is up does not stack a second prompt.
	r.w.Navigate("https://unlisted.example.com/second", true, true)
	if len(r.d.alerts) != 1 {
		t.Fatalf("stacked alerts = %d, want 1", len(r.d.alerts))
	}
	// Pressing Cancel (button 0) opens nothing.
	r.d.answer(t, 0)
	if len(r.sent()) != before {
		t.Fatalf("Cancel sent %+v", r.last())
	}

	// Clicking again and confirming (button 1) sends open.
	r.w.Navigate("https://unlisted.example.com/out", true, true)
	r.d.answer(t, 1)
	if f := r.last(); f.Type != "open" || f.URL != "https://unlisted.example.com/out" {
		t.Fatalf("confirm sent %+v, want open", f)
	}
}

// A page that calls history.pushState under its HTML file path stays the app's
// own document, and a moved message from Hyperclay Desktop moves the window's document
// check to the new path while keeping bridge calls working. Bugs that fail it:
// exact path equality in isDocument (breaks pushState), ignoring moved, or
// leaving the driver's URL at the old path so bridge calls fail with
// permission_denied.
func TestMovedAndPushStateKeepTheWindowDocument(t *testing.T) {
	r := newRig(t)
	wire := `{"type":"launch","url":"` + docURL + `","origin":"http://htmlclay1.localhost:1212","path":"/home/sam/notes.htmlclay","title":"Notes","owner":"yours"}` + "\n" +
		`{"type":"moved","path":"/folder/renamed.htmlclay","file":"/home/sam/folder/renamed.htmlclay"}` + "\n"
	lines := strings.Split(strings.TrimSpace(wire), "\n")

	var launchLine hostLine
	if err := json.Unmarshal([]byte(lines[0]), &launchLine); err != nil {
		t.Fatal(err)
	}
	r.w.heard(&launchLine)
	r.w.Response(docURL, "n1")
	r.w.Committed(docURL)

	// Simulate history.pushState to a sub-path of the document.
	r.d.Load("http://htmlclay1.localhost:1212/notes.htmlclay/today?tab=1#top")
	got := r.post(`{"id":"c1","power":"notifications","method":"send","args":{"title":"Hi"}}`)
	if *got != "" {
		t.Fatalf("bridge call after pushState failed immediately with %s", *got)
	}
	if f := r.last(); f.Type != "call" || f.ID != "1.c1" {
		t.Fatalf("sent %+v, want call 1.c1", f)
	}

	// Host reports the file moved while open.
	var movedLine hostLine
	if err := json.Unmarshal([]byte(lines[1]), &movedLine); err != nil {
		t.Fatal(err)
	}
	r.w.heard(&movedLine)

	if r.w.filePath != "/home/sam/folder/renamed.htmlclay" {
		t.Fatalf("filePath after moved = %q, want /home/sam/folder/renamed.htmlclay", r.w.filePath)
	}
	if r.d.URL() != "http://htmlclay1.localhost:1212/folder/renamed.htmlclay/today?tab=1#top" {
		t.Fatalf("URL after moved = %q", r.d.URL())
	}
	if !r.w.Navigate("http://htmlclay1.localhost:1212/folder/renamed.htmlclay", true, false) {
		t.Fatal("moved path was not allowed in the window")
	}
	if !r.w.Navigate("http://htmlclay1.localhost:1212/folder/renamed.htmlclay/sub", true, false) {
		t.Fatal("pushState sub-path of moved document was not allowed in the window")
	}
	if r.w.Navigate("http://htmlclay1.localhost:1212/notes.htmlclay", true, false) {
		t.Fatal("old path before moved was still allowed in the window")
	}
	got2 := r.post(`{"id":"c2","power":"notifications","method":"send","args":{"title":"Still here"}}`)
	if *got2 != "" {
		t.Fatalf("bridge call after moved failed with %s", *got2)
	}
	if f := r.last(); f.Type != "call" || f.ID != "1.c2" {
		t.Fatalf("after moved sent %+v, want call 1.c2", f)
	}

	// Reload on a pushState route loads the HTML file itself, because the
	// server has no file at the route; on the file itself it reloads.
	reloads := r.d.reloads
	r.w.reload()
	if r.d.URL() != "http://htmlclay1.localhost:1212/folder/renamed.htmlclay" || r.d.reloads != reloads {
		t.Fatalf("reload on a route: URL %q, reloads %d (was %d); want the document loaded", r.d.URL(), r.d.reloads, reloads)
	}
	r.w.reload()
	if r.d.reloads != reloads+1 {
		t.Fatalf("reload on the document: reloads %d, want %d", r.d.reloads, reloads+1)
	}

	// ReplacePathScript preserves pushState sub-routes when the filename contains
	// characters like (, ) and ' that Go's EscapedPath encodes (%28, %29, %27)
	// while browser location.pathname leaves unescaped.
	if nodePath, err := exec.LookPath("node"); err == nil {
		script := winapi.ReplacePathScript("/notes (1)'s.htmlclay", "/renamed (2)'s.htmlclay")
		harness := `let replaced = "";
const win = {
  location: { pathname: "/notes%20(1)'s.htmlclay/today/a%2Fb", search: "?tab=1", hash: "#top" },
  history: { state: { k: 1 }, replaceState(_s, _t, u) { replaced = u; } },
};
win.top = win;
globalThis.window = win;
` + script + "\nprocess.stdout.write(replaced);"
		out, err := exec.Command(nodePath, "-e", harness).CombinedOutput()
		if err != nil {
			t.Fatalf("node ReplacePathScript failed: %v (%s)", err, out)
		}
		wantReplaced := "/renamed%20%282%29%27s.htmlclay/today/a%2Fb?tab=1#top"
		if string(out) != wantReplaced {
			t.Fatalf("ReplacePathScript produced %q, want %q", out, wantReplaced)
		}
	}
}

// TestWindowsSpecAndUninstallProfileLifecycle guards W3.2's controller side:
// on Windows, a post-W3 app opens with WebViewDataDir pointing at the shared
// WebView2 folder and WebViewProfile "app-<id>", while a pre-W3 app that
// already has <appDir>/EBWebView keeps its own folder and empty profile so zero
// web storage or cookies are lost; and when Hyperclay Desktop answers "done" on
// uninstall, the window calls DeleteProfile before Quit (never on normal quit).
// Bugs that fail it: leaving WebViewProfile empty on new Windows apps, moving a
// pre-W3 app away from its existing EBWebView folder, or forgetting to call
// DeleteProfile before Quit on uninstall.
func TestWindowsSpecAndUninstallProfileLifecycle(t *testing.T) {
	localAppData := t.TempDir()
	t.Setenv("LOCALAPPDATA", localAppData)

	r := newRig(t)
	r.w.goos = "windows"
	r.launch()
	if r.d.opened == nil {
		t.Fatal("window was not opened")
	}
	wantShared := htmlfileapps.WindowsWebViewSharedDir(r.w.home)
	if r.d.opened.WebViewDataDir != wantShared || r.d.opened.WebViewProfile != "app-"+r.w.id {
		t.Fatalf("post-W3 Windows spec = (%q, %q), want (%q, %q)", r.d.opened.WebViewDataDir, r.d.opened.WebViewProfile, wantShared, "app-"+r.w.id)
	}

	// Normal quit does not delete the profile.
	r.w.heard(&hostLine{Frame: htmlfileapps.Frame{Type: "push", Name: "quit"}})
	if r.d.deletedProfile != 0 {
		t.Fatalf("normal quit called DeleteProfile %d times, want 0", r.d.deletedProfile)
	}

	// Uninstall ("done") deletes the profile before Quit.
	r2 := newRig(t)
	r2.w.goos = "windows"
	r2.launch()
	r2.w.heard(&hostLine{Frame: htmlfileapps.Frame{Type: "done"}})
	if r2.d.deletedProfile != 1 || !r2.d.deleteBeforeQ {
		t.Fatalf("done: deletedProfile=%d deleteBeforeQuit=%v, want 1 and true", r2.d.deletedProfile, r2.d.deleteBeforeQ)
	}
	if r2.d.quit == nil || *r2.d.quit != 0 {
		t.Fatalf("done quit = %v, want 0", r2.d.quit)
	}

	// Pre-W3 app with <appDir>/EBWebView keeps its own folder and empty profile.
	rLegacy := newRig(t)
	rLegacy.w.goos = "windows"
	legacyDir := htmlfileapps.WindowsAppDataDir(rLegacy.w.home, rLegacy.w.id)
	if err := os.MkdirAll(filepath.Join(legacyDir, "EBWebView", "Default"), 0o755); err != nil {
		t.Fatal(err)
	}
	rLegacy.launch()
	if rLegacy.d.opened == nil {
		t.Fatal("legacy window was not opened")
	}
	if rLegacy.d.opened.WebViewDataDir != legacyDir || rLegacy.d.opened.WebViewProfile != "" {
		t.Fatalf("legacy pre-W3 Windows spec = (%q, %q), want (%q, \"\")", rLegacy.d.opened.WebViewDataDir, rLegacy.d.opened.WebViewProfile, legacyDir)
	}
}

var _ = io.Discard
var _ = time.Second
