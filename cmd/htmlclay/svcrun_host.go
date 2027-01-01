package main

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"sync"
	"time"

	"github.com/panphora/htmlclay/internal/appworker"
	"github.com/panphora/htmlclay/internal/codeset"
	"github.com/panphora/htmlclay/internal/htmlfileapps"
	"github.com/panphora/htmlclay/internal/platform"
	"github.com/panphora/htmlclay/internal/procsweep"
	"github.com/panphora/htmlclay/internal/service"
	"github.com/panphora/htmlclay/internal/svcrun"
	"github.com/panphora/htmlclay/internal/update"
)

// serviceBridgeMu and serviceBridges hold one power bridge per running headless
// service: the appSession that judges its powers, and the app worker that does
// its file work.
func (d *htmlFileAppsHost) serviceBridge(id string) *servicePowerBridge {
	d.svcBridgesMu.Lock()
	defer d.svcBridgesMu.Unlock()
	if d.svcBridges == nil {
		d.svcBridges = map[string]*servicePowerBridge{}
	}
	return d.svcBridges[id]
}

// putServiceBridge records a bridge, closing one it replaces.
func (d *htmlFileAppsHost) putServiceBridge(id string, b *servicePowerBridge) {
	d.svcBridgesMu.Lock()
	if d.svcBridges == nil {
		d.svcBridges = map[string]*servicePowerBridge{}
	}
	old := d.svcBridges[id]
	d.svcBridges[id] = b
	d.svcBridgesMu.Unlock()
	if old != nil && old != b {
		old.close()
	}
}

// takeServiceBridge removes and closes a service's bridge.
func (d *htmlFileAppsHost) takeServiceBridge(id string) {
	d.svcBridgesMu.Lock()
	b := d.svcBridges[id]
	delete(d.svcBridges, id)
	d.svcBridgesMu.Unlock()
	if b != nil {
		b.close()
	}
}

// devServiceRuntime answers a service runner in a build that does not bundle
// one. Tests set it; production reads the environment instead.
var devServiceRuntime func() (string, string, error)

// resolveServiceRuntime answers the node binary and the svc.cjs runner a
// headless service's code runs in. A released build runs only the runner it
// shipped with, from its own runtime root, never anything an environment
// variable points at.
func (a *app) resolveServiceRuntime() (string, string, error) {
	if service.Bundled() {
		cmd, err := service.Install(serviceRuntimeRoot(a.rt.configDir), update.Unjudged(update.UpdatesDir(a.rt.configDir)))
		if err != nil {
			return "", "", err
		}
		if len(cmd) == 0 {
			return "", "", errors.New("the bundled service runner is missing")
		}
		return cmd[0], filepath.Join(filepath.Dir(cmd[len(cmd)-1]), "svc.cjs"), nil
	}
	if node := os.Getenv("HTMLCLAY_SVC_NODE"); node != "" {
		if script := os.Getenv("HTMLCLAY_SVC_SCRIPT"); script != "" {
			return node, script, nil
		}
	}
	if cmd := strings.Fields(os.Getenv("HTMLCLAY_SVC_CMD")); len(cmd) >= 2 {
		return cmd[0], cmd[1], nil
	}
	if cmd := strings.Fields(os.Getenv("HTMLCLAY_SERVICE_CMD")); len(cmd) > 1 {
		script := filepath.Join(filepath.Dir(cmd[len(cmd)-1]), "svc.cjs")
		if fileExists(script) {
			return cmd[0], script, nil
		}
	}
	if devServiceRuntime != nil {
		return devServiceRuntime()
	}
	if flag.Lookup("test.v") != nil {
		node, err := exec.LookPath("node")
		if err != nil {
			return "", "", errors.New("node is not installed")
		}
		if base, err := os.Getwd(); err == nil {
			for i := 0; i < 5; i++ {
				candidate := filepath.Join(base, "service", "svc.cjs")
				if fileExists(candidate) {
					abs, _ := filepath.Abs(candidate)
					return node, abs, nil
				}
				base = filepath.Dir(base)
			}
		}
	}
	return "", "", errors.New("no service runner is installed")
}

