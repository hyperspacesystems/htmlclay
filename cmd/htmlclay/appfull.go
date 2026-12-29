package main

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"maps"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/panphora/htmlclay/internal/appcore"
	"github.com/panphora/htmlclay/internal/appworker"
	"github.com/panphora/htmlclay/internal/codeset"
	"github.com/panphora/htmlclay/internal/confirm"
	"github.com/panphora/htmlclay/internal/htmlfileapps"
	"github.com/panphora/htmlclay/internal/platform"
	"github.com/panphora/htmlclay/internal/runner"
	"github.com/panphora/htmlclay/internal/shellapi"
)

// commandEnv is a full-access command's whole environment: the person's login
// environment without HTML Clay's own HTMLCLAY_* names, then the page's env on
// top, then HTMLCLAY_FILE, the calling HTML file's real path. Nothing else is
// removed: the person's own app needs their SSH agent and git settings (D18).
func commandEnv(login []string, extra map[string]string, document string) []string {
	out := make([]string, 0, len(login)+len(extra)+1)
	for _, kv := range login {
		name, _, _ := strings.Cut(kv, "=")
		if hostOwnName(name) {
			continue
		}
		if _, replaced := extra[name]; replaced {
			continue
		}
		if runtime.GOOS == "windows" && slices.ContainsFunc(slices.Collect(maps.Keys(extra)), func(own string) bool {
			return strings.EqualFold(name, own)
		}) {
			continue
		}
		out = append(out, kv)
	}
	for _, name := range slices.Sorted(maps.Keys(extra)) {
		out = append(out, name+"="+extra[name])
	}
	return append(out, callingFileEnv+"="+document)
}

// callingFileEnv is the name a command reads the calling HTML file's real path
// under. A page cannot set it, because hostOwnName refuses the name.
const callingFileEnv = "HTMLCLAY_FILE"

func hostOwnName(name string) bool { return strings.HasPrefix(strings.ToUpper(name), "HTMLCLAY_") }

const (
	maxCommandBytes = 4096
	maxArgs         = 4096
	maxArgvEnvBytes = 512 << 10
	maxStdin        = 16 << 20
	maxTimeoutMs    = 24 * 60 * 60 * 1000
	// killWait is how long a stopped command may take to report its end.
	killWait = 10 * time.Second
)

// commandNotFoundText is Carbon's sentence for a command the login PATH lacks
// (milestone 4, slot 25).
func commandNotFoundText() string {
	if runtime.GOOS == "darwin" {
		return "The command was not found on this Mac's login PATH, so install it or pass its full path."
	}
	return "The command was not found on your PATH, so install it or pass its full path."
}

var envName = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)

// fullAccessMethods are the file methods, by the worker call each makes.
var fullAccessMethods = map[string]string{
	"readText": "read", "readBytes": "read", "writeText": "write", "writeBytes": "write",
	"list": "list", "stat": "stat", "mkdir": "mkdir", "remove": "remove",
}

type runArgs struct {
	Command   string            `json:"command"`
	Args      []string          `json:"args"`
	Cwd       string            `json:"cwd"`
	Env       map[string]string `json:"env"`
	Stdin     string            `json:"stdin"`
	TimeoutMs int               `json:"timeoutMs"`
	Stream    bool              `json:"stream"`
}

// runCall is a checked run call; op builds the worker op with a login environment.
type runCall struct {
	args runArgs
	dir  string
	// document is the real path of the HTML file that asked.
	document string
	// program is the full path HTML Clay found the command at before it asked
	// (find). It is empty for an installed app, whose own worker finds it.
	program string
}

// argv is the command as the page wrote it, with ~/ written out. Running now,
// clay's running() and the log name a run this way.
func (r runCall) argv() []string { return append([]string{r.args.Command}, r.args.Args...) }

// command is the exact command line that runs, once find found the program.
func (r runCall) command() []string { return append([]string{r.program}, r.args.Args...) }

