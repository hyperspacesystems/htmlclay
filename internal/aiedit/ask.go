package aiedit

import (
	"context"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"github.com/panphora/htmlclay/internal/helper"
)

// AskRequest is one Ask AI question from an installed app.
type AskRequest struct {
	System string // the host's preamble and the page's system text
	Prompt string
}

// AskOptions picks the engine, like ToolOptions.
type AskOptions struct {
	Default string
	Engines map[string][]string
	Env     []string
	Models  map[string]string // engine name -> model; "" or missing is the engine's default
	Efforts map[string]string // engine name -> reasoning effort; "" or missing is the engine's default
	Mock    bool
	// AllowGeneric lets an app that already holds full access run an engine the
	// person configured by hand, which is a command like any other (decision 64).
	AllowGeneric bool
	// Dir is the folder a hand-configured engine runs in.
	Dir string
}

// AskResult is the whole answer.
type AskResult struct {
	Text   string
	Engine string
	Model  string
}

var mockAskHang = regexp.MustCompile(`\[mock:hang\]`)

// askAdapters are the engines Ask AI may use. A user-configured one runs with
// whatever tools it has in the HTML file's folder, which needs full access.
var askAdapters = map[string]bool{"claude": true, "codex": true, "agy": true}

// Ask answers one question with no tools, in an empty temporary folder, with
// the person's own instruction files turned off, through the page tool
// runner's engine path. onText gets the answer as it streams (Codex sends it
// whole at the end). A user-configured engine is refused: it runs with
// whatever tools it has in the HTML file's folder, which needs full access.
func Ask(ctx context.Context, q AskRequest, o AskOptions, onText func(string)) (AskResult, error) {
	if onText == nil {
		onText = func(string) {}
	}
	if o.Mock {
		if mockAskHang.MatchString(q.Prompt) {
			<-ctx.Done()
			return AskResult{}, ctx.Err()
		}
		text := "mock answer: " + strings.TrimSpace(q.Prompt)
		for _, part := range strings.SplitAfter(text, " ") {
			onText(part)
		}
		return AskResult{Text: text, Engine: "claude", Model: "mock"}, nil
	}
	named, err := engineNamed(o.Default, o.Engines)
	if err != nil {
		return AskResult{}, err
	}
	if !askAdapters[named.adapter] && !(named.adapter == "generic" && o.AllowGeneric) {
		return AskResult{}, &Error{Code: "engine_unsupported", Message: "Ask AI uses Claude Code, Codex or Gemini (agy)"}
	}
	chosen, bin, env, err := chooseAgent(o.Default, o.Engines, o.Env, false, nil)
	if err != nil {
		return AskResult{}, err
	}
	chosen = Options{Models: o.Models, Efforts: o.Efforts}.choose(chosen)
	var result Result
	switch chosen.adapter {
	case "claude":
		result, err = runAskClaude(ctx, chosen, bin, q.System, q.Prompt, env, onText)
	case "codex":
		result, err = runCodex(ctx, chosen, bin, q.System+"\n\n"+q.Prompt, env)
		if err == nil {
			onText(result.HTML)
		}
	case "agy":
		prompt := q.System + "\n\n" + q.Prompt
		if len(prompt) > agyMaxPromptBytes() {
			return AskResult{}, &Error{Code: "too_large", Message: "the question is too long for Gemini (agy)"}
		}
		result, err = runAgy(ctx, chosen, bin, prompt, env, onText)
	case "generic":
		result, err = runGeneric(ctx, chosen, bin, q.System+"\n\n"+q.Prompt, o.Dir, env, onText)
	default:
		return AskResult{}, &Error{Code: "engine_unsupported", Message: "Ask AI uses Claude Code, Codex or Gemini (agy)"}
	}
	if err != nil {
		return AskResult{}, err
	}
	if _, err := finish(result); err != nil {
		return AskResult{}, err
	}
	return AskResult{Text: result.HTML, Engine: chosen.name, Model: result.Model}, nil
}

// AskReady reports whether Ask has an engine to use, which, and whether it is
// a hand-configured (generic) one, which only an app with full access may use.
func AskReady(def string, configured map[string][]string, allowGeneric bool) (name string, ready, generic bool) {
	chosen, _, _, err := chooseAgent(def, configured, helper.LoginEnv(), false, nil)
	if err != nil {
		return "", false, false
	}
	switch chosen.adapter {
	case "claude", "codex", "agy":
		return chosen.name, true, false
	case "generic":
		if allowGeneric {
			return chosen.name, true, true
		}
	}
	return "", false, false
}

// askSafeModeEnv is Claude Code's --safe-mode as an environment variable:
// versions that have it start with every customization off, and older ones
// ignore it, where the settings file still turns hooks off.
const askSafeModeEnv = "CLAUDE_CODE_SAFE_MODE=1"

// runAskClaude is runToolClaude for Ask AI. The page, not the person, writes
// the prompt, so Claude Code loads none of the person's own customizations
// (hooks, memory, skills, plugins) that could add their text to the answer.
func runAskClaude(ctx context.Context, e engine, bin, systemPrompt, userPrompt string, env []string, report func(string)) (Result, error) {
	scratch, err := os.MkdirTemp("", "htmlclay-ask-claude-")
	if err != nil {
		return Result{}, engineFailure(err)
	}
	defer os.RemoveAll(scratch)
	systemPromptPath := filepath.Join(scratch, "system.md")
	if err := os.WriteFile(systemPromptPath, []byte(systemPrompt), 0o600); err != nil {
		return Result{}, engineFailure(err)
	}
	settingsPath := filepath.Join(scratch, "settings.json")
	if err := os.WriteFile(settingsPath, []byte(`{"disableAllHooks":true}`), 0o600); err != nil {
		return Result{}, engineFailure(err)
	}
	argv := append([]string{bin}, toolClaudeArgs(e.model, systemPromptPath)...)
	argv = append(argv, "--settings", settingsPath)
	if slices.Contains(toolEfforts["claude"], e.effort) {
		argv = append(argv, "--effort", e.effort)
	}
	return runClaude(ctx, e, argv, userPrompt, append(toolEnv(env), askSafeModeEnv), report)
}
