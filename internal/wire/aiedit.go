package wire

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"time"

	"github.com/panphora/htmlclay/internal/aiedit"
	"github.com/panphora/htmlclay/internal/pathrel"
)

// The built-in ai-edit helper. ClayJS sends a named request with helper
// "ai-edit"; this server answers it itself, from internal/aiedit, with no
// declaration, no approval and without the document's handler slot. Only the
// AI Editing switch gates it, and one request runs per document at a time.

const (
	aiEditBudget = 5 * time.Minute
	// sessionTurnBudget is how long a Cmd+J live-session turn watches its file.
	// It is longer than one-shot AI editing because a person is talking to a live
	// session, not waiting on a single engine run.
	sessionTurnBudget = 15 * time.Minute
	// sessionListBudget bounds auditioning the sessions a page may pick from.
	sessionListBudget   = 5 * time.Second
	aiEditProgressEvery = 250 * time.Millisecond
	maxAIEditEnvelope   = 1 << 20
	aiEditOffText       = "AI Editing is off. Turn it on in Hyperclay Desktop's menu."
	aiEditAskText       = "Allow this version of the page in Hyperclay Desktop to run AI editing."
)

// HelperMeta is one helper's entry in a document's discovery.
type HelperMeta struct {
	Name  string `json:"name"`
	State string `json:"state"`
	// Sessions says this document may send to agent sessions from its own
	// Cmd+J bar.
	Sessions bool   `json:"sessions,omitempty"`
	Note     string `json:"note,omitempty"`
}

type AIEditRun struct {
	ID     string
	Cancel context.CancelFunc
}

type aiEditRegistry struct {
	Mu      sync.Mutex
	Running map[string]AIEditRun // document path -> its one request in flight
}

// HelperDiscovery is the built-in helpers this server offers for file.
func (s *Core) HelperDiscovery(file string) (string, []HelperMeta) {
	mode, _ := s.Hub.handlerMode(file)
	var meta []HelperMeta
	for _, entry := range []func(string) (HelperMeta, bool){s.aiEditMeta, s.pageToolMeta} {
		if m, ok := entry(file); ok {
			meta = append(meta, m)
		}
	}
	return mode, meta
}

func encodeHelperJSON(value any) json.RawMessage {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(value); err != nil {
		return nil
	}
	return json.RawMessage(bytes.TrimSuffix(buf.Bytes(), []byte("\n")))
}

// AgentSessionPolicy is the live-session half of the ai-edit helper: the
// sessions a document may pick from, one turn sent into one of them, and the
// undo of a finished turn. A Policy that does not implement it offers no Cmd+J
// sessions at all.
type AgentSessionPolicy interface {
	AgentSessionsOffered(document string) bool
	ListAgentSessions(ctx context.Context, document, root, docURL string) (any, error)
	RunAgentSessionTurn(ctx context.Context, req SessionTurnRequest, status func(text string)) (SessionTurnResult, error)
	UndoAgentSessionTurn(ctx context.Context, document, turnID string) error
}

// AIToolPolicy is a policy that knows whether an AI tool is set up on this
// computer and whether a live agent session is bound to a document. A policy
// without it is taken to have a tool.
type AIToolPolicy interface {
	AIToolReady() bool
	AgentSessionBound(document string) bool
}

// aiToolMissing reports that nothing could answer an AI request for file: no AI
// tool is set up, and no live agent session is bound to it.
func (s *Core) aiToolMissing(file string, sessions bool) bool {
	tp, ok := s.policy.(AIToolPolicy)
	if !ok || tp.AIToolReady() {
		return false
	}
	return !(sessions && tp.AgentSessionBound(file))
}

// SessionTurnRequest is one Cmd+J turn as the page describes it. The page names
// a session by the opaque handle list-sessions gave it, never by its id.
type SessionTurnRequest struct {
	Document      string
	Root          string
	DocumentURL   string
	SessionHandle string
	EditID        string
	Tag           string
	ElementHTML   string
	Comment       string
	Quote         string
	ContextRefs   []string
}

// SessionTurnResult is what a finished turn answers the page.
type SessionTurnResult struct {
	Mode          string `json:"mode"`
	TurnID        string `json:"turnId"`
	Target        string `json:"target"`
	UndoAvailable bool   `json:"undoAvailable"`
	Note          string `json:"note,omitempty"`
}

func (s *Core) agentSessions() (AgentSessionPolicy, bool) {
	sp, ok := s.policy.(AgentSessionPolicy)
	return sp, ok
}

func (s *Core) aiEditOffered() bool {
	return s.policy.AIEditOffered()
}

