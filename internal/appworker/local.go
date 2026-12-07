package appworker

import (
	"io"
	"sync"
	"time"

	"github.com/panphora/htmlclay/internal/procsweep"
)

// Local is a worker inside the app window's own process, on Windows and
// Linux: that process already is the app's own, so no worker process is
// needed. Lines go in through Write and answers come out on out, one line per
// Write call on out, from the worker's goroutines.
type Local struct {
	w     *worker
	in    *io.PipeWriter
	mu    sync.Mutex
	queue [][]byte
	ended bool
	wake  chan struct{}
	done  chan struct{}
}

// StartLocal starts a worker in this process. session is the pipe every
// command also holds, or nil.
func StartLocal(out io.Writer, sweep procsweep.Sweeper, session *procsweep.Pipe) *Local {
	pr, pw := io.Pipe()
	l := &Local{w: newWorker(out, sweep), in: pw, wake: make(chan struct{}, 1), done: make(chan struct{})}
	l.w.session = session
	go func() {
		defer close(l.done)
		l.w.serve(pr)
		pr.Close()
	}()
	go l.pump()
	go l.reap()
	return l
}

// Write queues one op line and never waits for the worker, so a slow disk
// never holds the window's UI thread. It reports false once Stop began.
func (l *Local) Write(line []byte) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.ended {
		return false
	}
	l.queue = append(l.queue, append(append([]byte(nil), line...), '\n'))
	select {
	case l.wake <- struct{}{}:
	default:
	}
	return true
}

func (l *Local) pump() {
	for {
		l.mu.Lock()
		batch, ended := l.queue, l.ended
		l.queue = nil
		l.mu.Unlock()
		for _, line := range batch {
			if _, err := l.in.Write(line); err != nil {
				return
			}
		}
		if len(batch) > 0 {
			continue
		}
		if ended {
			l.in.Close()
			return
		}
		select {
		case <-l.wake:
		case <-l.done:
			return
		}
	}
}

// reap waits for orphans the window adopted, every two seconds, until the
// worker ends.
func (l *Local) reap() {
	t := time.NewTicker(2 * time.Second)
	defer t.Stop()
	for {
		select {
		case <-t.C:
			procsweep.ReapOrphans(l.w.leader)
		case <-l.done:
			return
		}
	}
}

// Stop ends every command and what it started (stop-all and its sweep), then
// waits for the worker. It may be called more than once.
func (l *Local) Stop() {
	l.mu.Lock()
	l.ended = true
	l.mu.Unlock()
	select {
	case l.wake <- struct{}{}:
	default:
	}
	l.w.cancel()
	<-l.done
	procsweep.ReapOrphans(l.w.leader)
}
