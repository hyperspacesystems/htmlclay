package main

import (
	"context"

	"github.com/panphora/htmlclay/internal/wire"
)

// servedWirePolicy is what a served folder's wire may do: AI editing by the
// switch and, in a team folder, the person's allow for each HTML file.
type servedWirePolicy struct{ a *app }

func (servedWirePolicy) AIEditOffered() bool { return true }
func (p servedWirePolicy) AIEditFor(document string) (on, ask bool) {
	return p.a.aiEditFor(document)
}
func (p servedWirePolicy) AskAIEdit(document string) { p.a.askAIEdit(document) }
func (p servedWirePolicy) AIEditFiles(document string) bool {
	return p.a.aiEditFiles(document)
}

func (p servedWirePolicy) AppInstalled(document string) bool {
	return p.a.isInstalledAppDocument(document)
}
func (p servedWirePolicy) RelayBlockedDocument(document string) bool {
	return p.a.relayBlockedDocument(document)
}
func (p servedWirePolicy) AIEditEngines() (string, map[string][]string) {
	return p.a.rt.cfg.AIEditEngines()
}

func (p servedWirePolicy) NoteAIEditResult(document, elementHTML, tag, resultHTML string) {
	p.a.noteAIEditResult(document, elementHTML, tag, resultHTML)
}

func (p servedWirePolicy) NoteRetiredHelper() { p.a.noteRetiredProgramUsed() }

func (p servedWirePolicy) NoteDocumentSaved(document string, data []byte) {
	p.a.documentSaved(document, data)
}

func (p servedWirePolicy) AIEditModels() map[string]string {
	return p.a.rt.cfg.AIEditModels()
}

func (p servedWirePolicy) AIEditEfforts() map[string]string {
	return p.a.rt.cfg.AIEditEfforts()
}

func (p servedWirePolicy) AIToolReady() bool { return p.a.aiToolReady() }

func (p servedWirePolicy) AgentSessionBound(document string) bool {
	return p.a.agentSessionBound(document)
}

func (p servedWirePolicy) AgentSessionsOffered(document string) bool {
	return p.a.AgentSessionsOffered(document)
}

func (p servedWirePolicy) ListAgentSessions(ctx context.Context, document, root, docURL string) (any, error) {
	return p.a.ListAgentSessions(ctx, document, root, docURL)
}

func (p servedWirePolicy) RunAgentSessionTurn(ctx context.Context, req wire.SessionTurnRequest, status func(text string)) (wire.SessionTurnResult, error) {
	return p.a.RunAgentSessionTurn(ctx, req, status)
}

func (p servedWirePolicy) UndoAgentSessionTurn(ctx context.Context, document, turnID string) error {
	return p.a.UndoAgentSessionTurn(ctx, document, turnID)
}

var _ wire.Policy = servedWirePolicy{}
var _ wire.AgentSessionPolicy = servedWirePolicy{}
var _ wire.AIToolPolicy = servedWirePolicy{}
