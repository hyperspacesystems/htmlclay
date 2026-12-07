package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/panphora/htmlclay/internal/aiedit"
	"github.com/panphora/htmlclay/internal/aitools"
	"github.com/panphora/htmlclay/internal/appcore"
	"github.com/panphora/htmlclay/internal/appworker"
	"github.com/panphora/htmlclay/internal/codeset"
	"github.com/panphora/htmlclay/internal/confirm"
	"github.com/panphora/htmlclay/internal/htmlfileapps"
)

// Ask AI limits (01-design.md, "Ask AI reading files" and "Powers"). The sizes
// only guard HTML Clay's memory: each engine refuses what its model cannot
// take, and that refusal reaches the page as too_large. At 60 asks in an hour
// the person is asked whether the app may keep asking today.
const (
	askMaxSend    = 4 << 20 // the prompt, the system text and every attached file
	askMaxOut     = 4 << 20
	askMaxFiles   = 20
	askPerHour    = 60
	askAcrossApps = 2
)

// askSlots holds the Ask AI limits: one ask per app, two across apps, and 60
// an hour per app unless the person let the app keep asking today.
type askSlots struct {
	mu      sync.Mutex
	running map[string]bool        // app id → an ask in flight
	recent  map[string][]time.Time // app id → when its asks of the last hour started
	allowed map[string]time.Time   // app id → when "keep asking today" ends
}

// take reserves a slot for appID, or says which limit refused it: busy, or
// hourly when the app started 60 asks in the last hour and may not go past
// that today. hourly reserves nothing, so a question waiting for the person
// never holds a slot other apps need.
func (q *askSlots) take(appID string, now time.Time) (release func(), code string) {
	q.mu.Lock()
	defer q.mu.Unlock()
	if q.running == nil {
		q.running, q.recent, q.allowed = map[string]bool{}, map[string][]time.Time{}, map[string]time.Time{}
	}
	if q.running[appID] || len(q.running) >= askAcrossApps {
		return nil, "busy"
	}
	kept := q.recent[appID][:0]
	for _, t := range q.recent[appID] {
		if now.Sub(t) < time.Hour {
			kept = append(kept, t)
		}
	}
	q.recent[appID] = kept
	if len(kept) >= askPerHour && !now.Before(q.allowed[appID]) {
		return nil, "hourly"
	}
	q.running[appID] = true
	q.recent[appID] = append(kept, now)
	return func() {
		q.mu.Lock()
		delete(q.running, appID)
		q.mu.Unlock()
	}, ""
}

// allowToday lets appID go past the hourly limit until midnight on this Mac.
func (q *askSlots) allowToday(appID string, now time.Time) {
	y, m, d := now.In(time.Local).Date()
	q.mu.Lock()
	defer q.mu.Unlock()
	if q.allowed == nil {
		q.allowed = map[string]time.Time{}
	}
	q.allowed[appID] = time.Date(y, m, d+1, 0, 0, 0, 0, time.Local)
}

// over reports whether appID has started 60 asks in the last hour and may not
// go past that today.
func (q *askSlots) over(appID string, now time.Time) bool {
	q.mu.Lock()
	defer q.mu.Unlock()
	n := 0
	for _, t := range q.recent[appID] {
		if now.Sub(t) < time.Hour {
			n++
		}
	}
	return n >= askPerHour && !now.Before(q.allowed[appID])
}

type askArgs struct {
	Prompt string          `json:"prompt"`
	System string          `json:"system"`
	JSON   bool            `json:"json"`
	Read   json.RawMessage `json:"read"`
}

type askReply struct {
	Text   string `json:"text"`
	Value  any    `json:"value,omitempty"`
	Engine string `json:"engine"`
	Model  string `json:"model,omitempty"`
}

// askAIWith is aiedit.Ask; tests replace it.
var askAIWith = aiedit.Ask

// askFolderWith runs a folder ask through aitools; tests replace it.
var askFolderWith = func(ctx context.Context, a *app, job aitools.AskJob) (aitools.AskResult, error) {
	return a.aiToolsService().Ask(ctx, job)
}