// find looks the command up as its worker would. When the cached login PATH
// lacks it, it may be newly installed, so find looks again with a fresh one if
// refresh allows it: that starts the person's login shell.
func (r *runCall) find(refresh func() bool) bool {
	env := commandEnv(runner.LoginEnv(), r.args.Env, r.document)
	path, ok := appworker.Find(r.args.Command, r.dir, env)
	if !ok && refresh() {
		path, ok = appworker.Find(r.args.Command, r.dir, commandEnv(runner.RefreshLoginEnv(), r.args.Env, r.document))
	}
	if !ok || !filepath.IsAbs(path) {
		return false
	}
	r.program = filepath.Clean(path)
	return true
}

func (r runCall) op(login []string) *appworker.ExecOp {
	argv := r.argv()
	if r.program != "" {
		argv = r.command()
	}
	return &appworker.ExecOp{Argv: argv, Dir: r.dir, Env: commandEnv(login, r.args.Env, r.document),
		Stdin: r.args.Stdin, TimeoutMs: r.args.TimeoutMs, Stream: r.args.Stream}
}

// stopCommands asks the worker to stop every command of this window and
// everything they started, and returns at once; their Done lines carry end.
// It sends nothing when this load ran no command, so it never starts a worker.
func (s *appSession) stopCommands(end string) {
	s.mu.Lock()
	ran := s.ranCommands
	s.mu.Unlock()
	if ran {
		s.sendWorker(appworker.Op{ID: newHandleID(), Op: "stop-all", Kill: &appworker.KillOp{End: end}})
	}
}

// checkRun checks a run call before any question, so the question names the
// command that will run. It opens nothing on disk: the worker enters the
// folder, as the app's own process. A command or a folder may start with ~/,
// which is the person's home folder; the arguments stay exactly as given.
func checkRun(raw json.RawMessage, documentPath, home string) (runCall, bool) {
	var a runArgs
	if json.Unmarshal(raw, &a) != nil {
		return runCall{}, false
	}
	a.Command, a.Cwd = fromHome(a.Command, home), fromHome(a.Cwd, home)
	if a.Command == "" || len(a.Command) > maxCommandBytes ||
		strings.ContainsRune(a.Command, 0) || len(a.Args) > maxArgs || len(a.Stdin) > maxStdin ||
		a.TimeoutMs < 0 || a.TimeoutMs > maxTimeoutMs {
		return runCall{}, false
	}
	size := len(a.Command)
	for _, arg := range a.Args {
		if strings.ContainsRune(arg, 0) {
			return runCall{}, false
		}
		size += len(arg) + 1
	}
	for name, value := range a.Env {
		if !envName.MatchString(name) || hostOwnName(name) || strings.ContainsRune(value, 0) {
			return runCall{}, false
		}
		size += len(name) + len(value) + 2
	}
	dir := a.Cwd
	if dir == "" {
		dir = filepath.Dir(documentPath)
	}
	if size > maxArgvEnvBytes || !filepath.IsAbs(dir) {
		return runCall{}, false
	}
	return runCall{args: a, dir: filepath.Clean(dir), document: canonicalPath(documentPath)}, true
}

// fromHome writes out a leading ~/ as the person's home folder, as a shell
// does. Another user's ~name is left alone.
func fromHome(path, home string) string {
	if home == "" || path == "" || path[0] != '~' {
		return path
	}
	if path == "~" {
		return home
	}
	if path[1] == '/' || path[1] == filepath.Separator {
		return filepath.Join(home, path[2:])
	}
	return path
}

type fileCallArgs struct {
	Path  string `json:"path"`
	Text  string `json:"text"`
	Bytes string `json:"bytes"`
}

