package main

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"path/filepath"
	"sync"
	"time"

	"github.com/panphora/htmlclay/internal/appcore"
	"github.com/panphora/htmlclay/internal/server"
	"github.com/panphora/htmlclay/internal/service"
	"github.com/panphora/htmlclay/internal/update"
)

const (
	// serviceSpawnTimeout is how long the service has to start, print READY and,
	// later, print ATTACHED.
	serviceSpawnTimeout = 20 * time.Second
	// serviceStopGrace is how long a stopping service has to exit on its own
	// before it is killed.
	serviceStopGrace = 5 * time.Second
	// serviceCloseWait is how long shutdown waits for the process to be gone.
	serviceCloseWait = 6 * time.Second
	// serviceRootDeadline is the deadline the root and flush calls carry.
	serviceRootDeadline = 5000
	// serviceCallGrace is how long a call waits beyond its body's deadline.
	serviceCallGrace = 10 * time.Second
	// serviceBodyLimit is the largest answer a supervisor call reads.
	serviceBodyLimit = 1 << 20
	// catchUpLease is how long a page catch-up keeps the service wanted after it.
	catchUpLease = 60 * time.Second
	// catchUpStart is how long a catch-up waits for the service to start.
	catchUpStart = 5 * time.Second
	// catchUpBodyLimit is the largest catch-up answer: a page state at its 4 MB cap
	// and the file a save of it writes, after JSON escaping.
	catchUpBodyLimit = 24 << 20
	// fileDataBodyLimit is the largest answer about a page with data: the page itself.
	fileDataBodyLimit = 64 << 20
)

// errAnswerTooLarge is a service answer longer than its call reads.
var errAnswerTooLarge = errors.New("the live-room service's answer is too large")

// errNoService is a supervisor call made with no attached service to answer it.
var errNoService = errors.New("no live-room service is attached")

// errUnsavedEdits is a stop serving the service kept: the folder still has
// documents with edits that are not saved, so the folder stays served.
type errUnsavedEdits struct {
	Names []string
}

func (e errUnsavedEdits) Error() string {
	return fmt.Sprintf("%d document(s) have edits that are not saved yet", len(e.Names))
}

// unsavedDoc is one document the service has edits for that it could not save.
type unsavedDoc struct {
	Root string `json:"root"`
	Name string `json:"name"`
}

// serviceClient is a running service's address and secret. The zero value is no
// service.
type serviceClient struct {
	URL    string
	Secret string
	Epoch  string
}

// rootsAnswer is the service's answer to POST /v1/roots.
type rootsAnswer struct {
	Added   []string `json:"added"`
	Removed []string `json:"removed"`
	Kept    []struct {
		ID       string       `json:"id"`
		Unsaved  []unsavedDoc `json:"unsaved"`
		TimedOut bool         `json:"timedOut"`
	} `json:"kept"`
}

// flushAnswer is the service's answer to POST /v1/flush.
type flushAnswer struct {
	Unsaved  []unsavedDoc `json:"unsaved"`
	TimedOut bool         `json:"timedOut"`
}

// serviceHTTPClient is the client every supervisor call uses: loopback only, so
// no proxy, and no compression to unwrap.
var serviceHTTPClient = &http.Client{Transport: &http.Transport{Proxy: nil, DisableCompression: true}}

// serviceRunner drives one service process with the supervisor's state machine.
type serviceRunner struct {
	a       *app
	command []string                 // from HTMLCLAY_SERVICE_CMD; nil in a bundled build
	install func() ([]string, error) // extracts the bundled program; nil without one
	dataDir string                   // <config dir>/service

	mu         sync.Mutex
	machine    service.Machine
	proc       *service.Process
	peer       serviceClient // the running process's URL and secret, zero when none
	timer      *time.Timer
	stateCh    chan struct{} // closed when state or rootsReady changes; nil when no one waits
	rootsReady bool          // true once reconcileRoots has completed for the current Running process
	// afterSave, when a test sets it, runs once close's final save has finished.
	afterSave func()

	// catchUpUntil keeps the service wanted after a page catch-up; catchUpTimer
	// asks again once it passes.
	catchUpUntil time.Time
	catchUpTimer *time.Timer

	controlSecret string       // 64 hex, made once at startup
	controlURL    string       // http://127.0.0.1:<port>
	control       *http.Server // serves a.served.ControlHandler(controlSecret)
}

