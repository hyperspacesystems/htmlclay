// Package pagecall is what Hyperclay Desktop's two page servers hand the app for a
// page's commands (page scripts P2): which page asked, and the event stream
// both servers answer with.
package pagecall

import (
	"context"
	"net/http"
	"strings"
	"sync"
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

// CallLimit bounds one call's body: a 16 MiB file write as base64, or a run's
// command, arguments, environment and standard input, with room.
const CallLimit = 24 << 20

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

// FromAppWindow reports a request from a Hyperclay Desktop app window. App windows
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

// pushes is how long after a line Stream sends each empty line behind it.
// WebKit can keep the last bytes of a chunk until more bytes arrive, which held
// a page's answer until the next ping, up to 15 seconds later. A page skips an
// empty line.
var pushes = []time.Duration{50 * time.Millisecond, 200 * time.Millisecond, time.Second}

// Stream answers a page's event request: it lifts the write deadline, sends
// the headers, and writes each line run sends, flushed, until run returns or a
// write fails. Empty lines follow a line that nothing else follows.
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
	var mu sync.Mutex
	var push *time.Timer
	sent := 0
	write := func(line []byte) bool {
		_, err := w.Write(append(line[:len(line):len(line)], '\n'))
		return err == nil && rc.Flush() == nil
	}
	var pushAfter func(line, step int)
	pushAfter = func(line, step int) {
		if step == len(pushes) {
			return
		}
		push = time.AfterFunc(pushes[step], func() {
			mu.Lock()
			defer mu.Unlock()
			if line == sent && write(nil) {
				pushAfter(line, step+1)
			}
		})
	}
	stop := func() {
		sent++
		if push != nil {
			push.Stop()
		}
	}
	defer func() {
		mu.Lock()
		defer mu.Unlock()
		stop()
	}()
	run(func(line []byte) bool {
		mu.Lock()
		defer mu.Unlock()
		stop()
		if !write(line) {
			return false
		}
		pushAfter(sent, 0)
		return true
	})
}
