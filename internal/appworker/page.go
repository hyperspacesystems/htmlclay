package appworker

import (
	"fmt"
	"os"
	"os/signal"
	"runtime"
	"syscall"
	"time"

	"github.com/panphora/htmlclay/internal/procsweep"
)

// PageArg, as the first argument, starts the Hyperclay Desktop binary as the command
// worker of one page Hyperclay Desktop serves in a browser tab (page scripts P2).
const PageArg = "--page-worker"

// PageMain is `hyperclay --page-worker`. Hyperclay Desktop starts it with the page's
// session pipe as fd 3 (not on Windows, where each command has its own Job
// Object), sends ops on standard input and reads results on standard output.
// Input ending, or SIGTERM, SIGINT or SIGHUP, stops every command and what it
// started.
func PageMain() int {
	signal.Ignore(syscall.SIGPIPE)
	if err := procsweep.BecomeSubreaper(); err != nil {
		fmt.Fprintf(os.Stderr, "page worker: could not adopt orphans: %v\n", err)
	}
	w := newWorker(os.Stdout, procsweep.ForPageWorker())
	if runtime.GOOS != "windows" {
		if p, ok := procsweep.Inherited(3, "session"); ok {
			w.session = p
		}
	}
	sig := make(chan os.Signal, 1)
	signal.Notify(sig, syscall.SIGTERM, syscall.SIGINT, syscall.SIGHUP)
	go func() {
		<-sig
		w.cancel()
		w.shutdown()
		os.Exit(0)
	}()
	go func() {
		t := time.NewTicker(2 * time.Second)
		defer t.Stop()
		for range t.C {
			procsweep.ReapOrphans(w.leader)
		}
	}()
	return w.serve(os.Stdin)
}
