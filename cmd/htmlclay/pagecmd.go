package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/panphora/htmlclay/internal/appcore"
	"github.com/panphora/htmlclay/internal/appworker"
	"github.com/panphora/htmlclay/internal/clayruntime"
	"github.com/panphora/htmlclay/internal/codeset"
	"github.com/panphora/htmlclay/internal/confirm"
	"github.com/panphora/htmlclay/internal/htmlfileapps"
	"github.com/panphora/htmlclay/internal/pagecall"
	"github.com/panphora/htmlclay/internal/pagegrants"
	"github.com/panphora/htmlclay/internal/platform"
	"github.com/panphora/htmlclay/internal/runner"
	"github.com/panphora/htmlclay/internal/served"
	"github.com/panphora/htmlclay/internal/shellapi"
	"github.com/panphora/htmlclay/internal/tier"
)

const (
	// pageTailBytes is how much of each stream a run keeps for a tab that
	// comes back.
	pageTailBytes = 64 << 10
	// pageResultKeep is how long a finished run's result waits for its tab.
	pageResultKeep = 5 * time.Minute
	// pageRunsPerPage is how many commands one page may have running at once.
	pageRunsPerPage = 16
	// pageFolderScanLimit bounds how many HTML-like files the walk for
	// downloaded pages in a served folder checks, and pageFolderEntryLimit how
	// many entries of any kind it visits (build output and virtual environments
	// are large but hold few pages).
	pageFolderScanLimit  = 20000
	pageFolderEntryLimit = 500000
	// pageFolderScanKeep is how long a served folder's walk is reused.
	pageFolderScanKeep = 10 * time.Second
	// pageFolderAskMax is how many downloaded pages a folder may hold and still
	// be asked about one by one.
	pageFolderAskMax = 3
)

// COPY: Carbon's pass replaces these.
const (
	pageFolderWhyText        = "COPY: A page in this folder wants to run a command. Commands stay off for every page here while %s, which was downloaded, is in the folder. If you made this HTML file, confirm it is yours."
	pageFolderManyText       = "COPY: Commands are off in this folder while it holds %d downloaded HTML files. Move them out, or keep the page in another folder."
	pageFolderTooBigText     = "COPY: This folder is too big to check for downloaded HTML files, so its pages cannot run commands."
	pageFolderRefusedText    = "COPY: Commands are off in this folder while it holds a downloaded HTML file you did not confirm as yours."
	pageFolderCannotAskText  = "COPY: Commands are off in this folder while it holds %s, a downloaded file HTML Clay cannot ask you about. Move it out of the folder to run commands here."
	pageFolderAppText        = "COPY: Commands are off in this folder while it holds %s, an app you installed from elsewhere. Move it out of the folder to run commands here."
	pageInstalledAppText     = "COPY: This HTML file is an installed app, so it runs commands from its own window."
	pageSharedFolderText     = "Commands are off for pages in this folder while HTML Clay asks before new code here runs, because someone else can change the files. Turn that off in Settings › Folders to run commands."
	pageGrantsUnreadableText = "COPY: HTML Clay cannot read its list of pages that may run commands, so no page can run one. Move %s aside and HTML Clay starts a new list."
	pageUnpinnedText         = "COPY: This page loads %s from another site in a way HTML Clay cannot keep a copy of, so it cannot run commands. Load it with a plain script tag from an https address, or save it beside the page."
)

// pageRunID is the id a tab picks for a run, so it can listen before the run
// starts.
var pageRunID = regexp.MustCompile(`^[0-9a-f]{16}$`)

// pageScripts runs the commands of pages HTML Clay serves in a browser tab
// (page scripts P2): one worker per page with running work, the page's
// question, Running now, and the event stream each tab reads.
type pageScripts struct {
	a      *app
	grants *pagegrants.Store

	mu      sync.Mutex
	workers map[string]*pageWorker       // by page path
	runs    map[string]*pageRun          // by pageRunKey, live and recently ended
	subs    map[string]map[*pageSub]bool // by page path
	asking  map[string]chan struct{}     // one question per page (or served folder) at a time
	quiet   map[string]time.Time         // a minute of quiet after a dismissed question, by page path or folder key
	folders map[string]folderScan        // each served folder's last walk, by root
	closing bool
	done    chan struct{}  // closed at quit, once the runs' exit lines are queued, which ends every event stream
	live    sync.WaitGroup // one per run still executing
}

