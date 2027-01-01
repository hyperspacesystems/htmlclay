package wire

import (
	"github.com/panphora/htmlclay/internal/aitools"
	"github.com/panphora/htmlclay/internal/builtin"
)

// Programs are retired: Hyperclay Desktop runs none of them for a page. The names stay
// here so a page that still asks for one is told what replaced it instead of
// waiting for a program that will never be there.

const carriedHelperName = "programs"

const programsUnavailableText = "This HTML file's code needs updating to work in Hyperclay Desktop. AI Editing can update it."

const aiToolsUnavailableText = "This HTML file's code needs updating. AI Editing can update it."

// RelayBlockedText is live sync's refusal for an HTML file RelayBlocked reports.
const RelayBlockedText = "live sync relay is off for installed HTML file apps and HTML files with wire helpers, linked agent sessions, or permission to run commands or call services"

type appInstalledPolicy interface {
	AppInstalled(document string) bool
}

func (s *Core) appInstalled(path string) bool {
	p, ok := s.policy.(appInstalledPolicy)
	return ok && p.AppInstalled(path)
}

func (s *Core) relayBlockedByPolicy(path string) bool {
	return s.appInstalled(path) || (s.policy != nil && s.policy.RelayBlockedDocument(path))
}

// RelayBlocked reports an HTML file live sync must not push a snapshot into:
// one with helpers bound, an installed HTML file app, or an HTML file that
// declares app powers, AI tools or a retired program tag on disk. A snapshot
// from another tab of the same origin would otherwise run its scripts with that
// file's abilities. Block Editor pages load none of these.
func (s *Core) RelayBlocked(path string) bool {
	return s.HelpersBound(path) || s.relayBlockedByPolicy(path) || aitools.DocumentCarriesAI(path)
}

// RelayBlockedFor is RelayBlocked for path holding data, the bytes a save just
// wrote, so the save need not read the file again under its lock.
func (s *Core) RelayBlockedFor(path string, data []byte) bool {
	return s.HelpersBound(path) || s.relayBlockedByPolicy(path) || aitools.BytesCarryAI(data)
}

// WhileRelayAllowed runs fn while path may take a relayed snapshot, holding the
// helper bindings' lock across fn as WhileUnbound does, and reports whether it
// ran.
func (s *Core) WhileRelayAllowed(path string, fn func()) bool {
	if aitools.DocumentCarriesAI(path) {
		return false
	}
	s.HelperBindings.mu.RLock()
	defer s.HelperBindings.mu.RUnlock()
	if s.HelperBindings.byFile[path].bound || s.relayBlockedByPolicy(path) {
		return false
	}
	fn()
	return true
}

func isRetiredHelper(name string) bool {
	return builtin.Is(name) || name == carriedHelperName || name == aitools.HelperName
}

// startRetiredHelper answers a page's request to a helper Hyperclay Desktop no longer
// runs, so the page learns what to use instead of waiting for an answer.
func (s *Core) startRetiredHelper(request Envelope) {
	if s.policy != nil {
		s.policy.NoteRetiredHelper()
	}
	switch {
	case request.Helper == aitools.HelperName:
		if request.Type != "wire/request" {
			s.refuseAIEdit(request, "host", "invalid_type", "ai-tools does not support "+request.Type)
			return
		}
		s.refuseAIEdit(request, "host", "ai_unavailable", aiToolsUnavailableText)
	case builtin.Is(request.Helper):
		if request.Type == "wire/describe" {
			s.refuseAIEdit(request, "host", "invalid_type", "This built-in program does not support that request.")
			return
		}
		s.refuseAIEdit(request, "host", "programs_unavailable", programsUnavailableText)
	case request.Helper == carriedHelperName:
		s.refuseAIEdit(request, "host", "programs_unavailable", programsUnavailableText)
	}
}