// askRead is ai.ask's read option on the wire: one folder handle, up to 20
// file handles (the app's own file is "document"), or, with full access, one
// absolute path.
type askRead struct {
	Folder string   `json:"folder"`
	Files  []string `json:"files"`
	Path   string   `json:"path"`
}

// askInput is what an ask reads: a folder the agent reads with read tools
// only, or files attached to the prompt.
type askInput struct {
	folder string
	files  []askFile
	// handles are the picked or kept handle ids read, and byPath marks a read
	// that full access allowed, so a revoke of either stops the call.
	handles []string
	byPath  bool
}

type askFile struct {
	name string
	text string
}

func askRefusal(code string) gateOut { return gateOut{step: htmlfileapps.StepRefuse, code: code} }

// resolveRead turns the page's read option into what the agent reads. Only
// what the app already holds counts: its own file, handles picked in this
// load, roots it keeps for its loaded code, and a path when it holds full
// access. A refusal comes back as a gateOut for refuse.
func (s *appSession) resolveRead(ctx context.Context, rec htmlfileapps.Record, raw json.RawMessage, room int) (askInput, gateOut, bool) {
	var r askRead
	if json.Unmarshal(raw, &r) != nil {
		return askInput{}, askRefusal("invalid"), false
	}
	set := 0
	for _, on := range []bool{r.Folder != "", len(r.Files) > 0, r.Path != ""} {
		if on {
			set++
		}
	}
	if set != 1 || len(r.Files) > askMaxFiles {
		return askInput{}, askRefusal("invalid"), false
	}
	if r.Path != "" {
		in, out, ok := s.readPath(ctx, rec, r.Path, room)
		in.byPath = true
		return in, out, ok
	}
	if r.Folder != "" {
		root, out, ok := s.readRoot(ctx, r.Folder)
		if !ok {
			return askInput{}, out, false
		}
		if root.Kind != "directory" {
			return askInput{}, askRefusal("invalid"), false
		}
		folder, ok := s.askFolder(root.Path)
		if !ok {
			return askInput{}, askRefusal("permission_denied"), false
		}
		return askInput{folder: folder, handles: []string{r.Folder}}, gateOut{}, true
	}
	var in askInput
	total := 0
	for _, id := range r.Files {
		var f askFile
		if id == "document" {
			info, err := os.Stat(rec.DocumentPath)
			if err != nil {
				return askInput{}, askRefusal("io_error"), false
			}
			if info.Size() > int64(room) {
				return askInput{}, askRefusal("too_large"), false
			}
			data, err := os.ReadFile(rec.DocumentPath)
			if err != nil {
				return askInput{}, askRefusal("io_error"), false
			}
			f = askFile{name: filepath.Base(rec.DocumentPath), text: strings.ToValidUTF8(string(data), "�")}
		} else {
			root, out, ok := s.readRoot(ctx, id)
			if !ok {
				return askInput{}, out, false
			}
			if root.Kind != "file" {
				return askInput{}, askRefusal("invalid"), false
			}
			text, code := s.readForAsk(ctx, &appworker.FSOp{Call: "read", Root: filepath.Dir(root.Path), Path: filepath.Base(root.Path), Deny: s.a.rt.configDir}, room-total)
			if code != "" {
				return askInput{}, askRefusal(code), false
			}
			s.a.countFiles(rec.ID, root.Path, "read")
			f = askFile{name: filepath.Base(root.Path), text: text}
			in.handles = append(in.handles, id)
		}
		if total += len(f.text); total > room {
			return askInput{}, askRefusal("too_large"), false
		}
		in.files = append(in.files, f)
	}
	return in, gateOut{}, true
}

// readRoot finds a handle the page passed: a pick in this load, or a root the
// app keeps for its loaded code. A kept root whose row Settings removed
// answers revoked, as a file call on it does.
func (s *appSession) readRoot(ctx context.Context, id string) (htmlfileapps.Root, gateOut, bool) {
	root, scope, ok := s.handleRoot(ctx, id)
	if !ok {
		if len(id) == 32 {
			return htmlfileapps.Root{}, askRefusal("revoked"), false
		}
		return htmlfileapps.Root{}, askRefusal("invalid"), false
	}
	out := s.check(ctx, "files", scope)
	switch out.step {
	case htmlfileapps.StepGo:
		return root, gateOut{}, true
	case htmlfileapps.StepAskPower:
		return htmlfileapps.Root{}, askRefusal("revoked"), false
	}
	return htmlfileapps.Root{}, out, false
}

