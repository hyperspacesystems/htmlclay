package svcrun

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/panphora/htmlclay/internal/htmlfileapps"
)

// testNode is the node this Mac has, or a skip when it has none: the runner is
// real Node, so these tests need it.
func testNode(t *testing.T) string {
	t.Helper()
	path, err := exec.LookPath("node")
	if err != nil {
		t.Skip("node is not installed")
	}
	if out, err := exec.Command(path, "--version").Output(); err != nil || !strings.HasPrefix(strings.TrimSpace(string(out)), "v24.") {
		t.Skipf("the service runner needs Node 24, this node says %q", strings.TrimSpace(string(out)))
	}
	return path
}

// testScript is the service runner this repository ships.
func testScript(t *testing.T) string {
	t.Helper()
	path, err := filepath.Abs(filepath.Join("..", "..", "service", "svc.cjs"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(path); err != nil {
		t.Fatalf("service/svc.cjs is missing: %v", err)
	}
	return path
}

// testManager is a manager with every timeout short, so a test ends quickly.
func testManager(t *testing.T, power func(ctx context.Context, serviceID string, call PowerCall) PowerReply) *Manager {
	t.Helper()
	m := New(Config{
		NodePath:                testNode(t),
		ScriptPath:              testScript(t),
		OnPowerCall:             power,
		Logf:                    t.Logf,
		MaxConcurrentPerService: 2,
		BackoffBase:             50 * time.Millisecond,
		DefaultIdleTimeout:      2 * time.Second,
	})
	t.Cleanup(m.Close)
	return m
}

// specOf is a service whose every op takes text, a number of milliseconds, a
// count and a name, so the tests can call them without their own schemas.
func specOf(code string, timeout time.Duration, ops ...string) Spec {
	spec := Spec{ID: "svc1", Name: "local-search", CodeHash: "hash-1", Code: code, Ops: map[string]htmlfileapps.OpSpec{}}
	for _, name := range ops {
		spec.Ops[name] = htmlfileapps.OpSpec{Label: name, TimeoutMs: int(timeout / time.Millisecond),
			Args: map[string]htmlfileapps.ArgSchema{
				"text":  {Type: "string"},
				"ms":    {Type: "number"},
				"count": {Type: "integer"},
				"name":  {Type: "string"},
			}}
	}
	return spec
}

func TestServiceColdStartAndCall(t *testing.T) {
	m := testManager(t, nil)
	const code = `
globalThis.clay.provide('echo', async (args) => args.text);
globalThis.clay.provide('slow', async (args) => { await new Promise((r) => setTimeout(r, args.ms)); return 'done'; });
globalThis.clay.provide('ticker', async (args, api) => { api.progress(1); api.progress(2); return 'ticked'; });
`
	spec := specOf(code, 5*time.Second, "echo", "slow", "ticker")

	out, err := m.Call(context.Background(), spec, CallRequest{Op: "echo", Args: json.RawMessage(`{"text":"hi"}`)})
	if err != nil {
		t.Fatalf("echo: %v", err)
	}
	if string(out) != `"hi"` {
		t.Fatalf("echo = %s, want the argument back", out)
	}
	if state := m.State(spec.ID); state.Status != StatusRunning || state.PID == 0 {
		t.Fatalf("state after a call = %+v, want running with a PID", state)
	}

	var progress []string
	var progressMu sync.Mutex
	if _, err := m.Call(context.Background(), spec, CallRequest{Op: "ticker", Args: json.RawMessage(`{}`),
		OnProgress: func(data json.RawMessage) {
			progressMu.Lock()
			progress = append(progress, string(data))
			progressMu.Unlock()
		}}); err != nil {
		t.Fatalf("ticker: %v", err)
	}
	progressMu.Lock()
	if !slices.Equal(progress, []string{"1", "2"}) {
		t.Fatalf("progress = %v, want every progress line", progress)
	}
	progressMu.Unlock()

	ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
	defer cancel()
	if _, err := m.Call(ctx, spec, CallRequest{Op: "slow", Args: json.RawMessage(`{"ms":5000}`)}); err == nil {
		t.Fatal("a call past its context was not stopped")
	}

	// The worker is still there after a stopped call.
	if _, err := m.Call(context.Background(), spec, CallRequest{Op: "echo", Args: json.RawMessage(`{"text":"again"}`)}); err != nil {
		t.Fatalf("echo after a cancel: %v", err)
	}
}

func TestServiceCallRefusalsNeverStart(t *testing.T) {
	m := testManager(t, nil)
	const code = `globalThis.clay.provide('echo', async (args) => args.text); globalThis.clay.provide('typed', async (args) => args.count);`
	spec := specOf(code, 5*time.Second, "echo")
	spec.Ops["typed"] = htmlfileapps.OpSpec{Label: "Typed", Args: map[string]htmlfileapps.ArgSchema{
		"count": {Type: "integer", Required: true},
		"name":  {Type: "string", MaxLength: 3},
	}}
	if _, err := m.Call(context.Background(), spec, CallRequest{Op: "nope", Args: json.RawMessage(`{}`)}); !isCode(err, CodeUnknownOp) {
		t.Fatalf("unknown op = %v, want %s", err, CodeUnknownOp)
	}
	if _, err := m.Call(context.Background(), spec, CallRequest{Op: "typed", Args: json.RawMessage(`{"count":1.5}`)}); !isCode(err, CodeInvalidArgs) {
		t.Fatalf("a fractional integer = %v, want %s", err, CodeInvalidArgs)
	}
	if _, err := m.Call(context.Background(), spec, CallRequest{Op: "typed", Args: json.RawMessage(`{"count":1,"extra":true}`)}); !isCode(err, CodeInvalidArgs) {
		t.Fatalf("an unknown argument = %v, want %s", err, CodeInvalidArgs)
	}
	if state := m.State(spec.ID); state.Status != StatusStopped || state.PID != 0 {
		t.Fatalf("state = %+v, want no worker started for a refused call", state)
	}
	if _, err := m.Call(context.Background(), spec, CallRequest{Op: "typed", Args: json.RawMessage(`{"count":2,"name":"abc"}`)}); err != nil {
		t.Fatalf("a valid call: %v", err)
	}
}

func isCode(err error, code string) bool {
	var se *ServiceError
	return errors.As(err, &se) && se.Code == code
}

func TestServiceConcurrencyCap(t *testing.T) {
	m := testManager(t, nil)
	const code = `globalThis.clay.provide('slow', async (args) => { await new Promise((r) => setTimeout(r, 400)); return 'done'; });`
	spec := specOf(code, 5*time.Second, "slow")
	var wg sync.WaitGroup
	for i := 0; i < 2; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if _, err := m.Call(context.Background(), spec, CallRequest{Op: "slow", Args: json.RawMessage(`{}`)}); err != nil {
				t.Errorf("a slow call: %v", err)
			}
		}()
	}
	// Wait for both calls to hold their slots: a fixed sleep lets a slow cold
	// start hand the third call a slot first, and then a slow call is refused.
	deadline := time.Now().Add(10 * time.Second)
	for m.State(spec.ID).ActiveCalls < 2 {
		if time.Now().After(deadline) {
			t.Fatalf("state = %+v, want two calls running", m.State(spec.ID))
		}
		time.Sleep(5 * time.Millisecond)
	}
	_, err := m.Call(context.Background(), spec, CallRequest{Op: "slow", Args: json.RawMessage(`{}`)})
	if !isCode(err, CodeBusy) {
		t.Fatalf("a third call = %v, want %s", err, CodeBusy)
	}
	wg.Wait()
}