// folderScan is one walk of a served folder for downloaded pages.
type folderScan struct {
	files    []string
	complete bool
	at       time.Time
}

// pageRun is one command a page started.
type pageRun struct {
	id, page, pageID, name, label string
	started                       time.Time
	stopNotice                    bool
	cancel                        context.CancelFunc
	startedCh                     chan struct{} // closed once the PID is known or the run ended
	pid                           int
	tails                         [2]string // stdout, stderr: the last pageTailBytes of each
	endAs                         string    // why the run is being stopped, for its end
	ended                         bool
	endedAt                       time.Time
	result                        runReply
	failCode                      string // the run never started: not_found, or the worker's code
}

// pageSub is one tab's event stream.
type pageSub struct{ ch chan []byte }

func pageRunKey(page, id string) string { return page + "\x00" + id }

// pageCommands is the app's page commands, made on first use.
func (a *app) pageCommands() *pageScripts {
	a.pagesOnce.Do(func() {
		a.pages = &pageScripts{a: a, grants: pagegrants.Open(a.rt.configDir),
			workers: map[string]*pageWorker{}, runs: map[string]*pageRun{}, subs: map[string]map[*pageSub]bool{},
			asking: map[string]chan struct{}{}, quiet: map[string]time.Time{}, folders: map[string]folderScan{},
			done: make(chan struct{})}
	})
	return a.pages
}

// pageCall is both servers' PageCall hook.
func (a *app) pageCall(ctx context.Context, page pagecall.Ref, body []byte) (int, []byte) {
	return a.pageCommands().call(ctx, page, body)
}

// pageEvents is both servers' PageEvents hook.
func (a *app) pageEvents(ctx context.Context, page pagecall.Ref, send func([]byte) bool) {
	a.pageCommands().events(ctx, page, send)
}

// closePageCommands stops every page's commands at quit.
func (a *app) closePageCommands() { a.pageCommands().close() }

type pageCallFrame struct {
	Method string          `json:"method"`
	Args   json.RawMessage `json:"args"`
}

type pageRunArg struct {
	Run string `json:"run"`
}

func pageOK(value any) []byte {
	data, _ := json.Marshal(struct {
		OK    bool `json:"ok"`
		Value any  `json:"value"`
	}{true, value})
	return data
}

func pageFail(code, message string) []byte {
	data, _ := json.Marshal(struct {
		OK      bool   `json:"ok"`
		Code    string `json:"code"`
		Message string `json:"message,omitempty"`
	}{false, code, message})
	return data
}

// call is one call from a page's tab: use, run, kill, running or result.
func (p *pageScripts) call(ctx context.Context, page pagecall.Ref, body []byte) (int, []byte) {
	var f pageCallFrame
	if json.Unmarshal(body, &f) != nil {
		return http.StatusBadRequest, pageFail("invalid", "")
	}
	path := canonicalPath(page.Path)
	switch f.Method {
	case "use":
		if _, ok := p.a.installedAppAtPath(path); ok {
			return http.StatusOK, pageFail("invalid", pageInstalledAppText)
		}
		if p.a.sharedOn(path) {
			return http.StatusOK, pageFail("shared_folder", pageSharedFolderText)
		}
		if row, ok := p.grants.Get(path); ok && row.Answer == pagegrants.AnswerNever {
			return http.StatusOK, pageFail("never", "")
		}
		return http.StatusOK, pageOK(nil)
	case "run":
		return http.StatusOK, p.run(ctx, page, path, f.Args)
	case "kill":
		var a pageRunArg
		json.Unmarshal(f.Args, &a)
		if !p.kill(path, a.Run, "stopped") {
			return http.StatusOK, pageFail("invalid", "")
		}
		return http.StatusOK, pageOK(nil)
	case "running":
		return http.StatusOK, pageOK(p.running(path))
	case "result":
		var a pageRunArg
		json.Unmarshal(f.Args, &a)
		return http.StatusOK, p.result(path, a.Run)
	}
	return http.StatusOK, pageFail("invalid", "")
}

