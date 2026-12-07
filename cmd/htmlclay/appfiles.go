package main

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"path/filepath"
	"runtime"
	"time"

	"github.com/panphora/htmlclay/internal/appcore"
	"github.com/panphora/htmlclay/internal/appworker"
	"github.com/panphora/htmlclay/internal/confirm"
	"github.com/panphora/htmlclay/internal/htmlfileapps"
)

// handle is what the page holds for a folder or file.
type handle struct {
	ID   string `json:"id"`
	Name string `json:"name"`
	Kind string `json:"kind"` // "file" | "directory"
}

type pickArgs struct {
	Title         string   `json:"title"`
	Extensions    []string `json:"extensions"`
	Keep          bool     `json:"keep"`
	SuggestedName string   `json:"suggestedName"`
}

type fileArgs struct {
	Handle string `json:"handle"`
	Path   string `json:"path"`
	Text   string `json:"text"`
	Bytes  string `json:"bytes"` // base64
}

var pickKinds = map[string]string{"chooseFolder": htmlfileapps.PickFolder, "chooseFile": htmlfileapps.PickFile, "saveFile": htmlfileapps.PickSave}

// The lines that say why a pick was refused, shown at the top of the panel
// that opens again (D38). They live in the host so a later change needs no
// re-seal.
const (
	pickRefusedHome    = "An HTML file app cannot use your whole home folder or anything above it. Choose a folder inside it, such as Documents or a project folder. Apps that need everything ask for full access."
	pickRefusedLibrary = "Your Library folder holds other apps' data and items that run at login, so an HTML file app cannot use it. Choose another folder instead. iCloud Drive and cloud storage folders are fine."
	// pickRefusedLibraryWindows is the same refusal on Windows, where the folder
	// is AppData.
	pickRefusedLibraryWindows = "Your AppData folder holds other apps' settings and sign-in data, so an HTML file app cannot use it. Choose another folder instead, such as Documents or a project folder."
	pickRefusedHidden         = "Names starting with a dot hold settings and keys, so an HTML file app cannot use them. Choose a folder or file without any name starting with a dot in its path."
	pickRefusedConfig         = "HTML Clay keeps its own settings in this folder, so an HTML file app cannot use it. Choose another folder."
	pickRefusedSaveName       = "HTML Clay cannot save to that file name because it starts with a dot or matches a folder or link already there. Choose another name."
	pickRefusedKind           = "That item does not match what this app asked to open. Choose a regular folder or file instead."
)

var fileCalls = map[string]string{
	"readText": "read", "readBytes": "read", "writeText": "write", "writeBytes": "write",
	"list": "list", "stat": "stat", "mkdir": "mkdir", "remove": "remove",
}

func (s *appSession) filesCall(ctx context.Context, c *appCall, f htmlfileapps.Frame) {
	switch {
	case f.Method == "use":
		s.use(c, "files")
	case pickKinds[f.Method] != "":
		s.pick(ctx, c, f)
	case f.Method == "kept":
		s.kept(ctx, c)
	case fileCalls[f.Method] != "":
		s.fileOp(ctx, c, f)
	default:
		s.fail(c.id, "invalid")
	}
}

