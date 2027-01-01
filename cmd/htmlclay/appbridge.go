package main

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"math"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/panphora/htmlclay/internal/appcore"
	"github.com/panphora/htmlclay/internal/codeset"
	"github.com/panphora/htmlclay/internal/confirm"
	"github.com/panphora/htmlclay/internal/htmlfileapps"
	"github.com/panphora/htmlclay/internal/platform"
	"github.com/panphora/htmlclay/internal/procsweep"
	"github.com/panphora/htmlclay/internal/svcrun"
)

const (
	// maxAppCalls is the most calls one window may have running. The launcher
	// allows 8 and ClayJS queues past that; this only bounds a broken launcher.
	maxAppCalls = 16
	// reloadQuietFor is the least time between two reload pushes to one window.
	reloadQuietFor = 10 * time.Second
	// workerWait is how long one file operation may take.
	workerWait = 30 * time.Second
)

// appSession is the host's side of one connected app window.
type appSession struct {
	a    *app
	id   string // the app's install id
	pid  int
	send func(htmlfileapps.Frame) bool

	mu         sync.Mutex
	load       string                       // the current load's number, from its page frame
	loaded     htmlfileapps.Loaded          // empty Hash: this load has no loaded code
	picks      map[string]htmlfileapps.Root // handle id → a folder or file picked in this load
	calls      map[string]*appCall          // frame id → running call
	natives    map[string]chan string       // frame id → the path a native panel returned
	waiters    map[string]waiter            // op id → the call relaying its results
	lastReload time.Time
	closed     bool
	// gone closes once this window's connection has closed (closedSignal).
	gone chan struct{}
	// ranCommands is set once this load sent an exec, so a new load or a revoke
	// knows whether a stop-all is worth sending.
	ranCommands bool
	// sweep and canSweep are the host's last layer for this window, once its
	// launcher has exited.
	sweep    procsweep.Sweeper
	canSweep bool
	// menuBar is the Running now id of a menu bar item this load keeps
	// running after its window closes, or "".
	menuBar string
	// smallAsks holds one smaller-power question per key and scope at a time.
	smallAsks map[string]*sync.Mutex
	// questions reports that this window draws its own native permission and
	// code questions; qSyncMu orders question/question-close pushes to this
	// window against registry changes.
	qSyncMu       sync.Mutex
	questions     bool
	sentQuestions map[string]sentQuestion
	// reopening is set while Hyperclay Desktop waits for this window to close before
	// opening the app again, so two changes at once do not open it twice.
	reopening atomic.Bool
}

type sentQuestion struct {
	revision  uint64
	attention uint64
}

type appCall struct {
	id      string
	power   string
	method  string
	run     string // Running now id, for Ask AI
	cancel  context.CancelFunc
	revoked bool
	// command is the CommandScope of the one-command answer that let a run go,
	// or "" when full access did: removing that answer stops the run.
	command string
	// in is what the gate judged a run by, to judge it again when an answer goes.
	in htmlfileapps.Input
	// label is a run's command line, for Running now and the page's running().
	label string
	// fullAccess marks an Ask AI call that only full access allows (a
	// hand-configured engine or a read by path): revoking full access stops it.
	fullAccess bool
	// reads are the picked or kept handle ids an Ask AI call reads: Revoke
	// All or removing that root stops it.
	reads []string
}

func (a *app) openAppSession(r htmlfileapps.Record, pid int, send func(htmlfileapps.Frame) bool) htmlfileapps.Session {
	s := &appSession{a: a, id: r.ID, pid: pid, send: send,
		picks: map[string]htmlfileapps.Root{}, calls: map[string]*appCall{},
		natives: map[string]chan string{}, waiters: map[string]waiter{}}
	s.sweep, s.canSweep = procsweep.ForLauncher(pid)
	a.htmlFileApps.sessions.Store(r.ID, s)
	return s
}

