package aiedit

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strings"
	"sync"
	"time"
)

const (
	maxStdout      = 4 << 20
	stderrTail     = 4096
	childWaitDelay = 2 * time.Second
)

type adapterFunc func(ctx context.Context, e engine, bin, userPrompt string, o Options, env []string, report func(string)) (Result, error)

var adapters = map[string]adapterFunc{
	"claude":  claudeAdapter,
	"codex":   codexAdapter,
	"agy":     agyAdapter,
	"generic": genericAdapter,
}

// claudeArgs is the headless Claude Code invocation: no tools, no MCP servers
// from the person's config, one turn, streaming output.
func claudeArgs(model, effort string) []string {
	argv := []string{
		"-p",
		"--model", model,
	}
	if slices.Contains(toolEfforts["claude"], effort) {
		argv = append(argv, "--effort", effort)
	}
	return append(argv,
		"--tools", "",
		"--strict-mcp-config",
		"--no-session-persistence",
		"--max-turns", "1",
		"--output-format", "stream-json",
		"--include-partial-messages",
		"--verbose",
		"--append-system-prompt", systemPrompt,
	)
}

// A read-only sandbox still lets codex run shell commands; these features are
// what give it tools.
var codexDisabledFeatures = []string{
	"shell_tool", "unified_exec", "apps", "browser_use", "computer_use",
	"multi_agent", "plugins", "image_generation", "view_image",
}

func codexArgs(dir, outFile, model, effort string) []string {
	argv := []string{
		"exec",
		"--ephemeral", "--ignore-user-config", "--ignore-rules",
		"--skip-git-repo-check",
		"--sandbox", "read-only",
	}
	for _, feature := range codexDisabledFeatures {
		argv = append(argv, "--disable", feature)
	}
	if model != "" {
		argv = append(argv, "-m", model)
	}
	if slices.Contains(toolEfforts["codex"], effort) {
		argv = append(argv, "-c", `model_reasoning_effort="`+effort+`"`)
	}
	return append(argv, "-C", dir, "-o", outFile, "-")
}

type claudeEvent struct {
	Type       string `json:"type"`
	Subtype    string `json:"subtype"`
	Model      string `json:"model"`
	Result     string `json:"result"`
	StopReason string `json:"stop_reason"`
	IsError    bool   `json:"is_error"`
	Event      *struct {
		Delta *struct {
			Type string `json:"type"`
			Text string `json:"text"`
		} `json:"delta"`
	} `json:"event"`
}

func claudeAdapter(ctx context.Context, e engine, bin, userPrompt string, _ Options, env []string, report func(string)) (Result, error) {
	return runClaude(ctx, e, append([]string{bin}, claudeArgs(e.model, e.effort)...), userPrompt, env, report)
}

// runClaude runs one Claude Code child and reads its stream-json output. argv
// names the program in its first entry.
func runClaude(ctx context.Context, e engine, argv []string, userPrompt string, env []string, report func(string)) (Result, error) {
	scratch, err := os.MkdirTemp("", "ai-edit-claude-")
	if err != nil {
		return Result{}, engineFailure(err)
	}
	defer os.RemoveAll(scratch)

	cmd := childCommand(ctx, argv, scratch, env)
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return Result{}, engineFailure(err)
	}
	stderr := &tailBuffer{limit: stderrTail}
	cmd.Stderr = stderr
	if err := startChild(cmd, userPrompt); err != nil {
		return Result{}, engineFailure(err)
	}

	var (
		result    *claudeEvent
		modelSeen = e.model
		// One byte past the cap is enough to know the reply is too large, so no
		// line, however long, ever buffers more than that.
		reader = bufio.NewReaderSize(io.LimitReader(stdout, maxStdout+1), 64<<10)
		read   int
	)
	for {
		line, readErr := reader.ReadString('\n')
		read += len(line)
		if read > maxStdout {
			killChild(cmd)
			cmd.Wait()
			return Result{}, &Error{Code: "engine_failed", Message: "reply too large"}
		}
		if text := strings.TrimSpace(line); text != "" {
			var event claudeEvent
			ok := json.Unmarshal([]byte(text), &event) == nil
			if ok {
				switch {
				case event.Type == "stream_event":
					if event.Event != nil && event.Event.Delta != nil && event.Event.Delta.Type == "text_delta" {
						report(event.Event.Delta.Text)
					}
				case event.Type == "system" && event.Subtype == "init":
					modelSeen = event.Model
				case event.Type == "result":
					seen := event
					result = &seen
				}
			}
		}
		if readErr != nil {
			break
		}
	}
	cmd.Wait()
	if ctx.Err() != nil {
		return Result{}, ctx.Err()
	}
	if result == nil {
		message := fmt.Sprintf("claude exited (%d) without a result", exitCode(cmd))
		if tail := stderr.String(); tail != "" {
			message += ": " + tail
		}
		return Result{}, &Error{Code: "engine_failed", Message: message}
	}
	if result.IsError {
		text := result.Result
		if text == "" {
			text = result.Subtype
		}
		return Result{}, &Error{Code: "engine_failed", Message: text}
	}
	stop := result.StopReason
	if stop == "" {
		stop = result.Subtype
		if stop == "success" {
			stop = "end_turn"
		}
	}
	return Result{HTML: stripFences(result.Result), Model: modelSeen, StopReason: stop}, nil
}