// pick lets the launcher show the system panel, then checks what the person
// picked. The panel is the consent; the checks refuse what no pick may name.
func (s *appSession) pick(ctx context.Context, c *appCall, f htmlfileapps.Frame) {
	var args pickArgs
	if len(f.Args) > 0 && json.Unmarshal(f.Args, &args) != nil || len(args.Title) > 200 || len(args.SuggestedName) > 255 || len(args.Extensions) > 32 {
		s.fail(c.id, "invalid")
		return
	}
	if out := s.check(ctx, "files", ""); out.step != htmlfileapps.StepGo {
		s.refuse(ctx, c, out)
		return
	}
	wait := make(chan string, 1)
	s.mu.Lock()
	s.natives[c.id] = wait
	s.mu.Unlock()
	defer func() {
		s.mu.Lock()
		delete(s.natives, c.id)
		s.mu.Unlock()
	}()
	kind := pickKinds[f.Method]
	message, refusedOnce := "", false
	var real string
	for {
		s.send(htmlfileapps.Frame{Type: "reply", ID: c.id, OK: true, Native: true, Message: message})
		var path string
		select {
		case path = <-wait:
		case <-ctx.Done():
			s.stopped(c)
			return
		}
		if path == "" {
			if refusedOnce {
				s.fail(c.id, "permission_denied")
			} else {
				s.ok(c.id, nil)
			}
			return
		}
		var err error
		if real, err = htmlfileapps.RootAllowed(path, kind, s.a.rt.configDir); err == nil {
			break
		}
		var why *htmlfileapps.PathRefusal
		if !errors.As(err, &why) {
			s.fail(c.id, "permission_denied")
			return
		}
		refusedOnce, message = true, pickRefusedMessage(why.Reason, kind)
	}
	root := htmlfileapps.Root{ID: newHandleID(), Kind: "file", Path: real, Writable: true}
	if kind == htmlfileapps.PickFolder {
		root.Kind = "directory"
	}
	s.mu.Lock()
	if ctx.Err() != nil {
		s.mu.Unlock()
		s.stopped(c)
		return
	}
	s.picks[root.ID] = root
	s.mu.Unlock()
	if args.Keep {
		s.keep(ctx, root)
	}
	s.ok(c.id, handle{ID: root.ID, Name: filepath.Base(real), Kind: root.Kind})
}

// pickRefusedMessage is the line the panel shows at its top when the person
// picked something no app may have, saying why and what to pick instead.
func pickRefusedMessage(reason, kind string) string {
	switch reason {
	case htmlfileapps.RefusedHome:
		return pickRefusedHome
	case htmlfileapps.RefusedLibrary:
		if runtime.GOOS == "windows" {
			return pickRefusedLibraryWindows
		}
		return pickRefusedLibrary
	case htmlfileapps.RefusedHidden:
		return pickRefusedHidden
	case htmlfileapps.RefusedConfig:
		return pickRefusedConfig
	}
	if kind == htmlfileapps.PickSave {
		return pickRefusedSaveName
	}
	return pickRefusedKind
}

// native delivers the path a panel returned to the pick that asked for it. A
// native frame for an id the host did not approve is ignored.
func (s *appSession) native(f htmlfileapps.Frame) {
	s.mu.Lock()
	wait := s.natives[f.ID]
	s.mu.Unlock()
	if wait == nil {
		return
	}
	var v struct {
		Path string `json:"path"`
	}
	if len(f.Value) > 0 && string(f.Value) != "null" && json.Unmarshal(f.Value, &v) != nil {
		v.Path = ""
	}
	select {
	case wait <- v.Path:
	default:
	}
}

