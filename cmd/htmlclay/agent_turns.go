package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"time"

	"github.com/panphora/htmlclay/internal/agentlane"
	"github.com/panphora/htmlclay/internal/agentturns"
	"github.com/panphora/htmlclay/internal/htmlfileapps"
	"github.com/panphora/htmlclay/internal/pagecall"
	"github.com/panphora/htmlclay/internal/pagegate"
	"github.com/panphora/htmlclay/internal/sessionbind"
	"github.com/panphora/htmlclay/internal/sessions"
	"github.com/panphora/htmlclay/internal/wire"
)

// Agent sessions off, the same sentence the Send to Agent refusal uses.
const agentSessionsOffText = "Turn on agent sessions in Hyperclay Desktop Settings under AI Editing to send edits here."

// sessionGoneText is what a page is told when the handle it sent names nothing.
const sessionGoneText = "That session is no longer available. Reopen the menu to pick a session."

// agentTurns is the registry of Cmd+J turns running now, made on first use. The
// first use also sweeps envelopes older than a day.
func (a *app) agentTurns() *agentturns.Manager {
	a.turnsOnce.Do(func() {
		a.turns = agentturns.New(a.rt.configDir)
		a.turns.Sweep(agentturns.DefaultSweepAge)
	})
	return a.turns
}

// agentRootFor is the folder a document's page answers at: its served or
// trusted folder, and "" for a loose file at an address of its own. It is the
// Root a page's own request would carry, so the folder rule judges the same
// folder either way.
func (a *app) agentRootFor(absPath string) string {
	owner, err := a.ResolveDocument(absPath)
	if err != nil {
		return ""
	}
	if owner.Kind == OwnerServed || owner.Kind == OwnerTrusted {
		return owner.FolderPath
	}
	return ""
}

// AgentSessionsOffered reports whether this host advertises Cmd+J live sessions
// for document in /_/meta. It aligns with pagegate (agent sessions enabled, not
// an installed app, not in a shared folder, and owned by the user via
// DecideOwner so local loose files work while unclaimed downloads stay off)
// without scanning folders on every discovery fetch; the full pagegate check
// still runs inside ListAgentSessions and RunAgentSessionTurn.
func (a *app) AgentSessionsOffered(document string) bool {
	if !a.rt.cfg.AgentSessionsEnabled() {
		return false
	}
	path := canonicalPath(document)
	if a.isInstalledAppDocument(path) || a.sharedOn(path) {
		return false
	}
	owner, _, err := (appPageGateHost{a: a}).DecideOwner(path)
	return err == nil && owner == htmlfileapps.OwnerYours
}

// ListAgentSessions answers the sessions one document may pick from, named by
// per-file opaque handles. A document the gate refuses learns nothing: no
// session, no folder, no binding.
func (a *app) ListAgentSessions(ctx context.Context, document, root, docURL string) (any, error) {
	if !a.rt.cfg.AgentSessionsEnabled() {
		return agentturns.EmptyList(), nil
	}
	path := canonicalPath(document)
	if root == "" {
		root = a.agentRootFor(path)
	}
	res, code, _ := a.pageGate().Check(ctx, pagecall.Ref{Path: path, Root: root, DocumentURL: docURL}, pagegate.AgentListNeed())
	if code != "" {
		return agentturns.EmptyList(), nil
	}
	hub := a.agentHubInstance()
	var live []sessions.Session
	for _, kind := range []sessions.Kind{sessions.KindClaude, sessions.KindAgy} {
		src := hub.source(kind)
		if src == nil {
			continue
		}
		found, err := src.List(ctx)
		if err != nil {
			continue
		}
		live = append(live, found...)
	}
	var bound *sessions.Session
	if b, ok := a.sessionBindings().ForPath(res.Path); ok && b.Mark == res.Mark {
		if sess, found := a.agentSessionOf(ctx, b); found {
			bound = &sess
		}
	}
	return agentturns.MintHandles(res.Path, bound, live), nil
}

// agentSessionOf answers the live session a stored link names, or a stand-in
// built from the link when discovery no longer lists it.
func (a *app) agentSessionOf(ctx context.Context, b sessionbind.Binding) (sessions.Session, bool) {
	kind := sessions.Kind(b.Kind)
	if src := a.agentHubInstance().source(kind); src != nil {
		if found, ok := src.Get(ctx, b.Session); ok {
			return found, true
		}
	}
	if !sessions.ValidKind(kind) || !sessions.ValidUUID(b.Session) {
		return sessions.Session{}, false
	}
	return sessions.Session{Kind: kind, ID: b.Session, Name: b.Name, Cwd: b.Cwd}, true
}