func (s *appSession) Frame(f htmlfileapps.Frame) {
	switch f.Type {
	case "page":
		s.page(f.ID, f.Served)
	case "call":
		s.start(f)
	case "cancel":
		s.mu.Lock()
		c := s.calls[f.ID]
		s.mu.Unlock()
		if c != nil {
			c.cancel()
		}
	case "native":
		s.native(f)
	case "worker":
		s.workerFrame(f)
	case "questions":
		s.setQuestions(f.OK)
	case "answer":
		s.answerQuestion(f)
	}
}

func (s *appSession) Close() {
	s.mu.Lock()
	wasClosed := s.closed
	s.closed = true
	s.questions = false
	s.sentQuestions = nil
	calls := s.calls
	s.calls = map[string]*appCall{}
	s.picks = map[string]htmlfileapps.Root{}
	gone := s.gone
	s.mu.Unlock()
	if gone != nil && !wasClosed {
		close(gone)
	}
	for _, c := range calls {
		c.cancel()
	}
	s.endMenuBarRun()
	s.failWorker()
	s.a.flushFileCounts(s.id)
	s.a.htmlFileApps.sessions.CompareAndDelete(s.id, s)
	if s.canSweep {
		go sweepAfterLauncher(s.pid, s.sweep)
	}
}

// closedSignal closes once the window's connection has closed, at once when it
// already has.
func (s *appSession) closedSignal() <-chan struct{} {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.gone == nil {
		s.gone = make(chan struct{})
		if s.closed {
			close(s.gone)
		}
	}
	return s.gone
}

// sweepAfterLauncher is the host's last layer: once the launcher has exited,
// nothing may stay in the coalition it led (a worker that crashed, or a
// launcher and worker both killed). It waits up to two seconds for the exit
// and does nothing while the launcher is still there. After the exit it waits
// workerStopTime more, so a live worker's own stop (SIGTERM, half a second,
// SIGKILL, its sweep) lets git remove its lock files before anything is killed.
func sweepAfterLauncher(pid int, sw procsweep.Sweeper) {
	for i := 0; i < 20; i++ {
		if !procsweep.Alive(pid) {
			time.Sleep(workerStopTime)
			sw.Sweep(nil, 2, 100*time.Millisecond)
			return
		}
		time.Sleep(100 * time.Millisecond)
	}
}

// workerStopTime outlasts the worker's stopAll: 500 ms of SIGTERM grace, then
// its three sweep passes 100 ms apart.
const workerStopTime = time.Second

// page starts a new load: the old load's calls stop, its questions close
// (their contexts end), its picks are forgotten, and the load gets the code
// its response was served with, or none.
func (s *appSession) page(load, nonce string) {
	var loaded htmlfileapps.Loaded
	ok := false
	if r, found := s.record(); found && nonce != "" {
		loaded, ok = s.a.htmlFileApps.served.Claim(nonce, canonicalPath(r.DocumentPath))
	}
	s.mu.Lock()
	old := s.calls
	s.load = load
	s.loaded = htmlfileapps.Loaded{}
	if ok {
		s.loaded = loaded
	}
	s.calls = map[string]*appCall{}
	s.picks = map[string]htmlfileapps.Root{}
	s.mu.Unlock()
	s.stopCommands("reload")
	s.endMenuBarRun()
	s.mu.Lock()
	s.ranCommands = false
	s.mu.Unlock()
	for _, c := range old {
		c.cancel()
	}
}

func (s *appSession) start(f htmlfileapps.Frame) {
	s.mu.Lock()
	if s.closed || s.load == "" || !strings.HasPrefix(f.ID, s.load+".") {
		s.mu.Unlock()
		return
	}
	if _, dup := s.calls[f.ID]; dup || len(s.calls) >= maxAppCalls {
		s.mu.Unlock()
		s.fail(f.ID, "busy")
		return
	}
	ctx, cancel := context.WithCancel(withUserStarted(context.Background(), f.User))
	c := &appCall{id: f.ID, power: f.Power, method: f.Method, cancel: cancel}
	s.calls[f.ID] = c
	s.mu.Unlock()
	go func() {
		defer func() {
			cancel()
			s.mu.Lock()
			if s.calls[c.id] == c {
				delete(s.calls, c.id)
			}
			s.mu.Unlock()
		}()
		s.dispatch(ctx, c, f)
	}()
}

