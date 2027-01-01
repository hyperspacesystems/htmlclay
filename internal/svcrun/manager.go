package svcrun

import (
	"bufio"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/panphora/htmlclay/internal/htmlfileapps"
)

// Defaults for a Manager built without them.
const (
	DefaultMaxConcurrent = 8
	DefaultMaxReplyBytes = 16 << 20
	DefaultIdleTimeout   = 2 * time.Minute
	DefaultCrashWindow   = 60 * time.Second
	DefaultMaxCrashes    = 3
	DefaultBackoffBase   = 500 * time.Millisecond
	DefaultStartTimeout  = 20 * time.Second
	// maxArgsBytes is the biggest invoke body a service may be sent.
	maxArgsBytes = 4 << 20
	// stopGrace is how long a stopped worker has to end by itself.
	stopGrace = 2 * time.Second
)

// Config is what the manager needs besides a Spec.
type Config struct {
	NodePath   string
	ScriptPath string
	// OnPowerCall brokers one call of a power into Hyperclay Desktop.
	OnPowerCall func(ctx context.Context, serviceID string, call PowerCall) PowerReply
	// OnStateChange is called, outside every lock, when a service's state moves.
	OnStateChange func(serviceID string, st State)
	Logf          func(format string, args ...any)

	MaxConcurrentPerService int
	MaxReplyBytes           int64
	DefaultIdleTimeout      time.Duration
	CrashWindow             time.Duration
	MaxCrashes              int
	BackoffBase             time.Duration
	StartTimeout            time.Duration
}

// Manager runs the service workers of one Hyperclay Desktop process.
type Manager struct {
	cfg Config

	mu       sync.Mutex
	workers  map[string]*worker
	states   map[string]*serviceState
	closed   bool
	closedCh chan struct{}
	wg       sync.WaitGroup
}

// serviceState is what outlives one worker: its crash history and whether it
// gave up.
type serviceState struct {
	crashes []time.Time
	failed  bool
	lastErr string
	name    string
	hash    string
	keep    bool
	restart bool
}

// New builds a manager. A zero Config gets every default.
func New(cfg Config) *Manager {
	if cfg.MaxConcurrentPerService <= 0 {
		cfg.MaxConcurrentPerService = DefaultMaxConcurrent
	}
	if cfg.MaxReplyBytes <= 0 {
		cfg.MaxReplyBytes = DefaultMaxReplyBytes
	}
	if cfg.DefaultIdleTimeout <= 0 {
		cfg.DefaultIdleTimeout = DefaultIdleTimeout
	}
	if cfg.CrashWindow <= 0 {
		cfg.CrashWindow = DefaultCrashWindow
	}
	if cfg.MaxCrashes <= 0 {
		cfg.MaxCrashes = DefaultMaxCrashes
	}
	if cfg.BackoffBase <= 0 {
		cfg.BackoffBase = DefaultBackoffBase
	}
	if cfg.StartTimeout <= 0 {
		cfg.StartTimeout = DefaultStartTimeout
	}
	return &Manager{cfg: cfg, workers: map[string]*worker{}, states: map[string]*serviceState{}}
}

func (m *Manager) logf(format string, args ...any) {
	if m.cfg.Logf != nil {
		m.cfg.Logf(format, args...)
	}
}

// trackGoroutine starts fn as a goroutine the manager waits for in Close. It
// answers false, without starting anything, once the manager is closed, so a
// goroutine never joins the wait group after Close began waiting.
func (m *Manager) trackGoroutine(fn func()) bool {
	m.mu.Lock()
	if m.closed {
		m.mu.Unlock()
		return false
	}
	m.wg.Add(1)
	m.mu.Unlock()
	go func() {
		defer m.wg.Done()
		fn()
	}()
	return true
}

// notifyState tells the host a service's state moved. It runs outside every
// manager lock.
func (m *Manager) notifyState(serviceID string) {
	if m.cfg.OnStateChange != nil {
		m.cfg.OnStateChange(serviceID, m.State(serviceID))
	}
}

func newID() string {
	b := make([]byte, 12)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}

// Script answers the canonical service script the worker runs, so the
// permission model allows exactly that one file.
func (m *Manager) Script() string { return m.cfg.ScriptPath }

