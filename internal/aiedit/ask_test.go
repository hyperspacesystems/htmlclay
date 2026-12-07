package aiedit

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// TestAskMockStreamsAndAnswers: the mock streams parts that join to its answer,
// and holds a [mock:hang] question open until its context ends.
func TestAskMockStreamsAndAnswers(t *testing.T) {
	var parts []string
	result, err := Ask(context.Background(), AskRequest{Prompt: "write a line"}, AskOptions{Mock: true}, func(chunk string) {
		parts = append(parts, chunk)
	})
	if err != nil {
		t.Fatal(err)
	}
	if result.Text != "mock answer: write a line" || strings.Join(parts, "") != result.Text {
		t.Fatalf("result %+v, streamed %v", result, parts)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := Ask(ctx, AskRequest{Prompt: "[mock:hang] write"}, AskOptions{Mock: true}, nil); !errors.Is(err, context.Canceled) {
		t.Fatalf("a hanging question returned %v", err)
	}
}

// TestAskRefusesAUserConfiguredEngine: a user-configured engine runs with
// whatever tools it has in the HTML file's folder, so Ask refuses it. Bug that
// fails it: the default case running runGeneric.
func TestAskRefusesAUserConfiguredEngine(t *testing.T) {
	missing := filepath.Join(t.TempDir(), "not-a-command")
	_, err := Ask(context.Background(), AskRequest{Prompt: "hi"}, AskOptions{
		Default: "generic",
		Engines: map[string][]string{"generic": {missing}},
		Env:     testEnv(t.TempDir()),
	}, nil)
	if got := errorCode(t, err); got != "engine_unsupported" {
		t.Fatalf("a user-configured engine = %q, want engine_unsupported", got)
	}
}

// TestAskRunsAHandConfiguredEngineOnlyWhenAllowed is decision 64: an app that
// already holds full access may run the engine the person configured by hand,
// which is a command like any other. Bug that fails it: the guard dropped, so
// every app can run that command.
func TestAskRunsAHandConfiguredEngineOnlyWhenAllowed(t *testing.T) {
	requireUnix(t)
	dir := t.TempDir()
	writeAgent(t, dir, "mine", "#!/bin/sh\nfor a in \"$@\"; do printf '%s\\n' \"$a\"; done\n")
	mine := filepath.Join(dir, "mine")
	ask := func(allow bool) (AskResult, error) {
		return Ask(context.Background(), AskRequest{Prompt: "write a line"}, AskOptions{
			Default:      "mine",
			Engines:      map[string][]string{"mine": {mine, "{prompt}"}},
			Env:          []string{"PATH=" + dir},
			AllowGeneric: allow,
			Dir:          dir,
		}, nil)
	}
	if _, err := ask(false); errorCode(t, err) != "engine_unsupported" {
		t.Fatalf("a hand-configured engine without full access = %v, want engine_unsupported", err)
	}
	result, err := ask(true)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(result.Text, "write a line") {
		t.Fatalf("the answer %q does not hold the prompt", result.Text)
	}
}

// TestAskNeverFallsBackToAnotherEngine: an app's prompt may hold the person's
// own writing, so it goes only to the AI they picked. Bug that fails it: Ask
// passing fallback: true.
func TestAskNeverFallsBackToAnotherEngine(t *testing.T) {
	requireUnix(t)
	binDir := t.TempDir()
	marker := filepath.Join(t.TempDir(), "ran")
	writeAgent(t, binDir, "codex", "#!/bin/sh\ntouch "+marker+"\n")
	_, err := Ask(context.Background(), AskRequest{Prompt: "hi"}, AskOptions{
		Default: "claude",
		Env:     []string{"PATH=" + binDir},
	}, nil)
	if got := errorCode(t, err); got != "engine_unavailable" {
		t.Fatalf("an ask with no claude = %q, want engine_unavailable", got)
	}
	if _, statErr := os.Stat(marker); statErr == nil {
		t.Fatal("Ask ran the other engine")
	}
}

// TestAskRefusesAPromptTooLongForAgy: a question too long for agy answers
// too_large before the engine runs, so the page is not told to set AI up.
// Bug that fails it: leaving the check to runAgy, whose refusal reads as
// engine_unsupported and the host turns into no_engine.
func TestAskRefusesAPromptTooLongForAgy(t *testing.T) {
	requireUnix(t)
	binDir := t.TempDir()
	marker := filepath.Join(t.TempDir(), "ran")
	writeAgent(t, binDir, "agy", "#!/bin/sh\ntouch "+marker+"\n")
	_, err := Ask(context.Background(), AskRequest{Prompt: strings.Repeat("a", agyMaxPromptBytes()+1)}, AskOptions{
		Default: "agy",
		Env:     []string{"PATH=" + binDir},
	}, nil)
	if got := errorCode(t, err); got != "too_large" {
		t.Fatalf("an over-long question = %q, want too_large", got)
	}
	if _, statErr := os.Stat(marker); statErr == nil {
		t.Fatal("Ask ran agy for a question it knew was too long")
	}
}

// TestAskStartsClaudeWithoutThePersonsCustomizations: the page writes Ask AI's
// prompt, so Claude Code runs in safe mode with hooks off, and no hook of the
// person's can add their own text to the answer the page reads. Bug that fails
// it: Ask calling runToolClaude, which loads the person's settings. It also runs
// the model and effort the person chose. Bug that fails it: Ask ignoring
// AskOptions.Models.
func TestAskStartsClaudeWithoutThePersonsCustomizations(t *testing.T) {
	requireUnix(t)
	binDir := t.TempDir()
	seen := filepath.Join(t.TempDir(), "seen")
	writeAgent(t, binDir, "claude", "#!/bin/sh\nprev=\nfor a in \"$@\"; do echo \"arg:$a\" >> "+seen+"; if [ \"$prev\" = --settings ]; then IFS= read -r line < \"$a\"; echo \"$line\" >> "+seen+"; fi; prev=\"$a\"; done\necho \"env:$CLAUDE_CODE_SAFE_MODE\" >> "+seen+"\nexit 1\n")
	Ask(context.Background(), AskRequest{Prompt: "hi"}, AskOptions{
		Default: "claude",
		Env:     []string{"PATH=" + binDir},
		Models:  map[string]string{"claude": "test-model"},
		Efforts: map[string]string{"claude": "low"},
	}, nil)
	data, err := os.ReadFile(seen)
	if err != nil {
		t.Fatalf("claude never ran: %v", err)
	}
	for _, want := range []string{"arg:--settings", `"disableAllHooks":true`, "env:1", "arg:test-model", "arg:--effort", "arg:low"} {
		if !strings.Contains(string(data), want) {
			t.Errorf("claude saw %q, want %q in it", data, want)
		}
	}
}
