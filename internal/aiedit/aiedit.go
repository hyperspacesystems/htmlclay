package aiedit

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"unicode"

	"github.com/panphora/htmlclay/internal/runner"
)

const HelperName = "ai-edit"

// NoToolText is the one message for "no AI tool is set up", everywhere Hyperclay Desktop says it.
// COPY:C19
const NoToolText = "No AI tool is set up yet. Install Claude Code, Codex or Antigravity CLI, then try again."

const systemPrompt = `You edit one HTML element on a static page.
Reply with exactly one complete element: the revised version of the element you are given, keeping its tag and every attribute it already has (id, class, data-*).
Output raw HTML only, no markdown fences, no commentary before or after. Your reply is morphed into the live page verbatim.
The page's stylesheet is external to the element; stay consistent with the class and structure conventions visible in the element you are given.
Never add <script> tags, inline event handlers or javascript: URLs. The page refuses a reply that contains them.`

type Selection struct {
	Start int `json:"start"`
	End   int `json:"end"`
}

// Payload is what ClayJS sends as the wire request payload.
type Payload struct {
	ID          string     `json:"id"`
	EditID      string     `json:"editId"`
	Tag         string     `json:"tag"`
	ElementHTML string     `json:"elementHTML"`
	Comment     string     `json:"comment"`
	Quote       string     `json:"quote,omitempty"`
	Selection   *Selection `json:"selection,omitempty"`
	ContextRefs []string   `json:"contextRefs,omitempty"`
	Page        bool       `json:"page,omitempty"`
}

type Options struct {
	File     string                 // absolute path of the document
	BaseDir  string                 // folder @file references resolve in (the document's folder)
	Default  string                 // default engine name; "" means "claude"
	Engines  map[string][]string    // user-configured engines: name -> argv; "{prompt}" in an arg substitutes the prompt
	Env      []string               // environment for the child; nil means runner.LoginEnv()
	Internal func(path string) bool // reports a path in the server's own state; nil means none
	Models   map[string]string      // engine name -> model; "" or missing is the engine's default
	Efforts  map[string]string      // engine name -> reasoning effort; "" or missing is the engine's default
	Mock     bool                   // deterministic fake reply, for tests and MOCK_MODEL=1
	Status   func(text string)      // lifecycle status for the page; nil means none
	// ContextFiles lets @file references attach the document's sibling files.
	// Hyperclay Desktop sets it only for a document whose code the person or a signed
	// release vouches for; anything else edits with the page alone.
	ContextFiles bool
}

// choose applies the model and effort the person picked for e.
func (o Options) choose(e engine) engine {
	if model := o.Models[e.name]; model != "" {
		e.model = model
	}
	if effort := o.Efforts[e.name]; effort != "" {
		e.effort = effort
	}
	return e
}

type Result struct {
	HTML       string `json:"html"`
	Model      string `json:"model"`
	StopReason string `json:"stopReason"`
}

// Error is a refusal the page shows. Code is one of: invalid_request,
// unknown_engine, invalid_context, engine_unavailable, engine_unsupported,
// engine_failed, declined, incomplete.
type Error struct {
	Code    string
	Message string
}

func (e *Error) Error() string { return e.Message }

// engine is one agent CLI AI editing can start.
type engine struct {
	name    string
	adapter string
	model   string
	effort  string
	command []string
}

var builtinOrder = []string{"claude", "fable", "codex", "agy"}

// BuiltinAgent is the built-in engine the person's default names ("" is
// Claude Code, as in engineNamed), the agent program it runs and its model,
// such as "fable" running Claude Code with claude-fable-5-2. ok is false for
// an engine the person configured by hand.
func BuiltinAgent(def string) (name, agent, model string, ok bool) {
	name = strings.ToLower(def)
	if name == "" {
		name = "claude"
	}
	e, ok := builtinEngines()[name]
	return name, e.adapter, e.model, ok
}

func builtinEngines() map[string]engine {
	return map[string]engine{
		"claude": {name: "claude", adapter: "claude", model: "claude-opus-5-5", effort: "high"},
		"fable":  {name: "fable", adapter: "claude", model: "claude-fable-5-2", effort: "high"},
		"codex":  {name: "codex", adapter: "codex", model: "gpt-5.6-sol", effort: "high"},
		"agy":    {name: "agy", adapter: "agy", model: "gemini-4-carbon", effort: "high"},
	}
}

// A user engine name has to work as a leading @token, and never replaces a
// built-in one.
var userEngineName = regexp.MustCompile(`^[a-z0-9_-]{1,32}$`)

func resolveEngines(configured map[string][]string) map[string]engine {
	engines := builtinEngines()
	for name, command := range configured {
		key := strings.ToLower(name)
		if !userEngineName.MatchString(key) {
			continue
		}
		if _, builtin := engines[key]; builtin {
			continue
		}
		engines[key] = engine{name: key, adapter: "generic", command: command}
	}
	return engines
}