// checkFile checks a full-access file call and builds its worker op.
func checkFile(method string, raw json.RawMessage, configDir string) (*appworker.FSOp, string) {
	call, known := fullAccessMethods[method]
	var a fileCallArgs
	if !known || json.Unmarshal(raw, &a) != nil || !filepath.IsAbs(a.Path) || len(a.Path) > 4096 || strings.ContainsRune(a.Path, 0) {
		return nil, "invalid"
	}
	op := &appworker.FSOp{Call: call, Path: filepath.Clean(a.Path), Deny: configDir, Full: true}
	switch method {
	case "writeText":
		op.Data = []byte(a.Text)
	case "writeBytes":
		data, err := base64.StdEncoding.DecodeString(a.Bytes)
		if err != nil {
			return nil, "invalid"
		}
		op.Data = data
	}
	if len(op.Data) > appworker.MaxFile {
		return nil, "too_large"
	}
	return op, ""
}

// fullAccessCall is every full-access call: the checks, the gate, then a
// command or one file operation through the worker.
func (s *appSession) fullAccessCall(ctx context.Context, c *appCall, f htmlfileapps.Frame) {
	if f.Method == "use" {
		s.use(c, "full-access")
		return
	}
	rec, ok := s.record()
	if !ok {
		s.fail(c.id, "revoked")
		return
	}
	var (
		run    runCall
		fsop   *appworker.FSOp
		action string
		target string
	)
	if f.Method == "run" {
		if run, ok = checkRun(f.Args, rec.DocumentPath, s.a.rt.home); !ok {
			s.fail(c.id, "invalid")
			return
		}
		action = commandLine(run.argv())
	} else {
		var code string
		if fsop, code = checkFile(f.Method, f.Args, s.a.rt.configDir); code != "" {
			s.fail(c.id, code)
			return
		}
		action, target = fsop.Call, fsop.Path
	}
	out := s.fullAccessGate(ctx, action, target)
	if out.step != htmlfileapps.StepGo {
		if out.code == "unpinned_script" {
			go s.offerScriptFix(rec)
		}
		s.refuse(ctx, c, out)
		return
	}
	if fsop == nil {
		s.runCommand(ctx, c, out, run)
		return
	}
	s.fullFile(ctx, c, out, f.Method, fsop)
}

// fullAccessGate runs check and, when it says so, the full-access question,
// until the call may go or is refused.
func (s *appSession) fullAccessGate(ctx context.Context, action, target string) gateOut {
	for round := 0; round < 3; round++ {
		out := s.check(ctx, "full-access", "")
		if out.step != htmlfileapps.StepAskPower {
			return out
		}
		next, again := s.askFullAccess(ctx, out, action, target)
		if !again {
			return next
		}
	}
	return gateOut{step: htmlfileapps.StepRefuse, code: "dismissed"}
}