func TestServiceTimeout(t *testing.T) {
	m := testManager(t, nil)
	const code = `globalThis.clay.provide('slow', async () => { await new Promise((r) => setTimeout(r, 5000)); return 'done'; });`
	spec := specOf(code, 200*time.Millisecond, "slow")
	start := time.Now()
	_, err := m.Call(context.Background(), spec, CallRequest{Op: "slow", Args: json.RawMessage(`{}`)})
	if !isCode(err, CodeTimeout) {
		t.Fatalf("a slow call = %v, want %s", err, CodeTimeout)
	}
	if elapsed := time.Since(start); elapsed > 3*time.Second {
		t.Fatalf("the call took %s to time out", elapsed)
	}
}

func TestServiceIdleStopAndColdStart(t *testing.T) {
	m := testManager(t, nil)
	const code = `globalThis.clay.provide('echo', async (args) => args.text);`
	spec := specOf(code, 5*time.Second, "echo")
	spec.IdleTimeout = 300 * time.Millisecond
	if _, err := m.Call(context.Background(), spec, CallRequest{Op: "echo", Args: json.RawMessage(`{"text":"a"}`)}); err != nil {
		t.Fatalf("echo: %v", err)
	}
	first := m.State(spec.ID)
	if first.PID == 0 {
		t.Fatal("no worker started")
	}
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) && m.State(spec.ID).Status != StatusStopped {
		time.Sleep(20 * time.Millisecond)
	}
	if state := m.State(spec.ID); state.Status != StatusStopped || state.PID != 0 {
		t.Fatalf("state after the idle stop = %+v, want stopped", state)
	}
	if pidAlive(first.PID) {
		t.Fatalf("process %d is still running after the idle stop", first.PID)
	}
	if _, err := m.Call(context.Background(), spec, CallRequest{Op: "echo", Args: json.RawMessage(`{"text":"b"}`)}); err != nil {
		t.Fatalf("echo after an idle stop: %v", err)
	}
	if second := m.State(spec.ID); second.PID == first.PID || second.Status != StatusRunning {
		t.Fatalf("state after the next call = %+v, want a fresh worker", second)
	}
}

