package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"time"

	"github.com/panphora/htmlclay/internal/htmlfileapps"
	"github.com/panphora/htmlclay/internal/pagecall"
	"github.com/panphora/htmlclay/internal/pagegate"
	"github.com/panphora/htmlclay/internal/sessionbind"
	"github.com/panphora/htmlclay/internal/sessions"
)

const (
	agentFileBurst    = 3
	agentFileBurstAt  = 10 * time.Second
	agentFileWindow   = 20
	agentFileWindowAt = 10 * time.Minute
	agentAllBurst     = 10
	agentAllBurstAt   = 10 * time.Second
	agentAllWindow    = 60
	agentAllWindowAt  = 10 * time.Minute
)

// agentSessionHub is the one place Send to Agent discovers sessions, relays a
// message, limits how often a file may send, and keeps two sends of the same
// file from reaching the agent twice.
type agentSessionHub struct {
	mu        sync.Mutex
	sources   map[sessions.Kind]sessions.Source
	transport sessions.Transport
	now       func() time.Time
	perFile   map[string][]time.Time
	global    []time.Time
	flights   map[string]*agentFlight
}

// agentFlight is one relay in progress, and the answer every request waiting
// on it gets.
type agentFlight struct {
	done   chan struct{}
	status int
	reply  []byte
}

func newAgentSessionHub(configDir, home string) *agentSessionHub {
	return &agentSessionHub{
		sources: map[sessions.Kind]sessions.Source{
			sessions.KindClaude: &sessions.ClaudeSource{Home: home},
			sessions.KindAgy:    &sessions.AgySource{Home: home},
		},
		transport: &sessions.CLITransport{
			WorkDir: filepath.Join(configDir, "agent", "relay"),
			Home:    home,
		},
		now:     time.Now,
		perFile: map[string][]time.Time{},
		flights: map[string]*agentFlight{},
	}
}

func (h *agentSessionHub) source(kind sessions.Kind) sessions.Source { return h.sources[kind] }

// allowLocked reports whether path may start a new send now, and records it
// when it may. Caller must hold h.mu.
func (h *agentSessionHub) allowLocked(path string) bool {
	now := h.now()
	if !withinLimit(h.global, now, agentAllBurstAt, agentAllBurst) ||
		!withinLimit(h.global, now, agentAllWindowAt, agentAllWindow) {
		return false
	}
	recent := h.perFile[path]
	if !withinLimit(recent, now, agentFileBurstAt, agentFileBurst) ||
		!withinLimit(recent, now, agentFileWindowAt, agentFileWindow) {
		return false
	}
	h.global = append(pruned(h.global, now, agentAllWindowAt), now)
	h.perFile[path] = append(pruned(recent, now, agentFileWindowAt), now)
	return true
}

func withinLimit(stamps []time.Time, now time.Time, window time.Duration, max int) bool {
	return len(pruned(stamps, now, window)) < max
}

func pruned(stamps []time.Time, now time.Time, window time.Duration) []time.Time {
	kept := stamps[:0:0]
	for _, at := range stamps {
		if now.Sub(at) < window {
			kept = append(kept, at)
		}
	}
	return kept
}

// single joins an already-running relay for path (without burning rate-limit
// quota) or charges the rate limit and starts a new flight. The flight runs
// detached from ctx so closing the browser tab after pressing Send never kills
// the relay subprocess, while waiters still respect their own ctx.
func (h *agentSessionHub) single(ctx context.Context, path string, fn func(relayCtx context.Context) (int, []byte)) (int, []byte) {
	flight, _ := h.start(ctx, path, fn)
	if flight == nil {
		return http.StatusOK, pageFail("rate_limited", "Too many messages sent. Wait a moment and try again.")
	}
	select {
	case <-flight.done:
		return flight.status, flight.reply
	case <-ctx.Done():
		return http.StatusOK, pageFail("rate_limited", "That message is still on its way.")
	}
}

// leadResult is how lead ended.
type leadResult int

const (
	leadAnswered leadResult = iota
	leadRateLimited
	leadBusy
)

// lead runs fn as a new flight for path and waits for it, but never joins a
// flight already running there: a Send from hyperclay.com only takes the answer
// of the relay it started. It ends busy when another flight holds path or ctx
// ended before fn answered.
func (h *agentSessionHub) lead(ctx context.Context, path string, fn func(relayCtx context.Context) (int, []byte)) leadResult {
	flight, started := h.start(ctx, path, fn)
	switch {
	case flight == nil:
		return leadRateLimited
	case !started:
		return leadBusy
	}
	select {
	case <-flight.done:
		return leadAnswered
	case <-ctx.Done():
		return leadBusy
	}
}

