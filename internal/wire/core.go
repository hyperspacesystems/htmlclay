package wire

import (
	"net/http"

	"github.com/panphora/htmlclay/internal/logging"
)

type Document struct {
	Path string
	Name string
	Ref  any
}

type Documents interface {
	Caller(r *http.Request) (isBrowser, ok bool)
	Target(r *http.Request, isBrowser bool, supplied string) (Document, bool)
	At(path string) (Document, bool)
	MayUsePrograms(doc Document, isBrowser bool, presented string) bool
	OpenHistory(doc Document) error
	Lease(doc Document)
	Unlease(doc Document)
	Poke(doc Document)
	Internal(absPath string) bool
}

type Policy interface {
	AIEditOffered() bool
	// AIEditFor answers whether document may use AI editing now (on), and when
	// it may not, whether the person should be asked (ask).
	AIEditFor(document string) (on, ask bool)
	// AskAIEdit raises the question for document. It answers at once; the
	// person decides later.
	AskAIEdit(document string)
	// AIEditFiles answers whether document's AI requests may attach its sibling
	// files with @file. Only a document whose code the person or a signed
	// release vouches for may.
	AIEditFiles(document string) bool
	AIEditEngines() (string, map[string][]string)
	// AIEditModels is the model each AI engine runs with, by engine name.
	AIEditModels() map[string]string
	// AIEditEfforts is the reasoning effort each AI engine runs with, by engine name.
	AIEditEfforts() map[string]string
	// NoteAIEditResult hears an AI edit that finished on document, so a save
	// after Keep can trust exactly the code that edit produces.
	NoteAIEditResult(document, elementHTML, tag, resultHTML string)
	// NoteDocumentSaved hears the bytes a page saved into document.
	NoteDocumentSaved(document string, data []byte)
	// RelayBlockedDocument reports a document live sync must not push a
	// snapshot into beyond an installed HTML file app.
	RelayBlockedDocument(document string) bool
	// NoteRetiredHelper hears that a page asked for a program or AI tools Hyperclay
	// Desktop no longer runs, so the home notice can show to everyone who used one.
	NoteRetiredHelper()
}

type Core struct {
	docs       Documents
	policy     Policy
	Logger     *logging.Logger
	writeError func(w http.ResponseWriter, status int, message string)

	Hub            *Hub
	HelperBindings helperBindingRegistry
	AIEdit         aiEditRegistry
	RunFiles       RunFiles
}

func NewCore(docs Documents, policy Policy, logger *logging.Logger, writeError func(http.ResponseWriter, int, string)) *Core {
	return &Core{
		docs:       docs,
		policy:     policy,
		Logger:     logger,
		writeError: writeError,
		Hub:        NewHub(),
	}
}

// Shutdown cancels every AI run and closes every stream. A served root calls
// it when the root goes away; the loose Server keeps its own two calls.
func (s *Core) Shutdown() {
	s.CancelAI()
	s.Hub.Shutdown()
	s.RunFiles.Clear()
}
