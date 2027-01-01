package main

import (
	"bufio"
	"context"
	"encoding/json"
	"io"
	"os"
	"os/exec"
	"sync"
	"time"

	"github.com/panphora/htmlclay/internal/appworker"
	"github.com/panphora/htmlclay/internal/procsweep"
)

// pageWorkerExecutable is the binary a page worker runs; tests run the test
// binary, whose TestMain serves --page-worker.
var pageWorkerExecutable = os.Executable

// pageWorkerMain is `hyperclay --page-worker`.
func pageWorkerMain() int {
	appworker.Trash = workerTrash
	return appworker.PageMain()
}

// pageWorker is one page's hyperclay --page-worker process: ops go in on its
// standard input, results come back on its standard output, matched to the
// waiting call by op id.
type pageWorker struct {
	cmd     *exec.Cmd
	session *procsweep.Pipe
	wmu     sync.Mutex // one op line at a time on in
	in      io.WriteCloser
	mu      sync.Mutex
	waiters map[string]waiter
	closed  bool
	done    chan struct{} // closed when the worker's output ended and it was swept
}

// startPageWorker starts a worker in its own process group with the session
// pipe every command holds, so what a dead worker left running can be stopped.
func startPageWorker() (*pageWorker, error) {
	exe, err := pageWorkerExecutable()
	if err != nil {
		return nil, err
	}
	session, err := newAppSession()
	if err != nil {
		return nil, err
	}
	cmd := exec.Command(exe, appworker.PageArg)
	in, err := cmd.StdinPipe()
	if err != nil {
		if session != nil {
			session.Close()
		}
		return nil, err
	}
	out, err := cmd.StdoutPipe()
	if err != nil {
		if session != nil {
			session.Close()
		}
		return nil, err
	}
	cmd.Stderr = os.Stderr
	appChildAttr(cmd, session)
	err = cmd.Start()
	if session != nil {
		session.Started()
	}
	if err != nil {
		if session != nil {
			session.Close()
		}
		return nil, err
	}
	w := &pageWorker{cmd: cmd, session: session, in: in, waiters: map[string]waiter{}, done: make(chan struct{})}
	go w.read(out)
	return w, nil
}

// read hands each result line to its waiter. When the output ends it fails
// every waiter, waits for the process and sweeps the session pipe.
func (w *pageWorker) read(out io.Reader) {
	r := bufio.NewReaderSize(out, 64<<10)
	for {
		line, err := r.ReadBytes('\n')
		if len(line) > 0 {
			w.dispatch(line)
		}
		if err != nil {
			break
		}
	}
	w.mu.Lock()
	w.closed = true
	waiters := w.waiters
	w.waiters = map[string]waiter{}
	w.mu.Unlock()
	for _, wt := range waiters {
		select {
		case wt.results <- workerResult{Done: true, Code: "io_error"}:
		case <-wt.gone:
		}
	}
	w.cmd.Wait()
	if w.session != nil {
		procsweep.Sweeper{Self: os.Getpid()}.Sweep([]*procsweep.Pipe{w.session}, 3, 100*time.Millisecond)
		w.session.Close()
	}
	close(w.done)
}

func (w *pageWorker) dispatch(line []byte) {
	var r workerResult
	if json.Unmarshal(line, &r) != nil || r.ID == "" {
		return
	}
	w.mu.Lock()
	wt, ok := w.waiters[r.ID]
	if r.Done {
		delete(w.waiters, r.ID)
	}
	w.mu.Unlock()
	if ok {
		select {
		case wt.results <- r:
		case <-wt.gone:
		}
	}
}

func (w *pageWorker) send(op appworker.Op) bool {
	data, err := json.Marshal(op)
	if err != nil {
		return false
	}
	w.mu.Lock()
	closed := w.closed
	w.mu.Unlock()
	if closed {
		return false
	}
	w.wmu.Lock()
	defer w.wmu.Unlock()
	_, err = w.in.Write(append(data, '\n'))
	return err == nil
}

// request sends one op and waits for its result, io_error when the worker goes
// away first. ok is false when the op was never sent or ctx ended; the worker
// still finishes an op it has.
func (w *pageWorker) request(ctx context.Context, op appworker.Op) (res workerResult, ok bool) {
	op.ID = newHandleID()
	wt, forget := w.wait(op.ID, 1)
	if forget == nil {
		return workerResult{}, false
	}
	defer forget()
	if ctx.Err() != nil || !w.send(op) {
		return workerResult{}, false
	}
	select {
	case r := <-wt.results:
		return r, true
	case <-ctx.Done():
		return workerResult{}, false
	}
}

// wait registers the call waiting for an op's results, keeping room for that
// many. forget is nil when the worker is gone.
func (w *pageWorker) wait(id string, room int) (wt waiter, forget func()) {
	wt = waiter{results: make(chan workerResult, room), gone: make(chan struct{})}
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.closed {
		return wt, nil
	}
	w.waiters[id] = wt
	return wt, func() {
		close(wt.gone)
		w.mu.Lock()
		delete(w.waiters, id)
		w.mu.Unlock()
	}
}

// gone reports a worker that ended.
func (w *pageWorker) gone() bool {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.closed
}

// kill ends the worker at once, with whatever it is doing; read then fails
// every waiting call.
func (w *pageWorker) kill() { w.cmd.Process.Kill() }

// execute sends one exec op and relays its results: the process ID, each
// output chunk, then the Done. When ctx ends it asks the worker to stop the
// command, naming end(), and still waits for the Done. ok is false when the
// worker went away first.
func (w *pageWorker) execute(ctx context.Context, e *appworker.ExecOp, end func() string, onPID func(int), onChunk func(stream string, chunk []byte)) (appworker.Result, bool) {
	op := appworker.Op{ID: newHandleID(), Op: "exec", Exec: e}
	wt, forget := w.wait(op.ID, 256)
	if forget == nil {
		return appworker.Result{}, false
	}
	defer forget()
	if ctx.Err() != nil {
		return appworker.Result{Done: true, End: end()}, true // stopped before it started
	}
	if !w.send(op) {
		return appworker.Result{}, false
	}
	done := ctx.Done()
	var late <-chan time.Time
	for {
		select {
		case r := <-wt.results:
			if r.PID != 0 {
				onPID(r.PID)
			}
			if r.Stream != "" {
				onChunk(r.Stream, r.Chunk)
			}
			if r.Done {
				return r, true
			}
		case <-done:
			done = nil
			if !w.send(appworker.Op{ID: newHandleID(), Op: "kill", Kill: &appworker.KillOp{Run: op.ID, End: end()}}) {
				return appworker.Result{}, false
			}
			late = time.After(killWait)
		case <-late:
			return appworker.Result{}, false
		}
	}
}

// close stops every command, naming end, closes the worker's input and waits
// up to two seconds for it to finish before killing it.
func (w *pageWorker) close(end string) {
	w.send(appworker.Op{ID: newHandleID(), Op: "stop-all", Kill: &appworker.KillOp{End: end}})
	w.wmu.Lock()
	w.in.Close()
	w.wmu.Unlock()
	select {
	case <-w.done:
	case <-time.After(2 * time.Second):
		w.cmd.Process.Kill()
		<-w.done
	}
}