// ensureServiceManager builds the manager the first time a service needs one.
func (a *app) ensureServiceManager() *svcrun.Manager {
	d := a.htmlFileApps
	if d == nil {
		return nil
	}
	d.svcMu.Lock()
	defer d.svcMu.Unlock()
	if d.svcMgr != nil {
		return d.svcMgr
	}
	node, script, err := a.resolveServiceRuntime()
	if err != nil {
		a.rt.logger.Printf("Headless services: %v", err)
		return nil
	}
	d.svcMgr = svcrun.New(svcrun.Config{
		NodePath:      node,
		ScriptPath:    script,
		OnPowerCall:   a.headlessPowerCall,
		OnStateChange: func(string, svcrun.State) { a.changed() },
		Logf:          func(format string, args ...any) { a.rt.logger.Printf(format, args...) },
	})
	return d.svcMgr
}

// closeServiceManager stops every headless service worker and its app worker.
func (a *app) closeServiceManager() {
	d := a.htmlFileApps
	if d == nil {
		return
	}
	d.svcMu.Lock()
	mgr := d.svcMgr
	d.svcMgr = nil
	d.svcMu.Unlock()
	if mgr != nil {
		mgr.Close()
	}
	d.svcBridgesMu.Lock()
	bridges := d.svcBridges
	d.svcBridges = map[string]*servicePowerBridge{}
	d.svcBridgesMu.Unlock()
	for _, b := range bridges {
		b.close()
	}
}

// stopServiceWorker ends a headless service's worker and forgets the state it
// kept between calls.
func (a *app) stopServiceWorker(serviceID, reason string) {
	d := a.htmlFileApps
	if d == nil {
		return
	}
	d.svcMu.Lock()
	mgr := d.svcMgr
	d.svcMu.Unlock()
	if mgr != nil {
		mgr.Stop(serviceID, reason)
	}
	d.takeServiceBridge(serviceID)
}

// stopHeadlessService stops a background service's worker; its next call starts
// it again.
func (a *app) stopHeadlessService(serviceID string) error {
	d := a.htmlFileApps
	if d == nil {
		return errNoSuchApp
	}
	rec, ok := d.store.Get(serviceID)
	if !ok || !rec.IsService() {
		return errNoSuchApp
	}
	a.stopServiceWorker(serviceID, "stopped")
	return nil
}

// serviceRunnerState is a service's runner status and last error, for Settings
// and the panel.
func (a *app) serviceRunnerState(serviceID string) (string, string) {
	d := a.htmlFileApps
	if d == nil {
		return string(svcrun.StatusStopped), ""
	}
	d.svcMu.Lock()
	mgr := d.svcMgr
	d.svcMu.Unlock()
	if mgr == nil {
		return string(svcrun.StatusStopped), ""
	}
	st := mgr.State(serviceID)
	status := string(st.Status)
	if status == "" {
		status = string(svcrun.StatusStopped)
	}
	lastError := ""
	if st.Status == svcrun.StatusFailed || st.Status == svcrun.StatusRestarting {
		lastError = st.LastError
	}
	return status, lastError
}

