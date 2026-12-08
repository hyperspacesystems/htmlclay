package sessions

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"sync"
	"time"

	"github.com/panphora/htmlclay/internal/runner"
)

const (
	defaultRelayTimeout  = 150 * time.Second
	defaultResumeTimeout = 60 * time.Second
	defaultCooldown      = 2 * time.Minute
)

// The refusal codes a relay answers with.
const (
	CodeRelayFailed    = "relay_failed"
	CodeResumeFailed   = "resume_failed"
	CodeResumeCooldown = "resume_cooldown"
	CodeNotLive        = "not_live"
	CodeEngineMissing  = "engine_missing"
)

var (
	errEngineMissing = &DeliveryError{Code: CodeEngineMissing, Message: "The agent program is not installed on this computer."}
	errCooldown      = &DeliveryError{Code: CodeResumeCooldown, Message: "HTML Clay just started this session. Wait a moment and send again."}
	errNotLive       = &DeliveryError{Code: CodeNotLive, Message: "This session is not running and cannot be resumed."}
	errRelayFailed   = &DeliveryError{Code: CodeRelayFailed, Message: "The session did not take the message."}
)

// CLITransport relays one message by running an agent program's own command
// line. WorkDir is the folder it runs in, Home the person's home folder, and
// BaseEnv the environment it starts from.
type CLITransport struct {
	WorkDir        string
	Home           string
	BaseEnv        []string
	ClaudeBin      string
	AgyBin         string
	RelayTimeout   time.Duration
	ResumeTimeout  time.Duration
	ResumeCooldown time.Duration
	Now            func() time.Time
	StartDetached  func(cmd *exec.Cmd) error
	CheckPID       func(pid int, procStart int64) bool
	IsAgyLive      func(id string) bool

	mu      sync.Mutex
	resumed map[string]time.Time
}

// ScrubEnv is the environment an agent program runs with: none of the
// variables the calling session exports, the ones that stop an update prompt,
// and a PATH that finds the program.
func ScrubEnv(base []string, home string) []string {
	out := make([]string, 0, len(base)+4)
	pathValue := ""
	hasPath := false
	for _, kv := range base {
		key, value, ok := strings.Cut(kv, "=")
		if ok && dropEnvKey(key) {
			continue
		}
		if strings.EqualFold(key, "PATH") {
			pathValue, hasPath = value, true
			continue
		}
		out = append(out, kv)
	}
	var dirs []string
	if home != "" {
		dirs = append(dirs, filepath.Join(home, ".local", "bin"))
	}
	if runtime.GOOS != "windows" {
		dirs = append(dirs, "/opt/homebrew/bin")
	}
	existing := []string{}
	if hasPath {
		existing = filepath.SplitList(pathValue)
	}
	missing := make([]string, 0, len(dirs))
	for _, dir := range dirs {
		found := false
		for _, have := range existing {
			if have == dir {
				found = true
				break
			}
		}
		if !found {
			missing = append(missing, dir)
		}
	}
	if hasPath || len(missing) > 0 {
		out = append(out, "PATH="+strings.Join(append(missing, existing...), string(os.PathListSeparator)))
	}
	return append(out,
		"AGENTBOARD_IGNORE=1",
		"DISABLE_AUTOUPDATER=1",
		"AGY_CLI_DISABLE_AUTO_UPDATE=true",
	)
}

func dropEnvKey(key string) bool {
	for _, prefix := range []string{"CLAUDE_CODE_", "CMUX_", "HTMLCLAY_WIRE_", "ANTIGRAVITY_"} {
		if strings.HasPrefix(key, prefix) {
			return true
		}
	}
	return key == "CLAUDECODE" || key == "CLAUDE_PID"
}

var claudeSuccessRe = regexp.MustCompile(`"success"\s*:\s*true`)

type claudeStreamLine struct {
	Type    string `json:"type"`
	Message struct {
		Content []struct {
			Type    string          `json:"type"`
			Text    string          `json:"text"`
			Content json.RawMessage `json:"content"`
		} `json:"content"`
	} `json:"message"`
}

// ClaudeSendSucceeded reports a stream where the send tool answered success.
func ClaudeSendSucceeded(streamJSON string) bool {
	for _, line := range ndjson(streamJSON) {
		var event claudeStreamLine
		if json.Unmarshal(line, &event) != nil || event.Type != "user" {
			continue
		}
		for _, block := range event.Message.Content {
			if block.Type != "tool_result" {
				continue
			}
			if claudeSuccessRe.MatchString(blockText(block.Text, block.Content)) {
				return true
			}
		}
	}
	return false
}

