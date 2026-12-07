package served

import (
	"io"
	"net/http"
	"time"

	"github.com/panphora/htmlclay/internal/pagecall"
)

// pageCommandTarget names the page a command route is for, or answers the
// refusal itself. It needs the page's own token, so the trial host, which
// mints none, has no such route, and a same-origin request naming the page.
func (s *rootServer) pageCommandTarget(w http.ResponseWriter, r *http.Request, pathToken string) (string, bool) {
	refuse := func(status int, message string) (string, bool) {
		uploadAnswer(w, r, status, orderedObject{{Key: "ok", Value: false}, {Key: "message", Value: message}})
		return "", false
	}
	// The live-room service's own calls skip the page token check; commands are
	// never one of them.
	if s.pageCall == nil || s.pageEvents == nil || s.publicHost == "" || pathToken == "" || pagecall.FromAppWindow(r) || s.fromService(r) {
		return refuse(http.StatusNotFound, "This action is not available.")
	}
	href := documentURLHeader(r)
	if r.Header.Get("Sec-Fetch-Site") != "same-origin" || href == "" {
		return refuse(http.StatusForbidden, "Save token does not match this document.")
	}
	name, authorized := s.authorizePageTarget(r, pathToken, "", href)
	if !authorized || name == "" {
		return refuse(http.StatusForbidden, "Save token does not match this document.")
	}
	filePath, err := resolveWriteTarget(s.registry, name)
	if err != nil {
		return refuse(http.StatusNotFound, "No document named.")
	}
	return filePath, true
}

// servePageCall is one call from a page's tab to its commands.
func (s *rootServer) servePageCall(w http.ResponseWriter, r *http.Request, pathToken string) error {
	filePath, ok := s.pageCommandTarget(w, r, pathToken)
	if !ok {
		return nil
	}
	body, err := io.ReadAll(io.LimitReader(r.Body, pagecall.CallLimit+1))
	if err != nil || len(body) > pagecall.CallLimit {
		return uploadAnswer(w, r, http.StatusBadRequest, orderedObject{{Key: "ok", Value: false}, {Key: "message", Value: "The request is not valid."}})
	}
	_ = http.NewResponseController(w).SetWriteDeadline(time.Now().Add(pagecall.CallDeadline))
	status, reply := s.pageCall(r.Context(), pagecall.Ref{Path: filePath, Root: s.baseDir, DocumentURL: documentURLHeader(r)}, body)
	pagecall.Reply(w, status, reply)
	return nil
}

// servePageEvents streams a page's runs' output to its tab until the tab goes away.
func (s *rootServer) servePageEvents(w http.ResponseWriter, r *http.Request, pathToken string) error {
	filePath, ok := s.pageCommandTarget(w, r, pathToken)
	if !ok {
		return nil
	}
	pagecall.Stream(w, func(send func([]byte) bool) {
		s.pageEvents(r.Context(), pagecall.Ref{Path: filePath, Root: s.baseDir, DocumentURL: documentURLHeader(r)}, send)
	})
	return nil
}