// A service may reach nothing a headless app may not: no module of its own, no
// eval, no loopback or metadata fetch, no WebSocket, no undici dispatcher, no
// Request spoofing, and no way back into Node's internals. Bugs that fail it:
// a JS-side host check a Request's own url property or a {url, toString}
// object slips past; a fetch that follows a dispatcher to a local server; a
// console write that corrupts the NDJSON result.
func TestServiceSecurityContainment(t *testing.T) {
	var hits atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		_, _ = w.Write([]byte("never"))
	}))
	defer server.Close()
	hostPort := strings.TrimPrefix(server.URL, "http://")

	m := testManager(t, nil)
	code := fmt.Sprintf(`
const attempt = async (fn) => { try { await fn(); return 'allowed'; } catch (e) { return String((e && e.code) || (e && e.name) || e); } };
process.stdout.write('noise on stdout');
globalThis.clay.provide('escape', async () => ({
  fs: await attempt(() => import('node:fs')),
  net: await attempt(() => import('node:net')),
  child: await attempt(() => import('node:child_process')),
  builtin: await attempt(() => process.getBuiltinModule('node:fs')),
  binding: await attempt(() => process.binding('fs')),
  dlopen: await attempt(() => process.dlopen({})),
  eval: await attempt(() => eval('1+1')),
  fn: await attempt(() => new Function('return 1')()),
  loopback: await attempt(() => fetch('http://%[1]s/')),
  localhost: await attempt(() => fetch('http://localhost:%[2]s/')),
  localhostDot: await attempt(() => fetch('http://localhost.:%[2]s/')),
  ipv6Mapped: await attempt(() => fetch('http://[::127.0.0.1]:%[2]s/')),
  metadata: await attempt(() => fetch('http://169.254.169.254/')),
  numeric: await attempt(() => fetch('http://2130706433/')),
  websocket: await attempt(() => new WebSocket('ws://%[1]s/')),
  requestShadow: await attempt(() => { const r = new Request('http://%[1]s/'); Object.defineProperty(r, 'url', { value: 'http://example.com/' }); return fetch(r); }),
  toctou: await attempt(() => fetch({ url: 'http://%[1]s/', toString() { return 'http://example.com/'; } })),
  dispatcher: await attempt(() => fetch('http://%[1]s/', { dispatcher: { dispatch() { throw new Error('bypass'); } } })),
  undici: await attempt(() => { const d = globalThis[Symbol.for('undici.globalDispatcher.1')]; if (d) d.dispatch({}); }),
  kill: await attempt(() => process.kill(process.pid, 0)),
  data: await attempt(() => import('data:text/javascript;base64,' + Buffer.from('export const x = 1;').toString('base64'))),
}));
`, hostPort, strings.Split(hostPort, ":")[1])
	spec := specOf(code, 5*time.Second, "escape")
	out, err := m.Call(context.Background(), spec, CallRequest{Op: "escape", Args: json.RawMessage(`{}`)})
	if err != nil {
		t.Fatalf("escape: %v", err)
	}
	var got map[string]string
	if err := json.Unmarshal(out, &got); err != nil {
		t.Fatalf("escape answered %s: %v", out, err)
	}
	for name, answer := range got {
		if answer == "allowed" {
			t.Errorf("%s was allowed, want every escape refused", name)
		}
	}
	for _, name := range []string{"fs", "net", "child", "data"} {
		if got[name] != "ERR_ACCESS_DENIED" {
			t.Errorf("%s answered %q, want ERR_ACCESS_DENIED", name, got[name])
		}
	}
	for _, name := range []string{"eval", "fn"} {
		if got[name] != "EvalError" {
			t.Errorf("%s answered %q, want EvalError", name, got[name])
		}
	}
	for _, name := range []string{"loopback", "localhost", "localhostDot", "ipv6Mapped", "metadata", "numeric",
		"websocket", "requestShadow", "toctou", "dispatcher", "undici", "kill"} {
		if got[name] != "ERR_ACCESS_DENIED" {
			t.Errorf("%s answered %q, want ERR_ACCESS_DENIED", name, got[name])
		}
	}
	if n := hits.Load(); n != 0 {
		t.Fatalf("%d requests reached the local test server, want none", n)
	}
}