// serviceSpecFor reads what the manager needs to run an installed service now.
func (a *app) serviceSpecFor(rec htmlfileapps.Record) (svcrun.Spec, error) {
	if !rec.IsService() || rec.Provides == nil {
		return svcrun.Spec{}, &svcrun.ServiceError{Code: svcrun.CodeNotInstalled, Message: "This app is not a background service."}
	}
	if rec.Owner != htmlfileapps.OwnerYours {
		return svcrun.Spec{}, &svcrun.ServiceError{Code: "caller_untrusted", Message: "Only HTML files you made or claimed can run as background services."}
	}
	if htmlfileapps.NeedsAnswer(rec) && htmlfileapps.Checked(rec.Owner, a.sharedOn(rec.DocumentPath)) {
		return svcrun.Spec{}, &svcrun.ServiceError{Code: svcrun.CodeChanged, Message: "This service's code changed and needs your confirmation before running again."}
	}
	data, err := os.ReadFile(rec.DocumentPath)
	if err != nil {
		return svcrun.Spec{}, &svcrun.ServiceError{Code: svcrun.CodeNotInstalled, Message: "The service's HTML file is missing."}
	}
	decl, ok := htmlfileapps.ParseDeclaration(data)
	if !ok || !decl.IsService() || !strings.EqualFold(decl.Provides.Name, rec.ServiceName) {
		return svcrun.Spec{}, &svcrun.ServiceError{Code: svcrun.CodeNotInstalled, Message: "The service's HTML file no longer declares this service."}
	}
	hash := htmlfileapps.ServiceCodeHash(data)
	if hash == "" {
		code := svcrun.CodeNotInstalled
		if htmlfileapps.NeedsAnswer(rec) {
			code = svcrun.CodeChanged
		}
		return svcrun.Spec{}, &svcrun.ServiceError{Code: code, Message: "The service's HTML file has no service code."}
	}
	code, ok := htmlfileapps.ExtractServiceScript(data)
	if !ok {
		return svcrun.Spec{}, &svcrun.ServiceError{Code: svcrun.CodeNotInstalled, Message: "The service's HTML file has no service code."}
	}
	spec := svcrun.Spec{ID: rec.ID, Name: rec.ServiceName, CodeHash: hash, Code: code,
		Ops: decl.Provides.Ops, KeepRunning: decl.Provides.KeepRunning, Powers: decl.Powers()}
	if decl.Provides.IdleMs > 0 {
		spec.IdleTimeout = time.Duration(decl.Provides.IdleMs) * time.Millisecond
	}
	if !sameProvides(rec.Provides, decl.Provides) && !htmlfileapps.NeedsAnswer(rec) {
		if d := a.htmlFileApps; d != nil {
			if _, err := d.store.Update(rec.ID, func(x *htmlfileapps.Record) { x.Provides = decl.Provides }); err != nil {
				a.rt.logger.Printf("Headless services: could not record what %s provides now: %v", rec.Name, err)
			}
		}
	}
	return spec, nil
}

// sameProvides reports whether two declarations provide the same thing.
func sameProvides(a, b *htmlfileapps.ServiceSpec) bool {
	return reflect.DeepEqual(a, b)
}

// reconcileHeadlessService is every write path's one reconciliation: it stops a
// running worker whose code or declaration changed, keeps the stored
// declaration current, and starts a keepRunning service again.
func (a *app) reconcileHeadlessService(rec htmlfileapps.Record, abs string, data []byte) {
	d := a.htmlFileApps
	if d == nil {
		return
	}
	updated, ok := d.store.Get(rec.ID)
	if !ok || !updated.Windowless {
		return
	}
	svcHash := htmlfileapps.ServiceCodeHash(data)
	d.svcMu.Lock()
	mgr := d.svcMgr
	d.svcMu.Unlock()
	if mgr != nil {
		switch state := mgr.State(updated.ID); state.Status {
		case svcrun.StatusRunning, svcrun.StatusStarting, svcrun.StatusRestarting:
			if svcHash == "" || svcHash != state.CodeHash || htmlfileapps.NeedsAnswer(updated) {
				a.stopServiceWorker(updated.ID, svcrun.CodeChanged)
			}
		}
	}
	if htmlfileapps.NeedsAnswer(updated) {
		return
	}
	decl, ok := htmlfileapps.ParseDeclaration(data)
	if !ok || !decl.IsService() || !strings.EqualFold(decl.Provides.Name, updated.ServiceName) {
		return
	}
	if !sameProvides(updated.Provides, decl.Provides) {
		var err error
		updated, err = d.store.Update(updated.ID, func(x *htmlfileapps.Record) { x.Provides = decl.Provides })
		if err != nil {
			a.rt.logger.Printf("Headless services: could not record what %s provides now: %v", updated.Name, err)
			return
		}
	}
	if updated.Owner == htmlfileapps.OwnerYours && decl.Provides.KeepRunning {
		go a.ensureServiceRunning(updated)
	}
}

// ensureServiceRunning starts a service whose declaration asked to keep
// running.
func (a *app) ensureServiceRunning(rec htmlfileapps.Record) {
	if !a.rt.cfg.HTMLFileAppsEnabled() {
		return
	}
	mgr := a.ensureServiceManager()
	if mgr == nil {
		return
	}
	spec, err := a.serviceSpecFor(rec)
	if err != nil {
		a.rt.logger.Printf("Headless services: %s was not started: %v", rec.Name, err)
		return
	}
	if err := mgr.EnsureRunning(spec); err != nil {
		a.rt.logger.Printf("Headless services: %s was not started: %v", rec.Name, err)
	}
	a.changed()
}