func codexAdapter(ctx context.Context, e engine, bin, userPrompt string, _ Options, env []string, _ func(string)) (Result, error) {
	return runCodex(ctx, e, bin, systemPrompt+"\n\n"+userPrompt, env)
}

var agyDeniedTools = []string{
	"read_file(*)", "write_file(*)", "edit_file(*)",
	"list_dir(*)", "find_by_name(*)", "grep_search(*)",
	"run_command(*)", "command(*)",
	"search_web(*)", "read_url_content(*)", "open_browser_url(*)",
	"browser(*)", "execute_browser_javascript(*)",
	"call_mcp_tool(*)", "invoke_subagent(*)", "define_subagent(*)",
	"manage_subagents(*)", "swarm(*)", "schedule(*)",
	"send_message(*)", "run_workflow(*)", "manage_task(*)",
	"generate_image(*)",
}

func agyMaxPromptBytes() int {
	if runtime.GOOS == "windows" {
		return 30000
	}
	return 120000
}

// resolveAgyModel maps a base Gemini model + reasoning effort into agy's
// combined model flag (e.g. "gemini-4-carbon-high", "gemini-4-neon-xhigh"),
// clamping unsupported efforts (like xhigh on gemini-4-carbon) to high.
func resolveAgyModel(model, effort string) string {
	if model == "" {
		model = "gemini-4-carbon"
	}
	for _, suffix := range []string{"-low", "-medium", "-high", "-xhigh"} {
		if strings.HasSuffix(model, suffix) {
			return model
		}
	}
	allowed := EffortsForModel("agy", model)
	if len(allowed) == 0 {
		allowed = []string{"low", "medium", "high"}
	}
	if effort == "" {
		effort = "high"
	}
	if !slices.Contains(allowed, effort) {
		if slices.Contains(allowed, "high") {
			effort = "high"
		} else {
			effort = allowed[len(allowed)-1]
		}
	}
	return model + "-" + effort
}

type agyStreamEvent struct {
	Event string `json:"event"`
	Init  *struct {
		Model string `json:"model"`
	} `json:"init"`
	StepUpdate *struct {
		TextDelta string `json:"text_delta"`
	} `json:"step_update"`
	Result *struct {
		Status   string `json:"status"`
		Response string `json:"response"`
		Error    string `json:"error"`
	} `json:"result"`
}

func agyAdapter(ctx context.Context, e engine, bin, userPrompt string, _ Options, env []string, report func(string)) (Result, error) {
	return runAgy(ctx, e, bin, systemPrompt+"\n\n"+userPrompt, env, report)
}