func (s *appSession) dispatch(ctx context.Context, c *appCall, f htmlfileapps.Frame) {
	if f.Power != "app" && !s.a.rt.cfg.HTMLFileAppsEnabled() {
		s.failWith(c.id, "unavailable", appsOffMessage)
		return
	}
	switch f.Power {
	case "app":
		s.appCall(ctx, c, f)
	case "ai":
		s.aiCall(ctx, c, f)
	case "files":
		s.filesCall(ctx, c, f)
	case "full-access":
		s.fullAccessCall(ctx, c, f)
	case "notifications", "clipboard", "shortcuts", "menu-bar", "always-on-top":
		s.smallPowerCall(ctx, c, f)
	default:
		if strings.HasPrefix(f.Power, "service:") {
			s.serviceCall(ctx, c, f)
			return
		}
		s.fail(c.id, "unavailable")
	}
}

func (s *appSession) record() (htmlfileapps.Record, bool) { return s.a.htmlFileApps.store.Get(s.id) }

func (s *appSession) ok(id string, value any) {
	data, err := json.Marshal(value)
	if err != nil {
		s.fail(id, "io_error")
		return
	}
	s.send(htmlfileapps.Frame{Type: "reply", ID: id, OK: true, Value: data})
}

func (s *appSession) fail(id, code string) { s.failWith(id, code, appErrorMessage(code)) }

// failWith answers one call with code and its own developer sentence, or with
// the code's usual sentence when it brings none.
func (s *appSession) failWith(id, code, message string) {
	if message == "" {
		message = appErrorMessage(code)
	}
	s.send(htmlfileapps.Frame{Type: "reply", ID: id, Code: code, Message: message})
}

// stopped answers a call whose context ended: revoked when Settings took the
// power away, stopped otherwise (the page's signal, Stop, a new load).
func (s *appSession) stopped(c *appCall) {
	s.mu.Lock()
	revoked := c.revoked
	s.mu.Unlock()
	if revoked {
		s.fail(c.id, "revoked")
		return
	}
	s.fail(c.id, "stopped")
}

func (s *appSession) pushReload() {
	s.mu.Lock()
	if time.Since(s.lastReload) < reloadQuietFor {
		s.mu.Unlock()
		return
	}
	s.lastReload = time.Now()
	s.mu.Unlock()
	s.send(htmlfileapps.Frame{Type: "push", Name: "reload"})
}

func newHandleID() string {
	b := make([]byte, 16)
	rand.Read(b)
	return hex.EncodeToString(b)
}

// appsOffMessage is the developer sentence for a call refused because HTML file
// apps are turned off in Settings. The window's own facts (the free "app"
// power) still answer, so a page that stayed open can save and close.
const appsOffMessage = "HTML file apps are turned off in Hyperclay Desktop Settings, so this call was refused. It will work again once they are turned back on, so fall back cleanly."