// aiEditMeta is the discovery entry for a document, when this server offers AI
// editing for it.
func (s *Core) aiEditMeta(file string) (HelperMeta, bool) {
	if !s.aiEditOffered() || !aiedit.IsDocument(file) {
		return HelperMeta{}, false
	}
	state := "unavailable"
	on, ask := s.policy.AIEditFor(file)
	if on || ask {
		state = "ready"
	}
	meta := HelperMeta{Name: aiedit.HelperName, State: state}
	if sp, ok := s.agentSessions(); ok && sp.AgentSessionsOffered(file) {
		meta.Sessions = true
	}
	if meta.State == "ready" && s.aiToolMissing(file, meta.Sessions) {
		meta.State, meta.Note = "unavailable", aiedit.NoToolText
	}
	return meta, true
}

func (s *Core) publishAIEdit(request Envelope, typ, text string, payload any) {
	env := Envelope{
		V:      1,
		Type:   typ,
		ID:     request.ID,
		From:   "process",
		File:   request.File,
		Helper: request.Helper,
		Text:   text,
	}
	if payload != nil {
		env.Payload = encodeHelperJSON(payload)
	}
	if len(encodeHelperJSON(env)) > maxAIEditEnvelope {
		env.Type = "wire/error"
		env.Text = "the rewrite does not fit in a wire envelope"
		env.Payload = encodeHelperJSON(map[string]string{"source": "host", "code": "helper_result_too_large"})
	}
	s.Hub.Publish(request.File, env)
}

func (s *Core) refuseAIEdit(request Envelope, source, code, text string) {
	s.publishAIEdit(request, "wire/error", text, map[string]string{"source": source, "code": code})
}

// startAIEdit registers the request and runs it in the background. The caller
// has already checked the document's token.
func (s *Core) startAIEdit(doc Document, request Envelope) {
	if request.Type == "wire/describe" {
		s.refuseAIEdit(request, "host", "invalid_type", "ai-edit does not support wire/describe")
		return
	}
	// Mode 2 live-session operations (list-sessions, session-turn, undo-turn)
	// are governed by AgentSessionsEnabled + pagegate rather than one-shot
	// AIEditFor, so opening Cmd+J on an untrusted file never pops AskAIEdit,
	// turning off one-shot AI Editing still allows live-session turns and Undo,
	// and turning off Agent Sessions reaches RunAgentSessionTurn's exact copy.
	var opCheck struct {
		Op            string `json:"op"`
		SessionHandle string `json:"sessionHandle"`
		TurnID        string `json:"turnId"`
	}
	if len(request.Payload) > 0 {
		if err := json.Unmarshal(request.Payload, &opCheck); err != nil {
			s.refuseAIEdit(request, "application", "invalid_request", "malformed ai-edit request")
			return
		}
	}
	switch {
	case opCheck.Op == "list-sessions":
		s.listAgentSessions(doc, request)
		return
	case opCheck.Op == "undo-turn":
		s.undoAgentSessionTurn(doc, request, opCheck.TurnID)
		return
	case opCheck.Op == "session-turn" || opCheck.SessionHandle != "":
		s.startAgentSessionTurn(doc, request, opCheck.SessionHandle, payloadFrom(request))
		return
	}
	if on, ask := s.policy.AIEditFor(doc.Path); !on {
		if ask {
			s.policy.AskAIEdit(doc.Path)
			s.refuseAIEdit(request, "host", "helper_not_granted", aiEditAskText)
			return
		}
		s.refuseAIEdit(request, "host", "helper_not_granted", aiEditOffText)
		return
	}

	var payload aiedit.Payload
	if err := json.Unmarshal(request.Payload, &payload); err != nil {
		s.refuseAIEdit(request, "application", "invalid_request", "malformed ai-edit request")
		return
	}

	ctx, cancel := context.WithTimeout(context.Background(), aiEditBudget)
	s.AIEdit.Mu.Lock()
	if s.AIEdit.Running == nil {
		s.AIEdit.Running = make(map[string]AIEditRun)
	}
	if run, busy := s.AIEdit.Running[doc.Path]; busy {
		s.AIEdit.Mu.Unlock()
		cancel()
		if run.ID == request.ID {
			s.refuseAIEdit(request, "host", "duplicate_request", "a request with this id is already running")
			// This refusal is about the second request. Left retained, it would win
			// the id's one remembered outcome and a reconnect would replay it
			// instead of the running request's real answer.
			s.Hub.forgetTerminal(request.File, request.ID)
		} else {
			s.refuseAIEdit(request, "host", "helper_busy", "an AI edit is already running on this document")
		}
		return
	}
	s.AIEdit.Running[doc.Path] = AIEditRun{ID: request.ID, Cancel: cancel}
	s.AIEdit.Mu.Unlock()
	// An accepted request starts with no stale outcome under its id.
	s.Hub.forgetTerminal(request.File, request.ID)

	s.publishAIEdit(request, "wire/ack", "", map[string]any{"mode": "jsonl", "budgetMs": aiEditBudget.Milliseconds()})
	go s.RunAIEdit(ctx, cancel, doc.Path, request, payload)
}