// restartHeadlessService starts a service's code again after its crashes.
func (a *app) restartHeadlessService(serviceID string) error {
	d := a.htmlFileApps
	if d == nil {
		return errNoSuchApp
	}
	rec, ok := d.store.Get(serviceID)
	if !ok || !rec.IsService() {
		return errNoSuchApp
	}
	if !a.rt.cfg.HTMLFileAppsEnabled() {
		return errAppsOff
	}
	mgr := a.ensureServiceManager()
	if mgr == nil {
		return errors.New("no service runner")
	}
	spec, err := a.serviceSpecFor(rec)
	if err != nil {
		return err
	}
	d.takeServiceBridge(serviceID)
	return mgr.Restart(spec)
}

// callHeadlessService runs one op of the installed service that provides
// serviceName.
func (a *app) callHeadlessService(ctx context.Context, serviceName string, req svcrun.CallRequest) (json.RawMessage, error) {
	d := a.htmlFileApps
	if d == nil {
		return nil, &svcrun.ServiceError{Code: svcrun.CodeNotInstalled, Message: "HTML file apps are not available."}
	}
	if !a.rt.cfg.HTMLFileAppsEnabled() {
		return nil, &svcrun.ServiceError{Code: "unavailable", Message: appsOffMessage}
	}
	rec, ok := d.store.ByServiceName(serviceName)
	if !ok {
		return nil, &svcrun.ServiceError{Code: svcrun.CodeNotInstalled, Message: "No service named " + serviceName + " is installed."}
	}
	mgr := a.ensureServiceManager()
	if mgr == nil {
		return nil, &svcrun.ServiceError{Code: svcrun.CodeNotInstalled, Message: "This build cannot run background services."}
	}
	spec, err := a.serviceSpecFor(rec)
	if err != nil {
		return nil, err
	}
	out, err := mgr.Call(ctx, spec, req)
	a.changed()
	return out, err
}

// headlessPowerCall brokers one call of a power from service code into the same
// appSession an app window uses.
func (a *app) headlessPowerCall(ctx context.Context, serviceID string, call svcrun.PowerCall) svcrun.PowerReply {
	d := a.htmlFileApps
	if d == nil {
		return svcrun.PowerReply{Code: "unavailable"}
	}
	rec, ok := d.store.Get(serviceID)
	if !ok {
		return svcrun.PowerReply{Code: "service_not_installed", Message: "This service is not installed any more."}
	}
	b, err := a.serviceBridgeFor(rec)
	if err != nil {
		return svcrun.PowerReply{Code: "unavailable", Message: err.Error()}
	}
	return b.call(ctx, call)
}

// serviceBridgeFor answers the bridge of a service, building one when it has
// none or its code changed under it. Two callers that arrive together share one
// bridge; the loser closes the bridge it built and never stored.
func (a *app) serviceBridgeFor(rec htmlfileapps.Record) (*servicePowerBridge, error) {
	d := a.htmlFileApps
	hash := ""
	if data, err := os.ReadFile(rec.DocumentPath); err == nil {
		if set, err := codeset.Of(data); err == nil {
			hash = set.HashV2
		}
	}
	d.svcBridgesMu.Lock()
	if cur := d.svcBridges[rec.ID]; cur != nil && cur.hash == hash && !cur.isDead() {
		d.svcBridgesMu.Unlock()
		return cur, nil
	}
	d.svcBridgesMu.Unlock()

	nw, err := newServicePowerBridge(a, rec, hash)
	if err != nil {
		return nil, err
	}
	d.svcBridgesMu.Lock()
	if d.svcBridges == nil {
		d.svcBridges = map[string]*servicePowerBridge{}
	}
	if cur := d.svcBridges[rec.ID]; cur != nil && cur.hash == hash && !cur.isDead() {
		d.svcBridgesMu.Unlock()
		nw.close()
		return cur, nil
	}
	old := d.svcBridges[rec.ID]
	d.svcBridges[rec.ID] = nw
	d.sessions.Store(rec.ID, nw.session)
	d.svcBridgesMu.Unlock()
	if old != nil && old != nw {
		old.close()
	}
	return nw, nil
}

// isDead reports whether the bridge has been closed.
func (b *servicePowerBridge) isDead() bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.dead
}

// servicePowerBridge is one service's connection to Hyperclay Desktop's powers: an
// appSession judging them, and an app worker doing the file work.
type servicePowerBridge struct {
	a       *app
	rec     htmlfileapps.Record
	hash    string
	session *appSession

	mu    sync.Mutex
	seq   int
	calls map[string]*bridgeCall
	work  *serviceAppWorker
	dead  bool
}

