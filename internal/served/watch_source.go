package served

import (
	"fmt"
	"path/filepath"
	"strings"
	"time"

	"github.com/panphora/htmlclay/internal/filewatch"
)

const (
	// watchNap is the longest rest between two turns, so that a night's sleep is noticed soon after it, and watchSlept is
	// how much longer than planned a rest has to last to be one.
	watchNap   = 30 * time.Second
	watchSlept = 30 * time.Second

	// A folder that keeps changing rests watchBusyCost times as long as the last look at it took, at most watchBusyMax.
	watchBusyCost = 10
	watchBusyMax  = time.Second
)

// treeSource reports the folders something may have happened in. A watcher without one finds everything by full checks.
type treeSource interface {
	// Wake receives when there is something to take, also when Live has changed.
	Wake() <-chan struct{}
	Take() filewatch.Hints
	// Live is false while the system has stopped reporting.
	Live() bool
	// Doubt says that a look found a change, so that a source that reported nothing tests itself.
	Doubt()
	Close()
}

// useReports has the watcher follow the system's reports. internalDir is the app's own data folder.
func (w *rootWatcher) useReports(internalDir string) {
	canary := ""
	if internalDir != "" {
		canary = filepath.Join(internalDir, ".watch")
	}
	w.openSource = func() (treeSource, error) {
		tree, err := filewatch.WatchTree(w.baseDir, filewatch.TreeOptions{
			Canary: canary,
			Skip:   watcherIgnored,
			Logf:   func(format string, args ...any) { w.logf("watch %s: %s", w.baseDir, fmt.Sprintf(format, args...)) },
		})
		if err != nil {
			return nil, err
		}
		return tree, nil
	}
}

// listen opens the source. It comes before the folder is listed, so that nothing changes unnoticed between the two.
func (w *rootWatcher) listen() {
	if w.source != nil || w.openSource == nil {
		return
	}
	source, err := w.openSource()
	if err != nil {
		w.logf("watch %s: %v; checking at intervals", w.baseDir, err)
		return
	}
	w.source = source
}

func (w *rootWatcher) hangUp() {
	if w.source != nil {
		w.source.Close()
		w.source = nil
	}
}

func (w *rootWatcher) wakes() <-chan struct{} {
	if w.source == nil {
		return nil
	}
	return w.source.Wake()
}

// informed reports whether full checks only have to find what the source missed.
func (w *rootWatcher) informed() bool { return w.source != nil && w.source.Live() }

func (w *rootWatcher) doubt() {
	if w.source != nil {
		w.source.Doubt()
	}
}

// slept looks at everything after the computer slept, because reports may have been lost.
func (w *rootWatcher) slept() {
	w.fullAt = time.Time{}
	w.doubt()
}

// takeHints marks the folders a source named. A system that is overloaded loses reports again and again, so full checks for
// that rest watchBusyCost times as long as the last one took.
func (w *rootWatcher) takeHints(hints filewatch.Hints) {
	if hints.All || hints.Folders[""] {
		if at := w.checkedAt.Add(min(watchBusyCost*w.took, watchPollMax)); at.Before(w.fullAt) {
			w.fullAt = at
		}
	}
	for rel, deep := range hints.Folders {
		if !watcherIgnored(rel) && !(rel == "" && deep) {
			w.markKnown(rel, deep)
		}
	}
}

// markKnown marks a folder, or its nearest known parent when it is new, because a look there finds it.
func (w *rootWatcher) markKnown(dir string, deep bool) {
	known := ""
	for segment := range strings.SplitSeq(dir, "/") {
		child := childOf(known, segment)
		if w.folders[child] == nil {
			if child = w.otherName(known, segment); child == "" {
				break
			}
		}
		known = child
	}
	if f := w.folders[known]; !deep && f != nil && f.restUntil.After(w.clock()) {
		w.lookAgain(known, f.restUntil)
		return
	}
	w.mark(known, deep)
}

// otherName finds the known folder that is meant by a name the disk does not use for it: in other letter case, or with an
// accent written the other way. The parent is looked at too, in case it is another folder after all.
func (w *rootWatcher) otherName(dir, name string) string {
	f := w.folders[dir]
	seen, err := lookAt(w.path(childOf(dir, name)))
	if f == nil || err != nil || seen.kind != watchDir {
		return ""
	}
	for kid, entry := range f.kids {
		if child := childOf(dir, kid); entry.kind == watchDir && entry.id == seen.id && w.folders[child] != nil {
			w.mark(dir, false)
			return child
		}
	}
	return ""
}