// run checks one run call, asks when it must, starts the command and answers
// with its run id and process ID once the command started.
func (p *pageScripts) run(ctx context.Context, page pagecall.Ref, path string, raw json.RawMessage) []byte {
	var id struct {
		ID string `json:"id"`
	}
	json.Unmarshal(raw, &id)
	if !pageRunID.MatchString(id.ID) {
		return pageFail("invalid", "")
	}
	r, ok := checkRun(raw, path)
	if !ok {
		return pageFail("invalid", "")
	}
	r.args.Stream = true
	if code, message := p.gate(ctx, page, path, commandLine(r.argv())); code != "" {
		return pageFail(code, message)
	}
	stopNotice := p.noteRun(path, r.args.Command)
	run, code := p.start(path, id.ID, r, stopNotice)
	if code != "" {
		return pageFail(code, "")
	}
	select {
	case <-run.startedCh:
	case <-ctx.Done():
	}
	p.mu.Lock()
	pid, failCode := run.pid, run.failCode
	p.mu.Unlock()
	switch failCode {
	case "":
		return pageOK(map[string]any{"run": run.id, "pid": pid})
	case appworker.CodeNotFound:
		return pageFail("invalid", commandNotFoundText())
	}
	return pageFail(failCode, "")
}

// noteRun records the program on the page's row and shows the Stop notice
// when an edited page starts a program it never ran (design 2.4).
func (p *pageScripts) noteRun(path, program string) bool {
	data, _ := os.ReadFile(path)
	code := ""
	if set, err := codeset.Of(data); err == nil {
		code = set.HashV2
	}
	notice, err := p.grants.NoteRun(path, program, code, data != nil && p.a.isServerOwnWrite(path, data))
	if err != nil {
		p.a.rt.logger.Printf("Page commands: could not note what %s ran: %v", filepath.Base(path), err)
	}
	if notice {
		p.a.notice(shellapi.Notice{
			ID:     "page-stop:" + pagegrants.IDFor(path) + ":" + program,
			Kind:   noticeFirstCommandAfterEdit,
			Name:   filepath.Base(path),
			Detail: program,
		})
	}
	return notice
}

// gate decides one run: the served folder's rule, then the page's own answer,
// asking when there is none. code is "" when the run may start.
func (p *pageScripts) gate(ctx context.Context, page pagecall.Ref, path, action string) (code, message string) {
	if err := p.grants.Err(); err != nil {
		p.a.rt.logger.Printf("Page commands: %v", err)
		return "io_error", fmt.Sprintf(pageGrantsUnreadableText, p.grants.Path())
	}
	// An installed app runs commands through its own window and grant, never
	// through a tab's (D10), on whichever route its page reached HTML Clay.
	if _, ok := p.a.installedAppAtPath(path); ok {
		return "invalid", pageInstalledAppText
	}
	// In a folder whose shared switch is on, someone else can change what runs
	// under this page's answer: the page itself, a script beside it, or a
	// sibling page that opens it and reads its token. So no page there runs
	// commands until the person turns the switch off (design 2.10).
	if p.a.sharedOn(path) {
		return "shared_folder", pageSharedFolderText
	}
	row, hasRow := p.grants.Get(path)
	if hasRow && row.Answer == pagegrants.AnswerNever {
		return "never", ""
	}
	if page.Root != "" {
		if code, message := p.folderGate(ctx, path, page.Root); code != "" {
			return code, message
		}
	}
	sem := p.askSem(path)
	select {
	case sem <- struct{}{}:
	case <-ctx.Done():
		return "dismissed", ""
	}
	defer func() { <-sem }()
	var seen tier.SeenRecord
	if store := p.a.tierStore(); store != nil {
		seen, _ = store.Seen(closedPath(path))
	}
	owner, mark, err := htmlfileapps.DecideOwner(path, seen)
	if err != nil {
		return "io_error", ""
	}
	// Read the row again: another call may have answered while this one waited.
	row, hasRow = p.grants.Get(path)
	if hasRow && row.Answer == pagegrants.AnswerNever {
		return "never", ""
	}
	if hasRow {
		if row.Mark == mark {
			return p.pinned(ctx, page, path, true)
		}
		// A new download replaced the page the person answered for.
		if _, _, err := p.grants.Delete(row.ID); err != nil {
			return "io_error", ""
		}
		p.a.changed()
	}
	p.mu.Lock()
	until := p.quiet[path]
	p.mu.Unlock()
	if time.Now().Before(until) {
		return "dismissed", ""
	}
	// A page that could never run commands is refused before it is asked
	// about, judged by its script tags alone: nothing is fetched for a page the
	// person has not allowed.
	if code, message := p.pinned(ctx, page, path, false); code != "" {
		return code, message
	}
	typed := owner == htmlfileapps.OwnerElsewhere
	q := confirm.Ask{Kind: appcore.RequestAppFullAccess, Scope: "page-commands", Power: "full-access",
		Document: path, Program: pagegrants.IDFor(path), Detail: filepath.Base(path),
		Origin: ownerOrigin(owner), Owner: string(owner), Action: action, Typed: typed,
		Answers: appcore.AnswersFor(appcore.RequestAppFullAccess), Raise: true}
	reg := p.a.registry()
	reply, err := reg.Ask(ctx, q)
	if err != nil {
		return "dismissed", ""
	}
	reg.Close(reply.ID)
	row = pagegrants.Row{Path: path, Name: filepath.Base(path), Owner: string(owner), Mark: mark,
		At: time.Now().UTC().Format(time.RFC3339)}
	switch {
	case reply.Choice == "allow" && (!typed || confirm.PhraseOK(reply.Text)):
		row.Answer, row.Typed = pagegrants.AnswerAllow, typed
	case reply.Choice == "never":
		row.Answer = pagegrants.AnswerNever
	default:
		p.mu.Lock()
		p.quiet[path] = time.Now().Add(pageAskQuietFor)
		p.mu.Unlock()
		return "dismissed", ""
	}
	if err := p.grants.Put(row); err != nil {
		p.a.rt.logger.Printf("Page commands: could not keep the answer for %s: %v", row.Name, err)
		return "io_error", ""
	}
	p.a.changed()
	if row.Answer == pagegrants.AnswerNever {
		return "never", ""
	}
	return p.pinned(ctx, page, path, true)
}