// Call runs one op of a service, cold-starting the worker when it must.
func (m *Manager) Call(ctx context.Context, spec Spec, req CallRequest) (json.RawMessage, error) {
	op, ok := spec.Ops[req.Op]
	if !ok {
		return nil, &ServiceError{Code: CodeUnknownOp, Message: "This service does not provide " + req.Op + "."}
	}
	if len(req.Args) > maxArgsBytes {
		return nil, &ServiceError{Code: CodeTooLarge, Message: "The arguments are larger than a call may carry."}
	}
	if err := htmlfileapps.ValidateOpArgs(op, req.Args); err != nil {
		return nil, &ServiceError{Code: CodeInvalidArgs, Message: err.Error()}
	}
	timeout := req.Timeout
	if timeout <= 0 && op.TimeoutMs > 0 {
		timeout = time.Duration(op.TimeoutMs) * time.Millisecond
	}
	w, err := m.ensure(ctx, spec)
	if err != nil {
		return nil, err
	}
	return w.call(ctx, req, timeout)
}

// EnsureRunning starts a service's worker when it is not running.
func (m *Manager) EnsureRunning(spec Spec) error {
	_, err := m.ensure(context.Background(), spec)
	return err
}

// Stop ends a service's worker now, failing its calls with reason. The worker
// leaves the manager once its process is gone.
func (m *Manager) Stop(serviceID, reason string) {
	m.mu.Lock()
	w := m.workers[serviceID]
	if st := m.states[serviceID]; st != nil {
		st.restart = false
	}
	m.mu.Unlock()
	if w != nil {
		w.stop(reason)
	}
}

// Restart clears a service's crash history and starts its code again.
func (m *Manager) Restart(spec Spec) error {
	m.mu.Lock()
	st := m.stateLocked(spec)
	st.crashes = nil
	st.failed = false
	st.lastErr = ""
	st.restart = false
	w := m.workers[spec.ID]
	delete(m.workers, spec.ID)
	m.mu.Unlock()
	if w != nil {
		w.stop("restarted")
	}
	if spec.KeepRunning {
		return m.EnsureRunning(spec)
	}
	return nil
}

// State answers one service's state.
func (m *Manager) State(serviceID string) State {
	m.mu.Lock()
	w := m.workers[serviceID]
	var stCopy *serviceState
	if st := m.states[serviceID]; st != nil {
		cp := *st
		stCopy = &cp
	}
	m.mu.Unlock()
	return stateOf(serviceID, w, stCopy)
}

// States answers every service the manager knows.
func (m *Manager) States() []State {
	m.mu.Lock()
	ids := make([]string, 0, len(m.states))
	for id := range m.states {
		ids = append(ids, id)
	}
	slices.Sort(ids)
	workers := make(map[string]*worker, len(m.workers))
	states := make(map[string]*serviceState, len(m.states))
	for _, id := range ids {
		workers[id] = m.workers[id]
		if st := m.states[id]; st != nil {
			cp := *st
			states[id] = &cp
		}
	}
	m.mu.Unlock()
	out := make([]State, 0, len(ids))
	for _, id := range ids {
		out = append(out, stateOf(id, workers[id], states[id]))
	}
	return out
}

// Close stops every worker and waits for them to be gone.
func (m *Manager) Close() {
	m.mu.Lock()
	m.closed = true
	if m.closedCh != nil {
		close(m.closedCh)
		m.closedCh = nil
	}
	workers := make([]*worker, 0, len(m.workers))
	for _, w := range m.workers {
		workers = append(workers, w)
	}
	m.workers = map[string]*worker{}
	m.mu.Unlock()
	var wg sync.WaitGroup
	for _, w := range workers {
		wg.Add(1)
		go func(w *worker) {
			defer wg.Done()
			w.stop(CodeHostStopped)
		}(w)
	}
	wg.Wait()
	m.wg.Wait()
}