// readPath reads a path the page named, which only an app holding full access
// for its loaded code may do: a folder goes to the agent, a file is attached.
func (s *appSession) readPath(ctx context.Context, rec htmlfileapps.Record, path string, room int) (askInput, gateOut, bool) {
	if !filepath.IsAbs(path) {
		return askInput{}, askRefusal("invalid"), false
	}
	path = filepath.Clean(path)
	if !s.holdsFullAccess() || htmlfileapps.InsideConfig(path, s.a.rt.configDir) {
		return askInput{}, askRefusal("permission_denied"), false
	}
	res, code := s.workerOp(ctx, appworker.Op{Op: "fs", FS: &appworker.FSOp{Call: "stat", Path: path, Deny: s.a.rt.configDir, Full: true}})
	if code == "" {
		code = res.Code
	}
	if code != "" {
		return askInput{}, askRefusal(code), false
	}
	var entry struct {
		Kind string `json:"kind"`
		Size int64  `json:"size"`
	}
	if json.Unmarshal(res.Value, &entry) != nil || entry.Kind == "" {
		return askInput{}, askRefusal("io_error"), false
	}
	if entry.Kind == "directory" {
		folder, ok := s.askFolder(path)
		if !ok {
			return askInput{}, askRefusal("permission_denied"), false
		}
		return askInput{folder: folder}, gateOut{}, true
	}
	if entry.Size > int64(room) {
		return askInput{}, askRefusal("too_large"), false
	}
	text, code := s.readForAsk(ctx, &appworker.FSOp{Call: "read", Path: path, Deny: s.a.rt.configDir, Full: true}, room)
	if code != "" {
		return askInput{}, askRefusal(code), false
	}
	s.a.countFiles(rec.ID, "full-access", "read")
	return askInput{files: []askFile{{name: filepath.Base(path), text: text}}}, gateOut{}, true
}

// askFolder is the real path of a folder an Ask AI agent will read. The agent
// reads everything under it and follows links, so the folder is refused when,
// once links are followed, it is HTML Clay's config folder, inside it or holds
// it, as file calls refuse those.
func (s *appSession) askFolder(path string) (string, bool) {
	real, err := filepath.EvalSymlinks(path)
	if err != nil {
		return "", false
	}
	config := s.a.rt.configDir
	if c, err := filepath.EvalSymlinks(config); err == nil {
		config = c
	}
	if holdsPath(real, config) || htmlfileapps.InsideConfig(real, s.a.rt.configDir) {
		return "", false
	}
	return real, true
}

// holdsPath reports whether path is dir or inside it, ignoring case as macOS
// file names do. It reads no file, so it raises no macOS privacy question.
func holdsPath(dir, path string) bool {
	rel, err := filepath.Rel(strings.ToLower(filepath.Clean(dir)), strings.ToLower(filepath.Clean(path)))
	return err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
}

// readForAsk reads one file through the app's worker, so macOS judges the read
// as the app's, and refuses one larger than what is left of the ask's room.
func (s *appSession) readForAsk(ctx context.Context, op *appworker.FSOp, room int) (string, string) {
	res, code := s.workerOp(ctx, appworker.Op{Op: "fs", FS: op})
	if code == "" {
		code = res.Code
	}
	if code != "" {
		return "", code
	}
	var data []byte
	if json.Unmarshal(res.Value, &data) != nil {
		return "", "io_error"
	}
	if len(data) > room {
		return "", "too_large"
	}
	return strings.ToValidUTF8(string(data), "�"), ""
}

// withFiles puts the attached files after the app's question, each fenced
// with its name, so the agent can tell them apart and from the question.
func withFiles(prompt string, files []askFile) string {
	if len(files) == 0 {
		return prompt
	}
	var b strings.Builder
	b.WriteString(prompt)
	b.WriteString("\n\nThe app attached these files for you to read:\n")
	for _, f := range files {
		fmt.Fprintf(&b, "\n<file name=%q>\n%s\n</file>\n", f.name, f.text)
	}
	return b.String()
}