// appErrorMessage is the developer sentence for each error code, seen in the
// browser console.
func appErrorMessage(code string) string {
	switch code {
	case "not_declared":
		return "This permission is not listed in the HTML file's app declaration, so add it there before calling this feature."
	case "dismissed":
		return "The person chose Not Now. Requests the page makes by itself are refused for one minute without asking, while a request started by a click or key press asks again."
	case "never":
		return "This permission is turned off for this HTML file app, and can only be turned back on in Hyperclay Desktop Settings."
	case "permission_denied":
		return "This call came from outside the main app window or used a restricted path, so run it in the top page on a file or folder the person picked."
	case "code_changed":
		return "The HTML file's code changed since permissions were granted, so wait for the app window to reload and try again."
	case "unpinned_script":
		return "This HTML file loads an outside script without an integrity hash, so choose Pin These Scripts in Hyperclay Desktop on your own file, or add integrity and crossorigin attributes to the script in error.url or copy it into the file."
	case "revoked":
		return "Access to this permission or folder was removed in Hyperclay Desktop Settings, so ask the person to choose or allow it again."
	case "stopped":
		return "The call was stopped by the page, by Stop in Hyperclay Desktop, or by a page reload, so start a new call if the result is still needed."
	case "busy":
		return "Too many calls are running at once or another Ask AI request is still in flight, so wait for the current call to finish before starting another."
	case "rate_limited":
		return "This HTML file app reached 60 Ask AI requests in an hour and the person did not allow more today, so wait before sending another request."
	case "no_engine":
		return "Ask AI needs Claude Code, Codex, or Gemini set up in Hyperclay Desktop Settings under AI Editing before this app can ask questions."
	case "bad_json":
		return "The AI reply was not valid JSON, so ask the model to return only raw JSON or call ask without the json option."
	case "too_large":
		return "The request, a file, or the AI reply was longer than the AI model accepts or past Hyperclay Desktop's 4 MiB limit, so send less text or ask for a shorter reply."
	case "invalid":
		return "The call's arguments or handle are invalid, so check the parameter types, lengths, and handle ID passed to ClayJS."
	case "unavailable":
		return "This feature is not available in this version of Hyperclay Desktop or on this platform, so check whether clay.use returned it or fall back cleanly."
	case "io_error":
		return "Reading or writing the file or folder failed, so check that it still exists and is writable before trying again."
	case "host_gone":
		return "The app window lost its connection to Hyperclay Desktop, so make sure Hyperclay Desktop is running and reopen the app if needed."
	case "service_not_installed":
		return "No installed background service provides that name, so install one from its HTML file or check the name in the declaration."
	case "unknown_op":
		return "The service does not provide that op, so call the name its declaration lists."
	case "invalid_args":
		return "The op\u0027s arguments do not match the shape the service declares for it."
	case "no_root":
		return "This files call named a folder the app was not given, or one removed in Hyperclay Desktop Settings. Ask for it again with chooseFolder."
	case "shared_folder":
		return "This HTML file is in a folder other people or programs can change (such as a sync service, git remote or shared folder), so Hyperclay Desktop refuses background services and page commands for it there."
	case "caller_untrusted":
		return "Only HTML files the person made or claimed as theirs can use background services or run commands from a browser tab, and this HTML file came from somewhere else."
	case "caller_denied":
		return "The person did not allow this HTML file to use that background service, or dismissed the question a moment ago, so the call was refused."
	case svcrun.CodeHostStopped:
		return "Hyperclay Desktop stopped before the service answered. Try again once Hyperclay Desktop is running."
	case svcrun.CodeFailed:
		return "The background service failed while answering. Check its log in Hyperclay Desktop Settings."
	case "folder_downloads":
		return "HTML files in the Downloads folder cannot use this. Move the HTML file to one of your own folders."
	}
	return ""
}

// gateOut is what check tells a caller: go on, ask the power question, or
// answer with code (reload: forget this load's picks and push a reload first).
type gateOut struct {
	step    htmlfileapps.Step
	code    string
	message string // the refusal's own sentence, when it has one
	url     string
	reload  bool
	rec     htmlfileapps.Record
	in      htmlfileapps.Input
	verdict htmlfileapps.Verdict
}

// diskCode reads path's version 2 code hash, declared powers and raw bytes, or
// empty values when the file cannot be read.
func (s *appSession) diskCode(path string) (hash string, can []string, data []byte) {
	info, err := os.Stat(path)
	if err != nil || !info.Mode().IsRegular() || info.Size() > codeset.MaxDocument {
		return "", nil, nil
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		return "", nil, nil
	}
	set, err := codeset.Of(raw)
	if err != nil || set.HashV2 == "" {
		return "", nil, nil
	}
	decl, _ := htmlfileapps.ParseDeclaration(raw)
	return set.HashV2, decl.Powers(), raw
}

