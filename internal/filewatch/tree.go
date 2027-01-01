package filewatch

import (
	"errors"
	"strings"
	"sync"
	"sync/atomic"
)

// ErrNoReports means the system tells nobody what changes in a folder, so whoever wants to know has to look at intervals.
var ErrNoReports = errors.New("the system reports no changes here")

// TreeOptions is what WatchTree needs to know besides the folder.
type TreeOptions struct {
	// Canary is a folder of Hyperclay Desktop's own, made when it is missing, for a source that has to test whether reports still
	// arrive. Empty means it cannot test that.
	Canary string
	// Skip reports whether a path relative to the watched folder is one nobody looks at.
	Skip func(rel string) bool
	Logf func(format string, args ...any)
}

// Tree turns the system's reports about one folder and everything below it into Hints. WatchTree opens one.
type Tree struct {
	closing sync.Once
	system  treeSystem
	wake    chan struct{}
	live    atomic.Bool

	mu    sync.Mutex
	hints Hints
}

// treeSystem is the part of a Tree that each operating system has its own version of.
type treeSystem interface {
	doubt()
	close()
}

func newTree() *Tree {
	t := &Tree{wake: make(chan struct{}, 1)}
	t.live.Store(true)
	return t
}

// Wake receives when there is something to take, also when Live has changed.
func (t *Tree) Wake() <-chan struct{} { return t.wake }

// Take empties what was reported since the last call.
func (t *Tree) Take() Hints {
	t.mu.Lock()
	defer t.mu.Unlock()
	hints := t.hints
	t.hints = Hints{}
	return hints
}

// Live is false while the system has stopped reporting, so that folders have to be checked at intervals.
func (t *Tree) Live() bool { return t.live.Load() }

// Doubt says that a look found a change. A source that has not reported anything lately then tests itself.
func (t *Tree) Doubt() { t.system.doubt() }

// folderSystem is a treeSystem that has to be told of every folder.
type folderSystem interface {
	listing(rel string) bool
	forget(rel string)
}

// Listing says that a folder is about to be listed, so that every change after the listing is reported. It is false for a
// folder that gets no reports, which has to be listed at intervals.
func (t *Tree) Listing(rel string) bool {
	system, ok := t.system.(folderSystem)
	return !ok || system.listing(rel)
}

// Forget says that nobody wants reports about a folder any more.
func (t *Tree) Forget(rel string) {
	if system, ok := t.system.(folderSystem); ok {
		system.forget(rel)
	}
}

// Close ends the reports.
func (t *Tree) Close() { t.closing.Do(t.system.close) }

func (t *Tree) note(rel string, deep bool) {
	t.mu.Lock()
	if t.hints.Folders == nil {
		t.hints.Folders = make(map[string]bool)
	}
	t.hints.Folders[rel] = t.hints.Folders[rel] || deep
	t.mu.Unlock()
	poke(t.wake)
}

func (t *Tree) noteAll() {
	t.mu.Lock()
	t.hints.All = true
	t.mu.Unlock()
	poke(t.wake)
}

func below(folder, path string) (rel string, inside bool) {
	folder = strings.TrimSuffix(folder, "/")
	path = strings.TrimSuffix(path, "/")
	if path == folder {
		return "", true
	}
	return strings.CutPrefix(path, folder+"/")
}

func isBelow(folder, path string) bool {
	_, inside := below(folder, path)
	return inside
}

func poke(signal chan<- struct{}) {
	select {
	case signal <- struct{}{}:
	default:
	}
}