// A result that JSON cannot hold fails at once with a clear error, instead of
// leaving the call to time out. Bug: a BigInt result serialized with
// JSON.stringify throws inside sendFrame and the call hangs.
func TestServiceNonJSONResultReturnsError(t *testing.T) {
	m := testManager(t, nil)
	const code = `globalThis.clay.provide('big', async () => ({ count: 10n }));`
	spec := specOf(code, 5*time.Second, "big")
	start := time.Now()
	_, err := m.Call(context.Background(), spec, CallRequest{Op: "big", Args: json.RawMessage(`{}`)})
	if !isCode(err, CodeFailed) {
		t.Fatalf("a BigInt result = %v, want %s", err, CodeFailed)
	}
	if elapsed := time.Since(start); elapsed > 2*time.Second {
		t.Fatalf("a BigInt result took %s to fail", elapsed)
	}
}

// A syntax error in service code fails fast (no four-second self-wait) and
// Close leaves no live or unreaped child behind.
func TestServiceBootErrorStopsFastAndCloseReapsProcess(t *testing.T) {
	m := testManager(t, nil)
	const code = `this is not javascript ((`
	spec := specOf(code, 5*time.Second, "echo")
	start := time.Now()
	if _, err := m.Call(context.Background(), spec, CallRequest{Op: "echo", Args: json.RawMessage(`{}`)}); !isCode(err, CodeFailed) {
		t.Fatalf("a boot error = %v, want %s", err, CodeFailed)
	}
	if elapsed := time.Since(start); elapsed > 2*time.Second {
		t.Fatalf("a boot error took %s to fail", elapsed)
	}
	pid := m.State(spec.ID).PID
	closeStart := time.Now()
	m.Close()
	if elapsed := time.Since(closeStart); elapsed > 2*time.Second {
		t.Fatalf("Close took %s after a boot error, want no self-wait", elapsed)
	}
	if pidAlive(pid) {
		t.Fatalf("process %d outlived Close", pid)
	}
}

// A worker stuck in a synchronous loop is stopped promptly: closing its input
// ends it, and the process is gone before Stop returns. Bug: stop waited on a
// wrong output frame and hung on a worker that no longer reads its input.
func TestServiceStopUnblocksStuckLoop(t *testing.T) {
	m := testManager(t, nil)
	const code = `globalThis.clay.provide('spin', async () => { while (true) {} });`
	spec := specOf(code, 5*time.Second, "spin")
	done := make(chan error, 1)
	go func() {
		_, err := m.Call(context.Background(), spec, CallRequest{Op: "spin", Args: json.RawMessage(`{}`)})
		done <- err
	}()
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) && m.State(spec.ID).ActiveCalls == 0 {
		time.Sleep(10 * time.Millisecond)
	}
	pid := m.State(spec.ID).PID
	if pid == 0 {
		t.Fatal("no worker started")
	}
	start := time.Now()
	m.Stop(spec.ID, CodeChanged)
	if elapsed := time.Since(start); elapsed > 6*time.Second {
		t.Fatalf("Stop took %s on a stuck worker", elapsed)
	}
	select {
	case err := <-done:
		if !isCode(err, CodeChanged) {
			t.Fatalf("the stuck call = %v, want %s", err, CodeChanged)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the stuck call was still waiting after Stop")
	}
	if pidAlive(pid) {
		t.Fatalf("process %d is still running after Stop", pid)
	}
}