// notSignedIn reports whether an engine failure message says the person is
// signed out or their token was rejected, which Ask AI reports as no_engine.
func notSignedIn(msg string) bool {
	s := strings.ToLower(msg)
	for _, m := range []string{
		"not signed in",
		"sign-in has expired",
		"not logged in",
		"codex login",
		"run /login",
		"invalid bearer",
		"missing bearer",
		"invalid api key",
		"401 unauthorized",
		"status 401",
		"unauthenticated",
	} {
		if strings.Contains(s, m) {
			return true
		}
	}
	return false
}

// askErrorCode is the page's code for an ask that failed, from aiedit's
// engines or, for a folder ask, from aitools.
func askErrorCode(err error, asJSON bool) string {
	if errors.Is(err, errAgentDenied) {
		return "permission_denied"
	}
	var coded *aiedit.Error
	if errors.As(err, &coded) {
		switch {
		case coded.Code == "too_large", coded.Code == "engine_failed" && (coded.Message == "reply too large" || aitools.TooLong(coded.Message)):
			return "too_large"
		case coded.Code == "engine_unavailable", coded.Code == "unknown_engine", coded.Code == "engine_unsupported",
			coded.Code == "engine_failed" && notSignedIn(coded.Message):
			return "no_engine"
		}
		return "unavailable"
	}
	var tools *aitools.Error
	if errors.As(err, &tools) {
		switch {
		case tools.Code == aitools.CodeTooLarge:
			return "too_large"
		case tools.Code == aitools.CodeEngineUnsupported, tools.Code == aitools.CodeLevelUnavailable,
			tools.Code == aitools.CodeEngineFailed && notSignedIn(tools.Message):
			return "no_engine"
		case tools.Code == aitools.CodeFolderMissing:
			return "io_error"
		case tools.Code == aitools.CodeBusy:
			return "busy"
		case tools.Code == aitools.CodeResultInvalid && asJSON:
			return "bad_json"
		}
	}
	return "unavailable"
}

func (s *appSession) aiCall(ctx context.Context, c *appCall, f htmlfileapps.Frame) {
	switch f.Method {
	case "use":
		s.use(c, "ai")
	case "available":
		if rec, ok := s.record(); ok && slices.ContainsFunc(s.a.htmlFileApps.grants.Rows(rec.ID), func(g htmlfileapps.Grant) bool {
			return g.Power == "ai" && g.Answer == htmlfileapps.AnswerNever
		}) {
			s.ok(c.id, map[string]any{"ready": false, "engine": ""})
			return
		}
		def, engines := s.a.rt.cfg.AIEditEngines()
		name, ready, _ := aiedit.AskReady(def, engines, s.holdsFullAccess())
		if !ready && os.Getenv("MOCK_MODEL") == "1" {
			if engine, _, _, builtin := aiedit.BuiltinAgent(def); builtin {
				name, ready = engine, true
			}
		}
		s.ok(c.id, map[string]any{"ready": ready, "engine": name})
	case "ask":
		s.askAI(ctx, c, f)
	default:
		s.fail(c.id, "invalid")
	}
}