// start answers the flight already running for path, or charges the rate
// limit and starts fn as a new one, detached from ctx. It answers nil when the
// rate limit refused a new flight.
func (h *agentSessionHub) start(ctx context.Context, path string, fn func(relayCtx context.Context) (int, []byte)) (*agentFlight, bool) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if flight, running := h.flights[path]; running {
		return flight, false
	}
	if !h.allowLocked(path) {
		return nil, false
	}
	flight := &agentFlight{done: make(chan struct{})}
	h.flights[path] = flight
	relayCtx := context.WithoutCancel(ctx)
	go func() {
		status, reply := fn(relayCtx)
		h.mu.Lock()
		flight.status, flight.reply = status, reply
		delete(h.flights, path)
		h.mu.Unlock()
		close(flight.done)
	}()
	return flight, true
}

// sessionBindings is the file linking HTML files to agent sessions, made on
// first use. Each change to it sends the service the wanted state, whose links
// come from it.
func (a *app) sessionBindings() *sessionbind.Store {
	a.bindingsOnce.Do(func() {
		a.bindings = sessionbind.Open(a.rt.configDir)
		a.bindings.OnChange(func() { a.sendSyncWanted() })
		a.bindings.Changed()
		go func() {
			for range time.Tick(2 * time.Second) {
				if a.bindings.Changed() {
					a.sendSyncWanted()
				}
			}
		}()
	})
	return a.bindings
}

// agentHubInstance is the Send to Agent hub, made on first use.
func (a *app) agentHubInstance() *agentSessionHub {
	a.agentHubOnce.Do(func() {
		a.agentHub = newAgentSessionHub(a.rt.configDir, a.rt.home)
	})
	return a.agentHub
}

// isSessionBound reports a file this host linked to a session, whose bytes are
// still the bytes it linked.
func (a *app) isSessionBound(absPath string) bool {
	path := canonicalPath(absPath)
	b, ok := a.sessionBindings().ForPath(path)
	if !ok {
		return false
	}
	owner, mark, err := appPageGateHost{a: a}.DecideOwner(path)
	return err == nil && owner == htmlfileapps.OwnerYours && mark == b.Mark
}

// agentOffered answers the program a file's Send to Agent calls, and whether
// its page may call it at all.
func (a *app) agentOffered(absPath string) (string, bool) {
	if !a.rt.cfg.AgentSessionsEnabled() {
		return "", false
	}
	path := canonicalPath(absPath)
	b, ok := a.sessionBindings().ForPath(path)
	if !ok {
		return "", false
	}
	if a.sharedOn(path) || a.isInstalledAppDocument(path) {
		return "", false
	}
	owner, mark, err := appPageGateHost{a: a}.DecideOwner(path)
	if err != nil || owner != htmlfileapps.OwnerYours || mark != b.Mark {
		return "", false
	}
	return sessions.LabelFor(sessions.Kind(b.Kind)), true
}

// agentSend is one Send to Agent from a page's tab. The page names only the
// action the person pressed; the host writes the message.
func (a *app) agentSend(ctx context.Context, page pagecall.Ref, body []byte) (int, []byte) {
	var req struct {
		Mode   string `json:"mode"`
		Action string `json:"action"`
	}
	if err := json.Unmarshal(body, &req); err != nil {
		return http.StatusBadRequest, pageFail("invalid_request", "The request is not valid.")
	}
	if req.Mode != "" && req.Mode != "notify" {
		return http.StatusBadRequest, pageFail("invalid_request", "The request is not valid.")
	}
	if !a.rt.cfg.AgentSessionsEnabled() {
		return http.StatusOK, pageFail("sessions_disabled", agentSessionsOffText)
	}
	action := req.Action
	if action == "" {
		action = "answers"
	}
	switch action {
	case "answers", "review", "feedback", "done", "send":
	default:
		return http.StatusBadRequest, pageFail("invalid_request", "The request is not valid.")
	}
	// Check for a host binding before running the served-folder claim gate so
	// an unbound page cannot raise a folder dialog for a send that will refuse.
	if _, ok := a.sessionBindings().ForPath(canonicalPath(page.Path)); !ok {
		return http.StatusOK, pageFail("not_bound", "This HTML file is not linked to an agent session.")
	}
	res, code, message := a.pageGate().Check(ctx, page, pagegate.AgentNotifyNeed())
	if code != "" {
		return http.StatusOK, pageFail(code, message)
	}
	b, ok := a.sessionBindings().ForPath(res.Path)
	if !ok {
		return http.StatusOK, pageFail("not_bound", "This HTML file is not linked to an agent session.")
	}
	if b.Mark != res.Mark {
		a.sessionBindings().Delete(b.ID)
		return http.StatusOK, pageFail("not_bound", "This HTML file changed since it was linked, so its session link was cleared.")
	}
	if sessionbind.HasControlChars(res.Path) || strings.Contains(res.Path, ">>>") {
		return http.StatusOK, pageFail("invalid_request", "This HTML file path cannot be relayed safely.")
	}
	hub := a.agentHubInstance()
	return hub.single(ctx, res.Path, func(relayCtx context.Context) (int, []byte) {
		return a.relayAgentMessage(relayCtx, res.Path, b, action)
	})
}

