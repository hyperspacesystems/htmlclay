//go:build windows

package appworker

// Windows has no installed apps until milestone 4's Windows work, so the
// worker runs no command there.

func (w *worker) exec(op Op) {
	w.send(Result{ID: op.ID, Done: true, Code: CodeUnavailable})
}

func (w *worker) kill(op Op) Result {
	return Result{ID: op.ID, Done: true}
}

func (w *worker) stopAll(end string) {}