func stateOf(id string, w *worker, st *serviceState) State {
	out := State{ServiceID: id}
	if st != nil {
		out.LastError = st.lastErr
		out.KeepRunning = st.keep
		out.CodeHash = st.hash
		out.ServiceName = st.name
		switch {
		case st.failed:
			out.Status = StatusFailed
		case st.restart && w == nil:
			out.Status = StatusRestarting
		}
	}
	if w != nil {
		s := w.snapshot()
		out.Status = s.Status
		out.PID = s.PID
		out.StartedAt = s.StartedAt
		out.ActiveCalls = s.ActiveCalls
		out.KeepRunning = s.KeepRunning
		out.CodeHash = s.CodeHash
		out.ServiceName = s.ServiceName
		if s.LastError != "" {
			out.LastError = s.LastError
		}
	}
	if out.Status == "" {
		out.Status = StatusStopped
	}
	return out
}

// stateLocked answers the crash history of spec, creating it. The caller holds
// m.mu.
func (m *Manager) stateLocked(spec Spec) *serviceState {
	st := m.states[spec.ID]
	if st == nil {
		st = &serviceState{}
		m.states[spec.ID] = st
	}
	if st.hash != "" && st.hash != spec.CodeHash {
		st.failed = false
		st.crashes = nil
		st.lastErr = ""
	}
	st.name, st.hash, st.keep = spec.Name, spec.CodeHash, spec.KeepRunning
	return st
}

// ensure answers the running worker for spec, starting one when it must. Two
// callers that arrive together wait on the same start.
func (m *Manager) ensure(ctx context.Context, spec Spec) (*worker, error) {
	for attempt := 0; attempt < 4; attempt++ {
		m.mu.Lock()
		if m.closed {
			m.mu.Unlock()
			return nil, &ServiceError{Code: CodeHostStopped, Message: "Hyperclay Desktop is shutting down."}
		}
		st := m.stateLocked(spec)
		if st.failed {
			m.mu.Unlock()
			return nil, &ServiceError{Code: CodeFailed, Message: "This service stopped after crashing too many times. Restart it in Hyperclay Desktop Settings."}
		}
		w := m.workers[spec.ID]
		if w != nil {
			ready, err := w.usable(spec.CodeHash)
			if err != nil {
				delete(m.workers, spec.ID)
				m.mu.Unlock()
				w.stop(CodeChanged)
				continue
			}
			if ready != nil {
				m.mu.Unlock()
				select {
				case <-ready:
				case <-ctx.Done():
					return nil, contextError(ctx)
				}
				if err := w.startErr(); err != nil {
					m.mu.Lock()
					if m.workers[spec.ID] == w {
						delete(m.workers, spec.ID)
					}
					m.mu.Unlock()
					return nil, err
				}
				if w.snapshot().Status == StatusRunning {
					return w, nil
				}
				continue
			}
			// The worker is gone and its record says so: replace it.
		}
		nw := &worker{mgr: m, spec: spec, status: StatusStarting, ready: make(chan struct{})}
		m.workers[spec.ID] = nw
		m.mu.Unlock()
		if err := nw.start(ctx); err != nil {
			m.mu.Lock()
			if m.workers[spec.ID] == nw {
				delete(m.workers, spec.ID)
			}
			m.mu.Unlock()
			return nil, err
		}
		m.mu.Lock()
		current := m.workers[spec.ID]
		m.mu.Unlock()
		if current != nw {
			nw.stop(CodeChanged)
			continue
		}
		return nw, nil
	}
	return nil, &ServiceError{Code: CodeFailed, Message: "This service could not start."}
}

func contextError(ctx context.Context) error {
	if errors.Is(ctx.Err(), context.DeadlineExceeded) {
		return &ServiceError{Code: CodeTimeout, Message: "The call took too long."}
	}
	return &ServiceError{Code: CodeCancelled, Message: "The call was stopped."}
}

// worker is one svc.cjs process.
type worker struct {
	mgr  *Manager
	spec Spec

	ready     chan struct{}
	readyOnce sync.Once

	cmd     *exec.Cmd
	stdin   io.WriteCloser
	writeMu sync.Mutex
	detach  func()

	closeOnce sync.Once
	readDone  chan struct{}

	mu          sync.Mutex
	status      Status
	pid         int
	startedAt   time.Time
	lastError   string
	startErrVal error
	tooLarge    bool
	calls       map[string]*call
	power       map[string]context.CancelFunc
	stopping    string
	idle        *time.Timer
	idleFor     time.Duration
}

type call struct {
	id       string
	result   chan callResult
	progress func(json.RawMessage)
	cancel   context.CancelFunc
	done     bool
}

