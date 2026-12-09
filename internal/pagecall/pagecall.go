// Package pagecall is what HTML Clay's two page servers hand the app for a
// page's commands (page scripts P2): which page asked, and the event stream
// both servers answer with.
package pagecall

import (
	"context"
	"net/http"
	"strings"
	"time"
)

// Ref names the page a command call came from. Path is the page's file; Root
// is the served folder the page is in, or "" for a page at its own address.
// DocumentURL is the page's address from its Document-URL header, which the
// server already checked names Path.
type Ref struct {
	Path        string
	Root        string
	DocumentURL string
}

// CallLimit bounds one call's body: a run's command, arguments, environment
// and standard input (16 MiB) with room.
const CallLimit = 17 << 20

// ServiceCallLimit bounds one service call's body: its op and arguments, which
// a service may allow up to 4 MiB of, with room.
const ServiceCallLimit = 4<<20 + 64<<10

// CallDeadline is how long one call may take to answer: a run waits for the
// person's answer to its question.
const CallDeadline = 15 * time.Minute

// answerRoom is how long before CallDeadline a call stops waiting, so its
// answer still reaches the page: a question answered after that would start a
// command the page was told had failed.
const answerRoom = 30 * time.Second

// Bound sets one call's write deadline and returns the context the call works
// under, which ends answerRoom before it.
func Bound(w http.ResponseWriter, r *http.Request) (context.Context, context.CancelFunc) {
	now := time.Now()
	_ = http.NewResponseController(w).SetWriteDeadline(now.Add(CallDeadline))
	return context.WithDeadline(r.Context(), now.Add(CallDeadline-answerRoom))
}

// FromAppWindow reports a request from an HTML Clay app window. App windows
// reach commands through their own bridge, never through a tab's routes.
func FromAppWindow(r *http.Request) bool {
	return strings.Contains(r.UserAgent(), "HTMLClayApp/")
}

// Reply writes one call's JSON answer.
func Reply(w http.ResponseWriter, status int, body []byte) {
	h := w.Header()
	h.Set("Content-Type", "application/json")
	h.Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	w.Write(body)
}

// Stream answers a page's event request: it lifts the write deadline, sends
// the headers, and writes each line run sends, flushed, until run returns or a
// write fails.
func Stream(w http.ResponseWriter, run func(send func(line []byte) bool)) {
	rc := http.NewResponseController(w)
	_ = rc.SetWriteDeadline(time.Time{})
	h := w.Header()
	h.Set("Content-Type", "application/x-ndjson")
	h.Set("Cache-Control", "no-store")
	h.Set("X-Content-Type-Options", "nosniff")
	w.WriteHeader(http.StatusOK)
	if rc.Flush() != nil {
		return
	}
	run(func(line []byte) bool {
		if _, err := w.Write(line); err != nil {
			return false
		}
		if _, err := w.Write([]byte{'\n'}); err != nil {
			return false
		}
		return rc.Flush() == nil
	})
}