// runAgy runs one zero-tool Gemini (agy) child in an empty child work directory
// with a lockdown settings JSON file denying every tool.
func runAgy(ctx context.Context, e engine, bin, prompt string, env []string, report func(string)) (Result, error) {
	if len(prompt) > agyMaxPromptBytes() {
		return Result{}, &Error{Code: "engine_unsupported", Message: "selection is too large for Gemini (agy) CLI"}
	}
	scratch, err := os.MkdirTemp("", "ai-edit-agy-")
	if err != nil {
		return Result{}, engineFailure(err)
	}
	defer os.RemoveAll(scratch)

	workDir := filepath.Join(scratch, "work")
	if err := os.Mkdir(workDir, 0o700); err != nil {
		return Result{}, engineFailure(err)
	}
	settingsJSON, err := json.Marshal(map[string]any{
		"allowNonWorkspaceAccess": false,
		"enableTerminalSandbox":   true,
		"trustedWorkspaces":       []string{},
		"permissions": map[string]any{
			"allow": []string{},
			"deny":  agyDeniedTools,
		},
	})
	if err != nil {
		return Result{}, engineFailure(err)
	}
	settingsPath := filepath.Join(scratch, "lockdown.json")
	if err := os.WriteFile(settingsPath, settingsJSON, 0o600); err != nil {
		return Result{}, engineFailure(err)
	}

	resolvedModel := resolveAgyModel(e.model, e.effort)
	argv := []string{
		bin,
		"--model", resolvedModel,
		"--output-format", "stream-json",
		"--sandbox",
		"--disable-slash-commands",
		"--settings", settingsPath,
		"-p=" + prompt,
	}
	cmd := childCommand(ctx, argv, workDir, env)
	cmd.Stdin = nil
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return Result{}, engineFailure(err)
	}
	stderr := &tailBuffer{limit: stderrTail}
	cmd.Stderr = stderr
	if err := cmd.Start(); err != nil {
		return Result{}, engineFailure(err)
	}

	var (
		resStatus   string
		resResponse string
		resError    string
		hasResult   bool
		modelSeen   = resolvedModel
		reader      = bufio.NewReaderSize(io.LimitReader(stdout, maxStdout+1), 64<<10)
		read        int
	)
	for {
		line, readErr := reader.ReadString('\n')
		read += len(line)
		if read > maxStdout {
			killChild(cmd)
			cmd.Wait()
			return Result{}, &Error{Code: "engine_failed", Message: "reply too large"}
		}
		if text := strings.TrimSpace(line); text != "" {
			var ev agyStreamEvent
			if json.Unmarshal([]byte(text), &ev) == nil {
				switch ev.Event {
				case "init":
					if ev.Init != nil && ev.Init.Model != "" {
						modelSeen = ev.Init.Model
					}
				case "step_update":
					if ev.StepUpdate != nil && ev.StepUpdate.TextDelta != "" {
						report(ev.StepUpdate.TextDelta)
					}
				case "result":
					if ev.Result != nil {
						hasResult = true
						resStatus = ev.Result.Status
						resResponse = ev.Result.Response
						resError = ev.Result.Error
					}
				}
			}
		}
		if readErr != nil {
			break
		}
	}
	cmd.Wait()
	if ctx.Err() != nil {
		return Result{}, ctx.Err()
	}
	if !hasResult {
		message := fmt.Sprintf("agy exited (%d) without a result", exitCode(cmd))
		if tail := stderr.String(); tail != "" {
			message += ": " + tail
		}
		return Result{}, &Error{Code: "engine_failed", Message: message}
	}
	if resStatus != "SUCCESS" {
		message := strings.TrimSpace(resError)
		if message == "" {
			message = strings.ToLower(resStatus)
		}
		if message == "" {
			message = fmt.Sprintf("agy exited (%d)", exitCode(cmd))
		}
		return Result{}, &Error{Code: "engine_failed", Message: message}
	}
	if strings.TrimSpace(resResponse) == "" {
		return Result{}, &Error{Code: "engine_failed", Message: "agy produced no reply"}
	}
	return Result{HTML: stripFences(resResponse), Model: modelSeen, StopReason: "end_turn"}, nil
}

// runCodex runs one codex child and reads the reply file it writes. prompt is
// the whole turn: the system prompt and the request.
func runCodex(ctx context.Context, e engine, bin, prompt string, env []string) (Result, error) {
	scratch, err := os.MkdirTemp("", "ai-edit-codex-")
	if err != nil {
		return Result{}, engineFailure(err)
	}
	defer os.RemoveAll(scratch)
	outFile := filepath.Join(scratch, "last-message.txt")

	argv := append([]string{bin}, codexArgs(scratch, outFile, e.model, e.effort)...)
	cmd := childCommand(ctx, argv, scratch, env)
	stderr := &tailBuffer{limit: stderrTail}
	cmd.Stderr = stderr
	if err := startChild(cmd, prompt); err != nil {
		return Result{}, engineFailure(err)
	}
	cmd.Wait()
	if ctx.Err() != nil {
		return Result{}, ctx.Err()
	}
	code := exitCode(cmd)
	if code != 0 {
		message := fmt.Sprintf("codex exited (%d)", code)
		if tail := stderr.String(); tail != "" {
			message += ": " + tail
		}
		if home := envValue(env, "HOME"); home != "" {
			if _, err := os.Stat(filepath.Join(home, ".codex", "auth.json")); err != nil {
				message += " (not signed in)"
			}
		}
		return Result{}, &Error{Code: "engine_failed", Message: message}
	}
	text, err := readCapped(outFile)
	if err != nil {
		return Result{}, err
	}
	if strings.TrimSpace(string(text)) == "" {
		return Result{}, &Error{Code: "engine_failed", Message: "codex produced no reply"}
	}
	return Result{HTML: stripFences(string(text)), Model: "codex", StopReason: "end_turn"}, nil
}

// readCapped reads the reply file without ever holding more than the cap plus one
// byte. A missing file reads as empty, which the caller reports as no reply.
func readCapped(path string) ([]byte, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, nil
	}
	defer f.Close()
	text, err := io.ReadAll(io.LimitReader(f, maxStdout+1))
	if err != nil {
		return nil, engineFailure(err)
	}
	if len(text) > maxStdout {
		return nil, &Error{Code: "engine_failed", Message: "reply too large"}
	}
	return text, nil
}

