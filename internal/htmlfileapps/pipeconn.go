package htmlfileapps

import (
	"io"
	"net"
	"os"
	"sync"
	"time"
)

// PipeConn is a net.Conn over a child process's pipes: reads come from its
// standard output and writes go to its standard input. A deadline that passes
// closes both pipes and calls onExpire (which kills the child), because an
// anonymous pipe on Windows cannot time out a read or a write in place.
type PipeConn struct {
	r        io.ReadCloser
	w        io.WriteCloser
	onExpire func()

	mu      sync.Mutex
	timers  [2]*time.Timer // read, write
	expired bool
	once    sync.Once
}

// NewPipeConn wraps a child's standard output (r) and standard input (w).
// onExpire may be nil.
func NewPipeConn(r io.ReadCloser, w io.WriteCloser, onExpire func()) *PipeConn {
	return &PipeConn{r: r, w: w, onExpire: onExpire}
}

func (c *PipeConn) Read(p []byte) (int, error) {
	n, err := c.r.Read(p)
	if err != nil && c.timedOut() {
		return n, os.ErrDeadlineExceeded
	}
	return n, err
}

func (c *PipeConn) Write(p []byte) (int, error) {
	n, err := c.w.Write(p)
	if err != nil && c.timedOut() {
		return n, os.ErrDeadlineExceeded
	}
	return n, err
}

func (c *PipeConn) timedOut() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.expired
}

func (c *PipeConn) Close() error {
	c.once.Do(func() {
		c.mu.Lock()
		for _, t := range c.timers {
			if t != nil {
				t.Stop()
			}
		}
		c.mu.Unlock()
		c.w.Close()
		c.r.Close()
	})
	return nil
}

func (c *PipeConn) setDeadline(i int, at time.Time) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.timers[i] != nil {
		c.timers[i].Stop()
		c.timers[i] = nil
	}
	if at.IsZero() {
		return
	}
	c.timers[i] = time.AfterFunc(max(time.Until(at), 0), func() {
		c.mu.Lock()
		c.expired = true
		c.mu.Unlock()
		if c.onExpire != nil {
			c.onExpire()
		}
		c.Close()
	})
}

func (c *PipeConn) SetDeadline(t time.Time) error {
	c.setDeadline(0, t)
	c.setDeadline(1, t)
	return nil
}
func (c *PipeConn) SetReadDeadline(t time.Time) error  { c.setDeadline(0, t); return nil }
func (c *PipeConn) SetWriteDeadline(t time.Time) error { c.setDeadline(1, t); return nil }
func (c *PipeConn) LocalAddr() net.Addr                { return pipeAddr{} }
func (c *PipeConn) RemoteAddr() net.Addr               { return pipeAddr{} }

type pipeAddr struct{}

func (pipeAddr) Network() string { return "pipe" }
func (pipeAddr) String() string  { return "pipe" }