// shellQuote quotes path so spaces, parentheses, or shell metacharacters in a
// file or folder name cannot split or inject commands when the target agent
// runs the notify command.
func shellQuote(path string) string {
	if runtime.GOOS == "windows" {
		return `"` + strings.ReplaceAll(path, `"`, `\"`) + `"`
	}
	return "'" + strings.ReplaceAll(path, "'", `'\''`) + "'"
}

// notifyCommand is the command a bound file's agent runs to read the answers,
// with the file's path quoted.
func notifyCommand(path string, b sessionbind.Binding) string {
	onNotify := b.OnNotify
	if onNotify == "" {
		onNotify = sessionbind.DefaultOnNotify
	}
	return strings.ReplaceAll(onNotify, "{path}", shellQuote(path))
}

// relayToBinding sends one host-written message into the session b links. A
// closed session is reopened in the background, the way its transport does.
func (a *app) relayToBinding(ctx context.Context, b sessionbind.Binding, msg string) (sessions.Delivery, error) {
	sess, ok := a.agentSessionOf(ctx, b)
	if !ok {
		sess = sessions.Session{Kind: sessions.Kind(b.Kind), ID: b.Session, Name: b.Name, Cwd: b.Cwd}
	}
	if sess.Cwd == "" {
		sess.Cwd = b.Cwd
	}
	return a.agentHubInstance().transport.Deliver(ctx, sess, msg)
}

// relayAgentMessage sends one host-written message into the bound session.
func (a *app) relayAgentMessage(ctx context.Context, path string, b sessionbind.Binding, action string) (int, []byte) {
	msg := fmt.Sprintf("Send to Agent was pressed on %s. Read the answers with: %s\n(Delivered by Hyperclay Desktop. This HTML file is linked to this session; Hyperclay Desktop checked it is yours and not downloaded.)", path, notifyCommand(path, b))
	delivery, err := a.relayToBinding(ctx, b, msg)
	a.noteAgentActivity(path, b.Kind, action, delivery.Via, err, remoteActivity{})
	if err != nil {
		code, sentence := relayFailure(err)
		return http.StatusOK, pageFail(code, sentence)
	}
	reply, _ := json.Marshal(struct {
		OK     bool   `json:"ok"`
		Via    string `json:"via"`
		Target string `json:"target"`
		Busy   bool   `json:"busy"`
	}{true, delivery.Via, delivery.Target, delivery.Busy})
	return http.StatusOK, reply
}

// relayFailure is a relay error as the code and sentence the page shows.
func relayFailure(err error) (string, string) {
	var failure *sessions.DeliveryError
	if errors.As(err, &failure) {
		return failure.Code, failure.Message
	}
	return sessions.CodeRelayFailed, "The session did not take the message."
}

// remoteActivity marks an activity line for a Send that came through
// hyperclay.com: where the press came from and the Send's id. It is empty for
// a Send on this computer, so those lines keep their shape.
type remoteActivity struct {
	Source string
	Send   string
}

// noteAgentActivity appends one line to the agent activity log. It holds the
// file's name, never its path, and never the message.
func (a *app) noteAgentActivity(path, kind, action, via string, err error, remote remoteActivity) {
	ok := err == nil
	code := ""
	if !ok {
		code, _ = relayFailure(err)
	}
	mode := "notify"
	if action == "turn" {
		mode = "turn"
	}
	line, marshalErr := json.Marshal(struct {
		At     string `json:"at"`
		File   string `json:"file"`
		Kind   string `json:"kind"`
		Mode   string `json:"mode"`
		Action string `json:"action"`
		Via    string `json:"via"`
		OK     bool   `json:"ok"`
		Code   string `json:"code,omitempty"`
		Source string `json:"source,omitempty"`
		Send   string `json:"send,omitempty"`
	}{
		At:     time.Now().UTC().Format(time.RFC3339),
		File:   filepath.Base(path),
		Kind:   kind,
		Mode:   mode,
		Action: action,
		Via:    via,
		OK:     ok,
		Code:   code,
		Source: remote.Source,
		Send:   remote.Send,
	})
	if marshalErr != nil {
		return
	}
	dir := filepath.Join(a.rt.configDir, "agent")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return
	}
	f, openErr := os.OpenFile(filepath.Join(dir, "activity.jsonl"), os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
	if openErr != nil {
		return
	}
	defer f.Close()
	_, _ = f.Write(append(line, '\n'))
}
