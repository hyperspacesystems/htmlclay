package appwindow

import (
	"bufio"
	"encoding/json"
	"io"
	"sync"
	"sync/atomic"

	"github.com/panphora/htmlclay/internal/htmlfileapps"
)

// hostLine is any line Hyperclay Desktop sends a window: a launch or refusal, or a frame.
type hostLine struct {
	htmlfileapps.Frame
	Origin    string                   `json:"origin,omitempty"`
	Title     string                   `json:"title,omitempty"`
	Worker    string                   `json:"worker,omitempty"`
	Window    *htmlfileapps.WindowSpec `json:"window,omitempty"`
	Owner     string                   `json:"owner,omitempty"`
	Address   string                   `json:"address,omitempty"`
	Reach     []string                 `json:"reach,omitempty"`
	WindowKey string                   `json:"windowKey,omitempty"`
}

// link is the window's end of the protocol.
type link struct {
	r    *bufio.Reader
	mu   sync.Mutex
	out  io.Writer
	gone atomic.Bool
}

// send writes one line. It is safe from any goroutine.
func (l *link) send(v any) bool {
	data, err := json.Marshal(v)
	if err != nil {
		return false
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.gone.Load() {
		return false
	}
	if _, err := l.out.Write(append(data, '\n')); err != nil {
		l.gone.Store(true)
		return false
	}
	return true
}

// listen reads Hyperclay Desktop's lines until its pipe closes and hands each to the
// UI thread in order, then nil. It never waits on the UI thread: Post queues.
func (l *link) listen(post func(func()), heard func(*hostLine)) {
	for {
		data, err := htmlfileapps.ReadFrame(l.r)
		if err != nil {
			l.gone.Store(true)
			post(func() { heard(nil) })
			return
		}
		m := new(hostLine)
		if json.Unmarshal(data, m) != nil {
			continue
		}
		post(func() { heard(m) })
	}
}