// pinned refuses a page with an outside script HTML Clay cannot keep a copy
// of, which would run with the page's commands while its site could change it
// at any time (D-P2.11). fetch keeps the copies too, for an allowed page.
func (p *pageScripts) pinned(ctx context.Context, page pagecall.Ref, path string, fetch bool) (string, string) {
	unpinned, ok := p.a.pageUnpinned(ctx, path, page.DocumentURL, fetch)
	if !ok {
		return "io_error", ""
	}
	if len(unpinned) > 0 {
		return "unpinned_script", fmt.Sprintf(pageUnpinnedText, unpinned[0])
	}
	return "", ""
}

func (p *pageScripts) askSem(path string) chan struct{} {
	p.mu.Lock()
	defer p.mu.Unlock()
	sem, ok := p.asking[path]
	if !ok {
		sem = make(chan struct{}, 1)
		p.asking[path] = sem
	}
	return sem
}

// folderGate runs the served-folder rule one question at a time per folder,
// and keeps a refused folder quiet for a minute so a page that polls does not
// raise the question again and again.
func (p *pageScripts) folderGate(ctx context.Context, path, root string) (string, string) {
	key := "folder\x00" + root
	p.mu.Lock()
	until := p.quiet[key]
	p.mu.Unlock()
	if time.Now().Before(until) {
		return "folder_downloads", pageFolderRefusedText
	}
	sem := p.askSem(key)
	select {
	case sem <- struct{}{}:
	case <-ctx.Done():
		return "dismissed", ""
	}
	defer func() { <-sem }()
	code, message, refused := p.folderRule(ctx, path, root)
	if refused {
		p.mu.Lock()
		p.quiet[key] = time.Now().Add(pageAskQuietFor)
		p.mu.Unlock()
	}
	return code, message
}