type callResult struct {
	value json.RawMessage
	err   error
}

// usable answers the start channel while this worker may still serve a call of
// hash, and an error when its code is not the code asked for.
func (w *worker) usable(hash string) (<-chan struct{}, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.spec.CodeHash != hash && w.status != StatusStopped {
		return nil, &ServiceError{Code: CodeChanged}
	}
	if w.stopping != "" {
		return nil, nil
	}
	switch w.status {
	case StatusStarting, StatusRunning, StatusRestarting:
		return w.ready, nil
	}
	return nil, nil
}

func (w *worker) snapshot() State {
	w.mu.Lock()
	defer w.mu.Unlock()
	return State{
		ServiceID:   w.spec.ID,
		ServiceName: w.spec.Name,
		Status:      w.status,
		PID:         w.pid,
		StartedAt:   w.startedAt,
		LastError:   w.lastError,
		ActiveCalls: len(w.calls),
		KeepRunning: w.spec.KeepRunning,
		CodeHash:    w.spec.CodeHash,
	}
}

func (w *worker) startErr() error {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.startErrVal
}

// workerEnv is everything a worker's environment holds: a fixed, minimal set,
// so no host secret or NODE_OPTIONS reaches service code.
func (m *Manager) workerEnv() []string {
	env := []string{"TZ=UTC", "LANG=C.UTF-8", "LC_ALL=C.UTF-8", "NODE_NO_WARNINGS=1"}
	if runtime.GOOS == "windows" {
		for _, name := range []string{"SYSTEMROOT", "COMSPEC", "TEMP", "TMP"} {
			if v := os.Getenv(name); v != "" {
				env = append(env, name+"="+v)
			}
		}
	}
	return env
}

// start launches the worker and waits for its ready line.
func (w *worker) start(ctx context.Context) error {
	m := w.mgr
	script := m.cfg.ScriptPath
	if real, err := filepath.EvalSymlinks(script); err == nil {
		script = real
	}
	if m.cfg.NodePath == "" || script == "" {
		return w.failed(&ServiceError{Code: CodeNotInstalled, Message: "This build cannot run headless service apps."})
	}
	m.mu.Lock()
	if m.closed {
		m.mu.Unlock()
		return w.failed(&ServiceError{Code: CodeHostStopped, Message: "Hyperclay Desktop is shutting down."})
	}
	wgTracked := true
	m.wg.Add(1)
	m.mu.Unlock()
	defer func() {
		if wgTracked {
			m.wg.Done()
		}
	}()
	cmd := exec.Command(m.cfg.NodePath, "--permission", "--allow-fs-read="+script, "--no-addons",
		"--disallow-code-generation-from-strings", script)
	cmd.Env = m.workerEnv()
	cmd.Dir = filepath.Dir(script)
	stdin, err := cmd.StdinPipe()
	if err != nil {
		return w.failed(err)
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return w.failed(err)
	}
	cmd.Stderr = os.Stderr
	isolate(cmd)
	if err := cmd.Start(); err != nil {
		return w.failed(&ServiceError{Code: CodeNotInstalled, Message: "Could not start the service runner: " + err.Error()})
	}
	detach, _ := attach(cmd)
	w.mgr.logf("svcrun: %s started (pid %d)", w.spec.Name, cmd.Process.Pid)
	w.mu.Lock()
	w.cmd = cmd
	w.stdin = stdin
	w.detach = detach
	w.pid = cmd.Process.Pid
	w.startedAt = time.Now().UTC()
	w.status = StatusStarting
	w.calls = map[string]*call{}
	w.power = map[string]context.CancelFunc{}
	w.readDone = make(chan struct{})
	w.mu.Unlock()

	go func() {
		defer m.wg.Done()
		w.read(stdout)
	}()
	wgTracked = false

	mentions := make([]bootOp, 0, len(w.spec.Ops))
	for name, op := range w.spec.Ops {
		mentions = append(mentions, bootOp{Name: name, Label: op.Label})
	}
	slices.SortFunc(mentions, func(a, b bootOp) int { return strings.Compare(a.Name, b.Name) })
	opsJSON, err := json.Marshal(mentions)
	if err != nil {
		w.stop(CodeFailed)
		return w.failed(err)
	}
	if err := w.send(message{Type: "boot", ServiceID: w.spec.ID, ServiceName: w.spec.Name,
		Ops: opsJSON, Powers: w.spec.Powers, Code: w.spec.Code}); err != nil {
		w.stop(CodeFailed)
		return w.failed(&ServiceError{Code: CodeFailed, Message: "The service runner could not be started."})
	}
	timer := time.NewTimer(m.cfg.StartTimeout)
	defer timer.Stop()
	select {
	case <-w.ready:
	case <-ctx.Done():
		return contextError(ctx)
	case <-timer.C:
		w.stop(CodeTimeout)
		return w.failed(&ServiceError{Code: CodeTimeout, Message: "The service took too long to start."})
	case <-w.readDone:
		select {
		case <-w.ready:
		default:
		}
	}
	if err := w.startErr(); err != nil {
		return err
	}
	if w.snapshot().Status != StatusRunning {
		return &ServiceError{Code: CodeFailed, Message: "The service runner ended while starting."}
	}
	return nil
}