func (s *appSession) askAI(ctx context.Context, c *appCall, f htmlfileapps.Frame) {
	var args askArgs
	if json.Unmarshal(f.Args, &args) != nil || strings.TrimSpace(args.Prompt) == "" {
		s.fail(c.id, "invalid")
		return
	}
	if len(args.Prompt)+len(args.System) > askMaxSend {
		s.fail(c.id, "too_large")
		return
	}
	out := s.check(ctx, "ai", "")
	if out.step != htmlfileapps.StepGo {
		s.refuse(ctx, c, out)
		return
	}
	var in askInput
	if len(args.Read) > 0 && string(args.Read) != "null" {
		got, refusal, ok := s.resolveRead(ctx, out.rec, args.Read, askMaxSend-len(args.Prompt)-len(args.System))
		if !ok {
			s.refuse(ctx, c, refusal)
			return
		}
		in = got
		s.mu.Lock()
		c.reads = in.handles
		c.fullAccess = c.fullAccess || in.byPath
		s.mu.Unlock()
	}
	def, engines := s.a.rt.cfg.AIEditEngines()
	// A folder ask runs the agent of the engine the person chose, with its
	// model, and never another provider (decision 64).
	agent, agentModel := "", ""
	if in.folder != "" {
		engine, builtinAgent, builtinModel, builtin := aiedit.BuiltinAgent(def)
		if !builtin {
			s.fail(c.id, "no_engine")
			return
		}
		agent, agentModel = builtinAgent, builtinModel
		if m := s.a.rt.cfg.AIEditModels()[engine]; m != "" {
			agentModel = m
		}
	}
	generic := s.holdsFullAccess() && in.folder == ""
	name, ready, usesGeneric := aiedit.AskReady(def, engines, generic)
	if !ready && os.Getenv("MOCK_MODEL") != "1" {
		s.a.setNotice("ask-ai-no-engine")
		s.fail(c.id, "no_engine")
		return
	}
	if name == "" {
		name = "claude"
	}
	s.a.setNotice("")
	release, code := s.a.htmlFileApps.asks.take(out.rec.ID, time.Now())
	if code == "hourly" {
		if code = s.askPastHourly(ctx, out); code == "" {
			release, code = s.a.htmlFileApps.asks.take(out.rec.ID, time.Now())
		}
	}
	if code == "stopped" {
		s.stopped(c)
		return
	}
	if code != "" {
		s.fail(c.id, code)
		return
	}
	defer release()
	if usesGeneric {
		// A hand-configured engine runs only under full access, so taking full
		// access back stops this ask too.
		s.mu.Lock()
		c.fullAccess = true
		s.mu.Unlock()
	}
	label := ""
	if in.folder != "" {
		label = filepath.Base(in.folder)
	}
	run := s.a.htmlFileApps.startRun(out.rec, c, "ai", name, label)
	s.a.changed()
	defer func() {
		s.a.htmlFileApps.endRun(run)
		s.a.changed()
	}()

	askCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	started, sent, tooLarge := time.Now(), 0, false
	onText := func(chunk string) {
		if tooLarge {
			return
		}
		if sent += len(chunk); sent > askMaxOut {
			tooLarge = true
			cancel()
			return
		}
		data, _ := json.Marshal(chunk)
		s.send(htmlfileapps.Frame{Type: "event", ID: c.id, Name: "text", Data: data})
	}
	var result aiedit.AskResult
	var err error
	if in.folder != "" {
		var r aitools.AskResult
		r, err = askFolderWith(askCtx, s.a, aitools.AskJob{App: out.rec.Name, Folder: in.folder, Prompt: args.Prompt, System: args.System,
			JSON: args.JSON, Agent: agent, Model: agentModel, Start: workerAgent{s}})
		result = aiedit.AskResult{Text: r.Text, Engine: r.Engine, Model: r.Model}
		if err == nil {
			onText(r.Text)
		}
	} else {
		result, err = askAIWith(askCtx, aiedit.AskRequest{
			System: askPreamble(out.rec.Name, len(in.files)) + args.System,
			Prompt: withFiles(args.Prompt, in.files),
		}, aiedit.AskOptions{Default: def, Engines: engines, Models: s.a.rt.cfg.AIEditModels(), Efforts: s.a.rt.cfg.AIEditEfforts(), Mock: os.Getenv("MOCK_MODEL") == "1",
			AllowGeneric: generic, Dir: filepath.Dir(out.rec.DocumentPath)}, onText)
	}
	end := "done"
	switch {
	case tooLarge || err == nil && len(result.Text) > askMaxOut:
		end = "too_large"
		s.fail(c.id, "too_large")
	case ctx.Err() != nil:
		end = "stopped"
		s.stopped(c)
	case err != nil:
		end = "failed"
		code := askErrorCode(err, args.JSON)
		if code == "too_large" {
			end = "too_large"
		}
		if code == "no_engine" {
			s.a.setNotice("ask-ai-no-engine")
		}
		s.fail(c.id, code)
	default:
		reply := askReply{Text: result.Text, Engine: result.Engine, Model: result.Model}
		if args.JSON {
			if json.Unmarshal([]byte(strings.TrimSpace(result.Text)), &reply.Value) != nil {
				end = "bad_json"
				s.fail(c.id, "bad_json")
				break
			}
		}
		s.ok(c.id, reply)
	}
	s.a.logApp(out.rec.ID, htmlfileapps.Activity{Kind: "ai", Engine: result.Engine, Model: result.Model, Root: in.folder, Files: len(in.files),
		In: len(args.Prompt) + len(args.System), Out: sent, Ms: time.Since(started).Milliseconds(), End: end})
}