// folderRule is David's served-folder rule: while an HTML file there came from
// elsewhere and is not marked as the person's, no page there runs commands.
// Each such file other than the asking page (whose own question covers it)
// gets the This File Is Mine question with why; yes to every one lets the run
// go on. refused reports the person said no to a question, which keeps the
// folder quiet for a minute.
func (p *pageScripts) folderRule(ctx context.Context, path, root string) (code, message string, refused bool) {
	files, complete := p.downloadedPagesCached(root)
	if !complete {
		return "folder_downloads", pageFolderTooBigText, false
	}
	var others []string
	for _, f := range files {
		if canonicalPath(f) != path {
			others = append(others, f)
		}
	}
	if len(others) > pageFolderAskMax {
		return "folder_downloads", fmt.Sprintf(pageFolderManyText, len(others)), false
	}
	for _, f := range others {
		// This File Is Mine on an installed app from elsewhere would make it
		// yours and drop its network limit, which a page's command must never do
		// unseen.
		if rec, ok := p.a.installedAppAtPath(f); ok && rec.Owner != htmlfileapps.OwnerYours {
			return "folder_downloads", fmt.Sprintf(pageFolderAppText, filepath.Base(f)), false
		}
		if !p.a.claimAskable(f) {
			return "folder_downloads", fmt.Sprintf(pageFolderCannotAskText, filepath.Base(f)), false
		}
	}
	for _, f := range others {
		if !p.a.askClaimFor(ctx, f, fmt.Sprintf(pageFolderWhyText, filepath.Base(f))) {
			return "folder_downloads", pageFolderRefusedText, ctx.Err() == nil
		}
		p.mu.Lock()
		delete(p.folders, root)
		p.mu.Unlock()
	}
	return "", "", false
}

// downloadedPagesCached is downloadedPages, reusing a walk of the same folder
// from the last pageFolderScanKeep.
func (p *pageScripts) downloadedPagesCached(root string) ([]string, bool) {
	p.mu.Lock()
	scan, ok := p.folders[root]
	p.mu.Unlock()
	if ok && time.Since(scan.at) < pageFolderScanKeep {
		return scan.files, scan.complete
	}
	files, complete := p.a.downloadedPages(root)
	p.mu.Lock()
	p.folders[root] = folderScan{files: files, complete: complete, at: time.Now()}
	p.mu.Unlock()
	return files, complete
}

var errStopWalk = errors.New("stop walking")

// downloadedPages lists the HTML files under root that can run script on the
// folder's address, came from elsewhere, and nobody vouches for. complete is
// false when the folder was too big to walk.
func (a *app) downloadedPages(root string) (files []string, complete bool) {
	seen, entries := 0, 0
	err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		if path != root && (strings.HasPrefix(d.Name(), ".") || d.IsDir() && d.Name() == "node_modules") {
			if d.IsDir() {
				return filepath.SkipDir
			}
			return nil
		}
		if entries++; entries > pageFolderEntryLimit {
			return errStopWalk
		}
		if !d.Type().IsRegular() || !served.RendersAsPage(d.Name()) {
			return nil
		}
		if seen++; seen > pageFolderScanLimit {
			return errStopWalk
		}
		if !platform.Downloaded(path) {
			return nil
		}
		// A file HTML Clay cannot read (too big, or text it cannot decode)
		// still runs in a browser, so it counts as if it had code.
		if v, data := a.readTier(path); v.Tier == tier.Unknown && (v.Code != "" || data == nil) {
			files = append(files, path)
		}
		return nil
	})
	return files, !errors.Is(err, errStopWalk)
}

// start records a run and starts it on the page's worker, starting the worker
// if the page has none.
func (p *pageScripts) start(path, id string, r runCall, stopNotice bool) (*pageRun, string) {
	p.mu.Lock()
	if p.closing {
		p.mu.Unlock()
		return nil, "host_gone"
	}
	// Remove deletes the row before it stops the page's runs under p.mu, so a
	// run its gate let through either sees the row gone or is stopped.
	if row, ok := p.grants.Get(path); !ok || row.Answer != pagegrants.AnswerAllow {
		p.mu.Unlock()
		return nil, "dismissed"
	}
	if _, taken := p.runs[pageRunKey(path, id)]; taken {
		p.mu.Unlock()
		return nil, "invalid"
	}
	if p.liveLocked(path) >= pageRunsPerPage {
		p.mu.Unlock()
		return nil, "busy"
	}
	w := p.workers[path]
	if w == nil {
		var err error
		if w, err = startPageWorker(); err != nil {
			p.mu.Unlock()
			p.a.rt.logger.Printf("Page commands: could not start a worker for %s: %v", filepath.Base(path), err)
			return nil, "io_error"
		}
		p.workers[path] = w
	}
	ctx, cancel := context.WithCancel(context.Background())
	run := &pageRun{id: id, page: path, pageID: pagegrants.IDFor(path), name: filepath.Base(path),
		label: commandLine(r.argv()), started: time.Now(), stopNotice: stopNotice, cancel: cancel,
		startedCh: make(chan struct{})}
	p.runs[pageRunKey(path, id)] = run
	p.live.Add(1) // under p.mu, so close never waits before a run it let start is counted
	p.mu.Unlock()
	p.a.changed()
	go p.execute(ctx, w, run, r)
	return run, ""
}

