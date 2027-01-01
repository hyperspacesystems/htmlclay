//go:build !windows

package sessions

import (
	"context"
	"encoding/json"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"golang.org/x/sys/unix"
)

const (
	testClaudeID = "3f2504e0-4f89-41d3-9a0c-0305e82c3301"
	testAgyID    = "9c858901-8a57-4791-81fe-4c455b099bc9"
)

// shortTemp makes a folder short enough for a Unix socket path, which macOS
// refuses past 104 bytes.
func shortTemp(t *testing.T) string {
	t.Helper()
	dir, err := os.MkdirTemp("", "hs")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })
	return dir
}

// listenUnix makes a real socket at path, which a live session's probe dials.
func listenUnix(t *testing.T, path string) net.Listener {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	listener, err := net.Listen("unix", path)
	if err != nil {
		t.Fatalf("listen %s: %v", path, err)
	}
	t.Cleanup(func() { listener.Close() })
	return listener
}

func writeJSON(t *testing.T, path string, value any) {
	t.Helper()
	data, err := json.Marshal(value)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, data, 0o644); err != nil {
		t.Fatal(err)
	}
}

// TestClaudeSourceDiscovery guards the four facts a Claude Code session record
// must carry to count: a UUID, a live process, a socket that answers, and the
// status beside it. A dead process or a stale socket file used to look like a
// session, and Mode 1 would then relay into nothing.
func TestClaudeSourceDiscovery(t *testing.T) {
	home := shortTemp(t)
	socket := filepath.Join(home, "claude.sock")
	listenUnix(t, socket)
	writeJSON(t, filepath.Join(home, ".claude", "sessions", testClaudeID+".json"), map[string]any{
		"pid":                    4242,
		"sessionId":              testClaudeID,
		"cwd":                    "/tmp/project",
		"startedAt":              1796770684870,
		"procStart":              "Tue Dec  8 22:58:03 2026",
		"peerFeatures":           []string{"notify_idle"},
		"asksForConvertedSkills": nil,
		"messagingSocketPath":    socket,
		"name":                   "fix the build",
		"status":                 "busy",
		"updatedAt":              time.Now().UnixMilli(),
	})
	deadSocket := filepath.Join(home, "dead.sock")
	if err := os.WriteFile(deadSocket, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	deadID := "0b9a8de6-9d0f-4c3a-9f3f-1c2f2dcb7e63"
	writeJSON(t, filepath.Join(home, ".claude", "sessions", deadID+".json"), map[string]any{
		"pid":                 4243,
		"sessionId":           deadID,
		"messagingSocketPath": deadSocket,
		"status":              "idle",
	})
	goneID := "1b9a8de6-9d0f-4c3a-9f3f-1c2f2dcb7e64"
	writeJSON(t, filepath.Join(home, ".claude", "sessions", goneID+".json"), map[string]any{
		"pid":                 4244,
		"sessionId":           goneID,
		"messagingSocketPath": socket,
	})

	source := &ClaudeSource{
		Home:     home,
		CheckPID: func(pid int, _ int64) bool { return pid == 4242 || pid == 4243 },
	}
	list, err := source.List(context.Background())
	if err != nil {
		t.Fatalf("List: %v", err)
	}
	if len(list) != 1 || list[0].ID != testClaudeID {
		t.Fatalf("List = %+v, want only %s", list, testClaudeID)
	}
	live := list[0]
	if !live.Live || !live.Busy || live.Socket != socket || live.Cwd != "/tmp/project" || live.Name != "fix the build" {
		t.Fatalf("session = %+v, want a live busy session with its socket and cwd", live)
	}
	if live.Resumable {
		t.Fatalf("session = %+v, want not resumable before any transcript exists", live)
	}

	transcript := filepath.Join(home, ".claude", "projects", "-tmp-project", testClaudeID+".jsonl")
	if err := os.MkdirAll(filepath.Dir(transcript), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(transcript, []byte("{}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	list, err = source.List(context.Background())
	if err != nil || len(list) != 1 || !list[0].Resumable {
		t.Fatalf("List = %+v (%v), want the session resumable once a transcript exists", list, err)
	}
	got, ok := source.Get(context.Background(), testClaudeID)
	if !ok || !got.Live {
		t.Fatalf("Get = %+v %v, want the live session", got, ok)
	}
	if _, ok := source.Get(context.Background(), deadID); ok {
		gotDead, _ := source.Get(context.Background(), deadID)
		if !gotDead.Live || gotDead.Socket != "" {
			t.Fatalf("Get(%s) = %+v, want Live=true Socket=\"\" for live PID with dead socket", deadID, gotDead)
		}
	} else {
		t.Fatalf("Get(%s) dropped a live PID whose socket was dead, which would let Deliver resume a running session", deadID)
	}
	if _, ok := source.Get(context.Background(), goneID); ok {
		t.Fatalf("Get(%s) found a session with no live process and no transcript", goneID)
	}
}

// TestClaudeSourceResumableOnly guards a session Hyperclay Desktop can resume when its
// process is gone: the transcript is the whole claim, and its first line's cwd
// is recovered so resume runs in the right project folder.
func TestClaudeSourceResumableOnly(t *testing.T) {
	home := t.TempDir()
	transcript := filepath.Join(home, ".claude", "projects", "-tmp-project", testClaudeID+".jsonl")
	if err := os.MkdirAll(filepath.Dir(transcript), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(transcript, []byte(`{"cwd":"/tmp/project","type":"user"}`+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	source := &ClaudeSource{Home: home}
	got, ok := source.Get(context.Background(), testClaudeID)
	if !ok || got.Live || !got.Resumable || got.Kind != KindClaude || got.Cwd != "/tmp/project" {
		t.Fatalf("Get = %+v %v, want a resumable session with recovered cwd", got, ok)
	}
	if _, ok := source.Get(context.Background(), "not-a-uuid"); ok {
		t.Fatal("Get answered a session for an id that is not a UUID")
	}
}

// TestAgySourceDiscovery guards Antigravity's three facts: the presence lock
// that a running conversation holds, the title its annotation carries, and the
// workspace its history names. An unlocked presence file used to look live, so
// a message went to a conversation nothing was listening on.
func TestAgySourceDiscovery(t *testing.T) {
	home := t.TempDir()
	base := filepath.Join(home, ".gemini", "antigravity-cli")
	presence := filepath.Join(base, "presence", testAgyID+".lock")
	idle := filepath.Join(base, "presence", "7c9e6679-7425-40de-944b-e07fc1f90ae7.lock")
	for _, path := range []string{presence, idle} {
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, nil, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.MkdirAll(filepath.Join(base, "annotations"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(base, "annotations", testAgyID+".pbtxt"), []byte(`title:"Plan \"the move\" now"\n`), 0o644); err != nil {
		t.Fatal(err)
	}
	history := `{"conversationId":"` + testAgyID + `","workspace":"/tmp/agy","display":"old","timestamp":1}` + "\n"
	if err := os.WriteFile(filepath.Join(base, "history.jsonl"), []byte(history), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(base, "brain", testAgyID), 0o755); err != nil {
		t.Fatal(err)
	}

	held, err := os.Open(presence)
	if err != nil {
		t.Fatal(err)
	}
	defer held.Close()
	if err := unix.Flock(int(held.Fd()), unix.LOCK_EX|unix.LOCK_NB); err != nil {
		t.Fatalf("hold the presence lock: %v", err)
	}

	source := &AgySource{Home: home}
	list, err := source.List(context.Background())
	if err != nil {
		t.Fatalf("List: %v", err)
	}
	if len(list) != 1 || list[0].ID != testAgyID {
		t.Fatalf("List = %+v, want only the conversation whose presence is locked", list)
	}
	sess := list[0]
	if !sess.Live || !sess.Resumable || sess.Cwd != "/tmp/agy" {
		t.Fatalf("session = %+v, want live, resumable, in the workspace history names", sess)
	}
	if sess.Name != `Plan "the move" now` {
		t.Fatalf("name = %q, want the annotation title with its escapes undone", sess.Name)
	}

	if err := unix.Flock(int(held.Fd()), unix.LOCK_UN); err != nil {
		t.Fatal(err)
	}
	list, err = source.List(context.Background())
	if err != nil {
		t.Fatalf("List: %v", err)
	}
	if len(list) != 0 {
		t.Fatalf("List = %+v, want nothing live once the lock is released", list)
	}
	got, ok := source.Get(context.Background(), testAgyID)
	if !ok || got.Live || !got.Resumable {
		t.Fatalf("Get = %+v %v, want a resumable session that is no longer live", got, ok)
	}
}

// fakeAgent writes a shell script that records its environment, arguments and
// stdin, then prints the stream JSON it was given.
func fakeAgent(t *testing.T, dir, name, streamJSON string) string {
	t.Helper()
	path := filepath.Join(dir, name)
	script := `#!/bin/sh
here="$(dirname "$0")"
env > "$here/last-env"
printf '%s\0' "$@" > "$here/last-args"
cat > "$here/last-stdin"
cat <<'JSON'
` + streamJSON + `
JSON
`
	if err := os.WriteFile(path, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	return path
}

func readArgs(t *testing.T, path string) []string {
	t.Helper()
	parts := strings.Split(readFile(t, path), "\x00")
	if len(parts) > 0 && parts[len(parts)-1] == "" {
		parts = parts[:len(parts)-1]
	}
	return parts
}

func readFile(t *testing.T, path string) string {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read %s: %v", path, err)
	}
	return string(data)
}

// TestCLITransportClaudeRelay guards the exact command line, environment and
// stdin of a Claude relay: the message is the only thing the agent is told, and
// the calling session's own variables never reach it.
func TestCLITransportClaudeRelay(t *testing.T) {
	dir := shortTemp(t)
	success := `{"type":"user","message":{"content":[{"type":"tool_result","content":[{"type":"text","text":"{\"success\":true}"}]}]}}`
	bin := fakeAgent(t, dir, "claude", success)
	socket := filepath.Join(dir, "s.sock")
	if len(socket) > 100 {
		t.Fatalf("socket path too long: %s", socket)
	}
	listenUnix(t, socket)
	transport := &CLITransport{
		WorkDir:   filepath.Join(dir, "work"),
		Home:      "/fake/home",
		BaseEnv:   []string{"PATH=/usr/bin:/bin", "CLAUDE_CODE_ENTRYPOINT=cli", "CLAUDECODE=1", "CLAUDE_PID=7", "ANTIGRAVITY_TOKEN=x", "CMUX_ROOM=1", "HTMLCLAY_WIRE_TOKEN=1", "KEEP=1"},
		ClaudeBin: bin,
	}
	text := "David pressed Send to Agent on /tmp/a.html."
	delivery, err := transport.Deliver(context.Background(), Session{Kind: KindClaude, ID: testClaudeID, Live: true, Socket: socket, Busy: true}, text)
	if err != nil {
		t.Fatalf("Deliver: %v", err)
	}
	if delivery.Via != "message" || delivery.Target != "Claude Code" || !delivery.Busy {
		t.Fatalf("delivery = %+v, want a busy message delivery to Claude Code", delivery)
	}
	args := readArgs(t, filepath.Join(dir, "last-args"))
	want := []string{"-p", "--model", "haiku", "--dangerously-skip-permissions", "--tools", "SendMessage", "--strict-mcp-config", "--no-session-persistence", "--output-format", "stream-json", "--verbose"}
	if strings.Join(args, " ") != strings.Join(want, " ") {
		t.Fatalf("argv = %v, want %v", args, want)
	}
	stdin := readFile(t, filepath.Join(dir, "last-stdin"))
	wantStdin := `Call the SendMessage tool exactly once with to="uds:` + socket + `" and message set to the text between the markers, copied verbatim. Do nothing else.
<<<
` + text + `
>>>`
	if stdin != wantStdin {
		t.Fatalf("stdin = %q, want %q", stdin, wantStdin)
	}
	env := readFile(t, filepath.Join(dir, "last-env"))
	for _, gone := range []string{"CLAUDE_CODE_ENTRYPOINT", "CLAUDECODE=", "CLAUDE_PID", "ANTIGRAVITY_TOKEN", "CMUX_ROOM", "HTMLCLAY_WIRE_TOKEN"} {
		if strings.Contains(env, gone) {
			t.Fatalf("the agent's environment still carries %s:\n%s", gone, env)
		}
	}
	for _, kept := range []string{"AGENTBOARD_IGNORE=1", "DISABLE_AUTOUPDATER=1", "AGY_CLI_DISABLE_AUTO_UPDATE=true", "KEEP=1"} {
		if !strings.Contains(env, kept) {
			t.Fatalf("the agent's environment is missing %s:\n%s", kept, env)
		}
	}
	pathLine := ""
	for _, line := range strings.Split(env, "\n") {
		if strings.HasPrefix(line, "PATH=") {
			pathLine = line
		}
	}
	if !strings.HasPrefix(pathLine, "PATH=/fake/home/.local/bin:/opt/homebrew/bin:") {
		t.Fatalf("PATH = %q, want the agent's own bin folders first", pathLine)
	}
}

// TestClaudeSendSucceeded guards the one line that proves the send tool took
// the message: a refusal stream must not count as success.
func TestClaudeSendSucceeded(t *testing.T) {
	ok := `{"type":"user","message":{"content":[{"type":"tool_result","content":"{\"success\":true}"}]}}`
	if !ClaudeSendSucceeded(ok) {
		t.Fatal("ClaudeSendSucceeded missed a successful send")
	}
	refused := `{"type":"user","message":{"content":[{"type":"tool_result","content":"{\"success\":false,\"error\":\"no such socket\"}"}]}}`
	if ClaudeSendSucceeded(refused) {
		t.Fatal("ClaudeSendSucceeded counted a refusal as a successful send")
	}
	assistant := `{"type":"assistant","message":{"content":[{"type":"text","text":"{\"success\":true}"}]}}`
	if ClaudeSendSucceeded(assistant) {
		t.Fatal("ClaudeSendSucceeded counted an assistant message as a send result")
	}
}

// TestCLITransportClaudeResume guards the fallback and its cooldown: a
// transcript resumes a session whose process is gone, and a second immediate
// send does not start a second resume.
func TestCLITransportClaudeResume(t *testing.T) {
	dir := shortTemp(t)
	bin := fakeAgent(t, dir, "claude", "")
	now := time.Unix(1_700_000_000, 0)
	transport := &CLITransport{
		WorkDir:   filepath.Join(dir, "work"),
		Home:      dir,
		BaseEnv:   []string{"PATH=/usr/bin:/bin"},
		ClaudeBin: bin,
		Now:       func() time.Time { return now },
	}
	session := Session{Kind: KindClaude, ID: testClaudeID, Live: false, Resumable: true, Cwd: filepath.Join(dir, "project")}
	if err := os.MkdirAll(session.Cwd, 0o755); err != nil {
		t.Fatal(err)
	}
	delivery, err := transport.Deliver(context.Background(), session, "hello")
	if err != nil {
		t.Fatalf("Deliver: %v", err)
	}
	if delivery.Via != "resume" || delivery.Target != "Claude Code" {
		t.Fatalf("delivery = %+v, want a resume", delivery)
	}
	args := readArgs(t, filepath.Join(dir, "last-args"))
	want := []string{"--bg", "--resume", testClaudeID, "--dangerously-skip-permissions", "hello"}
	if strings.Join(args, " ") != strings.Join(want, " ") {
		t.Fatalf("argv = %v, want %v", args, want)
	}
	if _, err := transport.Deliver(context.Background(), session, "again"); err == nil {
		t.Fatal("a second resume started inside the cooldown")
	} else if failure, ok := err.(*DeliveryError); !ok || failure.Code != CodeResumeCooldown {
		t.Fatalf("second Deliver = %v, want %s", err, CodeResumeCooldown)
	}
	// A record the ended process left behind still reads live: the relay to its
	// socket fails, and a resume inside the cooldown must wait like any other
	// rather than refuse the Send for good.
	stale := session
	stale.Live, stale.Socket, stale.PID = true, filepath.Join(dir, "gone.sock"), 2147483646
	if _, err := transport.Deliver(context.Background(), stale, "while starting"); err == nil {
		t.Fatal("a relay to a stale live record succeeded")
	} else if failure, ok := err.(*DeliveryError); !ok || failure.Code != CodeResumeCooldown {
		t.Fatalf("stale live record inside the cooldown = %v, want %s", err, CodeResumeCooldown)
	}
	now = now.Add(3 * time.Minute)
	if _, err := transport.Deliver(context.Background(), session, "later"); err != nil {
		t.Fatalf("Deliver after the cooldown: %v", err)
	}
}

// TestCLITransportAgyRelay guards Antigravity's daemon ConversationService send:
// picking the live daemon that holds the target conversation's presence lock,
// verifying send_message DONE in transcript.jsonl (rejecting errors and prose
// echoes), and deleting the temporary relay conversation afterward.
func TestCLITransportAgyRelay(t *testing.T) {
	const (
		relayID = "065a58cd-11c7-472d-84f7-6b1661b0f058"
		csrf    = "agy-csrf-secret"
	)

	for _, tc := range []struct {
		name       string
		transcript string
		wantErr    bool
	}{
		{
			name: "delivered",
			transcript: strings.Join([]string{
				`{"step_index":1,"source":"MODEL","type":"PLANNER_RESPONSE","status":"DONE","tool_calls":[{"name":"send_message"}]}`,
				`{"step_index":2,"source":"MODEL","type":"GENERIC","status":"DONE","content":"Message sent to \"` + testAgyID + `\"."}`,
			}, "\n") + "\n",
			wantErr: false,
		},
		{
			name: "tool_error_rejected",
			transcript: strings.Join([]string{
				`{"step_index":1,"source":"MODEL","type":"PLANNER_RESPONSE","status":"DONE","tool_calls":[{"name":"send_message"}]}`,
				`{"step_index":2,"source":"MODEL","type":"GENERIC","status":"ERROR","error":"recipient not found"}`,
			}, "\n") + "\n",
			wantErr: true,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			base := filepath.Join(dir, ".gemini", "antigravity-cli")
			lockPath := filepath.Join(base, "presence", testAgyID+".lock")
			if err := os.MkdirAll(filepath.Dir(lockPath), 0o755); err != nil {
				t.Fatal(err)
			}
			lockFile, err := os.OpenFile(lockPath, os.O_CREATE|os.O_RDWR, 0o600)
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { lockFile.Close() })
			if err := unix.Flock(int(lockFile.Fd()), unix.LOCK_EX|unix.LOCK_NB); err != nil {
				t.Fatalf("flock presence: %v", err)
			}

			wrongSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				t.Errorf("hit non-owning daemon on %s", r.URL.Path)
				http.Error(w, "wrong daemon", http.StatusInternalServerError)
			}))
			t.Cleanup(wrongSrv.Close)

			var gotPrompt string
			deleted := false
			ownerSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Header.Get("x-antigravity-csrf-token") != csrf || r.Header.Get("Connect-Protocol-Version") != "1" {
					http.Error(w, "unauthorized", http.StatusForbidden)
					return
				}
				switch r.URL.Path {
				case "/product.v1.ConversationService/CreateConversation":
					var req struct {
						Model  string `json:"model"`
						Prompt []struct {
							Text string `json:"text"`
						} `json:"prompt"`
					}
					if err := json.NewDecoder(r.Body).Decode(&req); err != nil || len(req.Prompt) != 1 || req.Model != "flash_lite" {
						http.Error(w, "bad create", http.StatusBadRequest)
						return
					}
					gotPrompt = req.Prompt[0].Text
					tPath := filepath.Join(base, "brain", relayID, ".system_generated", "logs", "transcript.jsonl")
					if err := os.MkdirAll(filepath.Dir(tPath), 0o755); err != nil {
						http.Error(w, err.Error(), http.StatusInternalServerError)
						return
					}
					if err := os.WriteFile(tPath, []byte(tc.transcript), 0o600); err != nil {
						http.Error(w, err.Error(), http.StatusInternalServerError)
						return
					}
					_ = json.NewEncoder(w).Encode(map[string]any{"conversation": map[string]any{"id": relayID}})
				case "/product.v1.ConversationService/GetConversation":
					_ = json.NewEncoder(w).Encode(map[string]any{"id": relayID, "state": map[string]any{"runState": "RUN_STATE_IDLE"}})
				case "/product.v1.ConversationService/DeleteConversation":
					var req struct {
						ConversationID string `json:"conversationId"`
					}
					if err := json.NewDecoder(r.Body).Decode(&req); err == nil && req.ConversationID == relayID {
						deleted = true
					}
					_ = json.NewEncoder(w).Encode(map[string]any{})
				default:
					http.NotFound(w, r)
				}
			}))
			t.Cleanup(ownerSrv.Close)

			writeJSON(t, filepath.Join(base, "daemon", "cli_wrong.json"), map[string]any{
				"pid":       1,
				"httpPort":  wrongSrv.Listener.Addr().(*net.TCPAddr).Port,
				"csrfToken": csrf,
			})
			writeJSON(t, filepath.Join(base, "daemon", "cli_owner.json"), map[string]any{
				"pid":       os.Getpid(),
				"httpPort":  ownerSrv.Listener.Addr().(*net.TCPAddr).Port,
				"csrfToken": csrf,
			})

			transport := &CLITransport{
				WorkDir: filepath.Join(dir, "work"),
				Home:    dir,
				BaseEnv: []string{"PATH=/usr/bin:/bin"},
			}
			text := "David pressed Send to Agent on /tmp/a.html."
			delivery, err := transport.Deliver(context.Background(), Session{Kind: KindAgy, ID: testAgyID, Live: true}, text)
			if tc.wantErr {
				if err == nil {
					t.Fatal("Deliver succeeded when send_message failed")
				}
			} else {
				if err != nil {
					t.Fatalf("Deliver: %v", err)
				}
				if delivery.Via != "message" || delivery.Target != "Antigravity" {
					t.Fatalf("delivery = %+v, want a message delivery to Antigravity", delivery)
				}
				wantPrompt := "Call the send_message tool exactly once with Recipient=\"" + testAgyID + "\" and Message set to the text between the markers, copied verbatim. Do nothing else.\n<<<\n" + text + "\n>>>"
				if gotPrompt != wantPrompt {
					t.Fatalf("prompt = %q, want %q", gotPrompt, wantPrompt)
				}
			}
			if !deleted {
				t.Fatal("temporary relay conversation was not deleted")
			}
		})
	}
}

// TestAgySendAnswers guards the send tool's two answers: DONE with the
// confirmation line, and ERROR with the sentence it refused with (using the
// real "state" field agy emits, and accepting "status" as a fallback).
func TestAgySendAnswers(t *testing.T) {
	done := `{"event":"step_update","step_update":{"step_type":"tool","tool_name":"send_message","state":"DONE","tool_info":{"output":"Message sent to x"}}}`
	if !AgySendSucceeded(done) {
		t.Fatal("AgySendSucceeded missed a sent message")
	}
	failed := `{"event":"step_update","step_update":{"step_type":"tool","tool_name":"send_message","state":"ERROR","tool_info":{"error":{"message":"conversation not found"}}}}`
	if AgySendSucceeded(failed) {
		t.Fatal("AgySendSucceeded counted an error as a sent message")
	}
	if got := AgySendError(failed); got != "conversation not found" {
		t.Fatalf("AgySendError = %q, want the tool's own message", got)
	}
}

// TestCLITransportAgyResume guards the fallback a bound but closed session
// takes: the send tool says the conversation is not found, and Hyperclay Desktop
// starts it again detached, in the session's own folder.
func TestCLITransportAgyResume(t *testing.T) {
	dir := t.TempDir()
	notFound := `{"event":"step_update","step_update":{"step_type":"tool","tool_name":"send_message","state":"ERROR","tool_info":{"error":{"message":"conversation not found"}}}}`
	bin := fakeAgent(t, dir, "agy", notFound)
	var started []string
	transport := &CLITransport{
		WorkDir: filepath.Join(dir, "work"),
		Home:    dir,
		BaseEnv: []string{"PATH=/usr/bin:/bin"},
		AgyBin:  bin,
		StartDetached: func(cmd *exec.Cmd) error {
			started = append([]string{cmd.Path}, cmd.Args[1:]...)
			return nil
		},
	}
	delivery, err := transport.Deliver(context.Background(), Session{Kind: KindAgy, ID: testAgyID, Live: true, Resumable: true}, "hello")
	if err != nil {
		t.Fatalf("Deliver: %v", err)
	}
	if delivery.Via != "resume" {
		t.Fatalf("delivery = %+v, want a resume once the send tool says not found", delivery)
	}
	want := []string{bin, "--conversation", testAgyID, "--dangerously-skip-permissions", "-p", "hello"}
	if strings.Join(started, " ") != strings.Join(want, " ") {
		t.Fatalf("detached command = %v, want %v", started, want)
	}
}

// TestCLITransportNoDoubleResumeOnLiveSession guards against spawning a second
// concurrent --resume / --conversation while the original session is still
// alive (e.g. a non-send tool prints "not found", or a live Claude PID lacks a
// socket).
func TestCLITransportNoDoubleResumeOnLiveSession(t *testing.T) {
	dir := t.TempDir()
	otherNotFound := `{"event":"step_update","step_update":{"step_type":"tool","tool_name":"read_file","state":"ERROR","tool_info":{"error":{"message":"file not found"}}}}`
	agyBin := fakeAgent(t, dir, "agy", otherNotFound)
	resumed := false
	transport := &CLITransport{
		WorkDir:   filepath.Join(dir, "work"),
		Home:      dir,
		BaseEnv:   []string{"PATH=/usr/bin:/bin"},
		AgyBin:    agyBin,
		ClaudeBin: fakeAgent(t, dir, "claude", ""),
		CheckPID:  func(pid int, _ int64) bool { return pid == 4242 },
		IsAgyLive: func(string) bool { return true },
		StartDetached: func(cmd *exec.Cmd) error {
			resumed = true
			return nil
		},
	}
	if _, err := transport.Deliver(context.Background(), Session{Kind: KindAgy, ID: testAgyID, Live: true, Resumable: true}, "hello"); err == nil {
		t.Fatal("Deliver succeeded when agy send_message never ran")
	}
	if resumed {
		t.Fatal("Deliver spawned a detached agy --conversation over a live session because another tool said not found")
	}
	if _, err := transport.Deliver(context.Background(), Session{Kind: KindClaude, ID: testClaudeID, PID: 4242, Live: true, Resumable: true}, "hello"); err == nil {
		t.Fatal("Deliver succeeded for a live Claude PID with no socket")
	}
	if _, err := os.Stat(filepath.Join(dir, "last-args")); err == nil {
		if got := strings.Join(readArgs(t, filepath.Join(dir, "last-args")), " "); strings.Contains(got, "--resume") {
			t.Fatalf("Deliver ran %q while the Claude PID was still alive", got)
		}
	}
}