// bridgeCall is one power call waiting on the appSession's answer.
type bridgeCall struct {
	power   string
	method  string
	args    json.RawMessage
	onEvent func(stream string, data json.RawMessage)
	replies chan svcrun.PowerReply
}

func newServicePowerBridge(a *app, rec htmlfileapps.Record, hash string) (*servicePowerBridge, error) {
	data, err := os.ReadFile(rec.DocumentPath)
	if err != nil {
		return nil, err
	}
	decl, _ := htmlfileapps.ParseDeclaration(data)
	b := &servicePowerBridge{a: a, rec: rec, hash: hash, calls: map[string]*bridgeCall{}}
	s := &appSession{a: a, id: rec.ID, send: b.send,
		picks: map[string]htmlfileapps.Root{}, calls: map[string]*appCall{},
		natives: map[string]chan string{}, waiters: map[string]waiter{}}
	s.load = "svc1"
	s.loaded = htmlfileapps.Loaded{Path: rec.DocumentPath, Hash: hash, Can: decl.Powers()}
	if set, err := codeset.Of(data); err == nil {
		s.loaded.Unpinned = set.UnpinnedV2
	}
	b.session = s
	return b, nil
}

// call runs one power call and answers its reply.
func (b *servicePowerBridge) call(ctx context.Context, c svcrun.PowerCall) svcrun.PowerReply {
	switch c.Method {
	case "chooseFolder", "chooseFile", "saveFile":
		return svcrun.PowerReply{Code: "unavailable", Message: "A headless service uses the folders its HTML file keeps, not a picker."}
	}
	power := c.Power
	if power == "data" {
		power = "app"
	}
	b.mu.Lock()
	if b.dead {
		b.mu.Unlock()
		return svcrun.PowerReply{Code: "host_gone", Message: "The service stopped."}
	}
	b.seq++
	id := "svc1." + itoa(b.seq)
	args := c.Args
	if power == "app" && c.Method == "readDocument" {
		args = nil
	}
	entry := &bridgeCall{
		power:   power,
		method:  c.Method,
		args:    args,
		onEvent: c.OnEvent,
		replies: make(chan svcrun.PowerReply, 8),
	}
	b.calls[id] = entry
	b.mu.Unlock()
	defer func() {
		b.mu.Lock()
		delete(b.calls, id)
		b.mu.Unlock()
	}()
	b.session.Frame(htmlfileapps.Frame{Type: "call", ID: id, Power: power, Method: c.Method, Args: args})
	for {
		select {
		case reply := <-entry.replies:
			return reply
		case <-ctx.Done():
			b.session.Frame(htmlfileapps.Frame{Type: "cancel", ID: id})
			return svcrun.PowerReply{Code: "cancelled", Message: "The call was stopped."}
		}
	}
}

// send is the appSession's way back: worker ops go to the app worker, replies
// answer the power call waiting on them, and a reload stops the service.
func (b *servicePowerBridge) send(f htmlfileapps.Frame) bool {
	switch f.Type {
	case "worker":
		return b.workerSend(f.Data)
	case "reply":
		return b.reply(f)
	case "event":
		b.mu.Lock()
		entry := b.calls[f.ID]
		b.mu.Unlock()
		if entry == nil {
			return false
		}
		// Service code hears stdout and stderr only: its runner takes any other
		// event for stdout.
		if entry.onEvent != nil && f.Name != "started" {
			entry.onEvent(f.Name, f.Data)
		}
		return true
	case "push":
		if f.Name == "reload" {
			b.a.stopServiceWorker(b.rec.ID, "code_changed")
		}
	}
	return true
}

// reply answers one power call, doing the work only the host can do.
func (b *servicePowerBridge) reply(f htmlfileapps.Frame) bool {
	if f.Native {
		return b.native(f)
	}
	if !f.OK {
		code := f.Code
		if code == "" {
			code = "service_failed"
		}
		return b.finish(f.ID, svcrun.PowerReply{Code: code, Message: f.Message})
	}
	return b.finish(f.ID, svcrun.PowerReply{OK: true, Value: f.Value})
}