// A worker carries a fixed, minimal environment: no host secret and no
// NODE_OPTIONS reaches service code.
func TestServiceWorkerEnvironmentIsMinimal(t *testing.T) {
	t.Setenv("NODE_OPTIONS", "--max-old-space-size=4096")
	t.Setenv("HTMLCLAY_TEST_SECRET", "please-do-not-leak")
	m := testManager(t, nil)
	const code = `globalThis.clay.provide('env', async () => Object.keys(process.env).sort());`
	spec := specOf(code, 5*time.Second, "env")
	out, err := m.Call(context.Background(), spec, CallRequest{Op: "env", Args: json.RawMessage(`{}`)})
	if err != nil {
		t.Fatalf("env: %v", err)
	}
	var names []string
	if err := json.Unmarshal(out, &names); err != nil {
		t.Fatalf("env answered %s: %v", out, err)
	}
	for _, name := range names {
		if name == "NODE_OPTIONS" || strings.HasPrefix(name, "HTMLCLAY_") || strings.HasPrefix(name, "CLAUDE_") || strings.HasPrefix(name, "ANTIGRAVITY_") {
			t.Errorf("the worker inherited %s", name)
		}
	}
}

// A service that keeps running starts again after a crash, and gives up after
// three crashes inside the window until someone restarts it.
func TestServiceKeepRunningCrashBackoff(t *testing.T) {
	m := testManager(t, nil)
	const code = `globalThis.clay.provide('boom', async () => { process.exit(1); });`
	spec := specOf(code, 2*time.Second, "boom")
	spec.KeepRunning = true

	_, err := m.Call(context.Background(), spec, CallRequest{Op: "boom", Args: json.RawMessage(`{}`)})
	if !isCode(err, CodeCrashed) {
		t.Fatalf("a crashing op = %v, want %s", err, CodeCrashed)
	}
	deadline := time.Now().Add(20 * time.Second)
	for time.Now().Before(deadline) && m.State(spec.ID).Status != StatusFailed {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		_, _ = m.Call(ctx, spec, CallRequest{Op: "boom", Args: json.RawMessage(`{}`)})
		cancel()
		time.Sleep(50 * time.Millisecond)
	}
	if state := m.State(spec.ID); state.Status != StatusFailed {
		t.Fatalf("state after repeated crashes = %+v, want failed", state)
	}
	if _, err := m.Call(context.Background(), spec, CallRequest{Op: "boom", Args: json.RawMessage(`{}`)}); !isCode(err, CodeFailed) {
		t.Fatalf("a call after the crashes = %v, want %s", err, CodeFailed)
	}
	if err := m.Restart(spec); err != nil {
		t.Fatalf("restart: %v", err)
	}
	if state := m.State(spec.ID); state.Status != StatusRunning {
		t.Fatalf("state after a restart = %+v, want running", state)
	}
}

// An outside edit stops the running worker at once, and the call it was
// running fails with code_changed.
func TestServiceCodeChangedStopsAtOnce(t *testing.T) {
	m := testManager(t, nil)
	const code = `globalThis.clay.provide('slow', async () => { await new Promise((r) => setTimeout(r, 5000)); return 'done'; });`
	spec := specOf(code, 5*time.Second, "slow")
	started := make(chan struct{})
	done := make(chan error, 1)
	go func() {
		close(started)
		_, err := m.Call(context.Background(), spec, CallRequest{Op: "slow", Args: json.RawMessage(`{}`)})
		done <- err
	}()
	<-started
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) && m.State(spec.ID).ActiveCalls == 0 {
		time.Sleep(10 * time.Millisecond)
	}
	pid := m.State(spec.ID).PID
	if pid == 0 {
		t.Fatal("no worker started")
	}
	m.Stop(spec.ID, CodeChanged)
	select {
	case err := <-done:
		if !isCode(err, CodeChanged) {
			t.Fatalf("the stopped call = %v, want %s", err, CodeChanged)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the call was still waiting after the stop")
	}
	if pidAlive(pid) {
		t.Fatalf("process %d is still running after an outside edit", pid)
	}
	if state := m.State(spec.ID); state.Status != StatusStopped {
		t.Fatalf("state after an outside edit = %+v, want stopped", state)
	}
}