// failed records a start failure and answers it, closing the ready channel so
// callers waiting on the start stop waiting.
func (w *worker) failed(err error) error {
	se := asServiceError(err, CodeFailed)
	w.mu.Lock()
	if w.startErrVal == nil {
		w.startErrVal = se
	}
	w.lastError = se.Error()
	if w.status != StatusRunning {
		w.status = StatusStopped
	}
	w.mu.Unlock()
	w.markReady()
	return se
}

func (w *worker) markReady() {
	w.readyOnce.Do(func() { close(w.ready) })
}

func asServiceError(err error, code string) *ServiceError {
	var se *ServiceError
	if errors.As(err, &se) {
		return se
	}
	return &ServiceError{Code: code, Message: err.Error()}
}

func (w *worker) send(msg message) error {
	data, err := json.Marshal(msg)
	if err != nil {
		return err
	}
	w.writeMu.Lock()
	defer w.writeMu.Unlock()
	w.mu.Lock()
	stdin := w.stdin
	w.mu.Unlock()
	if stdin == nil {
		return errors.New("svcrun: the worker has no input")
	}
	_, err = stdin.Write(append(data, '\n'))
	return err
}

// message is one NDJSON line either way.
type message struct {
	Type string `json:"type"`
	// boot
	ServiceID   string          `json:"serviceId,omitempty"`
	ServiceName string          `json:"serviceName,omitempty"`
	Ops         json.RawMessage `json:"ops,omitempty"`
	Powers      []string        `json:"powers,omitempty"`
	// The service code in a boot line, and an error code in a result or a
	// power reply.
	Code string `json:"code,omitempty"`
	// invoke, result, progress, cancel, power_call and power_reply
	ID      string          `json:"id,omitempty"`
	Ok      bool            `json:"ok,omitempty"`
	Op      string          `json:"op,omitempty"`
	Value   json.RawMessage `json:"value,omitempty"`
	Message string          `json:"message,omitempty"`
	// power_call
	Power  string          `json:"power,omitempty"`
	Method string          `json:"method,omitempty"`
	Args   json.RawMessage `json:"args,omitempty"`
	Caller json.RawMessage `json:"caller,omitempty"`
	Data   json.RawMessage `json:"data,omitempty"`
	Stream string          `json:"stream,omitempty"`
	// progress
}

type bootOp struct {
	Name  string `json:"name"`
	Label string `json:"label,omitempty"`
}