// input is Decide's input for one call on this load, and current, the file's
// code now. The declaration comes from the file when it holds newer code than
// the window loaded that is your app's, or accepted: code waiting for an answer
// declares nothing yet.
func (s *appSession) input(rec htmlfileapps.Record, key, scope string) (in htmlfileapps.Input, current string) {
	s.mu.Lock()
	loaded := s.loaded
	s.mu.Unlock()
	in = htmlfileapps.Input{
		Rec:      rec,
		Power:    key,
		Scope:    scope,
		Rows:     s.a.htmlFileApps.grants.Rows(rec.ID),
		Declared: loaded.Can,
		Unpinned: loaded.Unpinned,
		Code:     loaded.Hash,
		Shared:   s.a.sharedOn(rec.DocumentPath),
		Danger:   s.a.dangerOn(),
	}
	current, diskCan, _ := s.diskCode(rec.DocumentPath)
	if current != "" && (!in.Checked() || slices.Contains(rec.Code.Accepted, current)) {
		if !slices.Contains(loaded.Can, "full-access") {
			diskCan = slices.DeleteFunc(slices.Clone(diskCan), func(p string) bool { return p == "full-access" })
		}
		in.Declared = diskCan
	}
	return in, current
}

// noteDiskCode records code found in the app's file that Hyperclay Desktop never heard
// written, as an outside edit: on your app it is the person's edit, and on an
// app whose code already waits it only moves what waits.
func (s *appSession) noteDiskCode(rec htmlfileapps.Record, code string) {
	mark, _ := platform.MarkDigest(rec.DocumentPath)
	_ = s.a.htmlFileApps.store.OutsideEdit(rec.ID, code, mark, reachOfFile(rec, code), s.a.sharedOn(rec.DocumentPath))
}

// check runs Judge for one call and asks the code-change question when Judge
// says so. It loops because an answer changes the rows or the record, and the
// file can change while a question is open; three rounds is plenty for a person.
func (s *appSession) check(ctx context.Context, key, scope string) gateOut {
	return s.checkCommand(ctx, key, scope, nil)
}

// checkCommand is check for a full-access call that runs one exact command
// line, which an answer about that command alone may cover.
func (s *appSession) checkCommand(ctx context.Context, key, scope string, run *runCall) gateOut {
	for round := 0; round < 3; round++ {
		rec, ok := s.record()
		if !ok {
			return gateOut{step: htmlfileapps.StepRefuse, code: "revoked"}
		}
		in, current := s.input(rec, key, scope)
		if run != nil {
			in.Command, in.AnyOnly = run.judged()
			in.Dir = run.dir
		}
		if rec.Owner == htmlfileapps.OwnerYours && current != "" && !slices.Contains(rec.Code.Accepted, current) {
			s.noteDiskCode(rec, current)
			if updated, ok := s.record(); ok {
				rec, in.Rec = updated, updated
			}
		}
		g := htmlfileapps.Judge(in, current)
		switch g.Step {
		case htmlfileapps.StepGo:
			return gateOut{step: htmlfileapps.StepGo, rec: rec, in: in, verdict: g.Verdict}
		case htmlfileapps.StepAskPower:
			return gateOut{step: htmlfileapps.StepAskPower, rec: rec, in: in, verdict: g.Verdict}
		case htmlfileapps.StepReload:
			return gateOut{step: htmlfileapps.StepReload, code: "code_changed", reload: true}
		case htmlfileapps.StepRefuse:
			return gateOut{step: htmlfileapps.StepRefuse, code: g.Code, url: g.Verdict.URL, reload: g.Code == "code_changed" && in.Code == ""}
		case htmlfileapps.StepAskCodeChange:
			out, again := s.codeChange(ctx, rec, in, g)
			if !again {
				return out
			}
		}
	}
	return gateOut{step: htmlfileapps.StepRefuse, code: "code_changed", reload: true}
}

// refuse answers a call check did not let through. A call whose context
// ended while it waited answers stopped (or revoked), never dismissed.
func (s *appSession) refuse(ctx context.Context, c *appCall, out gateOut) {
	if ctx.Err() != nil {
		s.stopped(c)
		return
	}
	if out.reload {
		s.mu.Lock()
		s.picks = map[string]htmlfileapps.Root{}
		s.mu.Unlock()
		s.pushReload()
	}
	if out.message == "" {
		out.message = appErrorMessage(out.code)
	}
	s.send(htmlfileapps.Frame{Type: "reply", ID: c.id, Code: out.code, Message: out.message, URL: out.url})
}

