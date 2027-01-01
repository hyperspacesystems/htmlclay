package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"sync/atomic"
	"time"

	"github.com/panphora/htmlclay/internal/agyview"
	"github.com/panphora/htmlclay/internal/appworker"
	"github.com/panphora/htmlclay/internal/runner"
)

// workerAgent starts an Ask AI agent in the app's worker, the launcher's
// child, so macOS judges every read the agent makes as the app's, not Hyperclay
// Desktop's (m7b plan, D20). The argv, environment and stdin are exactly what
// internal/aitools built; only the process that starts them changes.
type workerAgent struct{ s *appSession }

var errWorkerGone = errors.New("the app's window or its worker went away")

// errAgentDenied is macOS refusing the app's worker its working folder: the agent could not start, or agy's copy could not be made.
var errAgentDenied = errors.New("macOS did not let the app read the folder")

// copyViewWait is how long the worker may take to copy a folder for agy, which
// may hold up to agyview's file and byte limits.
const copyViewWait = 2 * time.Minute

func (w workerAgent) Start(ctx context.Context, spec runner.Spec) (runner.Process, error) {
	stdin := ""
	if spec.Stdin != nil {
		data, err := io.ReadAll(spec.Stdin)
		if err != nil {
			return nil, err
		}
		stdin = string(data)
	}
	s := w.s
	op := appworker.Op{ID: newHandleID(), Op: "exec", Exec: &appworker.ExecOp{
		Argv: spec.Argv, Dir: spec.Dir, Env: append([]string{}, spec.Env...), Stdin: stdin, Stream: true}}
	p := &workerProc{s: s, id: op.ID, stdout: spec.Stdout, stderr: spec.Stderr, done: make(chan struct{}),
		w: waiter{results: make(chan workerResult, 256), gone: make(chan struct{})}}
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return nil, errWorkerGone
	}
	s.waiters[op.ID] = p.w
	s.ranCommands = true // reload, code change and quit now send stop-all
	s.mu.Unlock()
	if !s.sendWorker(op) {
		p.forget()
		return nil, errWorkerGone
	}
	go p.relay(ctx)
	return p, nil
}

func (w workerAgent) CopyView(ctx context.Context, folder, view string) error {
	op := appworker.Op{Op: "fs", FS: &appworker.FSOp{Call: "copy-view", Root: folder, Path: view, Deny: w.s.a.rt.configDir}}
	res, code := w.s.workerOpFor(ctx, op, copyViewWait)
	if code == "" {
		code = res.Code
	}
	switch code {
	case "":
		return nil
	case appworker.CodeTooLarge:
		return agyview.ErrTooBig
	case appworker.CodeDenied:
		return errAgentDenied
	}
	return fmt.Errorf("the app could not copy the folder (%s)", code)
}

// workerProc is one agent run in the worker. relay copies its output into the
// writers internal/aitools gave, and asks the worker to stop the run, with
// everything it started, when the ask's context ends.
type workerProc struct {
	s              *appSession
	id             string
	w              waiter
	stdout, stderr io.Writer
	pid            atomic.Int64
	done           chan struct{}
	err            error
}

func (p *workerProc) relay(ctx context.Context) {
	defer close(p.done)
	defer p.forget()
	stop := ctx.Done()
	var late <-chan time.Time
	for {
		select {
		case r := <-p.w.results:
			if r.PID != 0 {
				p.pid.Store(int64(r.PID))
			}
			switch {
			case r.Stream == "stdout" && p.stdout != nil:
				p.stdout.Write(r.Chunk)
			case r.Stream == "stderr" && p.stderr != nil:
				p.stderr.Write(r.Chunk)
			}
			if r.Done {
				p.err = agentEnd(r)
				return
			}
		case <-stop:
			stop = nil
			p.stop()
			late = time.After(killWait)
		case <-late:
			p.err = errWorkerGone
			return
		}
	}
}

// agentEnd is Wait's answer for the run's Done line: nil only for an exit 0.
func agentEnd(r workerResult) error {
	switch {
	case r.Code == appworker.CodeDenied:
		return errAgentDenied
	case r.Code != "":
		return errWorkerGone
	case r.End != "" && r.End != "exited":
		return fmt.Errorf("the agent was %s", r.End)
	case r.Exit != nil && *r.Exit != 0:
		return fmt.Errorf("exit status %d", *r.Exit)
	}
	return nil
}

func (p *workerProc) stop() {
	p.s.sendWorker(appworker.Op{ID: newHandleID(), Op: "kill", Kill: &appworker.KillOp{Run: p.id, End: "stopped"}})
}

func (p *workerProc) forget() {
	close(p.w.gone)
	p.s.mu.Lock()
	delete(p.s.waiters, p.id)
	p.s.mu.Unlock()
}

func (p *workerProc) Wait() error { <-p.done; return p.err }
func (p *workerProc) Kill() error { p.stop(); return nil }
func (p *workerProc) Pid() int    { return int(p.pid.Load()) }