// keep asks the keep question for a folder or file picked in this load. The
// pick works this load whatever the answer; the answer decides only whether it
// comes back on the next launch.
func (s *appSession) keep(ctx context.Context, root htmlfileapps.Root) {
	out := s.check(ctx, htmlfileapps.KeyFilesKeep, root.ID)
	if out.step != htmlfileapps.StepAskPower {
		return
	}
	q := confirm.Ask{
		Kind:   appcore.RequestAppPower,
		Scope:  htmlfileapps.KeyFilesKeep,
		Power:  htmlfileapps.KeyFilesKeep,
		Target: filepath.Base(root.Path),
		Loads:  scriptHosts(out.in.Loaded.Unpinned),
	}
	if out.decision.Checkbox {
		q.Answers = []string{"deny", "never", "allow", "allow-follow"}
	}
	choice, _ := s.ask(ctx, out.rec, q)
	d := s.a.htmlFileApps
	at := time.Now().UTC()
	verdict, data := s.a.readTier(out.rec.DocumentPath)
	switch choice {
	case "allow", "allow-follow":
		if verdict.Code != out.in.Loaded.Hash {
			return // the file's code changed while the question was open
		}
		root.Bookmark = s.bookmarkRoot(ctx, root.Path)
		row := htmlfileapps.Grant{AppID: out.rec.ID, Power: "files", Scope: root.ID, Answer: htmlfileapps.AnswerAllow,
			Code: verdict.Code, Tier: verdict.Tier.String(), Root: &root, At: at}
		follow := choice == "allow-follow" && out.decision.Checkbox || htmlfileapps.Following(d.grants.Rows(out.rec.ID))
		d.grants.Delete(func(g htmlfileapps.Grant) bool {
			return g.AppID == out.rec.ID && g.Power == "files" && g.Root != nil && g.Root.Path == root.Path
		})
		followed, err := d.putAllow(row, verdict, follow)
		if err != nil {
			return
		}
		decl, _ := htmlfileapps.ParseDeclaration(data)
		if snap, err := htmlfileapps.TakeSnapshot(data, verdict.Code, decl.Powers()); err == nil {
			s.a.saveSnapshot(out.rec.ID, snap)
		}
		s.a.logApp(out.rec.ID, htmlfileapps.Activity{Kind: "grant", Power: "files", Root: root.Path, Code: verdict.Code, Tier: verdict.Tier.String(), Follow: followed})
	case "never":
		d.grants.Put(htmlfileapps.Grant{AppID: out.rec.ID, Power: htmlfileapps.KeyFilesKeep, Answer: htmlfileapps.AnswerNever, Tier: verdict.Tier.String(), At: at})
		s.a.logApp(out.rec.ID, htmlfileapps.Activity{Kind: "never", Power: htmlfileapps.KeyFilesKeep, Tier: verdict.Tier.String()})
	}
}

// kept returns the folders and files the app keeps for the code it loaded. If
// only an older version kept them, Judge asks the code-change question first.
func (s *appSession) kept(ctx context.Context, c *appCall) {
	rec, ok := s.record()
	if !ok {
		s.fail(c.id, "revoked")
		return
	}
	s.mu.Lock()
	hash := s.loaded.Hash
	s.mu.Unlock()
	scope := ""
	for _, r := range s.a.htmlFileApps.grants.Rows(rec.ID) {
		if r.Power == "files" && r.Answer == htmlfileapps.AnswerAllow && r.Root != nil {
			scope = r.Scope
			if r.Code == hash {
				break
			}
		}
	}
	if scope == "" {
		s.ok(c.id, []handle{})
		return
	}
	out := s.check(ctx, "files", scope)
	switch {
	case out.step == htmlfileapps.StepGo:
	case out.reload || ctx.Err() != nil:
		s.refuse(ctx, c, out)
		return
	default:
		s.ok(c.id, []handle{})
		return
	}
	list := []handle{}
	for _, r := range s.a.htmlFileApps.grants.Rows(rec.ID) {
		if r.Power != "files" || r.Answer != htmlfileapps.AnswerAllow || r.Root == nil || (r.Code != hash && r.Follow != htmlfileapps.FollowMine) {
			continue
		}
		if root, ok := s.followRoot(ctx, rec.ID, r); ok {
			list = append(list, handle{ID: root.ID, Name: filepath.Base(root.Path), Kind: root.Kind})
		}
	}
	s.ok(c.id, list)
}

// followRoot finds a kept folder or file where it is now (its bookmark
// follows a move in Finder inside the app's worker), checks the new place like
// a fresh pick, and records it. A root that is gone, or moved somewhere no pick
// may name, is skipped and stays in Settings until the person removes it.
func (s *appSession) followRoot(ctx context.Context, appID string, r htmlfileapps.Grant) (htmlfileapps.Root, bool) {
	root := *r.Root
	path := root.Path
	if len(root.Bookmark) > 0 {
		if moved := s.resolveRootBookmark(ctx, root.Bookmark); moved != "" {
			path = moved
		}
	}
	kind := htmlfileapps.PickFolder
	if root.Kind == "file" {
		kind = htmlfileapps.PickFile
	}
	real, err := htmlfileapps.RootAllowed(path, kind, s.a.rt.configDir)
	if err != nil {
		return htmlfileapps.Root{}, false
	}
	if real != root.Path {
		root.Path = real
		row := r
		row.Root = &root
		s.a.htmlFileApps.grants.Put(row)
	}
	return root, true
}