// newServiceRunner builds the runner for this process. A bundled build runs
// the program it carries and ignores HTMLCLAY_SERVICE_CMD; any other build runs
// that command when it is set. With neither there is no service, and every call
// below is a no-op.
func newServiceRunner(a *app) *serviceRunner {
	r := &serviceRunner{
		a:             a,
		dataDir:       filepath.Join(a.rt.configDir, "service"),
		controlSecret: newControlSecret(),
	}
	if service.Bundled() {
		root := serviceRuntimeRoot(a.rt.configDir)
		// While an update is being judged, the version it replaced keeps its
		// extracted copy: a rollback starts that version again, and extracting
		// 70 MB a second time is what made its service late.
		r.install = func() ([]string, error) {
			return service.Install(root, update.Unjudged(update.UpdatesDir(a.rt.configDir)))
		}
	} else {
		r.command = service.CommandFromEnv()
	}
	return r
}

// serviceRuntimeRoot is where the bundled service is extracted, one folder per
// version.
func serviceRuntimeRoot(configDir string) string {
	return filepath.Join(configDir, "service-runtime")
}

// newControlSecret answers 64 lowercase hex characters for the control listener.
func newControlSecret() string {
	var b [32]byte
	if _, err := rand.Read(b[:]); err != nil {
		return ""
	}
	return hex.EncodeToString(b[:])
}

// enabled reports whether this build has a service program to run.
func (r *serviceRunner) enabled() bool {
	return r != nil && (len(r.command) > 0 || r.install != nil)
}

// startControl listens on a free loopback port and serves the host's control API
// there, so an attached service can reach this process. Without a service
// command there is nothing to listen for.
func (r *serviceRunner) startControl() {
	if !r.enabled() {
		return
	}
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		r.a.rt.logger.Printf("Could not start the live-room service's control listener: %v", err)
		return
	}
	server := &http.Server{
		Handler:           r.a.served.ControlHandler(r.controlSecret),
		ReadHeaderTimeout: 10 * time.Second,
	}
	r.mu.Lock()
	r.control = server
	r.controlURL = "http://" + listener.Addr().String()
	r.mu.Unlock()
	go server.Serve(listener)
}

// state is what the snapshot shows as host.service. Stopping shows as off: no
// folder is served any more.
func (r *serviceRunner) state() string {
	if r == nil {
		return appcore.ServiceOff
	}
	r.mu.Lock()
	state := r.machine.State()
	r.mu.Unlock()
	switch state {
	case service.Starting:
		return appcore.ServiceStarting
	case service.Running:
		return appcore.ServiceRunning
	case service.Restarting:
		return appcore.ServiceRestarting
	case service.Failed:
		return appcore.ServiceFailed
	}
	return appcore.ServiceOff
}

// step feeds one event to the machine and runs the commands it answers. The
// machine's state is read and written under mu; every command runs after mu is
// released, so no I/O ever happens while the runner is locked.
func (r *serviceRunner) step(ev service.Event) {
	r.mu.Lock()
	before := r.machine.State()
	cmds := r.machine.Step(time.Now(), ev)
	after := r.machine.State()
	if after != service.Running {
		r.rootsReady = false
	}
	if before != after && r.stateCh != nil {
		close(r.stateCh)
		r.stateCh = nil
	}
	r.mu.Unlock()
	for _, cmd := range cmds {
		r.run(cmd)
	}
	if before != after {
		r.a.changed()
	}
}