func blockText(text string, content json.RawMessage) string {
	if text != "" {
		return text
	}
	raw := bytes.TrimSpace(content)
	if len(raw) == 0 {
		return ""
	}
	var str string
	if json.Unmarshal(raw, &str) == nil {
		return str
	}
	var blocks []struct {
		Type string `json:"type"`
		Text string `json:"text"`
	}
	if json.Unmarshal(raw, &blocks) == nil {
		var text strings.Builder
		for _, block := range blocks {
			text.WriteString(block.Text)
			text.WriteString("\n")
		}
		return text.String()
	}
	return string(raw)
}

type agyStreamLine struct {
	Event      string `json:"event"`
	StepUpdate struct {
		StepType string `json:"step_type"`
		ToolName string `json:"tool_name"`
		State    string `json:"state"`
		Status   string `json:"status"`
		ToolInfo struct {
			Output string `json:"output"`
			Error  struct {
				Message string `json:"message"`
			} `json:"error"`
		} `json:"tool_info"`
	} `json:"step_update"`
}

func (s agyStreamLine) stepState() string {
	if s.StepUpdate.State != "" {
		return s.StepUpdate.State
	}
	return s.StepUpdate.Status
}

func agySendSteps(streamJSON string) []agyStreamLine {
	var steps []agyStreamLine
	for _, line := range ndjson(streamJSON) {
		var event agyStreamLine
		if json.Unmarshal(line, &event) != nil || event.Event != "step_update" {
			continue
		}
		if event.StepUpdate.StepType != "tool" || event.StepUpdate.ToolName != "send_message" {
			continue
		}
		steps = append(steps, event)
	}
	return steps
}

// AgySendSucceeded reports a stream where the send tool took the message.
func AgySendSucceeded(streamJSON string) bool {
	for _, step := range agySendSteps(streamJSON) {
		if step.stepState() == "DONE" && strings.HasPrefix(step.StepUpdate.ToolInfo.Output, "Message sent to ") {
			return true
		}
	}
	return false
}

// AgySendError is what the send tool said when it failed, empty when it said
// nothing.
func AgySendError(streamJSON string) string {
	for _, step := range agySendSteps(streamJSON) {
		if step.stepState() == "ERROR" {
			return step.StepUpdate.ToolInfo.Error.Message
		}
	}
	return ""
}

func ndjson(text string) [][]byte {
	var out [][]byte
	for _, line := range bytes.Split([]byte(text), []byte("\n")) {
		if line = bytes.TrimSpace(line); len(line) > 0 {
			out = append(out, line)
		}
	}
	return out
}

func claudeRelayPrompt(socket, text string) string {
	return "Call the SendMessage tool exactly once with to=\"uds:" + socket + "\" and message set to the text between the markers, copied verbatim. Do nothing else.\n<<<\n" + text + "\n>>>"
}

func agyRelayPrompt(id, text string) string {
	return "Call the send_message tool exactly once with Recipient=\"" + id + "\" and Message set to the text between the markers, copied verbatim. Do nothing else.\n<<<\n" + text + "\n>>>"
}

// Deliver relays text into s, by the session's own socket when it is live and
// by resuming it when it is not.
func (t *CLITransport) Deliver(ctx context.Context, s Session, text string) (Delivery, error) {
	if t.WorkDir != "" {
		if err := os.MkdirAll(t.WorkDir, 0o700); err != nil {
			return Delivery{}, &DeliveryError{Code: CodeNotLive, Message: "HTML Clay could not make the folder the agent runs in."}
		}
	}
	switch s.Kind {
	case KindClaude:
		return t.deliverClaude(ctx, s, text)
	case KindAgy:
		return t.deliverAgy(ctx, s, text)
	}
	return Delivery{}, errNotLive
}

func (t *CLITransport) isPIDAlive(pid int) bool {
	if pid <= 0 {
		return false
	}
	if t.CheckPID != nil {
		return t.CheckPID(pid, 0)
	}
	return pidMatches(pid, 0)
}

func (t *CLITransport) isAgyLive(id string) bool {
	if t.IsAgyLive != nil {
		return t.IsAgyLive(id)
	}
	if t.Home == "" || !ValidUUID(id) {
		return false
	}
	return isPresenceLocked(filepath.Join(t.Home, ".gemini", "antigravity-cli", "presence", id+".lock"))
}

