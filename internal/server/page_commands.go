package server

import (
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/panphora/htmlclay/internal/pagecall"
)

// pageCommandDocument is the page a command route is for: the page's own token,
// a same-origin request naming the page in Document-URL, never an app window.
func (s *Server) pageCommandDocument(w http.ResponseWriter, r *http.Request) (string, bool) {
	if s.hooks.PageCall == nil || s.hooks.PageEvents == nil || pagecall.FromAppWindow(r) {
		writeActionReply(w, http.StatusNotFound, "This action is not available.")
		return "", false
	}
	if strings.TrimSpace(r.Header.Get("Document-URL")) == "" {
		write403(w)
		return "", false
	}
	f, ok := s.actionDocument(w, r)
	if !ok {
		return "", false
	}
	return f.AbsPath, true
}

// handlePageCall is one call from a page's tab to its commands.
func (s *Server) handlePageCall(w http.ResponseWriter, r *http.Request) {
	path, ok := s.pageCommandDocument(w, r)
	if !ok {
		return
	}
	body, err := io.ReadAll(io.LimitReader(r.Body, pagecall.CallLimit+1))
	if err != nil || len(body) > pagecall.CallLimit {
		writeActionReply(w, http.StatusBadRequest, "The request is not valid.")
		return
	}
	_ = http.NewResponseController(w).SetWriteDeadline(time.Now().Add(pagecall.CallDeadline))
	status, reply := s.hooks.PageCall(r.Context(), pagecall.Ref{Path: path, DocumentURL: r.Header.Get("Document-URL")}, body)
	pagecall.Reply(w, status, reply)
}

// handlePageEvents streams a page's runs' output to its tab until the tab goes away.
func (s *Server) handlePageEvents(w http.ResponseWriter, r *http.Request) {
	path, ok := s.pageCommandDocument(w, r)
	if !ok {
		return
	}
	pagecall.Stream(w, func(send func([]byte) bool) {
		s.hooks.PageEvents(r.Context(), pagecall.Ref{Path: path, DocumentURL: r.Header.Get("Document-URL")}, send)
	})
}