// call sends one invoke and waits for its result.
func (w *worker) call(ctx context.Context, req CallRequest, timeout time.Duration) (json.RawMessage, error) {
	id := newID()
	cctx, cancel := context.WithCancel(ctx)
	defer cancel()
	c := &call{id: id, result: make(chan callResult, 8), progress: req.OnProgress, cancel: cancel}
	w.mu.Lock()
	if w.stopping != "" {
		reason := w.stopping
		w.mu.Unlock()
		return nil, &ServiceError{Code: reason, Message: "The service stopped."}
	}
	if w.status != StatusRunning {
		w.mu.Unlock()
		return nil, &ServiceError{Code: CodeCrashed, Message: "The service is not running."}
	}
	if len(w.calls) >= w.mgr.cfg.MaxConcurrentPerService {
		w.mu.Unlock()
		return nil, &ServiceError{Code: CodeBusy, Message: "Too many calls are running in this service."}
	}
	w.calls[id] = c
	if w.idle != nil {
		w.idle.Stop()
		w.idle = nil
	}
	w.mu.Unlock()
	defer w.endCall(c)

	if err := w.send(message{Type: "invoke", ID: id, Op: req.Op, Args: req.Args, Caller: callerJSON(req.Caller)}); err != nil {
		select {
		case r := <-c.result:
			return r.value, r.err
		default:
		}
		w.mu.Lock()
		reason := w.stopping
		w.mu.Unlock()
		if reason != "" {
			return nil, &ServiceError{Code: reason, Message: "The service stopped."}
		}
		return nil, &ServiceError{Code: CodeCrashed, Message: "The service stopped."}
	}
	var expire <-chan time.Time
	if timeout > 0 {
		timer := time.NewTimer(timeout)
		defer timer.Stop()
		expire = timer.C
	}
	select {
	case r := <-c.result:
		return r.value, r.err
	case <-cctx.Done():
		_ = w.send(message{Type: "cancel", ID: id})
		return nil, contextError(cctx)
	case <-expire:
		_ = w.send(message{Type: "cancel", ID: id})
		return nil, &ServiceError{Code: CodeTimeout, Message: "The call took too long."}
	}
}

func callerJSON(c CallerInfo) json.RawMessage {
	data, err := json.Marshal(c)
	if err != nil {
		return nil
	}
	return data
}

// endCall removes a call and, for a service that may stop when idle, starts the
// idle timer.
func (w *worker) endCall(c *call) {
	w.mu.Lock()
	delete(w.calls, c.id)
	idle := w.spec.KeepRunning == false && len(w.calls) == 0 && w.status == StatusRunning && w.stopping == ""
	if idle {
		wait := w.spec.IdleTimeout
		if wait <= 0 {
			wait = w.mgr.cfg.DefaultIdleTimeout
		}
		if w.idle != nil {
			w.idle.Stop()
		}
		w.idle = time.AfterFunc(wait, func() {
			w.mu.Lock()
			mayStop := len(w.calls) == 0 && w.stopping == ""
			w.mu.Unlock()
			if mayStop {
				w.mgr.Stop(w.spec.ID, "idle")
			}
		})
	}
	w.mu.Unlock()
}

// failCall answers one call, once.
func (w *worker) failCall(c *call, err error) {
	w.mu.Lock()
	if c.done {
		w.mu.Unlock()
		return
	}
	c.done = true
	w.mu.Unlock()
	select {
	case c.result <- callResult{err: err}:
	default:
	}
}

// read is the worker's side of the conversation until its output ends.
func (w *worker) read(out io.Reader) {
	robot := bufio.NewReaderSize(out, 64<<10)
	limit := w.mgr.cfg.MaxReplyBytes
	for {
		line, err := readLine(robot, limit)
		if len(line) > 0 {
			var msg message
			if json.Unmarshal(line, &msg) == nil {
				w.handle(msg)
			}
		}
		if err != nil {
			if errors.Is(err, errLineTooLong) {
				w.mu.Lock()
				w.tooLarge = true
				w.lastError = "The service sent a reply larger than Hyperclay Desktop accepts."
				cmd := w.cmd
				w.mu.Unlock()
				if cmd != nil {
					killTree(cmd)
				}
			}
			break
		}
	}
	w.reap()
}

var errLineTooLong = errors.New("svcrun: reply over the size limit")

// readLine reads one line of at most limit bytes.
func readLine(r *bufio.Reader, limit int64) ([]byte, error) {
	var line []byte
	for {
		chunk, err := r.ReadSlice('\n')
		if int64(len(line)+len(chunk)) > limit {
			return nil, errLineTooLong
		}
		line = append(line, chunk...)
		if err == nil {
			return line[:len(line)-1], nil
		}
		if !errors.Is(err, bufio.ErrBufferFull) {
			if len(line) > 0 {
				return line, err
			}
			return nil, err
		}
	}
}