func (t *CLITransport) deliverClaude(ctx context.Context, s Session, text string) (Delivery, error) {
	if !ValidUUID(s.ID) {
		return Delivery{}, errNotLive
	}
	relayed := false
	if s.Live && validSocketPath(s.Socket) {
		stdout, _, err := t.run(ctx, t.WorkDir, claudeRelayPrompt(s.Socket, text), t.relayTimeout(), t.claudeBin(),
			"-p", "--model", "haiku", "--dangerously-skip-permissions",
			"--tools", "SendMessage", "--strict-mcp-config",
			"--no-session-persistence", "--output-format", "stream-json", "--verbose")
		if errors.Is(err, errEngineMissing) {
			return Delivery{}, errEngineMissing
		}
		if err == nil && ClaudeSendSucceeded(stdout) {
			return Delivery{Via: "message", Target: LabelFor(KindClaude), Busy: s.Busy}, nil
		}
		relayed = true
	}
	// Never spawn a concurrent --bg --resume while the live process is still
	// alive; only resume when no live process owns the session (or it exited
	// between discovery and relay).
	stillAlive := s.Live && (s.PID <= 0 || t.isPIDAlive(s.PID))
	if s.Resumable && !stillAlive && (!s.Live || !validSocketPath(s.Socket) || !probeSocket(ctx, s.Socket, defaultProbeTimeout)) {
		key := "claude:" + s.ID
		if !t.takeResume(key) {
			return Delivery{}, errCooldown
		}
		_, _, err := t.run(ctx, t.resumeDir(s.Cwd), "", t.resumeTimeout(), t.claudeBin(),
			"--bg", "--resume", s.ID, "--dangerously-skip-permissions", text)
		if err != nil {
			t.clearResume(key)
			if errors.Is(err, errEngineMissing) {
				return Delivery{}, errEngineMissing
			}
			return Delivery{}, &DeliveryError{Code: CodeResumeFailed, Message: "HTML Clay could not resume this session."}
		}
		return Delivery{Via: "resume", Target: LabelFor(KindClaude)}, nil
	}
	if relayed || s.Live {
		return Delivery{}, errRelayFailed
	}
	return Delivery{}, errNotLive
}

func (t *CLITransport) deliverAgy(ctx context.Context, s Session, text string) (Delivery, error) {
	if !ValidUUID(s.ID) {
		return Delivery{}, errNotLive
	}
	toolErr := ""
	relayed := false
	if s.Live || !s.Resumable {
		stdout, _, err := t.run(ctx, t.WorkDir, "", t.relayTimeout(), t.agyBin(),
			"--model", "gemini-4-hydrogen-low", "--dangerously-skip-permissions",
			"--disable-slash-commands", "--output-format", "stream-json",
			"-p", agyRelayPrompt(s.ID, text))
		if errors.Is(err, errEngineMissing) {
			return Delivery{}, errEngineMissing
		}
		if err == nil && AgySendSucceeded(stdout) {
			return Delivery{Via: "message", Target: LabelFor(KindAgy), Busy: s.Busy}, nil
		}
		toolErr = AgySendError(stdout)
		relayed = true
	}
	// Only fall back to detached --conversation resume when the session is not
	// live (or send_message itself reported "not found" AND the presence lock is
	// no longer held), never over an active running conversation.
	canResume := s.Resumable && (!s.Live || (strings.Contains(strings.ToLower(toolErr), "not found") && !t.isAgyLive(s.ID)))
	if canResume {
		key := "agy:" + s.ID
		if !t.takeResume(key) {
			return Delivery{}, errCooldown
		}
		resolvedBin, env, err := t.resolveCommand(t.agyBin())
		if err != nil {
			t.clearResume(key)
			return Delivery{}, errEngineMissing
		}
		cmd := exec.Command(resolvedBin, "--conversation", s.ID, "--dangerously-skip-permissions", "-p", text)
		cmd.Dir = t.resumeDir(s.Cwd)
		cmd.Env = env
		if err := t.startDetached(cmd); err != nil {
			t.clearResume(key)
			if errors.Is(err, exec.ErrNotFound) {
				return Delivery{}, errEngineMissing
			}
			return Delivery{}, &DeliveryError{Code: CodeResumeFailed, Message: "HTML Clay could not resume this session."}
		}
		return Delivery{Via: "resume", Target: LabelFor(KindAgy)}, nil
	}
	if relayed {
		return Delivery{}, errRelayFailed
	}
	return Delivery{}, errNotLive
}

// run executes one agent command and answers its stdout and everything it
// said.
func (t *CLITransport) run(ctx context.Context, dir, stdin string, timeout time.Duration, bin string, args ...string) (string, string, error) {
	resolvedBin, env, err := t.resolveCommand(bin)
	if err != nil {
		return "", "", errEngineMissing
	}
	runCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	cmd := exec.CommandContext(runCtx, resolvedBin, args...)
	cmd.Dir = dir
	cmd.Env = env
	cmd.Stdin = strings.NewReader(stdin)
	var out, errBuf bytes.Buffer
	cmd.Stdout = &out
	cmd.Stderr = &errBuf
	err = cmd.Run()
	stdout := out.String()
	detail := stdout
	if errBuf.Len() > 0 {
		detail += "\n" + errBuf.String()
	}
	if err != nil {
		var execErr *exec.Error
		if errors.As(err, &execErr) || errors.Is(err, exec.ErrNotFound) {
			return stdout, detail, errEngineMissing
		}
	}
	return stdout, detail, err
}