// bookmarkRoot makes a Mac bookmark for a picked root inside the app's worker,
// so macOS attributes any privacy check to the app rather than HTML Clay.
func (s *appSession) bookmarkRoot(ctx context.Context, path string) []byte {
	res, code := s.workerOp(ctx, appworker.Op{Op: "fs", FS: &appworker.FSOp{Call: "bookmark", Path: path, Deny: s.a.rt.configDir}})
	if code != "" || res.Code != "" {
		return nil
	}
	var data []byte
	if json.Unmarshal(res.Value, &data) != nil {
		return nil
	}
	return data
}

// resolveRootBookmark resolves a kept root's Mac bookmark inside the app's
// worker, so macOS attributes any privacy check to the app rather than HTML Clay.
func (s *appSession) resolveRootBookmark(ctx context.Context, bookmark []byte) string {
	res, code := s.workerOp(ctx, appworker.Op{Op: "fs", FS: &appworker.FSOp{Call: "resolve-bookmark", Data: bookmark, Deny: s.a.rt.configDir}})
	if code != "" || res.Code != "" {
		return ""
	}
	var path string
	if json.Unmarshal(res.Value, &path) != nil {
		return ""
	}
	return path
}

// fileOp runs one operation on a handle through the worker.
func (s *appSession) fileOp(ctx context.Context, c *appCall, f htmlfileapps.Frame) {
	var args fileArgs
	if json.Unmarshal(f.Args, &args) != nil {
		s.fail(c.id, "invalid")
		return
	}
	root, scope, ok := s.handleRoot(ctx, args.Handle)
	if !ok {
		if len(args.Handle) == 32 {
			// A handle the host minted, whose kept row Settings removed: the
			// page must ask the person for the folder again.
			s.fail(c.id, "revoked")
			return
		}
		s.fail(c.id, "invalid")
		return
	}
	out := s.check(ctx, "files", scope)
	if out.step == htmlfileapps.StepAskPower {
		s.fail(c.id, "revoked") // a kept root whose rows Settings removed
		return
	}
	if out.step != htmlfileapps.StepGo {
		s.refuse(ctx, c, out)
		return
	}
	call := fileCalls[f.Method]
	opRoot, rel := root.Path, args.Path
	if root.Kind == "file" {
		if call != "read" && call != "write" {
			s.fail(c.id, "invalid")
			return
		}
		opRoot, rel = filepath.Dir(root.Path), filepath.Base(root.Path)
	} else {
		if rel == "" && call != "list" && call != "stat" || rel != "" && !htmlfileapps.SafeRel(rel) {
			s.fail(c.id, "permission_denied")
			return
		}
		if htmlfileapps.InsideConfig(filepath.Join(root.Path, filepath.FromSlash(rel)), s.a.rt.configDir) {
			s.fail(c.id, "permission_denied")
			return
		}
	}
	op := &appworker.FSOp{Call: call, Root: opRoot, Path: rel, Deny: s.a.rt.configDir}
	switch f.Method {
	case "writeText":
		op.Data = []byte(args.Text)
	case "writeBytes":
		data, err := base64.StdEncoding.DecodeString(args.Bytes)
		if err != nil {
			s.fail(c.id, "invalid")
			return
		}
		op.Data = data
	}
	if len(op.Data) > appworker.MaxFile {
		s.fail(c.id, "too_large")
		return
	}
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
	s.a.countFiles(out.rec.ID, root.Path, call)
	switch f.Method {
	case "readText", "readBytes":
		var data []byte
		json.Unmarshal(res.Value, &data)
		if f.Method == "readText" {
			s.ok(c.id, string(data))
		} else {
			s.ok(c.id, base64.StdEncoding.EncodeToString(data))
		}
	case "list", "stat":
		s.send(htmlfileapps.Frame{Type: "reply", ID: c.id, OK: true, Value: res.Value})
	default:
		s.ok(c.id, nil)
	}
}