// payloadFrom reads the ai-edit payload a session turn's page sent.
func payloadFrom(request Envelope) aiedit.Payload {
	var payload aiedit.Payload
	if len(request.Payload) > 0 {
		_ = json.Unmarshal(request.Payload, &payload)
	}
	return payload
}

// listAgentSessions answers the sessions a document may pick from. It takes no
// per-document run slot: opening the Cmd+J bar must answer at once.
func (s *Core) listAgentSessions(doc Document, request Envelope) {
	sp, ok := s.agentSessions()
	if !ok || !sp.AgentSessionsOffered(doc.Path) {
		s.publishAIEdit(request, "wire/done", "", emptySessionList())
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), sessionListBudget)
	go func() {
		defer cancel()
		res, err := sp.ListAgentSessions(ctx, doc.Path, "", "")
		if err != nil {
			s.publishAIEdit(request, "wire/done", "", emptySessionList())
			return
		}
		s.publishAIEdit(request, "wire/done", "", res)
	}()
}

func emptySessionList() map[string]any {
	return map[string]any{"enabled": false, "bound": nil, "sessions": []any{}}
}

// undoAgentSessionTurn puts back the version a finished turn replaced.
func (s *Core) undoAgentSessionTurn(doc Document, request Envelope, turnID string) {
	sp, ok := s.agentSessions()
	if !ok {
		s.refuseAIEdit(request, "host", "sessions_unavailable", sessionUnavailableText)
		return
	}
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), aiEditBudget)
		defer cancel()
		if err := sp.UndoAgentSessionTurn(ctx, doc.Path, turnID); err != nil {
			s.refuseAIEdit(request, "host", "undo_unavailable", err.Error())
			return
		}
		s.publishAIEdit(request, "wire/done", "", map[string]any{"ok": true, "restored": true})
	}()
}

const sessionUnavailableText = "This HTML file cannot send to agent sessions."

const sessionTimeoutText = "Stopped watching after 15 minutes, but later edits to this HTML file still save normally."

// startAgentSessionTurn registers one turn's run slot and watches for it in the
// background. The slot lives as long as the watch, which a page's own wire/cancel
// ends without touching the agent session.
func (s *Core) startAgentSessionTurn(doc Document, request Envelope, handle string, payload aiedit.Payload) {
	sp, ok := s.agentSessions()
	if !ok {
		s.refuseAIEdit(request, "host", "sessions_unavailable", sessionUnavailableText)
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), sessionTurnBudget)
	s.AIEdit.Mu.Lock()
	if s.AIEdit.Running == nil {
		s.AIEdit.Running = make(map[string]AIEditRun)
	}
	if run, busy := s.AIEdit.Running[doc.Path]; busy {
		s.AIEdit.Mu.Unlock()
		cancel()
		if run.ID == request.ID {
			s.refuseAIEdit(request, "host", "duplicate_request", "a request with this id is already running")
			s.Hub.forgetTerminal(request.File, request.ID)
		} else {
			s.refuseAIEdit(request, "host", "helper_busy", "An AI edit is already running on this HTML file.")
		}
		return
	}
	s.AIEdit.Running[doc.Path] = AIEditRun{ID: request.ID, Cancel: cancel}
	s.AIEdit.Mu.Unlock()
	s.Hub.forgetTerminal(request.File, request.ID)

	s.publishAIEdit(request, "wire/ack", "", map[string]any{"mode": "session", "budgetMs": sessionTurnBudget.Milliseconds()})

	go func() {
		release := func() {
			cancel()
			s.AIEdit.Mu.Lock()
			if run, ok := s.AIEdit.Running[doc.Path]; ok && run.ID == request.ID {
				delete(s.AIEdit.Running, doc.Path)
			}
			s.AIEdit.Mu.Unlock()
		}
		status := func(text string) {
			s.publishAIEdit(request, "wire/status", text, nil)
		}
		result, err := sp.RunAgentSessionTurn(ctx, SessionTurnRequest{
			Document:      doc.Path,
			SessionHandle: handle,
			EditID:        payload.EditID,
			Tag:           payload.Tag,
			ElementHTML:   payload.ElementHTML,
			Comment:       payload.Comment,
			Quote:         payload.Quote,
			ContextRefs:   payload.ContextRefs,
		}, status)
		ctxErr := ctx.Err() // read before release, whose cancel() would set it
		release()
		switch {
		case err == nil:
			s.publishAIEdit(request, "wire/done", "", result)
		case errors.Is(ctxErr, context.DeadlineExceeded):
			s.refuseAIEdit(request, "host", "turn_timeout", sessionTimeoutText)
		case ctxErr != nil || errors.Is(err, context.Canceled):
			s.refuseAIEdit(request, "host", "helper_cancelled", "helper cancelled")
		default:
			s.refuseAIEdit(request, "application", "session_turn_failed", err.Error())
		}
	}()
}