// waitingCode is the code the code-change question is about: Pending, or else
// the code the window loaded.
func waitingCode(rec htmlfileapps.Record, loaded string) string {
	if rec.Code.Pending != "" {
		return rec.Code.Pending
	}
	return loaded
}

// codeChange asks one one-click question with no "Never" about the code that
// waits, and Allow accepts exactly that code. again is true when check should
// run Judge once more (after Allow on a fresh load, or when the code that
// waits changed meanwhile).
func (s *appSession) codeChange(ctx context.Context, rec htmlfileapps.Record, in htmlfileapps.Input, g htmlfileapps.Gate) (out gateOut, again bool) {
	d := s.a.htmlFileApps
	if !userStarted(ctx) && d.isQuiet(rec.ID, "code-change") {
		return gateOut{step: htmlfileapps.StepRefuse, code: "dismissed"}, false
	}
	target := waitingCode(rec, in.Code)
	current, diskCan, data := s.diskCode(rec.DocumentPath)
	if data == nil || current != target {
		if rec.Code.Pending == "" {
			return gateOut{step: htmlfileapps.StepRefuse, code: "code_changed", reload: true}, false
		}
		if current != "" {
			s.noteDiskCode(rec, current)
		}
		return gateOut{}, true
	}
	after, err := htmlfileapps.TakeSnapshot(data, target, diskCan)
	if err != nil {
		return gateOut{step: htmlfileapps.StepRefuse, code: "io_error"}, false
	}
	before, have := htmlfileapps.LoadPriorSnapshot(s.a.rt.configDir, rec.ID, g.Prior, rec.Code.Accepted)
	change := htmlfileapps.Compare(before, have, after, htmlfileapps.HeldPowers(in.Rows))
	reach := appReach(rec.Owner, data)
	q := confirm.Ask{
		Kind:       appcore.RequestAppCodeChange,
		Scope:      "code-change",
		Origin:     ownerOrigin(rec.Owner),
		Owner:      string(rec.Owner),
		Loads:      scriptHosts(in.Unpinned),
		Addresses:  addedOrigins(reach, rec.Code.Reach),
		CodeChange: &change,
		Answers:    []string{"deny", "allow"},
	}
	if g.Stale {
		// The window may be running the new code already, so what acts outside
		// the window stops now: commands, global shortcuts, the menu bar item
		// and the floating level.
		s.stopCommands("code-change")
		s.dropOutsideWindow()
	}
	choice, _ := s.ask(ctx, rec, q)
	recNow, ok := s.record()
	if !ok {
		return gateOut{step: htmlfileapps.StepRefuse, code: "revoked"}, false
	}
	s.mu.Lock()
	loadedNow := s.loaded.Hash
	s.mu.Unlock()
	nowHash, _, _ := s.diskCode(recNow.DocumentPath)
	if waitingCode(recNow, loadedNow) != target || nowHash != target || recNow.Owner != rec.Owner {
		if recNow.Code.Pending != "" && nowHash != "" && nowHash != recNow.Code.Pending {
			s.noteDiskCode(recNow, nowHash)
		}
		return gateOut{}, true
	}
	if choice != "allow" {
		return gateOut{step: htmlfileapps.StepRefuse, code: "dismissed"}, false
	}
	mark, _ := platform.MarkDigest(recNow.DocumentPath)
	if err := d.store.AcceptCode(recNow.ID, target, mark, reach); err != nil {
		return gateOut{step: htmlfileapps.StepRefuse, code: "io_error"}, false
	}
	s.a.reconcileHeadlessService(recNow, recNow.DocumentPath, data)
	s.a.saveSnapshot(recNow.ID, after)
	s.a.logApp(recNow.ID, htmlfileapps.Activity{Kind: "code-change", Code: target})
	s.a.changed()
	if g.Stale {
		return gateOut{step: htmlfileapps.StepReload, code: "code_changed", reload: true}, false
	}
	return gateOut{}, true
}