func (r *serviceRunner) run(cmd service.Command) {
	switch cmd.Kind {
	case service.Spawn:
		go r.spawn()
	case service.Stop:
		if proc := r.process(); proc != nil {
			go proc.Close(serviceStopGrace)
		}
	case service.Kill:
		if proc := r.process(); proc != nil {
			proc.Kill()
		}
	case service.WakeAt:
		r.wakeAt(cmd.At)
	case service.Detach:
		r.a.served.DetachService()
		r.a.rt.logger.Printf("the live-room service stopped five times in two minutes; documents save directly until it is restarted")
	case service.Reattach:
		// Every page document Go saved while detached is already marked
		// unconfirmed (served commitHost.noteDetachedWrite); the new service
		// reconciles those before it admits a semantic write to them.
		r.a.served.AttachService()
	}
}

// wakeAt asks for a Tick at the machine's next deadline. The timer is not I/O,
// so it is set under mu with the rest of the runner's state.
func (r *serviceRunner) wakeAt(at time.Time) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.timer != nil {
		r.timer.Stop()
	}
	r.timer = time.AfterFunc(time.Until(at), func() {
		r.step(service.Event{Kind: service.Tick})
	})
}

// process is the running process, or nil.
func (r *serviceRunner) process() *service.Process {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.proc
}

// spawn starts one process, attaches it to this host and reports the exit that
// follows. It runs on a goroutine of its own: Start and Attach wait on the
// process, which must never happen under mu.
func (r *serviceRunner) spawn() {
	command := r.command
	if r.install != nil {
		installed, err := r.install()
		if err != nil {
			r.a.rt.logger.Printf("The live-room service could not be unpacked: %v", err)
			r.step(service.Event{Kind: service.Exited})
			return
		}
		command = installed
	}
	secret := newControlSecret()
	log := func(line string) { r.a.rt.logger.Printf("service: %s", line) }
	started := time.Now()
	proc, ready, err := service.Start(context.Background(), service.Spec{
		Command: command,
		DataDir: r.dataDir,
		Env:     []string{"HTMLCLAY_VERSION=" + version},
		Log:     log,
	}, secret, serviceSpawnTimeout)
	if err != nil {
		r.a.rt.logger.Printf("The live-room service did not start: %v", err)
		if proc != nil {
			proc.Kill()
		}
		r.step(service.Event{Kind: service.Exited})
		return
	}

	r.mu.Lock()
	r.proc = proc
	r.peer = serviceClient{URL: ready.URL, Secret: secret, Epoch: ready.Epoch}
	controlURL, controlSecret := r.controlURL, r.controlSecret
	r.mu.Unlock()
	r.a.rt.logger.Printf("The live-room service started in %v (pid %d)", time.Since(started).Round(time.Millisecond), ready.PID)
	r.step(service.Event{Kind: service.Spawned})
	go r.awaitExit(proc)

	if err := r.a.served.SetServicePeer(ready.URL, secret, ready.Epoch); err != nil {
		r.a.rt.logger.Printf("The live-room service's address was refused: %v", err)
	}
	host := service.Host{
		URL:    controlURL,
		Secret: controlSecret,
		Epoch:  r.a.served.Epoch(),
		Roots:  r.roots(),
	}
	if err := proc.Attach(host, serviceSpawnTimeout); err != nil {
		r.a.rt.logger.Printf("The live-room service did not attach: %v", err)
		proc.Kill()
		return
	}
	// Every new process starts with no key, so it gets the key again before it
	// counts as running.
	if serverURL, key, ok := r.a.syncKey(); ok {
		if err := proc.SendSyncKey(serverURL, key, serviceSpawnTimeout); err != nil {
			r.a.rt.logger.Printf("The live-room service did not take the sync key: %v", err)
		}
	}
	r.step(service.Event{Kind: service.Attached})
	r.reconcileRoots(host.Roots)
	r.mu.Lock()
	if r.proc == proc && r.machine.State() == service.Running {
		r.rootsReady = true
		if r.stateCh != nil {
			close(r.stateCh)
			r.stateCh = nil
		}
	}
	r.mu.Unlock()
	r.a.sendSyncWanted()
}