func (w *worker) handle(msg message) {
	switch msg.Type {
	case "ready":
		w.mu.Lock()
		if w.status == StatusStarting {
			w.status = StatusRunning
		}
		w.mu.Unlock()
		w.markReady()
		w.mgr.notifyState(w.spec.ID)
	case "boot_error":
		w.failed(&ServiceError{Code: CodeFailed, Message: "The service could not load: " + msg.Message})
		w.mu.Lock()
		if w.stopping == "" {
			w.stopping = CodeFailed
		}
		stdin := w.stdin
		w.mu.Unlock()
		w.closeOnce.Do(func() {
			if stdin != nil {
				_ = stdin.Close()
			}
		})
	case "result":
		w.mu.Lock()
		c := w.calls[msg.ID]
		w.mu.Unlock()
		if c == nil {
			return
		}
		if msg.Ok {
			value := msg.Value
			if len(value) == 0 {
				value = json.RawMessage("null")
			}
			w.finish(c, callResult{value: value})
			return
		}
		code := msg.Code
		if code == "" {
			code = CodeFailed
		}
		w.finish(c, callResult{err: &ServiceError{Code: code, Message: msg.Message}})
	case "progress":
		w.mu.Lock()
		c := w.calls[msg.ID]
		w.mu.Unlock()
		if c != nil && c.progress != nil {
			c.progress(msg.Data)
		}
	case "power_call":
		w.powerCall(msg)
	case "power_cancel":
		w.mu.Lock()
		cancel := w.power[msg.ID]
		delete(w.power, msg.ID)
		w.mu.Unlock()
		if cancel != nil {
			cancel()
		}
	}
}

func (w *worker) finish(c *call, r callResult) {
	w.mu.Lock()
	if c.done {
		w.mu.Unlock()
		return
	}
	c.done = true
	w.mu.Unlock()
	select {
	case c.result <- r:
	default:
	}
}

// powerCall brokereds one power call to Hyperclay Desktop on its own goroutine.
func (w *worker) powerCall(msg message) {
	ctx, cancel := context.WithCancel(context.Background())
	w.mu.Lock()
	w.power[msg.ID] = cancel
	stopping := w.stopping
	w.mu.Unlock()
	if stopping != "" {
		cancel()
		return
	}
	tracked := w.mgr.trackGoroutine(func() {
		defer func() {
			w.mu.Lock()
			delete(w.power, msg.ID)
			w.mu.Unlock()
			cancel()
		}()
		reply := PowerReply{Code: "unavailable"}
		if msg.Power == "net" && msg.Method == "fetch" {
			reply = brokerFetch(ctx, msg.Args)
		} else if w.mgr.cfg.OnPowerCall != nil {
			call := PowerCall{ID: msg.ID, Power: msg.Power, Method: msg.Method, Args: msg.Args,
				OnEvent: func(stream string, data json.RawMessage) {
					_ = w.send(message{Type: "power_event", ID: msg.ID, Stream: stream, Data: data})
				}}
			reply = w.mgr.cfg.OnPowerCall(ctx, w.spec.ID, call)
		}
		value := reply.Value
		if len(value) == 0 {
			value = nil
		}
		_ = w.send(message{Type: "power_reply", ID: msg.ID, Ok: reply.OK, Value: value, Code: reply.Code, Message: reply.Message})
	})
	if !tracked {
		cancel()
	}
}

// stop ends this worker: its calls fail with reason, then the process goes.
func (w *worker) stop(reason string) {
	w.mu.Lock()
	if w.stopping != "" {
		w.mu.Unlock()
		return
	}
	w.stopping = reason
	if w.idle != nil {
		w.idle.Stop()
		w.idle = nil
	}
	calls := w.calls
	w.calls = map[string]*call{}
	power := w.power
	w.power = map[string]context.CancelFunc{}
	stdin := w.stdin
	w.mu.Unlock()
	w.closeOnce.Do(func() {
		if stdin != nil {
			_ = stdin.Close()
		}
	})
	for _, c := range calls {
		w.failCall(c, &ServiceError{Code: reason, Message: "The service stopped."})
	}
	for _, cancel := range power {
		cancel()
	}
	w.markReady()
	w.waitExit(stopGrace)
	w.mu.Lock()
	w.status, w.pid = StatusStopped, 0
	w.mu.Unlock()
	w.mgr.logf("svcrun: %s stopped (%s)", w.spec.Name, reason)
	m := w.mgr
	m.mu.Lock()
	if m.workers[w.spec.ID] == w {
		delete(m.workers, w.spec.ID)
	}
	m.mu.Unlock()
	m.notifyState(w.spec.ID)
}