// ask shows one question for this app and waits. One question per app is
// open at a time; a call whose context ends while it waits gives up, and
// confirm closes a question nobody waits on any more. Not Now (or closing the
// window) keeps that key quiet for a minute. still, when given, runs once this
// call's turn comes: a question it says is no longer needed is not shown, and
// ask returns "".
func (s *appSession) ask(ctx context.Context, rec htmlfileapps.Record, q confirm.Ask, still ...func() bool) (choice, text string) {
	d := s.a.htmlFileApps
	sem := d.askSem(rec.ID)
	select {
	case sem <- struct{}{}:
	case <-ctx.Done():
		return "deny", ""
	}
	defer func() { <-sem }()
	for _, needed := range still {
		if !needed() {
			return "", ""
		}
	}
	if !userStarted(ctx) && d.isQuiet(rec.ID, q.Scope) {
		return "deny", ""
	}
	q.Document, q.Program, q.Detail = rec.DocumentPath, rec.ID, rec.Name
	if q.Answers == nil {
		q.Answers = appcore.AnswersFor(q.Kind)
	}
	q.Raise = true
	presenter := s.a.registry()
	reply, err := presenter.Ask(ctx, q)
	if err != nil {
		return "deny", ""
	}
	presenter.Close(reply.ID)
	switch reply.Choice {
	case "allow", "allow-follow", "allow-file", anyCommand, "never", "fix-scripts":
		return reply.Choice, reply.Text
	}
	d.quietFor(rec.ID, q.Scope, pageAskQuietFor)
	return "deny", ""
}

func (d *htmlFileAppsHost) answerSem(appID string) chan struct{} {
	d.answerMu.Lock()
	defer d.answerMu.Unlock()
	if d.answerSems == nil {
		d.answerSems = map[string]chan struct{}{}
	}
	sem, ok := d.answerSems[appID]
	if !ok {
		sem = make(chan struct{}, 1)
		d.answerSems[appID] = sem
	}
	return sem
}

func (d *htmlFileAppsHost) askSem(appID string) chan struct{} {
	d.askMu.Lock()
	defer d.askMu.Unlock()
	if d.askSems == nil {
		d.askSems = map[string]chan struct{}{}
	}
	sem, ok := d.askSems[appID]
	if !ok {
		sem = make(chan struct{}, 1)
		d.askSems[appID] = sem
	}
	return sem
}

// userStartedKey marks a call the person started with a click or a key press
// (Frame.User). Such a call asks again inside the quiet minute: the minute
// applies only to requests the page makes by itself (David, 2026-12-02).
type userStartedKey struct{}

func withUserStarted(ctx context.Context, on bool) context.Context {
	if !on {
		return ctx
	}
	return context.WithValue(ctx, userStartedKey{}, true)
}

func userStarted(ctx context.Context) bool {
	on, _ := ctx.Value(userStartedKey{}).(bool)
	return on
}

func (d *htmlFileAppsHost) isQuiet(appID, key string) bool {
	d.quietMu.Lock()
	defer d.quietMu.Unlock()
	return time.Now().Before(d.quiet[appID+"\x00"+key])
}

func (d *htmlFileAppsHost) quietFor(appID, key string, dur time.Duration) {
	d.quietMu.Lock()
	defer d.quietMu.Unlock()
	if d.quiet == nil {
		d.quiet = map[string]time.Time{}
	}
	d.quiet[appID+"\x00"+key] = time.Now().Add(dur)
}

// scriptHosts are the hosts of the loaded code's unpinned outside scripts,
// for the questions' "loads code from" sentence. A relative script has none.
func scriptHosts(unpinned []string) []string {
	var hosts []string
	for _, u := range unpinned {
		if p, err := url.Parse(u); err == nil && p.Hostname() != "" && !slices.Contains(hosts, p.Hostname()) {
			hosts = append(hosts, p.Hostname())
		}
	}
	return hosts
}

