//go:build !windows

package appworker

import (
	"bufio"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"syscall"
	"testing"
	"time"

	"github.com/panphora/htmlclay/internal/procsweep"
)

// Stop ends a running command and sends its Done with the end "quit", and a
// file op answers through the same writer. Bug that fails it: Stop closing the
// input without waiting, so the window exits while the command still runs.
func TestLocalWorkerStopEndsItsCommands(t *testing.T) {
	m := fmt.Sprintf("%d-%d", os.Getpid(), time.Now().UnixNano())
	t.Setenv(procsweep.TestMarkerEnv, m)
	outR, outW := io.Pipe()
	results := make(chan Result, 16)
	go func() {
		r := bufio.NewReader(outR)
		for {
			line, err := r.ReadString('\n')
			if err != nil {
				close(results)
				return
			}
			var res Result
			if json.Unmarshal([]byte(line), &res) == nil {
				results <- res
			}
		}
	}()
	l := StartLocal(outW, procsweep.Sweeper{Self: os.Getpid(), Launcher: os.Getppid()}, nil)
	op, _ := json.Marshal(Op{ID: "a", Op: "exec", Exec: &ExecOp{
		Argv: []string{"/bin/bash", "-c", "exec -a sleep-" + m + " /bin/sleep 300"},
		Dir:  os.TempDir(), Env: []string{"PATH=/bin:/usr/bin"},
	}})
	if !l.Write(op) {
		t.Fatal("Write refused the op")
	}
	var pid int
	select {
	case res := <-results:
		pid = res.PID
	case <-time.After(5 * time.Second):
		t.Fatal("the command never started")
	}
	if pid <= 1 {
		t.Fatalf("pid = %d", pid)
	}
	l.Stop()
	if syscall.Kill(pid, 0) == nil {
		t.Fatalf("%d survived Stop", pid)
	}
	var end string
	for res := range drain(results, time.Second) {
		if res.ID == "a" && res.Done {
			end = res.End
		}
	}
	if end != "quit" {
		t.Fatalf("the command ended as %q", end)
	}
	if l.Write(op) {
		t.Fatal("Write took an op after Stop")
	}
	outW.Close()
}

func drain(ch chan Result, wait time.Duration) chan Result {
	out := make(chan Result, 16)
	go func() {
		defer close(out)
		timer := time.After(wait)
		for {
			select {
			case r, ok := <-ch:
				if !ok {
					return
				}
				out <- r
			case <-timer:
				return
			}
		}
	}()
	return out
}