func (s *Core) RunAIEdit(ctx context.Context, cancel context.CancelFunc, file string, request Envelope, payload aiedit.Payload) {
	// The slot is released before the terminal frame goes out, so a page that
	// sends its next request on seeing that frame is never refused as busy.
	release := func() {
		cancel()
		s.AIEdit.Mu.Lock()
		if run, ok := s.AIEdit.Running[file]; ok && run.ID == request.ID {
			delete(s.AIEdit.Running, file)
		}
		s.AIEdit.Mu.Unlock()
	}

	var def string
	var engines map[string][]string
	def, engines = s.policy.AIEditEngines()
	opts := aiedit.Options{
		File:     file,
		BaseDir:  filepath.Dir(file),
		Default:  def,
		Engines:  engines,
		Models:   s.policy.AIEditModels(),
		Efforts:  s.policy.AIEditEfforts(),
		Internal: s.docs.Internal,
		Mock:     os.Getenv("MOCK_MODEL") == "1",
		Status: func(text string) {
			s.publishAIEdit(request, "wire/status", text, nil)
		},
		ContextFiles: s.policy.AIEditFiles(file),
	}

	var progressMu sync.Mutex
	var completed int
	var last time.Time
	progress := func(text string) {
		progressMu.Lock()
		defer progressMu.Unlock()
		completed += len(text)
		now := time.Now()
		if !last.IsZero() && now.Sub(last) < aiEditProgressEvery {
			return
		}
		last = now
		s.publishAIEdit(request, "wire/status", fmt.Sprintf("Writing, %.1f KB", float64(completed)/1024),
			map[string]any{"progress": map[string]any{"completed": completed, "unit": "bytes"}})
	}

	result, err := aiedit.Run(ctx, payload, opts, progress)
	ctxErr := ctx.Err() // read before release, whose cancel() would set it
	release()
	switch {
	case err == nil:
		if opts.ContextFiles {
			s.policy.NoteAIEditResult(file, payload.ElementHTML, payload.Tag, result.HTML)
		}
		s.publishAIEdit(request, "wire/done", "", result)
	case errors.Is(ctxErr, context.DeadlineExceeded):
		s.refuseAIEdit(request, "host", "helper_timeout", "the AI edit did not finish within five minutes")
	case ctxErr != nil:
		s.refuseAIEdit(request, "host", "helper_cancelled", "helper cancelled")
	default:
		var coded *aiedit.Error
		if errors.As(err, &coded) {
			s.refuseAIEdit(request, "application", coded.Code, coded.Message)
		} else {
			s.refuseAIEdit(request, "application", "engine_failed", err.Error())
		}
	}
}

// cancelAIEdit cancels the running AI edit on a document when its id matches,
// and reports whether it did.
func (s *Core) cancelAIEdit(file, id string) bool {
	s.AIEdit.Mu.Lock()
	defer s.AIEdit.Mu.Unlock()
	run, ok := s.AIEdit.Running[file]
	if !ok || run.ID != id {
		return false
	}
	run.Cancel()
	return true
}

// CancelAIEditFor cancels the AI request running on one document: the person
// took AI editing away from it.
func (s *Core) CancelAIEditFor(file string) {
	s.AIEdit.Mu.Lock()
	defer s.AIEdit.Mu.Unlock()
	if run, ok := s.AIEdit.Running[file]; ok {
		run.Cancel()
	}
}

// CancelAIEdits cancels every running AI edit: the switch was turned off, or the
// server is shutting down.
func (s *Core) CancelAIEdits() {
	s.AIEdit.Mu.Lock()
	defer s.AIEdit.Mu.Unlock()
	for _, run := range s.AIEdit.Running {
		run.Cancel()
	}
}

// CancelAIUnder cancels every AI request of an HTML file in dir: the folder was
// forgotten or lost its access.
func (s *Core) CancelAIUnder(dir string) {
	s.AIEdit.Mu.Lock()
	defer s.AIEdit.Mu.Unlock()
	for path, run := range s.AIEdit.Running {
		if pathrel.SameOrBelow(path, dir) {
			run.Cancel()
		}
	}
}

// CancelAIFor cancels the AI request running on one HTML file: the file was
// refused, forgotten or lost its access.
func (s *Core) CancelAIFor(file string) {
	s.CancelAIEditFor(file)
}

// CancelAI cancels every running AI request: the AI Editing switch was turned
// off, or the host is shutting down.
func (s *Core) CancelAI() {
	s.CancelAIEdits()
}