// appCall answers the free "app" power: the window's own facts, its title,
// bounds, badge and focus. None of it reaches the disk, so nothing is asked.
func (s *appSession) appCall(ctx context.Context, c *appCall, f htmlfileapps.Frame) {
	switch f.Method {
	case "use":
		s.use(c, "app")
	case "readDocument":
		s.readDocument(c)
	case "setTitle", "getBounds", "setBounds", "setBadge", "focus":
		if code := s.windowArgs(f); code != "" {
			s.fail(c.id, code)
			return
		}
		if out := s.check(ctx, "app", ""); out.step != htmlfileapps.StepGo {
			s.refuse(ctx, c, out)
			return
		}
		s.send(htmlfileapps.Frame{Type: "reply", ID: c.id, OK: true, Native: true})
	case "setMenu":
		if !setMenuOK(f.Args) {
			s.failWith(c.id, "invalid", menuTooBigMessage(runtime.GOOS))
			return
		}
		if out := s.check(ctx, "app", ""); out.step != htmlfileapps.StepGo {
			s.refuse(ctx, c, out)
			return
		}
		s.send(htmlfileapps.Frame{Type: "reply", ID: c.id, OK: true, Native: true})
	default:
		s.fail(c.id, "invalid")
	}
}

// windowArgs checks the arguments of a window step before the launcher acts on
// them. The launcher checks again; this refuses what no window may name.
func (s *appSession) windowArgs(f htmlfileapps.Frame) string {
	var args struct {
		Title  *string  `json:"title"`
		Text   *string  `json:"text"`
		X      *float64 `json:"x"`
		Y      *float64 `json:"y"`
		Width  *float64 `json:"width"`
		Height *float64 `json:"height"`
	}
	if len(f.Args) > 0 && string(f.Args) != "null" && json.Unmarshal(f.Args, &args) != nil {
		return "invalid"
	}
	finite := func(v *float64) bool { return v == nil || !math.IsNaN(*v) && !math.IsInf(*v, 0) }
	switch f.Method {
	case "setTitle":
		if args.Title != nil && len(strings.TrimSpace(*args.Title)) > 200 {
			return "invalid"
		}
	case "setBadge":
		if args.Text != nil && len(*args.Text) > 8 {
			return "invalid"
		}
	case "setBounds":
		if !finite(args.X) || !finite(args.Y) || !finite(args.Width) || !finite(args.Height) {
			return "invalid"
		}
		for _, size := range []*float64{args.Width, args.Height} {
			if size != nil && (*size < 100 || *size > 20_000) {
				return "invalid"
			}
		}
	}
	return ""
}

// readDocument answers the app's own file's text. The window already loaded
// these bytes, so no power is asked for.
func (s *appSession) readDocument(c *appCall) {
	rec, ok := s.record()
	if !ok {
		s.fail(c.id, "revoked")
		return
	}
	if info, err := os.Stat(rec.DocumentPath); err != nil || info.Size() > codeset.MaxDocument {
		s.fail(c.id, "too_large")
		return
	}
	data, err := os.ReadFile(rec.DocumentPath)
	if err != nil {
		s.fail(c.id, "io_error")
		return
	}
	s.ok(c.id, string(data))
}

// use tells ClayJS whether clay.use(power) resolves: {} for yes, an error
// code (which ClayJS turns into null) for not declared, never, or no loaded code.
func (s *appSession) use(c *appCall, power string) {
	rec, ok := s.record()
	if !ok {
		s.fail(c.id, "revoked")
		return
	}
	s.mu.Lock()
	loaded := s.loaded
	s.mu.Unlock()
	if power == "app" {
		s.ok(c.id, map[string]any{"platform": appPlatform(), "document": map[string]string{
			"id":   "document",
			"name": filepath.Base(rec.DocumentPath),
		}})
		return
	}
	if loaded.Hash == "" {
		s.pushReload()
		s.fail(c.id, "code_changed")
		return
	}
	in, _ := s.input(rec, power, "")
	v := htmlfileapps.Decide(in)
	if v.Kind == htmlfileapps.Refused {
		s.send(htmlfileapps.Frame{Type: "reply", ID: c.id, Code: v.Code, Message: appErrorMessage(v.Code), URL: v.URL})
		return
	}
	if power == "full-access" {
		s.ok(c.id, fullAccessHas)
		return
	}
	s.ok(c.id, struct{}{})
}