// askFullAccess asks the one question Decide chose: one click on your
// unclaimed file, or the typed warning on an app from elsewhere or your claimed
// file's first full-access call. action is the command line, or a file call's
// name with its path in target. It writes the answer; again means check should
// run once more.
func (s *appSession) askFullAccess(ctx context.Context, out gateOut, action, target string) (gateOut, bool) {
	d := s.a.htmlFileApps
	rec := out.rec
	typed := out.verdict.Kind == htmlfileapps.AskTyped
	answers := []string{"deny", "never", "allow"}
	q := confirm.Ask{Kind: appcore.RequestAppFullAccess, Scope: "full-access", Power: "full-access",
		Origin: ownerOrigin(rec.Owner), Owner: string(rec.Owner), Action: action, Target: target, Typed: typed, Answers: answers,
		Service: rec.IsService()}
	s.mu.Lock()
	loadedHash := s.loaded.Hash
	s.mu.Unlock()
	snap, have := s.loadedCode(rec, loadedHash)
	if have {
		whole := htmlfileapps.Compare(htmlfileapps.Snapshot{}, true, snap, nil)
		q.CodeChange = &whole
	}
	choice, text := s.ask(ctx, rec, q)
	recNow, ok := s.record()
	if !ok {
		return gateOut{step: htmlfileapps.StepRefuse, code: "revoked"}, false
	}
	if recNow.Owner != rec.Owner || recNow.Claimed != rec.Claimed {
		return gateOut{}, true // ownership changed while the question was open: ask its new question
	}
	switch choice {
	case "allow":
		if typed && !confirm.PhraseOK(text) {
			return gateOut{step: htmlfileapps.StepRefuse, code: "dismissed"}, false
		}
		if err := d.grants.Answer(recNow, "full-access", "", htmlfileapps.AnswerAllow, typed, loadedHash); err != nil {
			return gateOut{step: htmlfileapps.StepRefuse, code: "io_error"}, false
		}
		if have {
			s.a.saveSnapshot(recNow.ID, snap)
		}
		s.a.logApp(recNow.ID, htmlfileapps.Activity{Kind: "grant", Power: "full-access", Code: loadedHash, Typed: typed})
		s.a.changed()
		return gateOut{}, true
	case "never":
		_ = d.grants.Answer(recNow, "full-access", "", htmlfileapps.AnswerNever, false, "")
		s.a.logApp(recNow.ID, htmlfileapps.Activity{Kind: "never", Power: "full-access", Code: loadedHash})
		s.a.changed()
		return gateOut{step: htmlfileapps.StepRefuse, code: "never"}, false
	}
	return gateOut{step: htmlfileapps.StepRefuse, code: "dismissed"}, false
}

// loadedCode is the loaded code's snapshot: the saved one, or one taken from
// the file while it still holds that code.
func (s *appSession) loadedCode(rec htmlfileapps.Record, hash string) (htmlfileapps.Snapshot, bool) {
	if snap, ok := htmlfileapps.LoadSnapshot(s.a.rt.configDir, rec.ID, hash); ok {
		return snap, true
	}
	diskHash, diskCan, data := s.diskCode(rec.DocumentPath)
	if data == nil || diskHash != hash {
		return htmlfileapps.Snapshot{}, false
	}
	snap, err := htmlfileapps.TakeSnapshot(data, hash, diskCan)
	return snap, err == nil
}

type runReply struct {
	ExitCode *int   `json:"exitCode"`
	Stdout   string `json:"stdout"`
	Stderr   string `json:"stderr"`
	End      string `json:"end"`
}

// runCommand runs one approved command, retrying once with a fresh login PATH
// when the command was not found, and answers the page with how it ended. On
// your edited app, the first start of each never-before-run program shows the
// Stop notice once without clearing Edited (design.md 2.4).
func (s *appSession) runCommand(ctx context.Context, c *appCall, out gateOut, r runCall) {
	d, rec := s.a.htmlFileApps, out.rec
	prog := r.args.Command
	showStop, err := d.store.NoteRun(rec.ID, prog)
	if err != nil {
		s.a.rt.logger.Printf("HTML file apps: could not note what %s ran: %v", rec.Name, err)
	}
	if showStop {
		s.a.notice(shellapi.Notice{
			ID:     "app-stop:" + rec.ID + ":" + prog,
			Kind:   noticeFirstCommandAfterEdit,
			Name:   rec.Name,
			Detail: prog,
		})
	}
	run := d.startRunWithNotice(rec, c, "command", "", commandLine(r.argv()), showStop)
	s.a.changed()
	defer func() {
		d.endRun(run)
		s.a.changed()
	}()
	started := time.Now()
	e := r.op(runner.LoginEnv())
	res, ok := s.execute(ctx, c, out, run, e)
	if ok && res.Code == appworker.CodeNotFound {
		if fresh := r.op(runner.RefreshLoginEnv()); !slices.Equal(fresh.Env, e.Env) {
			res, ok = s.execute(ctx, c, out, run, fresh)
		}
	}
	switch {
	case !ok:
		end := "quit"
		if d.closing.Load() {
			end = "host-gone"
		}
		s.a.logApp(rec.ID, htmlfileapps.Activity{Kind: "command", Phase: "end", Run: run, Argv: cutArgv(r.argv()), End: end, Ms: time.Since(started).Milliseconds()})
		s.fail(c.id, "host_gone")
	case res.Code == appworker.CodeNotFound:
		s.failWith(c.id, "invalid", commandNotFoundText())
	case res.Code != "" && res.End == "":
		s.fail(c.id, res.Code) // it never started
	default:
		end := res.End
		if end == "" {
			end = "stopped" // the worker died under it
		}
		s.a.logApp(rec.ID, htmlfileapps.Activity{Kind: "command", Phase: "end", Run: run, Argv: cutArgv(r.argv()), Exit: res.Exit, End: end, Ms: time.Since(started).Milliseconds()})
		var v appworker.ExecValue
		json.Unmarshal(res.Value, &v)
		if end == "code-change" || end == "reload" || end == "quit" {
			end = "stopped"
		}
		s.ok(c.id, runReply{ExitCode: res.Exit, End: end,
			Stdout: strings.ToValidUTF8(string(v.Stdout), "\uFFFD"), Stderr: strings.ToValidUTF8(string(v.Stderr), "\uFFFD")})
	}
}