// RunAgentSessionTurn sends one Cmd+J turn into the session its handle names and
// watches the file until the turn completes, the page cancels it, or the budget
// runs out. The instruction and the element stay in the turn's own private
// envelope; the agent is told only where to read them.
func (a *app) RunAgentSessionTurn(ctx context.Context, req wire.SessionTurnRequest, status func(text string)) (wire.SessionTurnResult, error) {
	if !a.rt.cfg.AgentSessionsEnabled() {
		return wire.SessionTurnResult{}, errors.New(agentSessionsOffText)
	}
	path := canonicalPath(req.Document)
	root := a.agentRootFor(path)
	docURL := req.DocumentURL
	if docURL == "" {
		docURL = a.agentDocument(path).URL
	}
	res, code, message := a.pageGate().Check(ctx, pagecall.Ref{Path: path, Root: root, DocumentURL: docURL}, pagegate.AgentTurnNeed())
	if code != "" {
		if message == "" {
			message = "This HTML file cannot send to agent sessions."
		}
		return wire.SessionTurnResult{}, errors.New(message)
	}
	entry, ok := agentturns.ResolveHandle(res.Path, req.SessionHandle)
	if !ok {
		return wire.SessionTurnResult{}, errors.New(sessionGoneText)
	}
	access, err := a.documentAccess(res.Path)
	if err != nil {
		return wire.SessionTurnResult{}, errors.New("This HTML file cannot be read right now.")
	}
	data, etag, err := access.Read(ctx)
	if err != nil {
		return wire.SessionTurnResult{}, errors.New("This HTML file cannot be read right now.")
	}

	turnID := agentturns.NewTurnID()
	if turnID == "" {
		return wire.SessionTurnResult{}, errors.New("Hyperclay Desktop could not start this turn.")
	}
	beforeVersion, err := access.KeepVersion(ctx, data)
	if err != nil {
		return wire.SessionTurnResult{}, errors.New("The current version could not be stored in history, so nothing was sent.")
	}
	jsonPath, _, err := agentturns.WriteEnvelope(a.rt.configDir, agentturns.Envelope{
		TurnID:         turnID,
		File:           res.Path,
		AgentLaneDocID: agentlane.DocumentID(res.Path),
		ETag:           etag,
		OperationID:    "session-turn:" + turnID,
		EditID:         req.EditID,
		Tag:            req.Tag,
		Instruction:    req.Comment,
		Quote:          req.Quote,
		ContextRefs:    req.ContextRefs,
		CreatedAt:      time.Now().UTC().Format(time.RFC3339),
	}, req.ElementHTML)
	if err != nil {
		return wire.SessionTurnResult{}, errors.New("Hyperclay Desktop could not write this turn's request.")
	}

	targetLabel := entry.Label
	if targetLabel == "" {
		targetLabel = sessions.LabelFor(entry.Kind)
	}
	watchCtx, watchCancel := context.WithCancel(ctx)
	defer watchCancel()
	turn := &agentturns.ActiveTurn{
		TurnID:        turnID,
		File:          res.Path,
		TargetLabel:   targetLabel,
		Kind:          entry.Kind,
		Started:       time.Now(),
		BeforeVersion: beforeVersion,
		Cancel:        watchCancel,
		OnStatus:      status,
		Done:          make(chan agentturns.Completion, 1),
	}
	if err := a.agentTurns().Start(turn); err != nil {
		agentturns.RemoveEnvelope(a.rt.configDir, turnID)
		return wire.SessionTurnResult{}, errors.New("A turn is already running on this file.")
	}
	defer func() {
		a.agentTurns().Finish(turnID)
		a.changed()
	}()
	a.changed()

	sess := sessions.Session{Kind: entry.Kind, ID: entry.SessionID, Name: entry.Label, Cwd: entry.Cwd}
	if found, ok := a.agentSessionOf(watchCtx, sessionbind.Binding{Kind: string(entry.Kind), Session: entry.SessionID, Cwd: entry.Cwd, Name: entry.Label}); ok {
		sess = found
	}
	if sess.Cwd == "" {
		sess.Cwd = entry.Cwd
	}
	program := "hyperclay"
	if exe, err := os.Executable(); err == nil {
		program = shellQuote(exe)
	}
	hub := a.agentHubInstance()
	delivery, err := hub.transport.Deliver(context.WithoutCancel(watchCtx), sess, agentturns.Prompt(shellQuote(res.Path), shellQuote(jsonPath), program, turnID))
	a.noteAgentActivity(res.Path, string(entry.Kind), "turn", delivery.Via, err, remoteActivity{})
	if err != nil {
		// No session received this request, so remove its envelope right away.
		agentturns.RemoveEnvelope(a.rt.configDir, turnID)
		var failure *sessions.DeliveryError
		if errors.As(err, &failure) {
			return wire.SessionTurnResult{}, errors.New(failure.Message)
		}
		return wire.SessionTurnResult{}, errors.New("The session did not take the message.")
	}

	// Persist the session link only after delivery succeeds, preserving any
	// custom OnNotify (e.g. /redpen collect) already recorded for this file.
	onNotify := ""
	if existing, ok := a.sessionBindings().ForPath(res.Path); ok {
		onNotify = existing.OnNotify
	}
	if _, err := a.sessionBindings().Put(sessionbind.Binding{
		Path:     res.Path,
		Kind:     string(entry.Kind),
		Session:  entry.SessionID,
		Cwd:      entry.Cwd,
		Name:     entry.Label,
		Source:   "picked",
		OnNotify: onNotify,
		Mark:     res.Mark,
	}); err == nil {
		a.changed()
	}

	if status != nil {
		if delivery.Busy {
			status(fmt.Sprintf("%s is busy · Queued to run next", targetLabel))
		} else {
			status(fmt.Sprintf("Sent to %s · Waiting for edits", targetLabel))
		}
	}

	select {
	case done := <-turn.Done:
		pendingTab, editedAfter, agentWrote := a.agentTurns().TabState(turnID)
		finalBefore := beforeVersion
		undoAvailable := finalBefore != "" && !editedAfter
		finishCtx, finishCancel := context.WithTimeout(context.WithoutCancel(watchCtx), 5*time.Second)
		defer finishCancel()
		if undoAvailable && len(pendingTab) > 0 {
			if kept, keepErr := access.KeepVersion(finishCtx, pendingTab); keepErr == nil && kept != "" {
				finalBefore = kept
			} else {
				undoAvailable = false
			}
		}
		afterEtag := ""
		if undoAvailable {
			if _, currentEtag, readErr := access.Read(finishCtx); readErr == nil && currentEtag != "" {
				afterEtag = currentEtag
				if !agentWrote && afterEtag == etag {
					// No-op cli-done: nothing changed on disk, so hide Undo.
					undoAvailable = false
				}
			} else {
				undoAvailable = false
			}
		}
		if undoAvailable {
			a.agentTurns().Complete(turnID, finalBefore, afterEtag)
		} else {
			a.agentTurns().Complete(turnID, "", "")
		}
		return wire.SessionTurnResult{
			Mode:          "session",
			TurnID:        turnID,
			Target:        targetLabel,
			UndoAvailable: undoAvailable,
			Note:          done.Note,
		}, nil
	case <-watchCtx.Done():
		return wire.SessionTurnResult{TurnID: turnID, Target: targetLabel}, watchCtx.Err()
	}
}