func (b *servicePowerBridge) finish(id string, reply svcrun.PowerReply) bool {
	b.mu.Lock()
	entry := b.calls[id]
	b.mu.Unlock()
	if entry == nil {
		return false
	}
	select {
	case entry.replies <- reply:
	default:
	}
	return true
}

// serviceInform shows a background notification where the desktop has one.
// Tests replace it so they never pop a notification.
var serviceInform = defaultServiceInform

func defaultServiceInform(title, body string) error {
	if runtime.GOOS == "windows" {
		return errors.New("background notifications are unavailable on Windows")
	}
	return platform.Inform(title, body)
}

// native is a reply the launcher would have done itself: the clipboard, a
// notification, and nothing else. appSession replies only with {ID, OK, Native},
// so the original power, method and args come from the recorded bridgeCall.
func (b *servicePowerBridge) native(f htmlfileapps.Frame) bool {
	b.mu.Lock()
	entry := b.calls[f.ID]
	b.mu.Unlock()
	if entry == nil {
		return false
	}
	var args struct {
		Text  string `json:"text"`
		Title string `json:"title"`
		Body  string `json:"body"`
	}
	if len(entry.args) > 0 && string(entry.args) != "null" {
		_ = json.Unmarshal(entry.args, &args)
	}
	switch entry.power {
	case "clipboard":
		if entry.method == "readText" {
			text, err := platform.ReadText()
			if err != nil {
				return b.finish(f.ID, svcrun.PowerReply{Code: "unavailable", Message: err.Error()})
			}
			value, _ := json.Marshal(text)
			return b.finish(f.ID, svcrun.PowerReply{OK: true, Value: value})
		}
		err := platform.CopyText(args.Text)
		if err != nil {
			return b.finish(f.ID, svcrun.PowerReply{Code: "unavailable", Message: err.Error()})
		}
		return b.finish(f.ID, svcrun.PowerReply{OK: true, Value: json.RawMessage("null")})
	case "notifications":
		if err := serviceInform(args.Title, args.Body); err != nil {
			return b.finish(f.ID, svcrun.PowerReply{Code: "unavailable", Message: err.Error()})
		}
		return b.finish(f.ID, svcrun.PowerReply{OK: true, Value: json.RawMessage("null")})
	}
	return b.finish(f.ID, svcrun.PowerReply{Code: "unavailable", Message: "Headless services cannot do this."})
}

// workerSend writes one op to the app worker, starting it the first time.
func (b *servicePowerBridge) workerSend(data []byte) bool {
	b.mu.Lock()
	if b.dead {
		b.mu.Unlock()
		return false
	}
	w := b.work
	b.mu.Unlock()
	if w == nil {
		var err error
		var nw *serviceAppWorker
		nw, err = startServiceAppWorker(func(line []byte) {
			b.session.Frame(htmlfileapps.Frame{Type: "worker", Data: line})
		}, func() {
			b.mu.Lock()
			if b.work == nw {
				b.work = nil
			}
			b.mu.Unlock()
			b.session.Frame(htmlfileapps.Frame{Type: "worker", Name: "gone"})
		})
		if err != nil {
			return false
		}
		b.mu.Lock()
		switch {
		case b.dead:
			b.mu.Unlock()
			nw.close("stopped")
			return false
		case b.work != nil:
			w = b.work
			b.mu.Unlock()
			nw.close("stopped")
		default:
			b.work = nw
			w = nw
			b.mu.Unlock()
		}
	}
	return w.send(data)
}

// close ends the bridge: its app worker stops and its session leaves the host's
// list.
func (b *servicePowerBridge) close() {
	b.mu.Lock()
	if b.dead {
		b.mu.Unlock()
		return
	}
	b.dead = true
	w := b.work
	b.work = nil
	calls := b.calls
	b.calls = map[string]*bridgeCall{}
	b.mu.Unlock()
	for _, entry := range calls {
		select {
		case entry.replies <- svcrun.PowerReply{Code: "host_gone", Message: "The service stopped."}:
		default:
		}
	}
	if b.session != nil {
		b.session.Close()
	}
	if w != nil {
		w.close("stopped")
	}
}

// serviceAppWorker is the `--app-worker` process a headless service's file work
// runs in: the same worker an app window uses, with the same pipes.
type serviceAppWorker struct {
	cmd  *exec.Cmd
	in   io.WriteCloser
	wmu  sync.Mutex
	done chan struct{}
}