// execute sends one exec op and relays its results: the process ID (logged as
// the start), output events when the page streams, then the Done. When the
// call's context ends (the page's signal, Stop, revoke, a new load, the window
// closing) it asks the worker to stop the command, naming the end, and still
// waits for the Done. ok is false when the window or the worker went away first.
func (s *appSession) execute(ctx context.Context, c *appCall, out gateOut, run string, e *appworker.ExecOp) (appworker.Result, bool) {
	op := appworker.Op{ID: newHandleID(), Op: "exec", Exec: e}
	w := waiter{results: make(chan workerResult, 256), gone: make(chan struct{})}
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return appworker.Result{}, false
	}
	s.waiters[op.ID] = w
	s.ranCommands = true
	s.mu.Unlock()
	defer func() {
		close(w.gone)
		s.mu.Lock()
		delete(s.waiters, op.ID)
		s.mu.Unlock()
	}()
	if !s.sendWorker(op) {
		return appworker.Result{}, false
	}
	logged := false
	s.mu.Lock()
	loadedHash := s.loaded.Hash
	s.mu.Unlock()
	start := func(pid int) {
		if !logged {
			logged = true
			s.a.logApp(out.rec.ID, htmlfileapps.Activity{Kind: "command", Phase: "start", Run: run, Argv: cutArgv(e.Argv),
				Dir: e.Dir, PID: pid, Code: loadedHash})
		}
	}
	done := ctx.Done()
	var late <-chan time.Time
	for {
		select {
		case r := <-w.results:
			if r.PID != 0 {
				start(r.PID)
			}
			if r.Stream != "" && e.Stream {
				data, _ := json.Marshal(strings.ToValidUTF8(string(r.Chunk), "\uFFFD"))
				s.send(htmlfileapps.Frame{Type: "event", ID: c.id, Name: r.Stream, Data: data})
			}
			if r.Done {
				if r.Code != "" && logged {
					r.Code, r.End = "", "stopped" // the worker died under a running command
				}
				if r.End != "" {
					start(0)
				}
				return r, true
			}
		case <-done:
			done = nil
			end := "stopped"
			s.mu.Lock()
			if c.revoked {
				end = "revoked"
			}
			s.mu.Unlock()
			if !s.sendWorker(appworker.Op{ID: newHandleID(), Op: "kill", Kill: &appworker.KillOp{Run: op.ID, End: end}}) {
				return appworker.Result{}, false
			}
			late = time.After(killWait)
		case <-late:
			return appworker.Result{}, false
		}
	}
}