// genericAdapter runs a person's own engine in the document's folder only when
// the document may attach its sibling files. Anything else runs in an empty
// folder, so an engine with file tools of its own cannot reach the neighbours.
func genericAdapter(ctx context.Context, e engine, bin, userPrompt string, o Options, env []string, report func(string)) (Result, error) {
	dir := o.BaseDir
	if !o.ContextFiles {
		scratch, err := os.MkdirTemp("", "ai-edit-generic-")
		if err != nil {
			return Result{}, engineFailure(err)
		}
		defer os.RemoveAll(scratch)
		dir = scratch
	}
	return runGeneric(ctx, e, bin, systemPrompt+"\n\n"+userPrompt, dir, env, report)
}

// runGeneric runs a user-configured engine. prompt is the whole turn: the
// system prompt and the request.
func runGeneric(ctx context.Context, e engine, bin, prompt, dir string, env []string, report func(string)) (Result, error) {
	argv := append([]string{bin}, e.command[1:]...)
	viaStdin := true
	for i, arg := range argv {
		if strings.Contains(arg, "{prompt}") {
			viaStdin = false
			argv[i] = strings.ReplaceAll(arg, "{prompt}", prompt)
		}
	}
	cmd := childCommand(ctx, argv, dir, env)
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return Result{}, engineFailure(err)
	}
	stderr := &tailBuffer{limit: stderrTail}
	cmd.Stderr = stderr
	stdin := ""
	if viaStdin {
		stdin = prompt
	}
	if err := startChild(cmd, stdin); err != nil {
		return Result{}, engineFailure(err)
	}

	var out []byte
	buf := make([]byte, 32<<10)
	for {
		n, readErr := stdout.Read(buf)
		if n > 0 {
			out = append(out, buf[:n]...)
			if len(out) > maxStdout {
				killChild(cmd)
				cmd.Wait()
				return Result{}, &Error{Code: "engine_failed", Message: "reply too large"}
			}
			report(string(buf[:n]))
		}
		if readErr != nil {
			break
		}
	}
	cmd.Wait()
	if ctx.Err() != nil {
		return Result{}, ctx.Err()
	}
	if code := exitCode(cmd); code != 0 {
		message := fmt.Sprintf("@%s (%s) exited (%d)", e.name, e.command[0], code)
		if tail := stderr.String(); tail != "" {
			message += ": " + tail
		}
		return Result{}, &Error{Code: "engine_failed", Message: message}
	}
	if strings.TrimSpace(string(out)) == "" {
		return Result{}, &Error{Code: "engine_failed", Message: fmt.Sprintf("@%s produced no reply", e.name)}
	}
	return Result{HTML: stripFences(string(out)), Model: e.name, StopReason: "end_turn"}, nil
}

func childCommand(ctx context.Context, argv []string, dir string, env []string) *exec.Cmd {
	cmd := exec.CommandContext(ctx, argv[0], argv[1:]...)
	cmd.Dir = dir
	cmd.Env = env
	cmd.WaitDelay = childWaitDelay
	prepareProcess(cmd)
	return cmd
}

// startChild feeds stdin through a pipe of our own, so a program that exits
// without reading it cannot turn the write into a process failure.
func startChild(cmd *exec.Cmd, stdin string) error {
	pr, pw, err := os.Pipe()
	if err != nil {
		return err
	}
	cmd.Stdin = pr
	go func() {
		io.WriteString(pw, stdin)
		pw.Close()
	}()
	if err := cmd.Start(); err != nil {
		pw.Close()
		pr.Close()
		return err
	}
	pr.Close()
	return nil
}

func exitCode(cmd *exec.Cmd) int {
	if cmd.ProcessState == nil {
		return -1
	}
	return cmd.ProcessState.ExitCode()
}

func engineFailure(err error) *Error {
	return &Error{Code: "engine_failed", Message: err.Error()}
}

var (
	fenceStart = regexp.MustCompile("^```[a-zA-Z]*\\s*")
	fenceEnd   = regexp.MustCompile("\\s*```$")
)

// stripFences removes a markdown fence a model wrapped its reply in.
func stripFences(text string) string {
	trimmed := strings.TrimSpace(text)
	trimmed = fenceStart.ReplaceAllString(trimmed, "")
	trimmed = fenceEnd.ReplaceAllString(trimmed, "")
	return strings.TrimSpace(trimmed)
}

type tailBuffer struct {
	mu    sync.Mutex
	data  []byte
	limit int
}

func (b *tailBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.data = append(b.data, p...)
	if len(b.data) > b.limit {
		b.data = b.data[len(b.data)-b.limit:]
	}
	return len(p), nil
}

func (b *tailBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return strings.TrimSpace(string(b.data))
}