var engineToken = regexp.MustCompile(`^[a-zA-Z0-9_-]+`)

// routeEngine reads a leading bare @word (no dot, no slash) as an engine name.
// @page is a context token, never an engine, and anything else is prose. The
// third result reports whether the comment named a known engine itself.
func routeEngine(comment string, engines map[string]engine, fallback engine) (engine, string, bool, *Error) {
	trimmed := strings.TrimLeftFunc(comment, unicode.IsSpace)
	if !strings.HasPrefix(trimmed, "@") {
		return fallback, comment, false, nil
	}
	rest := trimmed[1:]
	word := engineToken.FindString(rest)
	if word == "" || strings.HasPrefix(rest[len(word):], ".") || strings.HasPrefix(rest[len(word):], "/") {
		return fallback, comment, false, nil
	}
	name := strings.ToLower(word)
	if name == "page" {
		return fallback, comment, false, nil
	}
	chosen, ok := engines[name]
	if !ok {
		return engine{}, "", false, unknownEngine(name, engines)
	}
	return chosen, strings.TrimSpace(rest[len(word):]), true, nil
}

// statusLabel is what the page's status bar calls an agent.
func statusLabel(e engine) string {
	switch e.name {
	case "claude":
		return "Claude Code"
	case "fable":
		return "Fable"
	case "codex":
		return "Codex"
	case "agy":
		return "Gemini"
	}
	return e.name
}

// programLabel names a missing program the way people know it: Fable runs on
// the Claude Code program.
func programLabel(e engine) string {
	switch e.adapter {
	case "claude":
		return "Claude Code"
	case "codex":
		return "Codex"
	case "agy":
		return "Antigravity CLI (agy)"
	}
	return statusLabel(e)
}

// fallbackNames are the other built-in agents a built-in default falls back to
// in order, and nil when the default cannot fall back.
func fallbackNames(defaultName string) []string {
	switch defaultName {
	case "claude", "fable":
		return []string{"codex", "agy"}
	case "codex":
		return []string{"claude", "agy"}
	case "agy":
		return []string{"claude", "codex"}
	}
	return nil
}

// engineProgram is the executable an engine starts.
func engineProgram(e engine) (string, *Error) {
	switch e.adapter {
	case "claude":
		return "claude", nil
	case "codex":
		return "codex", nil
	case "agy":
		return "agy", nil
	case "generic":
		if len(e.command) == 0 {
			return "", &Error{Code: "engine_failed", Message: fmt.Sprintf("engine @%s has an empty command", e.name)}
		}
		return e.command[0], nil
	}
	return e.name, nil
}

// unavailableError is the refusal for an engine whose program is not installed.
func unavailableError(e engine) *Error {
	missing := "`" + e.adapter + "`"
	if e.adapter == "generic" {
		missing = "its command"
	}
	return &Error{
		Code: "engine_unavailable",
		Message: fmt.Sprintf("@%s isn't available: %s was not found on this machine. Install it and sign in, or pick another agent with @claude, @fable, @codex or @agy.",
			e.name, missing),
	}
}

func scriptOnlyError(e engine) *Error {
	return &Error{
		Code:    "engine_unavailable",
		Message: fmt.Sprintf("%s is installed as a script here. Install the Windows app version.", programLabel(e)),
	}
}

func unknownEngine(name string, engines map[string]engine) *Error {
	seen := make(map[string]bool, len(engines))
	known := make([]string, 0, len(engines))
	for _, builtin := range builtinOrder {
		if _, ok := engines[builtin]; ok {
			known = append(known, "@"+builtin)
			seen[builtin] = true
		}
	}
	extra := make([]string, 0, len(engines))
	for key := range engines {
		if !seen[key] {
			extra = append(extra, "@"+key)
		}
	}
	sort.Strings(extra)
	known = append(known, extra...)
	return &Error{
		Code:    "unknown_engine",
		Message: fmt.Sprintf("unknown agent @%s, this server knows %s", name, strings.Join(known, " ")),
	}
}

func buildUserPrompt(p Payload, comment string, contextSections []string, pageText string) string {
	parts := []string{"The element to edit:\n\n" + p.ElementHTML}
	if p.Quote != "" {
		quote := "The user selected this text inside the element: \"" + p.Quote + "\""
		if p.Selection != nil {
			quote += fmt.Sprintf(" (characters %d to %d of the element's text)", p.Selection.Start, p.Selection.End)
		}
		parts = append(parts, quote)
	}
	parts = append(parts, contextSections...)
	if pageText != "" {
		parts = append(parts, "The full page, for context (@page):\n\n"+pageText)
	}
	parts = append(parts, "Request: "+comment)
	return strings.Join(parts, "\n\n")
}

