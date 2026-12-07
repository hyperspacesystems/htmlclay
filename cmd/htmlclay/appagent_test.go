//go:build darwin || linux

package main

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/panphora/htmlclay/internal/runner"
)

// collected is a writer that keeps everything an agent printed.
type collected struct {
	mu   sync.Mutex
	text strings.Builder
}

func (c *collected) Write(p []byte) (int, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.text.Write(p)
}

func (c *collected) String() string {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.text.String()
}

// runningProcs reports whether any process carries marker in its command line.
func runningProcs(t *testing.T, marker string) []string {
	t.Helper()
	out, err := exec.Command("pgrep", "-fl", marker).Output()
	if err != nil {
		return nil
	}
	return strings.Fields(string(out))
}

// TestWorkerAgentStreamsAndStops: an agent the host starts through the app's
// worker streams stdout and stderr while it runs, and the ask's end stops it
// and everything it started. macOS refusing the working folder reaches the
// page as permission_denied. Guards: the app's ask runs where macOS judges its
// reads as the app's. Bug that fails it: the ask's end not sent as a kill op
// (the sleep stays), chunks dropped, or a refused working folder answering
// unavailable.
func TestWorkerAgentStreamsAndStops(t *testing.T) {
	r := newBridgeRig(t, appBridgeHTML)
	r.startWorker()
	marker := "300.7781"
	out, errs := &collected{}, &collected{}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	proc, err := workerAgent{r.sess}.Start(ctx, runner.Spec{
		Argv:   []string{"/bin/sh", "-c", `printf "a\nb\n"; cat; printf "err\n" >&2; exec sleep ` + marker},
		Dir:    t.TempDir(),
		Env:    []string{"PATH=/bin:/usr/bin"},
		Stdin:  strings.NewReader("hello"),
		Stdout: out,
		Stderr: errs,
	})
	if err != nil {
		t.Fatal(err)
	}
	ended := make(chan error, 1)
	go func() { ended <- proc.Wait() }()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if strings.Contains(out.String(), "hello") && strings.Contains(errs.String(), "err") {
			break
		}
		time.Sleep(5 * time.Millisecond)
	}
	if got := out.String(); !strings.Contains(got, "a\n") || !strings.Contains(got, "b\n") || !strings.Contains(got, "hello") {
		t.Fatalf("stdout = %q, want the two lines and the stdin echoed back while the run goes on", got)
	}
	if got := errs.String(); got != "err\n" {
		t.Fatalf("stderr = %q, want the error line", got)
	}
	select {
	case err := <-ended:
		t.Fatalf("the run ended before the ask did: %v", err)
	default:
	}
	if len(runningProcs(t, marker)) == 0 {
		t.Fatal("the sleep is not running, so the stop below proves nothing")
	}
	cancel()
	select {
	case err := <-ended:
		if err == nil {
			t.Fatal("a stopped run answered with no error")
		}
	case <-time.After(killWait + 5*time.Second):
		t.Fatal("Wait never answered after the ask ended")
	}
	deadline = time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) && len(runningProcs(t, marker)) > 0 {
		time.Sleep(20 * time.Millisecond)
	}
	if left := runningProcs(t, marker); len(left) > 0 {
		t.Fatalf("%v still runs after the ask ended", left)
	}

	// macOS refuses a working folder the app may not read: the page gets
	// permission_denied, not a plain failure.
	locked := filepath.Join(t.TempDir(), "locked")
	if err := os.Mkdir(locked, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(locked, 0o000); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.Chmod(locked, 0o700) })
	denied, err := workerAgent{r.sess}.Start(context.Background(), runner.Spec{
		Argv: []string{"/bin/echo", "hi"}, Dir: locked, Env: []string{"PATH=/bin:/usr/bin"},
	})
	if err == nil {
		err = denied.Wait()
	}
	if err == nil || askErrorCode(err, false) != "permission_denied" {
		t.Fatalf("a refused working folder = %v (code %q), want permission_denied", err, askErrorCode(err, false))
	}
	if !errors.Is(err, errAgentDenied) && !errors.Is(err, errWorkerGone) {
		t.Fatalf("err = %v, want the app's denial or a gone worker", err)
	}
}