// UndoAgentSessionTurn puts back the version a finished turn replaced. The turn
// must have watched this exact file, and the document must still carry the
// stamp recorded when the turn settled so Undo never clobbers newer edits.
func (a *app) UndoAgentSessionTurn(ctx context.Context, docPath, turnID string) error {
	path := canonicalPath(docPath)
	beforeVersion, afterEtag, ok := a.agentTurns().UndoInfo(path, turnID)
	if !ok {
		return errors.New("Previous version is no longer available.")
	}
	access, err := a.documentAccess(path)
	if err != nil {
		return errors.New("This HTML file cannot be reached right now.")
	}
	if _, err := access.Restore(ctx, beforeVersion, afterEtag, "undo-"+turnID); err != nil {
		var stale ErrStale
		if errors.As(err, &stale) {
			return errors.New("This HTML file changed after the turn finished, so Undo was skipped.")
		}
		return errors.New("Hyperclay Desktop could not put the previous version back.")
	}
	a.changed()
	return nil
}

// ReportTurnStatus hears a live session's own progress line for one turn.
func (h agentHost) ReportTurnStatus(ctx context.Context, turnID, text string) (bool, error) {
	if err := ctx.Err(); err != nil {
		return false, err
	}
	return h.a.agentTurns().ReportStatus(turnID, text), nil
}

// ReportTurnDone hears a live session say it finished one turn.
func (h agentHost) ReportTurnDone(ctx context.Context, turnID, note string) (bool, error) {
	if err := ctx.Err(); err != nil {
		return false, err
	}
	return h.a.agentTurns().ReportDone(turnID, note), nil
}

// runningAgentTurns is what Running now lists for the turns in flight, oldest
// first.
func (a *app) runningAgentTurns() []runningItem {
	turns := a.agentTurns().Running()
	items := make([]runningItem, 0, len(turns))
	for _, turn := range turns {
		items = append(items, runningItem{
			ID:      turn.TurnID,
			AppID:   "agent-turn",
			AppName: filepath.Base(turn.File),
			Kind:    "agent-turn",
			Engine:  string(turn.Kind),
			Label:   fmt.Sprintf("Editing in %s", turn.TargetLabel),
			Started: turn.Started,
		})
	}
	return items
}

// stopAgentTurn ends one turn's watch. The agent session itself keeps running.
func (a *app) stopAgentTurn(turnID string) bool {
	stopped := a.agentTurns().Cancel(turnID)
	if stopped {
		a.changed()
	}
	return stopped
}