// waitExit waits for the process to end, killing it when it does not.
func (w *worker) waitExit(grace time.Duration) {
	w.mu.Lock()
	done := w.readDone
	cmd := w.cmd
	w.mu.Unlock()
	if done == nil || cmd == nil {
		return
	}
	select {
	case <-done:
		return
	case <-time.After(grace):
	}
	killTree(cmd)
	select {
	case <-done:
	case <-time.After(2 * time.Second):
	}
}

// reap cleans up after the process ended by itself.
func (w *worker) reap() {
	w.mu.Lock()
	cmd := w.cmd
	detach := w.detach
	w.detach = nil
	stopping := w.stopping
	w.mu.Unlock()
	if cmd != nil {
		_ = cmd.Wait()
	}
	if detach != nil {
		detach()
	}
	w.mu.Lock()
	calls := w.calls
	w.calls = map[string]*call{}
	w.power = map[string]context.CancelFunc{}
	tooLarge := w.tooLarge
	unexpected := stopping == ""
	if unexpected {
		w.status = StatusStopped
		if w.lastError == "" {
			w.lastError = "The service stopped unexpectedly."
		}
	}
	keep := w.spec.KeepRunning
	w.mu.Unlock()
	if unexpected {
		w.mgr.logf("svcrun: %s stopped unexpectedly", w.spec.Name)
	}
	failCode := CodeCrashed
	failMsg := "The service stopped unexpectedly."
	if tooLarge {
		failCode = CodeTooLarge
		failMsg = "The service sent a reply larger than Hyperclay Desktop accepts."
	} else if stopping != "" {
		failCode = stopping
		failMsg = "The service stopped."
	}
	for _, c := range calls {
		w.failCall(c, &ServiceError{Code: failCode, Message: failMsg})
	}
	close(w.readDone)
	w.markReady()
	if unexpected {
		w.mgr.crashed(w, keep)
	}
}

// crashed records a crash and decides whether to start the code again.
func (m *Manager) crashed(w *worker, keep bool) {
	defer m.notifyState(w.spec.ID)
	now := time.Now()
	m.mu.Lock()
	st := m.stateLocked(w.spec)
	if st.lastErr == "" {
		st.lastErr = w.snapshot().LastError
	}
	st.crashes = append(st.crashes, now)
	window := now.Add(-m.cfg.CrashWindow)
	st.crashes = slices.DeleteFunc(st.crashes, func(t time.Time) bool { return t.Before(window) })
	crashes := len(st.crashes)
	if m.workers[w.spec.ID] == w {
		delete(m.workers, w.spec.ID)
	}
	if crashes >= m.cfg.MaxCrashes {
		st.failed = true
		st.restart = false
		m.mu.Unlock()
		m.logf("svcrun: %s stopped after %d crashes in %s", w.spec.Name, crashes, m.cfg.CrashWindow)
		return
	}
	if !keep || m.closed {
		st.restart = false
		m.mu.Unlock()
		return
	}
	backoff := m.cfg.BackoffBase * time.Duration(1<<(crashes-1))
	if backoff > 10*time.Second {
		backoff = 10 * time.Second
	}
	st.restart = true
	spec := w.spec
	m.mu.Unlock()
	m.trackGoroutine(func() {
		select {
		case <-time.After(backoff):
		case <-m.done():
			return
		}
		m.mu.Lock()
		closed := m.closed
		m.mu.Unlock()
		if closed {
			return
		}
		if err := m.EnsureRunning(spec); err != nil {
			m.logf("svcrun: %s did not start again: %v", spec.Name, err)
			return
		}
		m.mu.Lock()
		if st := m.states[spec.ID]; st != nil {
			st.restart = false
		}
		m.mu.Unlock()
	})
}

// done answers a channel that closes when the manager does.
func (m *Manager) done() <-chan struct{} {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.closedCh == nil {
		m.closedCh = make(chan struct{})
		if m.closed {
			close(m.closedCh)
		}
	}
	return m.closedCh
}
