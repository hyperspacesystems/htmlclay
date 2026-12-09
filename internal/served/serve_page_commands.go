package served

import (
	"io"
	"net/http"

	"github.com/panphora/htmlclay/internal/pagecall"
)

// pageTokenTarget names the page a token-bound tab route is for, or answers the
// refusal itself. It needs the page's own token, so the trial host, which
// mints none, has no such route, and a same-origin request naming the page.
func (s *rootServer) pageTokenTarget(w http.ResponseWriter, r *http.Request, pathToken string, available bool) (string, bool) {
	refuse := func(status int, message string) (string, bool) {
		uploadAnswer(w, r, status, orderedObject{{Key: "ok", Value: false}, {Key: "message", Value: message}})
		return "", false
	}
	// The live-room service's own calls skip the page token check; tab action
	// routes are never one of them.
	if !available || s.publicHost == "" || pathToken == "" || pagecall.FromAppWindow(r) || s.fromService(r) {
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

func (s *rootServer) pageCommandTarget(w http.ResponseWriter, r *http.Request, pathToken string) (string, bool) {
	return s.pageTokenTarget(w, r, pathToken, s.pageCall != nil && s.pageEvents != nil)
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
	ctx, cancel := pagecall.Bound(w, r)
	defer cancel()
	status, reply := s.pageCall(ctx, pagecall.Ref{Path: filePath, Root: s.baseDir, DocumentURL: documentURLHeader(r)}, body)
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

// serviceCallTarget names the page a service route is for, or answers the
// refusal itself. It is pageCommandTarget's rule for the service routes.
func (s *rootServer) serviceCallTarget(w http.ResponseWriter, r *http.Request, pathToken string) (string, bool) {
	refuse := func(status int, message string) (string, bool) {
		uploadAnswer(w, r, status, orderedObject{{Key: "ok", Value: false}, {Key: "message", Value: message}})
		return "", false
	}
	if s.serviceCall == nil || s.serviceEvents == nil || s.publicHost == "" || pathToken == "" || pagecall.FromAppWindow(r) || s.fromService(r) || aliasHost(r) != "" {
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

// serveServiceCall is one call from a page's tab to an installed background
// service.
func (s *rootServer) serveServiceCall(w http.ResponseWriter, r *http.Request, pathToken string) error {
	filePath, ok := s.serviceCallTarget(w, r, pathToken)
	if !ok {
		return nil
	}
	body, err := io.ReadAll(io.LimitReader(r.Body, pagecall.ServiceCallLimit+1))
	if err != nil || len(body) > pagecall.ServiceCallLimit {
		return uploadAnswer(w, r, http.StatusBadRequest, orderedObject{{Key: "ok", Value: false}, {Key: "message", Value: "The request is not valid."}})
	}
	ctx, cancel := pagecall.Bound(w, r)
	defer cancel()
	status, reply := s.serviceCall(ctx, pagecall.Ref{Path: filePath, Root: s.baseDir, DocumentURL: documentURLHeader(r)}, body)
	pagecall.Reply(w, status, reply)
	return nil
}

// serveServiceEvents streams a page's service calls' progress to its tab until
// the tab goes away.
func (s *rootServer) serveServiceEvents(w http.ResponseWriter, r *http.Request, pathToken string) error {
	filePath, ok := s.serviceCallTarget(w, r, pathToken)
	if !ok {
		return nil
	}
	pagecall.Stream(w, func(send func([]byte) bool) {
		s.serviceEvents(r.Context(), pagecall.Ref{Path: filePath, Root: s.baseDir, DocumentURL: documentURLHeader(r)}, send)
	})
	return nil
}
