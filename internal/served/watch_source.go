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
	// Listing comes before a folder is listed, so that nothing changes unnoticed after it. It is false for a folder that
	// gets no reports.
	Listing(rel string) bool
	// Forget ends the reports about a folder.
	Forget(rel string)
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

// list lists a folder that the source reports about from now on. One that it cannot report about is noted in unheard.
func (w *rootWatcher) list(dir string) ([]watchName, error) {
	heard := w.source == nil || w.source.Listing(dir)
	listed, err := listFolder(w.path(dir))
	switch {
	case err != nil && w.folders[dir] == nil:
		w.ignore(dir)
	case heard:
		delete(w.unheard, dir)
	default:
		w.unheard[dir] = true
	}
	return listed, err
}

// count counts the files in dir and below it whose name counts accepts. It does not wait for a look that is under way, which
// can take long on a server.
func (w *rootWatcher) count(dir string, counts func(name string) bool) (n int, known bool) {
	if !w.index.TryLock() {
		return 0, false
	}
	defer w.index.Unlock()
	if w.folders[dir] == nil {
		return 0, false
	}
	for rel, f := range w.folders {
		if dir != "" && rel != dir && !strings.HasPrefix(rel, dir+"/") {
			continue
		}
		for name, kid := range f.kids {
			if kid.kind == watchFile && counts(name) {
				n++
			}
		}
	}
	return n, true
}

// holds reports whether dir is in the list, and no look at the folder is under way.
func (w *rootWatcher) holds(dir string) bool {
	if !w.index.TryLock() {
		return false
	}
	defer w.index.Unlock()
	return !w.away && w.folders[dir] != nil
}

// ignore ends the reports about a folder that is not in the index any more, or not at its path.
func (w *rootWatcher) ignore(dir string) {
	delete(w.unheard, dir)
	if w.source != nil {
		w.source.Forget(dir)
	}
}

// lookAtUnheard looks at the folders the source reports nothing about, as often as at a whole served folder without a
// source. It answers how long to rest after it. One that cannot be looked at stays among them.
func (w *rootWatcher) lookAtUnheard(now time.Time) time.Duration {
	w.mu.Lock()
	viewed := w.views > 0
	w.mu.Unlock()
	start := time.Now()
	for dir := range w.unheard {
		w.mark(dir, false)
	}
	w.round(now)
	took := time.Since(start)
	return took + fullCheckWait(took, false, viewed)
}

// serverOf is the highest folder without reports that dir is in: where a server is mounted, for example.
func (w *rootWatcher) serverOf(dir string) string {
	for dir != "" && w.unheard[parentOf(dir)] {
		dir = parentOf(dir)
	}
	return dir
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
