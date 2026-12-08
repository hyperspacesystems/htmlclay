package server

import (
	"io"
	"net/http"
	"strings"

	"github.com/panphora/htmlclay/internal/pagecall"
)

// agentSendLimit bounds a Send to Agent's body: a mode and an action.
const agentSendLimit = 64 << 10

// handleAgentSend is one Send to Agent from a page's tab. The host decides who
// the file is linked to and what the message says; the page names only the
// action the person pressed.
func (s *Server) handleAgentSend(w http.ResponseWriter, r *http.Request) {
	if s.hooks.AgentSend == nil || pagecall.FromAppWindow(r) || strings.TrimSpace(r.Header.Get("Document-URL")) == "" {
		write403(w)
		return
	}
	f, ok := s.actionDocument(w, r)
	if !ok {
		return
	}
	body, err := io.ReadAll(io.LimitReader(r.Body, agentSendLimit+1))
	if err != nil || len(body) > agentSendLimit {
		writeActionReply(w, http.StatusBadRequest, "The request is not valid.")
		return
	}
	ctx, cancel := pagecall.Bound(w, r)
	defer cancel()
	status, reply := s.hooks.AgentSend(ctx, pagecall.Ref{Path: f.AbsPath, DocumentURL: r.Header.Get("Document-URL")}, body)
	pagecall.Reply(w, status, reply)
}