// handleRoot finds a handle: a pick in this load (scope "") or a root the app
// keeps (scope: the root's id), which check then requires a row for.
func (s *appSession) handleRoot(ctx context.Context, id string) (htmlfileapps.Root, string, bool) {
	s.mu.Lock()
	root, ok := s.picks[id]
	s.mu.Unlock()
	if ok {
		return root, "", true
	}
	if len(id) != 32 {
		return htmlfileapps.Root{}, "", false
	}
	for _, r := range s.a.htmlFileApps.grants.Rows(s.id) {
		if r.Power == "files" && r.Answer == htmlfileapps.AnswerAllow && r.Scope == id && r.Root != nil {
			if root, ok := s.followRoot(ctx, s.id, r); ok {
				return root, id, true
			}
			return htmlfileapps.Root{}, "", false
		}
	}
	return htmlfileapps.Root{}, "", false
}

type workerResult = appworker.Result

// waiter is one call waiting on the worker: results carries every line the op
// answers (streams, the process ID, the Done), and gone is closed when the call
// stops listening, so a slow reader never blocks the worker's relay.
type waiter struct {
	results chan workerResult
	gone    chan struct{}
}

// workerOp sends one op to the app's worker through its launcher and waits for
// its result. code is non-empty when no result came: the window or the worker
// went away (io_error), the call stopped (stopped), or the op took too long.
func (s *appSession) workerOp(ctx context.Context, op appworker.Op) (workerResult, string) {
	return s.workerOpFor(ctx, op, workerWait)
}

// workerOpFor is workerOp with its own patience, for the worker's copy of a
// folder for agy.
func (s *appSession) workerOpFor(ctx context.Context, op appworker.Op, wait time.Duration) (workerResult, string) {
	op.ID = newHandleID()
	w := waiter{results: make(chan workerResult, 1), gone: make(chan struct{})}
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return workerResult{}, "io_error"
	}
	s.waiters[op.ID] = w
	s.mu.Unlock()
	defer func() {
		close(w.gone)
		s.mu.Lock()
		delete(s.waiters, op.ID)
		s.mu.Unlock()
	}()
	data, err := json.Marshal(op)
	if err != nil || !s.send(htmlfileapps.Frame{Type: "worker", Data: data}) {
		return workerResult{}, "io_error"
	}
	timer := time.NewTimer(wait)
	defer timer.Stop()
	select {
	case r := <-w.results:
		return r, ""
	case <-ctx.Done():
		return workerResult{}, "stopped"
	case <-timer.C:
		return workerResult{}, "io_error"
	}
}

// workerFrame takes one line from the worker, or the launcher's word that the
// worker exited (Name "gone"), which fails every op waiting.
func (s *appSession) workerFrame(f htmlfileapps.Frame) {
	if f.Name == "gone" {
		s.failWorker()
		return
	}
	var r workerResult
	if json.Unmarshal(f.Data, &r) != nil || r.ID == "" {
		return
	}
	s.mu.Lock()
	w, ok := s.waiters[r.ID]
	if r.Done {
		delete(s.waiters, r.ID)
	}
	s.mu.Unlock()
	if ok {
		select {
		case w.results <- r: // a command's output waits for its relay, so a fast command slows down instead of losing output
		case <-w.gone:
		}
	}
}

// failWorker gives every waiting call io_error, and asks for a stop-all when
// this load ran commands, so the launcher's new worker sweeps what the dead one
// left running.
func (s *appSession) failWorker() {
	s.mu.Lock()
	waiters := s.waiters
	s.waiters = map[string]waiter{}
	ran := s.ranCommands
	s.mu.Unlock()
	for _, w := range waiters {
		select {
		case w.results <- workerResult{Done: true, Code: "io_error"}:
		default:
		}
	}
	if ran {
		s.sendWorker(appworker.Op{ID: newHandleID(), Op: "stop-all", Kill: &appworker.KillOp{End: "stopped"}})
	}
}