// execute runs one command to its end, retrying once with a fresh login PATH
// when the command was not found, and tells the page's tabs how it ended.
func (p *pageScripts) execute(ctx context.Context, w *pageWorker, run *pageRun, r runCall) {
	defer p.live.Done()
	defer run.cancel()
	var once sync.Once
	started := func() { once.Do(func() { close(run.startedCh) }) }
	onPID := func(pid int) {
		p.mu.Lock()
		run.pid = pid
		p.mu.Unlock()
		started()
		p.a.rt.logger.Printf("Page commands: %s started %q (process %d)", run.name, run.label, pid)
		p.a.changed()
	}
	onChunk := func(stream string, chunk []byte) {
		text := strings.ToValidUTF8(string(chunk), "�")
		i := 0
		if stream == "stderr" {
			i = 1
		}
		p.mu.Lock()
		run.tails[i] = keepTail(run.tails[i]+text, pageTailBytes)
		p.publishLocked(run.page, pageEvent{Type: stream, Run: run.id, Data: text})
		p.mu.Unlock()
	}
	end := func() string {
		p.mu.Lock()
		defer p.mu.Unlock()
		if run.endAs != "" {
			return run.endAs
		}
		return "stopped"
	}
	e := r.op(runner.LoginEnv())
	res, ok := w.execute(ctx, e, end, onPID, onChunk)
	if ok && res.Code == appworker.CodeNotFound {
		if fresh := r.op(runner.RefreshLoginEnv()); !slices.Equal(fresh.Env, e.Env) {
			res, ok = w.execute(ctx, fresh, end, onPID, onChunk)
		}
	}
	p.mu.Lock()
	reply, failCode := runReply{End: "host-gone"}, ""
	switch {
	case !ok && run.pid == 0 && !p.closing:
		failCode = appworker.CodeIO // the worker went away before the command started
	case !ok:
		if !p.closing {
			reply.End = "stopped"
		}
	case res.Code != "" && run.pid == 0:
		failCode = res.Code // it never started
	default:
		endName := res.End
		switch endName {
		case "", "code-change", "reload":
			endName = "stopped"
		case "quit":
			endName = "host-gone"
		}
		var v appworker.ExecValue
		json.Unmarshal(res.Value, &v)
		reply = runReply{ExitCode: res.Exit, End: endName,
			Stdout: strings.ToValidUTF8(string(v.Stdout), "�"), Stderr: strings.ToValidUTF8(string(v.Stderr), "�")}
	}
	run.ended, run.endedAt, run.result, run.failCode = true, time.Now(), reply, failCode
	p.publishLocked(run.page, pageEvent{Type: "exit", Run: run.id, ExitCode: reply.ExitCode, End: reply.End, Code: failCode})
	idle := p.liveLocked(run.page) == 0 && p.workers[run.page] == w
	if idle {
		delete(p.workers, run.page)
	}
	p.pruneLocked(time.Now())
	p.mu.Unlock()
	started()
	if idle {
		go w.close("stopped")
	}
	p.a.rt.logger.Printf("Page commands: %s's %q ended (%s)", run.name, run.label, reply.End)
	p.a.changed()
}

// keepTail is the last n bytes of s, cut at a character boundary.
func keepTail(s string, n int) string {
	if len(s) <= n {
		return s
	}
	s = s[len(s)-n:]
	for i := 0; i < len(s) && i < 4; i++ {
		if s[i]&0xC0 != 0x80 {
			return s[i:]
		}
	}
	return s
}

func (p *pageScripts) liveLocked(path string) int {
	n := 0
	for _, r := range p.runs {
		if r.page == path && !r.ended {
			n++
		}
	}
	return n
}

func (p *pageScripts) pruneLocked(now time.Time) {
	for k, r := range p.runs {
		if r.ended && now.Sub(r.endedAt) > pageResultKeep {
			delete(p.runs, k)
		}
	}
}

// kill stops one of the page's runs, naming end.
func (p *pageScripts) kill(path, id, end string) bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	run := p.runs[pageRunKey(path, id)]
	if run == nil || run.ended {
		return false
	}
	run.endAs = end
	run.cancel()
	return true
}

