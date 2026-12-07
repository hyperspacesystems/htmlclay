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
	"github.com/panphora/htmlclay/internal/confirm"
	"github.com/panphora/htmlclay/internal/htmlfileapps"
	"github.com/panphora/htmlclay/internal/runner"
	"github.com/panphora/htmlclay/internal/tier"
)

// commandEnv is a full-access command's whole environment: the person's login
// environment without HTML Clay's own HTMLCLAY_* names, then the page's env on
// top. Nothing else is removed: the person's own app needs their SSH agent and
// git settings (D18).
func commandEnv(login []string, extra map[string]string) []string {
	out := make([]string, 0, len(login)+len(extra))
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
	return out
}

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
}

func (r runCall) argv() []string { return append([]string{r.args.Command}, r.args.Args...) }

func (r runCall) op(login []string) *appworker.ExecOp {
	return &appworker.ExecOp{Argv: r.argv(), Dir: r.dir, Env: commandEnv(login, r.args.Env),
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
// command that will run. It reads nothing from disk: the worker finds the
// command and enters the folder, as the app's own process.
func checkRun(raw json.RawMessage, documentPath string) (runCall, bool) {
	var a runArgs
	if json.Unmarshal(raw, &a) != nil || a.Command == "" || len(a.Command) > maxCommandBytes ||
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
	return runCall{args: a, dir: filepath.Clean(dir)}, true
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
		if run, ok = checkRun(f.Args, rec.DocumentPath); !ok {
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

// askFullAccess asks the one question Decide chose for the loaded code: one
// click, with David's checkbox when the file is the person's, or the typed
// warning for anyone else's file. action is the command line, or a file call's
// name with its path in target. It writes the answer; again means check should
// run once more.
func (s *appSession) askFullAccess(ctx context.Context, out gateOut, action, target string) (gateOut, bool) {
	d := s.a.htmlFileApps
	rec, in, dec := out.rec, out.in, out.decision
	typed := dec.Kind == htmlfileapps.AskTyped
	answers := []string{"deny", "never", "allow"}
	if dec.Checkbox {
		answers = append(answers, "allow-follow")
	}
	q := confirm.Ask{Kind: appcore.RequestAppFullAccess, Scope: "full-access", Power: "full-access",
		Origin: in.Verdict.Tier.String(), Action: action, Target: target, Typed: typed, Answers: answers}
	snap, have := s.loadedCode(rec, in.Loaded.Hash)
	if have {
		whole := htmlfileapps.Compare(htmlfileapps.Snapshot{}, true, snap, nil)
		q.CodeChange = &whole
	}
	choice, text := s.ask(ctx, rec, q)
	now, _ := s.a.readTier(rec.DocumentPath)
	if now.Tier != in.Verdict.Tier {
		return gateOut{}, true // the file changed hands while the question was open: ask its new question
	}
	at := time.Now().UTC()
	tierName := in.Verdict.Tier.String()
	switch choice {
	case "allow", "allow-follow":
		if typed && !confirm.PhraseOK(text) {
			return gateOut{step: htmlfileapps.StepRefuse, code: "dismissed"}, false
		}
		row := htmlfileapps.Grant{AppID: rec.ID, Power: "full-access", Answer: htmlfileapps.AnswerAllow,
			Code: in.Loaded.Hash, Tier: tierName, Typed: typed, At: at}
		followed, err := d.putAllow(row, now, choice == "allow-follow" && dec.Checkbox && now.Code == in.Loaded.Hash)
		if err != nil {
			return gateOut{step: htmlfileapps.StepRefuse, code: "io_error"}, false
		}
		if have {
			s.a.saveSnapshot(rec.ID, snap)
		}
		s.a.logApp(rec.ID, htmlfileapps.Activity{Kind: "grant", Power: "full-access", Code: in.Loaded.Hash,
			Tier: tierName, Typed: typed, Follow: followed})
		return gateOut{}, true
	case "never":
		d.grants.Put(htmlfileapps.Grant{AppID: rec.ID, Power: "full-access", Answer: htmlfileapps.AnswerNever, Tier: tierName, At: at})
		s.a.logApp(rec.ID, htmlfileapps.Activity{Kind: "never", Power: "full-access", Code: in.Loaded.Hash, Tier: tierName})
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
	verdict, data := s.a.readTier(rec.DocumentPath)
	if data == nil || verdict.Code != hash {
		return htmlfileapps.Snapshot{}, false
	}
	decl, _ := htmlfileapps.ParseDeclaration(data)
	snap, err := htmlfileapps.TakeSnapshot(data, hash, decl.Powers())
	return snap, err == nil
}

// noteFollowedCode logs, once per code version, that a call ran under code the
// person did not approve one by one, because their checkbox follows the file
// for every power (D13, D18).
func (s *appSession) noteFollowedCode(appID string, in htmlfileapps.Input) {
	hash := in.Loaded.Hash
	if in.Verdict.Tier != tier.Mine {
		return
	}
	if slices.ContainsFunc(in.Rows, func(r htmlfileapps.Grant) bool {
		return r.Answer == htmlfileapps.AnswerAllow && r.Follow == htmlfileapps.FollowMine &&
			r.Power == in.Key && r.Scope == in.Scope && r.Code == hash
	}) {
		return
	}
	d := s.a.htmlFileApps
	d.followMu.Lock()
	seen := d.followSeen[appID] == hash
	if !seen {
		if d.followSeen == nil {
			d.followSeen = map[string]string{}
		}
		d.followSeen[appID] = hash
	}
	d.followMu.Unlock()
	if !seen {
		s.a.logApp(appID, htmlfileapps.Activity{Kind: "code-change", Code: hash, Tier: "mine", Follow: true})
	}
}

type runReply struct {
	ExitCode *int   `json:"exitCode"`
	Stdout   string `json:"stdout"`
	Stderr   string `json:"stderr"`
	End      string `json:"end"`
}

// runCommand runs one approved command, retrying once with a fresh login PATH
// when the command was not found, and answers the page with how it ended.
func (s *appSession) runCommand(ctx context.Context, c *appCall, out gateOut, r runCall) {
	d, rec := s.a.htmlFileApps, out.rec
	run := d.startRun(rec, c, "command", "", commandLine(r.argv()))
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
	start := func(pid int) {
		if !logged {
			logged = true
			s.a.logApp(out.rec.ID, htmlfileapps.Activity{Kind: "command", Phase: "start", Run: run, Argv: cutArgv(e.Argv),
				Dir: e.Dir, PID: pid, Code: out.in.Loaded.Hash, Tier: out.in.Verdict.Tier.String()})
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
	res, code := s.workerOp(ctx, appworker.Op{Op: "fs", FS: op})
	if code == "" {
		code = res.Code
	}
	if code != "" {
		if ctx.Err() != nil {
			s.stopped(c)
			return
		}
		s.fail(c.id, code)
		return
	}
	s.a.countFiles(out.rec.ID, "full-access", op.Call)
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

func (s *appSession) sendWorker(op appworker.Op) bool {
	data, err := json.Marshal(op)
	return err == nil && s.send(htmlfileapps.Frame{Type: "worker", Data: data})
}

// commandLine is a command as Running now and the questions show it: the
// arguments joined by spaces, each with a space or quote in it quoted, cut at
// 300 characters.
func commandLine(argv []string) string {
	parts := make([]string, len(argv))
	for i, a := range argv {
		if a == "" || strings.ContainsAny(a, " \t\n\"'\\") {
			a = strconv.Quote(a)
		}
		parts[i] = a
	}
	line := strings.Join(parts, " ")
	if r := []rune(line); len(r) > 300 {
		line = string(r[:299]) + "…"
	}
	return line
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