// reconcileRoots sends the service the folders served or stopped while it was
// attaching: the attach carried the list as it stood before the handshake, and
// addRoot and removeRoot do nothing until the service is running.
func (r *serviceRunner) reconcileRoots(attached []service.Root) {
	sent := make(map[string]bool, len(attached))
	for _, root := range attached {
		sent[root.ID] = true
	}
	current := make(map[string]bool)
	var missing []*servedMount
	r.a.servedMu.RLock()
	for _, m := range r.a.servedByName {
		current[m.folder.ID] = true
		if !sent[m.folder.ID] {
			missing = append(missing, m)
		}
	}
	r.a.servedMu.RUnlock()
	for _, m := range missing {
		r.addRoot(m)
	}
	for id := range sent {
		if !current[id] {
			if _, err := r.removeRoot(id); err != nil {
				r.a.rt.logger.Printf("The live-room service did not let go of folder %s: %v", id, err)
			}
		}
	}
}

// awaitExit reports one process's exit to the machine. A process that is no
// longer the runner's own is a stale one: its exit says nothing about the
// process running now, so it is dropped.
func (r *serviceRunner) awaitExit(proc *service.Process) {
	<-proc.Done()
	r.mu.Lock()
	current := r.proc == proc
	if current {
		r.proc = nil
		r.peer = serviceClient{}
	}
	r.mu.Unlock()
	if !current {
		return
	}
	r.a.rt.logger.Printf("The live-room service exited (code %d)", proc.ExitCode())
	r.a.served.ClearServicePeer()
	r.step(service.Event{Kind: service.Exited})
}

// roots lists every mounted folder as the service knows it.
func (r *serviceRunner) roots() []service.Root {
	r.a.servedMu.RLock()
	defer r.a.servedMu.RUnlock()
	roots := make([]service.Root, 0, len(r.a.servedByName))
	for _, m := range r.a.servedByName {
		roots = append(roots, service.Root{ID: m.folder.ID, Path: m.folder.Path, URL: "http://" + m.host})
	}
	return roots
}

// want tells the machine whether the service is needed now: a folder is served,
// a sync key is held, or a connect is waiting for it.
func (r *serviceRunner) want() {
	if !r.enabled() {
		return
	}
	r.a.servedMu.RLock()
	on := len(r.a.servedByName) > 0
	r.a.servedMu.RUnlock()
	on = on || r.a.rt.syncHeld.Load() || r.a.rt.syncConnecting.Load() > 0 || r.catchUpHeld()
	r.step(service.Event{Kind: service.Want, On: on})
}

// catchUpHeld reports whether a page catch-up still holds the service.
func (r *serviceRunner) catchUpHeld() bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	return time.Now().Before(r.catchUpUntil)
}

// holdForCatchUp keeps the service wanted for catchUpLease from now.
func (r *serviceRunner) holdForCatchUp() {
	r.mu.Lock()
	r.catchUpUntil = time.Now().Add(catchUpLease)
	if r.catchUpTimer == nil {
		r.catchUpTimer = time.AfterFunc(catchUpLease, r.catchUpLeaseEnded)
	} else {
		r.catchUpTimer.Reset(catchUpLease)
	}
	r.mu.Unlock()
	r.want()
}

func (r *serviceRunner) catchUpLeaseEnded() {
	r.mu.Lock()
	if left := time.Until(r.catchUpUntil); left > 0 {
		r.catchUpTimer.Reset(left)
		r.mu.Unlock()
		return
	}
	r.mu.Unlock()
	r.want()
}

// convertPage catches a directly opened page file up onto its stored history
// (server.PageConverter), starting the service when nothing else needs it. A
// service that cannot start or answer leaves the page waiting, never fresh.
func (r *serviceRunner) convertPage(ctx context.Context, tag string, html []byte, generation, writer string) (server.PageCatchUp, error) {
	if !r.enabled() {
		return server.PageCatchUp{}, errNoService
	}
	r.holdForCatchUp()
	if !r.waitReady(catchUpStart) {
		return server.PageCatchUp{Kind: "pending", Code: "service-unavailable"}, nil
	}
	body := struct {
		Tag        string `json:"tag"`
		HTML       string `json:"html"`
		Generation string `json:"generation"`
		Writer     string `json:"writer"`
	}{Tag: tag, HTML: string(html), Generation: generation, Writer: writer}
	var answer server.PageCatchUp
	err := r.callLimited(ctx, "/v1/blockeditor/catch-up", body, &answer, catchUpBodyLimit)
	if errors.Is(err, errAnswerTooLarge) {
		return server.PageCatchUp{Kind: "pending", Code: "answer-too-large"}, nil
	}
	return answer, err
}