// resolveCommand finds bin on the scrubbed login PATH (retrying once against a
// fresh login PATH when BaseEnv is unset), so Dock-launched builds whose
// process PATH lacks ~/.local/bin or Homebrew still find claude and agy.
func (t *CLITransport) resolveCommand(bin string) (string, []string, error) {
	env := ScrubEnv(t.baseEnv(), t.Home)
	if resolved, ok := lookupInEnv(bin, env); ok {
		return resolved, env, nil
	}
	if t.BaseEnv == nil {
		env = ScrubEnv(runner.RefreshLoginEnv(), t.Home)
		if resolved, ok := lookupInEnv(bin, env); ok {
			return resolved, env, nil
		}
	}
	return "", nil, exec.ErrNotFound
}

func lookupInEnv(bin string, env []string) (string, bool) {
	if bin == "" {
		return "", false
	}
	if filepath.IsAbs(bin) || strings.ContainsRune(bin, filepath.Separator) || strings.Contains(bin, "/") {
		if isExecutableFile(bin) {
			return bin, true
		}
		return "", false
	}
	pathVal := ""
	for _, kv := range env {
		if k, v, ok := strings.Cut(kv, "="); ok && strings.EqualFold(k, "PATH") {
			pathVal = v
			break
		}
	}
	exts := []string{""}
	if runtime.GOOS == "windows" {
		exts = []string{"", ".exe", ".cmd", ".bat"}
	}
	for _, dir := range filepath.SplitList(pathVal) {
		if dir == "" {
			continue
		}
		for _, ext := range exts {
			candidate := filepath.Join(dir, bin+ext)
			if isExecutableFile(candidate) {
				return candidate, true
			}
		}
	}
	return "", false
}

func isExecutableFile(path string) bool {
	fi, err := os.Stat(path)
	if err != nil || fi.IsDir() {
		return false
	}
	if runtime.GOOS == "windows" {
		return true
	}
	return fi.Mode()&0o111 != 0
}

func (t *CLITransport) startDetached(cmd *exec.Cmd) error {
	if t.StartDetached != nil {
		return t.StartDetached(cmd)
	}
	cmd.Stdin, cmd.Stdout, cmd.Stderr = nil, nil, nil
	detach(cmd)
	if err := cmd.Start(); err != nil {
		return err
	}
	go func() { _ = cmd.Wait() }()
	return nil
}

func (t *CLITransport) claudeBin() string {
	if t.ClaudeBin != "" {
		return t.ClaudeBin
	}
	return "claude"
}

func (t *CLITransport) agyBin() string {
	if t.AgyBin != "" {
		return t.AgyBin
	}
	return "agy"
}

func (t *CLITransport) baseEnv() []string {
	if t.BaseEnv != nil {
		return t.BaseEnv
	}
	return runner.LoginEnv()
}

func (t *CLITransport) relayTimeout() time.Duration {
	if t.RelayTimeout > 0 {
		return t.RelayTimeout
	}
	return defaultRelayTimeout
}

func (t *CLITransport) resumeTimeout() time.Duration {
	if t.ResumeTimeout > 0 {
		return t.ResumeTimeout
	}
	return defaultResumeTimeout
}

func (t *CLITransport) now() time.Time {
	if t.Now != nil {
		return t.Now()
	}
	return time.Now()
}

// takeResume reports whether a resume may start now, and records it.
func (t *CLITransport) takeResume(key string) bool {
	cooldown := t.ResumeCooldown
	if cooldown <= 0 {
		cooldown = defaultCooldown
	}
	now := t.now()
	t.mu.Lock()
	defer t.mu.Unlock()
	if at, ok := t.resumed[key]; ok && now.Sub(at) < cooldown {
		return false
	}
	if t.resumed == nil {
		t.resumed = map[string]time.Time{}
	}
	t.resumed[key] = now
	return true
}

func (t *CLITransport) clearResume(key string) {
	t.mu.Lock()
	delete(t.resumed, key)
	t.mu.Unlock()
}

// resumeDir is the folder a resume runs in: the session's own, and the home
// folder when that one is gone.
func (t *CLITransport) resumeDir(cwd string) string {
	if cwd != "" {
		if fi, err := os.Stat(cwd); err == nil && fi.IsDir() {
			return cwd
		}
	}
	if t.Home != "" {
		return t.Home
	}
	return cwd
}
