package served

import (
	"io"
	"net/http"

	"github.com/panphora/htmlclay/internal/pagecall"
)

// agentSendLimit bounds a Send to Agent's body: a mode and an action.
const agentSendLimit = 64 << 10

// serveAgentSend is one Send to Agent from a page's tab. The host decides who
// the file is linked to and what the message says.
func (s *rootServer) serveAgentSend(w http.ResponseWriter, r *http.Request, pathToken string) error {
	filePath, ok := s.pageTokenTarget(w, r, pathToken, s.agentSend != nil)
	if !ok {
		return nil
	}
	body, err := io.ReadAll(io.LimitReader(r.Body, agentSendLimit+1))
	if err != nil || len(body) > agentSendLimit {
		return uploadAnswer(w, r, http.StatusBadRequest, orderedObject{{Key: "ok", Value: false}, {Key: "message", Value: "The request is not valid."}})
	}
	ctx, cancel := pagecall.Bound(w, r)
	defer cancel()
	status, reply := s.agentSend(ctx, pagecall.Ref{Path: filePath, Root: s.baseDir, DocumentURL: documentURLHeader(r)}, body)
	pagecall.Reply(w, status, reply)
	return nil
}