// Run answers one request. progress receives streamed reply text as it arrives
// (may be nil). A cancelled ctx kills the agent and returns ctx.Err().
func Run(ctx context.Context, p Payload, o Options, progress func(text string)) (Result, error) {
	if p.ElementHTML == "" || p.Comment == "" {
		return Result{}, &Error{Code: "invalid_request", Message: "malformed ai-edit request"}
	}
	engines := resolveEngines(o.Engines)
	defaultName := strings.ToLower(o.Default)
	if defaultName == "" {
		defaultName = FirstFound(nil)
	}
	fallback, ok := engines[defaultName]
	if !ok {
		return Result{}, &Error{Code: "unknown_engine", Message: fmt.Sprintf("default engine %q is not configured", defaultName)}
	}
	chosen, comment, explicit, routeErr := routeEngine(p.Comment, engines, fallback)
	if routeErr != nil {
		return Result{}, routeErr
	}
	chosen = o.choose(chosen)
	if chosen.adapter == "unsupported" {
		return Result{}, &Error{
			Code:    "engine_unsupported",
			Message: fmt.Sprintf("@%s can't be used for AI editing: it can read files without asking, and AI editing only runs agents with no tools", chosen.name),
		}
	}
	report := progress
	if report == nil {
		report = func(string) {}
	}
	status := o.Status
	if status == nil {
		status = func(string) {}
	}

	pageText := ""
	if p.Page {
		text, err := os.ReadFile(o.File)
		if err != nil {
			return Result{}, &Error{Code: "invalid_request", Message: "cannot read the document"}
		}
		pageText = string(text)
	}
	sections, err := resolveContext(p.ContextRefs, o.BaseDir, o.Internal, o.ContextFiles)
	if err != nil {
		return Result{}, err
	}
	userPrompt := buildUserPrompt(p, comment, sections, pageText)

	label := chosen.model
	if label == "" {
		label = chosen.name
	}
	if o.Mock {
		status("Editing with " + statusLabel(chosen))
		result, err := mockStream(ctx, p, comment, label, report)
		if err != nil {
			return Result{}, err
		}
		return finish(result)
	}

	program, programErr := engineProgram(chosen)
	if programErr != nil {
		return Result{}, programErr
	}

	env := o.Env
	if env == nil {
		env = runner.LoginEnv()
	}
	bin, lookErr := lookPath(program, env)
	if lookErr != nil && o.Env == nil {
		env = runner.RefreshLoginEnv()
		bin, lookErr = lookPath(program, env)
	}
	if lookErr != nil {
		var candidates []string
		if !explicit {
			candidates = fallbackNames(defaultName)
		}
		if len(candidates) == 0 {
			if errors.Is(lookErr, errScriptOnly) {
				return Result{}, scriptOnlyError(chosen)
			}
			return Result{}, unavailableError(chosen)
		}
		var (
			foundOther   bool
			other        engine
			otherProgram string
			otherBin     string
			scriptEngine *engine
		)
		if errors.Is(lookErr, errScriptOnly) {
			c := chosen
			scriptEngine = &c
		}
		for _, otherName := range candidates {
			cand, ok := engines[otherName]
			if !ok {
				continue
			}
			prog, progErr := engineProgram(cand)
			if progErr != nil {
				continue
			}
			if foundBin, err := lookPath(prog, env); err == nil {
				other, otherProgram, otherBin, foundOther = cand, prog, foundBin, true
				break
			} else if errors.Is(err, errScriptOnly) && scriptEngine == nil {
				c := cand
				scriptEngine = &c
			}
		}
		if !foundOther {
			if scriptEngine != nil {
				return Result{}, scriptOnlyError(*scriptEngine)
			}
			return Result{}, &Error{Code: "engine_unavailable", Message: NoToolText}
		}
		status(fmt.Sprintf("%s isn't installed, editing with %s", programLabel(chosen), statusLabel(other)))
		chosen, program, bin = o.choose(other), otherProgram, otherBin
	} else {
		status("Editing with " + statusLabel(chosen))
	}

	result, err := adapters[chosen.adapter](ctx, chosen, bin, userPrompt, o, env, report)
	if err != nil {
		return Result{}, err
	}
	return finish(result)
}

func finish(result Result) (Result, error) {
	switch result.StopReason {
	case "refusal":
		return Result{}, &Error{Code: "declined", Message: "the model declined this request"}
	case "end_turn":
		return result, nil
	default:
		return Result{}, &Error{Code: "incomplete", Message: fmt.Sprintf("reply incomplete (%s), not applied", result.StopReason)}
	}
}

// IsDocument reports whether a path is a document AI editing serves: .html or
// .htmlclay, any letter case.
func IsDocument(path string) bool {
	switch strings.ToLower(filepath.Ext(path)) {
	case ".html", ".htmlclay":
		return true
	}
	return false
}