// foldPage folds a directly opened page file's stored history into one update of
// the same page (server.PageFolder). A service that cannot start or answer leaves
// the history as it is.
func (r *serviceRunner) foldPage(ctx context.Context, tag string) (server.PageFold, error) {
	if !r.enabled() {
		return server.PageFold{}, errNoService
	}
	r.holdForCatchUp()
	if !r.waitReady(catchUpStart) {
		return server.PageFold{Kind: "unchanged", Code: "service-unavailable"}, nil
	}
	body := struct {
		Tag string `json:"tag"`
	}{Tag: tag}
	var answer server.PageFold
	err := r.callLimited(ctx, "/v1/blockeditor/fold", body, &answer, catchUpBodyLimit)
	if errors.Is(err, errAnswerTooLarge) {
		return server.PageFold{Kind: "unchanged", Code: "answer-too-large"}, nil
	}
	return answer, err
}

// keepFileData asks about the data people add to a page file in no served folder
// (server.FileDataKeeper), starting the service when nothing else needs it.
func (r *serviceRunner) keepFileData(ctx context.Context, request server.FileDataRequest) (server.FileDataAnswer, error) {
	var answer server.FileDataAnswer
	if !r.enabled() {
		return answer, errNoService
	}
	r.holdForCatchUp()
	if !r.waitReady(catchUpStart) {
		return answer, errNoService
	}
	err := r.callLimited(ctx, "/v1/file-data", request, &answer, fileDataBodyLimit)
	return answer, err
}

// waitReady waits until the initial service startup settles out of Starting
// (either attached and Running, or exited/failed) or timeout elapses. It
// returns true when the service is Running (so SetServicePeer and Attach have
// already succeeded) and returns immediately when the service is off or disabled.
func (r *serviceRunner) waitReady(timeout time.Duration) bool {
	if !r.enabled() {
		return false
	}
	deadline := time.NewTimer(timeout)
	defer deadline.Stop()
	for {
		r.mu.Lock()
		st := r.machine.State()
		if st != service.Starting && !(st == service.Running && !r.rootsReady) {
			ready := st == service.Running && r.rootsReady
			r.mu.Unlock()
			return ready
		}
		if r.stateCh == nil {
			r.stateCh = make(chan struct{})
		}
		ch := r.stateCh
		r.mu.Unlock()
		select {
		case <-ch:
		case <-deadline.C:
			return false
		}
	}
}

// restart starts the service again after it failed, on a person's request.
func (r *serviceRunner) restart() {
	if !r.enabled() {
		return
	}
	r.step(service.Event{Kind: service.Restart})
}

// call posts one JSON request to the attached service and decodes its answer.
// It is a no-op error when nothing is attached.
func (r *serviceRunner) call(ctx context.Context, path string, body, out any) error {
	return r.callLimited(ctx, path, body, out, serviceBodyLimit)
}

// callLimited is call with its own answer limit. An answer past it is never
// decoded from the bytes that fit.
func (r *serviceRunner) callLimited(ctx context.Context, path string, body, out any, limit int64) error {
	r.mu.Lock()
	peer := r.peer
	r.mu.Unlock()
	if peer.URL == "" {
		return errNoService
	}
	payload, err := json.Marshal(body)
	if err != nil {
		return err
	}
	request, err := http.NewRequestWithContext(ctx, http.MethodPost, peer.URL+path, bytes.NewReader(payload))
	if err != nil {
		return err
	}
	request.Header.Set("Content-Type", "application/json")
	request.Header.Set("Authorization", "Bearer "+peer.Secret)
	response, err := serviceHTTPClient.Do(request)
	if err != nil {
		return err
	}
	defer response.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(response.Body, limit+1))
	if err != nil {
		return err
	}
	if int64(len(raw)) > limit {
		return errAnswerTooLarge
	}
	if response.StatusCode != http.StatusOK {
		return fmt.Errorf("service %s answered %d: %s", path, response.StatusCode, bytes.TrimSpace(raw))
	}
	if out == nil {
		return nil
	}
	return json.Unmarshal(raw, out)
}