// fullFile runs one full-access file operation through the worker.
func (s *appSession) fullFile(ctx context.Context, c *appCall, out gateOut, method string, op *appworker.FSOp) {
	if op.Call == "write" {
		s.a.noteBeforeOwnWrite(op.Path, op.Data)
	}
	res, code := s.workerOp(ctx, appworker.Op{Op: "fs", FS: op})
	if code == "" {
		code = res.Code
	}
	if code != "" {
		if op.Call == "write" {
			s.a.htmlFileApps.clearOwnWriteIf(canonicalPath(op.Path), op.Data)
		}
		if ctx.Err() != nil {
			s.stopped(c)
			return
		}
		s.fail(c.id, code)
		return
	}
	s.a.countFiles(out.rec.ID, "full-access", op.Call)
	if op.Call == "write" {
		s.a.noteAppWrite(op.Path, op.Data)
	}
	switch method {
	case "readText", "readBytes":
		var data []byte
		json.Unmarshal(res.Value, &data)
		if method == "readText" {
			s.ok(c.id, strings.ToValidUTF8(string(data), "\uFFFD"))
		} else {
			s.ok(c.id, base64.StdEncoding.EncodeToString(data))
		}
	case "list", "stat":
		s.send(htmlfileapps.Frame{Type: "reply", ID: c.id, OK: true, Value: res.Value})
	default:
		s.ok(c.id, nil)
	}
}

// noteAppWrite records a full-access write onto an installed app's HTML file
// on that app, so code an app wrote waits on an app from elsewhere.
func (a *app) noteAppWrite(path string, data []byte) {
	d := a.htmlFileApps
	d.recordOwnWrite(canonicalPath(path), data)
	apps := d.installedAppsAt(path, true)
	if len(apps) == 0 {
		return
	}
	code := ""
	if set, err := codeset.Of(data); err == nil {
		code = set.HashV2
	}
	for _, r := range apps {
		mark, _ := platform.MarkDigest(r.DocumentPath)
		if err := d.store.AppWrite(r.ID, code, mark, a.sharedOn(r.DocumentPath)); err != nil {
			a.rt.logger.Printf("HTML file apps: could not record an app's write on %s: %v", r.Name, err)
		}
		if r.Windowless {
			a.reconcileHeadlessService(r, canonicalPath(path), data)
		}
	}
	a.changed()
}

func (s *appSession) sendWorker(op appworker.Op) bool {
	data, err := json.Marshal(op)
	return err == nil && s.send(htmlfileapps.Frame{Type: "worker", Data: data})
}

// commandLine is commandText cut at 300 characters, for Running now, the log
// and the any-command question.
func commandLine(argv []string) string {
	line := commandText(argv)
	if r := []rune(line); len(r) > 300 {
		line = string(r[:299]) + "…"
	}
	return line
}

// commandText is a whole command line for a person to read: the program and
// its arguments joined by spaces, each quoted when it would read as something
// else.
func commandText(argv []string) string {
	parts := make([]string, len(argv))
	for i, a := range argv {
		parts[i] = shownArg(a, runtime.GOOS == "windows")
	}
	return strings.Join(parts, " ")
}

// shownArg quotes an argument with a space or a quote in it, and writes out any
// character that would not show, such as a line break or one that turns the
// text around. backslashPaths leaves a backslash alone, as Windows paths have.
func shownArg(a string, backslashPaths bool) string {
	hidden := func(r rune) bool { return r == '"' || !strconv.IsPrint(r) }
	switch {
	case strings.ContainsFunc(a, hidden), !backslashPaths && strings.Contains(a, "\\"):
		return strconv.Quote(a)
	case a == "", strings.ContainsAny(a, " '"):
		return `"` + a + `"`
	}
	return a
}

// cutArgv keeps the log's argv to 2 KiB in all (the design's limit).
func cutArgv(argv []string) []string {
	var out []string
	size := 0
	for _, a := range argv {
		if size+len(a) > 2048 {
			out = append(out, "…")
			break
		}
		size += len(a)
		out = append(out, a)
	}
	return out
}