// stop is Running now's Stop for a page run.
func (p *pageScripts) stop(pageID, id string) bool {
	p.mu.Lock()
	var path string
	for _, r := range p.runs {
		if r.pageID == pageID && r.id == id && !r.ended {
			path = r.page
		}
	}
	p.mu.Unlock()
	return path != "" && p.kill(path, id, "stopped")
}

// revoke deletes the page's answer and stops its runs.
func (p *pageScripts) revoke(pageID string) error {
	if _, _, err := p.grants.Delete(pageID); err != nil {
		return err
	}
	p.mu.Lock()
	for _, r := range p.runs {
		if r.pageID == pageID && !r.ended {
			r.endAs = "revoked"
			r.cancel()
		}
	}
	p.mu.Unlock()
	p.a.changed()
	return nil
}

type pageRunning struct {
	Run     string `json:"run"`
	Command string `json:"command"`
	Started string `json:"started"`
	PID     int    `json:"pid"`
	Stdout  string `json:"stdout"`
	Stderr  string `json:"stderr"`
}

// running lists the page's live runs, oldest first, with what each printed last.
func (p *pageScripts) running(path string) []pageRunning {
	p.mu.Lock()
	defer p.mu.Unlock()
	out := []pageRunning{}
	for _, r := range p.runs {
		if r.page == path && !r.ended {
			out = append(out, pageRunning{Run: r.id, Command: r.label, Started: r.started.UTC().Format(time.RFC3339Nano),
				PID: r.pid, Stdout: r.tails[0], Stderr: r.tails[1]})
		}
	}
	slices.SortFunc(out, func(a, b pageRunning) int { return strings.Compare(a.Started, b.Started) })
	return out
}

// result is a finished run's result, for the tab that started or reattached it.
func (p *pageScripts) result(path, id string) []byte {
	p.mu.Lock()
	defer p.mu.Unlock()
	run := p.runs[pageRunKey(path, id)]
	switch {
	case run == nil:
		return pageFail("invalid", "")
	case !run.ended:
		return pageFail("running", "")
	case run.failCode == appworker.CodeNotFound:
		return pageFail("invalid", commandNotFoundText())
	case run.failCode != "":
		return pageFail(run.failCode, "")
	}
	return pageOK(run.result)
}

// runningNow is every live page run, for Running now.
func (p *pageScripts) runningNow() []runningItem {
	p.mu.Lock()
	defer p.mu.Unlock()
	var out []runningItem
	for _, r := range p.runs {
		if !r.ended {
			out = append(out, runningItem{ID: r.id, AppID: r.pageID, AppName: r.name, Kind: "command",
				Label: r.label, Started: r.started, StopNotice: r.stopNotice})
		}
	}
	return out
}

// pageEvent is one line of a page's event stream.
type pageEvent struct {
	Type     string `json:"type"` // "hello" | "ping" | "stdout" | "stderr" | "exit" | "lagged"
	Run      string `json:"run,omitempty"`
	Data     string `json:"data,omitempty"`
	ExitCode *int   `json:"exitCode,omitempty"`
	End      string `json:"end,omitempty"`
	Code     string `json:"code,omitempty"`
}

func (e pageEvent) line() []byte {
	data, _ := json.Marshal(e)
	return data
}

// publishLocked sends one event to every tab of the page. A tab too slow to
// keep up is dropped and told it lagged; a command is never held back.
func (p *pageScripts) publishLocked(path string, e pageEvent) {
	subs := p.subs[path]
	if len(subs) == 0 {
		return
	}
	line := e.line()
	for sub := range subs {
		select {
		case sub.ch <- line:
		default:
			delete(subs, sub)
			close(sub.ch)
		}
	}
}