// startServiceAppWorker runs one app worker, handing each result line to frame
// and its end to gone.
func startServiceAppWorker(frame func([]byte), gone func()) (*serviceAppWorker, error) {
	exe, err := pageWorkerExecutable()
	if err != nil {
		return nil, err
	}
	cmd := exec.Command(exe, appworker.Arg)
	in, err := cmd.StdinPipe()
	if err != nil {
		return nil, err
	}
	out, err := cmd.StdoutPipe()
	if err != nil {
		return nil, err
	}
	cmd.Stderr = os.Stderr
	session, err := newAppSession()
	if err != nil {
		session = nil
	}
	appChildAttr(cmd, session)
	if err := cmd.Start(); err != nil {
		if session != nil {
			session.Close()
		}
		return nil, err
	}
	if session != nil {
		session.Started()
	}
	w := &serviceAppWorker{cmd: cmd, in: in, done: make(chan struct{})}
	go func() {
		defer func() {
			if session != nil {
				procsweep.Sweeper{Self: os.Getpid()}.Sweep([]*procsweep.Pipe{session}, 3, 100*time.Millisecond)
				session.Close()
			}
			gone()
			close(w.done)
		}()
		r := bufio.NewReaderSize(out, 64<<10)
		for {
			line, err := r.ReadBytes('\n')
			if len(line) > 0 {
				frame(bytesTrimSpace(line))
			}
			if err != nil {
				cmd.Wait()
				return
			}
		}
	}()
	return w, nil
}

func bytesTrimSpace(b []byte) []byte {
	for len(b) > 0 && (b[len(b)-1] == '\n' || b[len(b)-1] == '\r' || b[len(b)-1] == ' ') {
		b = b[:len(b)-1]
	}
	return b
}

func (w *serviceAppWorker) send(data []byte) bool {
	w.wmu.Lock()
	defer w.wmu.Unlock()
	_, err := w.in.Write(append(data, '\n'))
	return err == nil
}

// close ends the worker: it stops what it runs, then its input closes and the
// process goes.
func (w *serviceAppWorker) close(end string) {
	w.send([]byte(`{"id":"stop","op":"stop-all","kill":{"end":"` + end + `"}}`))
	w.wmu.Lock()
	w.in.Close()
	w.wmu.Unlock()
	select {
	case <-w.done:
	case <-time.After(2 * time.Second):
		if w.cmd.Process != nil {
			_ = w.cmd.Process.Kill()
		}
		<-w.done
	}
}

// itoa is a small integer spelling, for frame ids.
func itoa(n int) string {
	if n == 0 {
		return "0"
	}
	var buf [20]byte
	i := len(buf)
	for n > 0 {
		i--
		buf[i] = byte('0' + n%10)
		n /= 10
	}
	return string(buf[i:])
}

// syncServiceRuns keeps Running now's rows for headless services current: one
// row for each running service, and none for one that stopped.
func (a *app) syncServiceRuns() {
	d := a.htmlFileApps
	if d == nil {
		return
	}
	d.svcMu.Lock()
	mgr := d.svcMgr
	d.svcMu.Unlock()
	if mgr == nil {
		return
	}
	d.svcRunMu.Lock()
	defer d.svcRunMu.Unlock()
	if d.svcRuns == nil {
		d.svcRuns = map[string]string{}
	}
	for id, run := range d.svcRuns {
		state := mgr.State(id)
		if state.Status == svcrun.StatusRunning || state.Status == svcrun.StatusRestarting {
			continue
		}
		d.endRun(run)
		delete(d.svcRuns, id)
	}
	for _, state := range mgr.States() {
		if state.Status != svcrun.StatusRunning && state.Status != svcrun.StatusRestarting {
			continue
		}
		id := state.ServiceID
		displayName := state.ServiceName
		if rec, ok := d.store.Get(id); ok && rec.Name != "" {
			displayName = rec.Name
		}
		if runID, ok := d.svcRuns[id]; ok {
			d.runMu.Lock()
			if item := d.runs[runID]; item != nil {
				item.AppName = displayName
			}
			d.runMu.Unlock()
			continue
		}
		started := state.StartedAt
		if started.IsZero() {
			started = time.Now()
		}
		d.svcRuns[id] = d.addRun(&runningItem{AppID: id, AppName: displayName, Kind: "service", Started: started,
			stop: func() { a.stopServiceWorker(id, "stopped") }})
	}
}