// askPastHourly asks whether the app may keep asking AI today, once it has
// started 60 asks in the last hour. It returns "" when the ask may take its
// slot again, rate_limited when it may not, or stopped. An ask that waited
// while another ask of the app had the question open takes that answer.
func (s *appSession) askPastHourly(ctx context.Context, out gateOut) string {
	d := s.a.htmlFileApps
	rec, in := out.rec, out.in
	// One hourly question per app at a time, held until its answer is
	// recorded, so an ask that waited sees that answer.
	gate := d.answerSem(rec.ID)
	select {
	case gate <- struct{}{}:
	case <-ctx.Done():
		return "stopped"
	}
	defer func() { <-gate }()
	in.Key, in.Scope = htmlfileapps.KeyAIHourly, ""
	never := func() bool {
		in.Rows = d.grants.Rows(rec.ID)
		return htmlfileapps.Decide(in).Kind == htmlfileapps.Never
	}
	if never() {
		return "rate_limited"
	}
	still := func() bool { return d.asks.over(rec.ID, time.Now()) && !never() }
	choice, _ := s.ask(ctx, rec, confirm.Ask{Kind: appcore.RequestAppPower, Scope: htmlfileapps.KeyAIHourly, Power: htmlfileapps.KeyAIHourly}, still)
	now := time.Now()
	tierName := in.Verdict.Tier.String()
	switch {
	case ctx.Err() != nil:
		return "stopped"
	case choice == "":
		if d.asks.over(rec.ID, now) {
			return "rate_limited"
		}
		return ""
	case choice == "allow":
		d.asks.allowToday(rec.ID, now)
		s.a.logApp(rec.ID, htmlfileapps.Activity{Kind: "grant", Power: htmlfileapps.KeyAIHourly, Tier: tierName})
		return ""
	case choice == "never":
		d.grants.Put(htmlfileapps.Grant{AppID: rec.ID, Power: htmlfileapps.KeyAIHourly, Answer: htmlfileapps.AnswerNever, Tier: tierName, At: now.UTC()})
		s.a.logApp(rec.ID, htmlfileapps.Activity{Kind: "never", Power: htmlfileapps.KeyAIHourly, Tier: tierName})
		return "rate_limited"
	}
	d.quietFor(rec.ID, htmlfileapps.KeyAIHourly, time.Hour)
	return "rate_limited"
}

// holdsFullAccess reports whether this load may use full access now without a
// question. Ask AI may then run an engine the person configured by hand, which
// is a command like any other (decision 64). It never asks: it judges the same
// input check builds.
func (s *appSession) holdsFullAccess() bool {
	rec, ok := s.record()
	if !ok {
		return false
	}
	s.mu.Lock()
	loaded := s.loaded
	s.mu.Unlock()
	verdict, _ := s.a.readTier(rec.DocumentPath)
	in := htmlfileapps.Input{
		Verdict:  verdict,
		Loaded:   codeset.Set{Hash: loaded.Hash, Unpinned: loaded.Unpinned},
		Declared: loaded.Can,
		Key:      "full-access",
		Rows:     s.a.htmlFileApps.grants.Rows(rec.ID),
	}
	g := htmlfileapps.Judge(in, verdict.Code, false)
	if g.Step == htmlfileapps.StepGo && g.Decision.ByFollow {
		s.noteFollowedCode(rec.ID, in)
	}
	return g.Step == htmlfileapps.StepGo
}

// askPreamble is the fixed start of every Ask AI system prompt that attaches
// files or none. It is not copy a person sees.
func askPreamble(name string, files int) string {
	if files > 0 {
		return "You are answering a question from the installed app \"" + name + "\". Your answer goes to the app, which shows or uses it. You have no tools. The files the app attached follow its question; read only those.\n\n"
	}
	return "You are answering a question from the installed app \"" + name + "\". Your answer goes to the app, which shows or uses it. You have no tools and cannot read files.\n\n"
}