// addRoot tells a running service about one more served folder. A failure is
// only logged: the next attach lists every mounted folder anyway.
func (r *serviceRunner) addRoot(m *servedMount) {
	if !r.enabled() || m == nil || r.state() != appcore.ServiceRunning {
		return
	}
	body := struct {
		Add []service.Root `json:"add"`
	}{Add: []service.Root{{ID: m.folder.ID, Path: m.folder.Path, URL: "http://" + m.host}}}
	ctx, cancel := context.WithTimeout(context.Background(), serviceRootDeadline*time.Millisecond+serviceCallGrace)
	defer cancel()
	if err := r.call(ctx, "/v1/roots", body, nil); err != nil {
		r.a.rt.logger.Printf("The live-room service did not take folder %s: %v", m.folder.Path, err)
		return
	}
	r.a.sendSyncWanted()
}

// removeRoot asks a running service to let go of one folder, flushing what it
// has first. A folder it kept still has unsaved edits, and its documents are
// the answer.
func (r *serviceRunner) removeRoot(id string) ([]unsavedDoc, error) {
	if !r.enabled() || r.state() != appcore.ServiceRunning {
		return nil, nil
	}
	// The folder's sync session stops before the service lets go of the folder.
	r.a.sendSyncWanted(id)
	body := struct {
		Remove     []string `json:"remove"`
		DeadlineMs int      `json:"deadlineMs"`
	}{Remove: []string{id}, DeadlineMs: serviceRootDeadline}
	ctx, cancel := context.WithTimeout(context.Background(), serviceRootDeadline*time.Millisecond+serviceCallGrace)
	defer cancel()
	var answer rootsAnswer
	if err := r.call(ctx, "/v1/roots", body, &answer); err != nil {
		return nil, err
	}
	for _, kept := range answer.Kept {
		if kept.ID == id {
			// The service kept the folder, so it stays served and its sync runs again.
			r.a.sendSyncWanted()
			return kept.Unsaved, nil
		}
	}
	return nil, nil
}

// flush asks a running service to save what it still holds and answers the
// documents it could not.
func (r *serviceRunner) flush() ([]unsavedDoc, error) {
	if !r.enabled() || r.state() != appcore.ServiceRunning {
		return nil, nil
	}
	body := struct {
		DeadlineMs int `json:"deadlineMs"`
	}{DeadlineMs: serviceRootDeadline}
	ctx, cancel := context.WithTimeout(context.Background(), serviceRootDeadline*time.Millisecond+serviceCallGrace)
	defer cancel()
	var answer flushAnswer
	if err := r.call(ctx, "/v1/flush", body, &answer); err != nil {
		return nil, err
	}
	return answer.Unsaved, nil
}

// close saves what the service still holds, stops it and waits for it to be
// gone, then stops the control listener. It runs once, on shutdown.
func (r *serviceRunner) close() {
	if !r.enabled() {
		return
	}
	if unsaved, err := r.flush(); err != nil {
		if !errors.Is(err, errNoService) {
			r.a.rt.logger.Printf("The live-room service did not answer before quitting: %v", err)
		}
	} else {
		for _, doc := range unsaved {
			r.a.rt.logger.Printf("Quitting with unsaved edits in %s: %s", doc.Root, doc.Name)
		}
	}
	if r.afterSave != nil {
		r.afterSave()
	}
	r.step(service.Event{Kind: service.Want, On: false})
	deadline := time.Now().Add(serviceCloseWait)
	for time.Now().Before(deadline) {
		if r.process() == nil {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	r.mu.Lock()
	if r.timer != nil {
		r.timer.Stop()
		r.timer = nil
	}
	server := r.control
	r.control = nil
	r.mu.Unlock()
	if server != nil {
		server.Close()
	}
}
