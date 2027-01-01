package served

import (
	"bytes"
	"errors"
	"io"
	"log"
	"net/http"
	"os"
	"sync"
	"time"

	"github.com/panphora/htmlclay/internal/htmlutil"
)

const newDocumentSegment = "/new-document"

// newDocumentGap is the shortest time between two new documents from one
// folder, as on a loose file's site, so a page's script cannot fill the folder.
const newDocumentGap = 5 * time.Second

const newDocumentFailed = "Couldn't make a new document. Try again."

type newDocumentTurns struct {
	mu   sync.Mutex
	last time.Time
}

func (t *newDocumentTurns) take(now time.Time) bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	if !t.last.IsZero() && now.Sub(t.last) < newDocumentGap {
		return false
	}
	t.last = now
	return true
}

// serveNewDocument is the page menu's "New [item name]" on a served document:
// the page builds the blank copy, and Hyperclay Desktop writes it beside the document
// and answers where it serves. It needs the page's own token, as serveOpenPath
// does. Without this route ClayJS downloads the copy instead.
func (s *rootServer) serveNewDocument(w http.ResponseWriter, r *http.Request, pathToken string) error {
	answer := func(status int, message string) error {
		return uploadAnswer(w, r, status, orderedObject{{Key: "ok", Value: false}, {Key: "message", Value: message}})
	}
	if s.newDocument == nil || s.publicHost == "" || pathToken == "" {
		return answer(http.StatusNotFound, "This action is not available.")
	}
	name, authorized := s.authorizePageTarget(r, pathToken, "", documentURLHeader(r))
	if !authorized || name == "" {
		return answer(http.StatusForbidden, "Save token does not match this document.")
	}
	filePath, err := resolveWriteTarget(s.registry, name)
	if err != nil {
		return answer(http.StatusNotFound, "No document named.")
	}
	if info, err := os.Stat(filePath); err != nil || !info.Mode().IsRegular() {
		return answer(http.StatusNotFound, "No document named.")
	}
	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, saveMaxBytes))
	if tooLarge := new(http.MaxBytesError); errors.As(err, &tooLarge) {
		return answer(http.StatusRequestEntityTooLarge, "This document is too large to copy.")
	}
	if err != nil {
		return answer(http.StatusBadRequest, newDocumentFailed)
	}
	// The copy is written as a save writes a document, and without the source's
	// document id.
	html := htmlutil.StripHTMLClayID([]byte(s.commit.canonicalForWrite(stripSaveToken(string(body)))))
	if len(bytes.TrimSpace(html)) == 0 || !htmlutil.HasHTMLTag(html) {
		return answer(http.StatusBadRequest, newDocumentFailed)
	}
	if !s.newDocumentTurns.take(time.Now()) {
		return answer(http.StatusTooManyRequests, "Wait a few seconds, then try again.")
	}
	href, refusal, err := s.newDocument(filePath, html)
	switch {
	case refusal != "":
		return answer(http.StatusForbidden, refusal)
	case err != nil:
		log.Printf("New document from %s failed: %v", filePath, err)
		return answer(http.StatusInternalServerError, newDocumentFailed)
	}
	return uploadAnswer(w, r, http.StatusOK, orderedObject{{Key: "ok", Value: true}, {Key: "href", Value: href}})
}