// Quitting stops every worker, and nothing is left running.
func TestServiceCloseCleansUp(t *testing.T) {
	m := New(Config{NodePath: testNode(t), ScriptPath: testScript(t), Logf: t.Logf, BackoffBase: 50 * time.Millisecond})
	const code = `globalThis.clay.provide('slow', async () => { await new Promise((r) => setTimeout(r, 5000)); return 'done'; });`
	spec := specOf(code, 5*time.Second, "slow")
	spec.KeepRunning = true
	done := make(chan error, 1)
	go func() {
		_, err := m.Call(context.Background(), spec, CallRequest{Op: "slow", Args: json.RawMessage(`{}`)})
		done <- err
	}()
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) && m.State(spec.ID).ActiveCalls == 0 {
		time.Sleep(10 * time.Millisecond)
	}
	pid := m.State(spec.ID).PID
	if pid == 0 {
		t.Fatal("no worker started")
	}
	m.Close()
	select {
	case err := <-done:
		if !isCode(err, CodeHostStopped) {
			t.Fatalf("the call when Hyperclay Desktop quit = %v, want %s", err, CodeHostStopped)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the call was still waiting after the quit")
	}
	if pidAlive(pid) {
		t.Fatalf("process %d outlived Hyperclay Desktop", pid)
	}
}

// Every power a service calls goes through the host, and a refused power comes
// back as an error the service code can read, while its own console output
// never corrupts the frames.
func TestServicePowerBridge(t *testing.T) {
	var mu sync.Mutex
	var seen []string
	power := func(ctx context.Context, serviceID string, call PowerCall) PowerReply {
		mu.Lock()
		seen = append(seen, call.Power+"."+call.Method)
		mu.Unlock()
		switch call.Power + "." + call.Method {
		case "files.use":
			return PowerReply{OK: false, Code: "not_declared", Message: "files is not declared"}
		case "data.use", "clipboard.use", "notifications.use":
			return PowerReply{OK: true, Value: json.RawMessage(`{}`)}
		case "data.readDocument":
			return PowerReply{OK: true, Value: json.RawMessage(`"<h1>hello</h1>"`)}
		case "clipboard.writeText":
			return PowerReply{OK: true, Value: json.RawMessage(`null`)}
		case "notifications.show":
			return PowerReply{OK: true, Value: json.RawMessage(`null`)}
		}
		return PowerReply{Code: "unavailable"}
	}
	m := testManager(t, power)
	const code = `
console.log('this must not corrupt stdout');
globalThis.clay.provide('doc', async () => {
  const data = await clay.use('data');
  return await data.readDocument();
});
globalThis.clay.provide('noFiles', async () => {
  const files = await clay.use('files');
  return files === null ? 'refused' : 'allowed';
});
globalThis.clay.provide('copy', async () => {
  const clipboard = await clay.use('clipboard');
  await clipboard.writeText('copied');
  return 'ok';
});
globalThis.clay.provide('missing', async () => {
  const notifications = await clay.use('notifications');
  await notifications.show({ title: 'Hi' });
  return 'ok';
});
`
	spec := specOf(code, 5*time.Second, "doc", "noFiles", "copy", "missing")
	out, err := m.Call(context.Background(), spec, CallRequest{Op: "doc", Args: json.RawMessage(`{}`)})
	if err != nil {
		t.Fatalf("doc: %v", err)
	}
	if string(out) != `"<h1>hello</h1>"` {
		t.Fatalf("readDocument = %s, want the document", out)
	}
	if out, err = m.Call(context.Background(), spec, CallRequest{Op: "noFiles", Args: json.RawMessage(`{}`)}); err != nil || string(out) != `"refused"` {
		t.Fatalf("a refused power = %s, %v, want null from clay.use", out, err)
	}
	if _, err := m.Call(context.Background(), spec, CallRequest{Op: "copy", Args: json.RawMessage(`{}`)}); err != nil {
		t.Fatalf("a declared power: %v", err)
	}
	if _, err := m.Call(context.Background(), spec, CallRequest{Op: "missing", Args: json.RawMessage(`{}`)}); err != nil {
		t.Fatalf("an undeclared power: %v", err)
	}
	mu.Lock()
	defer mu.Unlock()
	for _, want := range []string{"data.use", "data.readDocument", "files.use", "clipboard.use", "clipboard.writeText", "notifications.use"} {
		if !slices.Contains(seen, want) {
			t.Errorf("the host never saw %s, it saw %v", want, seen)
		}
	}
}