// events streams the page's events to one tab until the tab goes away. It
// says hello first, so the tab knows it is listening before it starts a run.
func (p *pageScripts) events(ctx context.Context, page pagecall.Ref, send func([]byte) bool) {
	path := canonicalPath(page.Path)
	sub := &pageSub{ch: make(chan []byte, 256)}
	p.mu.Lock()
	if p.subs[path] == nil {
		p.subs[path] = map[*pageSub]bool{}
	}
	p.subs[path][sub] = true
	p.mu.Unlock()
	defer func() {
		p.mu.Lock()
		if p.subs[path][sub] {
			delete(p.subs[path], sub)
		}
		if len(p.subs[path]) == 0 {
			delete(p.subs, path)
		}
		p.mu.Unlock()
	}()
	if !send(pageEvent{Type: "hello"}.line()) {
		return
	}
	ping := time.NewTicker(15 * time.Second)
	defer ping.Stop()
	for {
		select {
		case line, ok := <-sub.ch:
			if !ok {
				send(pageEvent{Type: "lagged"}.line())
				return
			}
			if !send(line) {
				return
			}
		case <-ping.C:
			if !send(pageEvent{Type: "ping"}.line()) {
				return
			}
		case <-ctx.Done():
			return
		case <-p.done:
			// Quit: send the exit lines already queued, then end.
			for {
				select {
				case line, ok := <-sub.ch:
					if !ok || !send(line) {
						return
					}
				default:
					return
				}
			}
		}
	}
}

// close stops every page's commands at quit; their runs end as host-gone.
// Once their exit lines are queued, or after closeExitWait, every event stream
// ends, so the server's shutdown need not wait for it and each tab learns at
// once how its runs ended.
func (p *pageScripts) close() {
	p.mu.Lock()
	first := !p.closing
	p.closing = true
	workers := make([]*pageWorker, 0, len(p.workers))
	for _, w := range p.workers {
		workers = append(workers, w)
	}
	p.workers = map[string]*pageWorker{}
	for _, r := range p.runs {
		if !r.ended {
			r.endAs = "quit"
		}
	}
	p.mu.Unlock()
	var wg sync.WaitGroup
	for _, w := range workers {
		wg.Add(1)
		go func() {
			defer wg.Done()
			w.close("quit")
		}()
	}
	wg.Wait()
	if !first {
		return
	}
	ended := make(chan struct{})
	go func() {
		p.live.Wait()
		close(ended)
	}()
	select {
	case <-ended:
	case <-time.After(closeExitWait):
	}
	close(p.done)
}

// closeExitWait bounds how long quit waits for runs to report their end after
// their workers are gone.
const closeExitWait = 2 * time.Second

// pageUnpinned lists the page's outside scripts HTML Clay cannot keep a copy
// of: module scripts, import maps, http addresses, and scripts that could not
// be fetched. It pins what it can first, so the page's next load runs HTML
// Clay's copies. Scripts at the page's own address are files beside it, so
// they never count. ok is false when the page could not be read.
func (a *app) pageUnpinned(ctx context.Context, path, documentURL string, fetch bool) (unpinned []string, ok bool) {
	base, err := url.Parse(documentURL)
	if err != nil || base.Host == "" {
		return nil, false
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, false
	}
	// The page is served with its ClayJS tag pointing at HTML Clay's own copy,
	// so the check reads the tag the same way (serveHtml's projectServed).
	if utf8.Valid(data) {
		if r := clayruntime.ProjectRuntimeHTML(data, clayruntime.Options{
			Releases:        clayruntime.Releases,
			SelectedVersion: clayruntime.Selected,
			DocumentURL:     documentURL,
		}); len(r.Mappings) > 0 {
			data = []byte(r.HTML)
		}
	}
	projected := htmlfileapps.ProjectOutsideScripts(data, func(rawURL string) (string, bool) {
		if _, ok := pinnableScript(rawURL, documentURL, httpsScript); !ok {
			return "", false
		}
		return htmlfileapps.AppScriptPrefix + htmlfileapps.ScriptCacheKey(rawURL) + ".js", true
	})
	if fetch {
		projected = a.pinOutsideScripts(ctx, data, documentURL, httpsScript, nil)
	}
	set, err := codeset.Of(projected)
	if err != nil {
		return nil, false
	}
	for _, src := range htmlfileapps.AppUnpinnedV2(set, documentURL) {
		u, err := base.Parse(strings.TrimSpace(src))
		if err != nil || u.Scheme != base.Scheme || u.Host != base.Host {
			unpinned = append(unpinned, src)
		}
	}
	return unpinned, true
}

// pageGrantFacts is the pages Settings lists under page commands.
func (a *app) pageGrantFacts() []appcore.PageGrant {
	out := []appcore.PageGrant{}
	for _, r := range a.pageCommands().grants.Rows() {
		out = append(out, appcore.PageGrant{ID: r.ID, Name: r.Name, Path: r.Path, Answer: r.Answer, Owner: r.Owner, Typed: r.Typed, At: r.At})
	}
	return out
}
