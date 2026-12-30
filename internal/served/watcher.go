package served

import (
	"cmp"
	"log"
	"maps"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/panphora/htmlclay/internal/filewatch"
)

// The served host's watcher. It keeps an index of every name in one served
// folder and is the only judge of what changed: it looks at a folder, compares
// it with the index, looks again a second later, and reports what is still
// different. A look is started by a timer, by a page somebody has open, or by a
// treeSource, and none of those is ever believed on its own.

const (
	// watchPollInterval is the shortest wait between full checks, and
	// SYNC_CONFIG.FILE_STABILIZATION.pollInterval.
	watchPollInterval = 100 * time.Millisecond

	// watchWalkCost and watchPollMax keep a large folder's idle cost down: after
	// each full check the next waits watchWalkCost times as long as that check took,
	// between watchPollInterval and watchPollMax. A walk of 50,000 files kept a full
	// core busy at a fixed 100 ms; the factor is 150 rather than the 50 that walking
	// alone would need, because each walk's garbage is collected on other threads
	// (measured: 60 left 2.9 percent of one core). Small folders are still checked
	// every 100 ms; the largest notice an outside edit of a page nobody has open
	// within about 15 seconds.
	watchWalkCost = 150
	watchPollMax  = 15 * time.Second

	// With a treeSource, a full check only finds what the source missed.
	watchReportedCost = 6000
	watchReportedMin  = 10 * time.Minute
	watchReportedMax  = time.Hour

	// watchStability is SYNC_CONFIG.FILE_STABILIZATION.stabilityThreshold: a
	// path is reported only after it has looked the same for this long, so the
	// halfway state of a slow write is never published and an outside edit is
	// judged once. A name that went missing waits as long, because many editors
	// move a file aside while they save it.
	watchStability = 1000 * time.Millisecond

	// watchEmptied is how long a file that had something in it stays empty before
	// that is reported. `node build.js > page.html` empties the page first and
	// fills it when the build ends.
	watchEmptied = 10 * time.Second

	// watchOpenLook is how often a page somebody has open is looked at on its own,
	// whatever the size of the folder.
	watchOpenLook = 250 * time.Millisecond

	// watchRetry is how often a served folder that is gone, or a folder in it that
	// cannot be read any more, is tried again.
	watchRetry = time.Second

	// While somebody has the dashboard open and nothing reports changes, every
	// folder whose own time moved and the folder on screen are listed again after
	// watchViewed, or after watchViewedNames times as long as that took, so a slow
	// network drive is not flooded. Full checks then rest watchViewedCost times as
	// long as one took.
	watchViewed      = 2 * time.Second
	watchViewedNames = 10
	watchViewedCost  = 20
)

// watchPending is what a name has looked like since it stopped matching the index.
type watchPending struct {
	entry watchEntry
	since time.Time
}

type watchFolder struct {
	kids    map[string]watchEntry
	pending map[string]watchPending
	// mtime is the folder's own time when it was last listed. It moves when a name in it comes, goes or is replaced.
	mtime int64
	// restUntil keeps a large folder that changes all the time from being listed all the time.
	restUntil time.Time
}

// watchReport is one change that has been published and may still have to be judged.
type watchReport struct {
	event string
	rel   string
	entry watchEntry
	// touched is a change that only the file's record shows (watchEntry.touched).
	touched bool
}

// rootWatcher watches one served root and reports what changed.
type rootWatcher struct {
	rootID  string
	baseDir string
	events  *eventRing
	// guardLive is where an outside edit's data-loss event goes, the way
	// root-observer hands its own root live to the guard.
	guardLive guardLive
	// observe tells the full host's service about a page document the watcher
	// reports (commitHost.observeOutside); nil when no host is attached.
	observe func(event, rel string)
	// fileChanged tells the root's open documents that a script or stylesheet changed; nil when
	// no live hooks are attached.
	fileChanged func(event, rel string, entry watchEntry)
	// differs reports whether a page's bytes are not the ones this host last served, wrote or
	// observed; nil when nothing remembers them.
	differs func(rel string, stored []byte) bool
	// openSource opens what reports changes in the folder, nil when nothing does. source is what it opened.
	openSource func() (treeSource, error)
	source     treeSource
	logf       func(format string, args ...any)
	// clock is time.Now, or a test's own time. wall goes on while the computer sleeps, which Go's own clock does not.
	clock, wall func() time.Time

	// The index. The goroutine that watches holds it for as long as it looks and publishes, so whoever else takes it reads
	// what the stream has told so far.
	index   sync.Mutex
	folders map[string]*watchFolder
	root    watchEntry
	away    bool
	dirty   map[string]bool
	due     map[string]time.Time
	found   []watchReport
	fullAt  time.Time
	took    time.Duration
	// checkedAt is when the last full check ended.
	checkedAt time.Time
	openAt    time.Time
	viewed    bool
	// wasInformed is what informed said at the last turn.
	wasInformed bool
	viewAt      time.Time
	// unheard is the folders the source cannot report about, which are looked at at unheardAt.
	unheard   map[string]bool
	unheardAt time.Time
	// missing is the open pages that were not there at the last look.
	missing map[string]bool

	mu     sync.Mutex
	open   map[string]int
	opened []string
	views  int
	screen string
	// asks is the folders to look at now.
	asks    []string
	reports []watchReport

	wake    chan struct{}
	toJudge chan struct{}
	halt    chan struct{}
	running sync.WaitGroup
}

func newRootWatcher(rootID, baseDir string, events *eventRing, guardLive guardLive) *rootWatcher {
	return &rootWatcher{
		rootID:    rootID,
		baseDir:   baseDir,
		events:    events,
		guardLive: guardLive,
		logf:      log.Printf,
		clock:     time.Now,
		wall:      func() time.Time { return time.Now().Round(0) },
		missing:   make(map[string]bool),
		open:      make(map[string]int),
		wake:      make(chan struct{}, 1),
		toJudge:   make(chan struct{}, 1),
	}
}

// start takes the root's current state without reporting it and watches from there. It is a no-op on a running watcher.
func (w *rootWatcher) start() {
	if w.halt != nil {
		return
	}
	w.index.Lock()
	w.learn()
	w.index.Unlock()
	halt := make(chan struct{})
	w.halt = halt
	w.running.Go(func() { w.watch(halt) })
	w.running.Go(func() { w.judge(halt) })
}

// stop ends the watching and waits for the look and the judgement in flight.
func (w *rootWatcher) stop() {
	if w.halt == nil {
		return
	}
	close(w.halt)
	w.running.Wait()
	w.hangUp()
	w.halt = nil
}

func poke(signal chan<- struct{}) {
	select {
	case signal <- struct{}{}:
	default:
	}
}

func (w *rootWatcher) watch(halt <-chan struct{}) {
	w.fullAt = time.Now().Add(fullCheckWait(0, w.informed(), false))
	rest := watchPollInterval
	timer := time.NewTimer(rest)
	defer timer.Stop()
	for {
		overslept := w.wall().Add(rest + watchSlept)
		var hints filewatch.Hints
		select {
		case <-halt:
			return
		case <-w.wakes():
			hints = w.source.Take()
		case <-w.wake:
		case <-timer.C:
		}
		w.index.Lock()
		w.takeHints(hints)
		if w.wall().After(overslept) {
			w.slept()
		}
		rest = min(w.turn(time.Now()), watchNap)
		w.index.Unlock()
		timer.Reset(rest)
	}
}

// turn does every look that is due at now and answers how long until the next one.
func (w *rootWatcher) turn(now time.Time) time.Duration {
	pages, opened := w.openPages()
	for _, rel := range opened {
		w.markKnown(parentOf(rel), false)
	}
	viewed, screen, asks := w.dashboard()
	for _, dir := range asks {
		w.markKnown(dir, false)
	}
	if viewed && !w.viewed {
		w.viewAt = now
	}
	informed := w.informed()
	if viewed && !w.viewed || !informed && w.wasInformed {
		if at := now.Add(fullCheckWait(w.took, informed, viewed)); at.Before(w.fullAt) {
			w.fullAt = at
		}
	}
	w.viewed, w.wasInformed = viewed, informed
	for dir, at := range w.due {
		if !at.After(now) {
			delete(w.due, dir)
			w.mark(dir, false)
		}
	}
	if len(pages) > 0 && !w.openAt.After(now) {
		w.lookAtPages(pages, now)
		w.openAt = now.Add(watchOpenLook)
	}
	switch {
	case !w.fullAt.After(now):
		w.took = w.examine(now)
		w.checkedAt = time.Now()
		w.fullAt = w.checkedAt.Add(fullCheckWait(w.took, w.informed(), viewed))
		w.viewAt = now.Add(w.took + watchViewed)
	case viewed && !w.viewAt.After(now):
		w.viewAt = now.Add(w.freshen(screen, now))
	case len(w.unheard) > 0 && !w.unheardAt.After(now):
		w.unheardAt = now.Add(w.lookAtUnheard(now))
	default:
		w.round(now)
	}
	if w.away {
		w.fullAt = now.Add(watchRetry)
	}
	next := w.fullAt
	if len(pages) > 0 && !w.away && w.openAt.Before(next) {
		next = w.openAt
	}
	if viewed && !w.away && w.viewAt.Before(next) {
		next = w.viewAt
	}
	if len(w.unheard) > 0 && !w.away && w.unheardAt.Before(next) {
		next = w.unheardAt
	}
	for _, at := range w.due {
		if at.Before(next) {
			next = at
		}
	}
	return max(time.Until(next), time.Millisecond)
}

// fullCheckWait is how long to wait after a full check that took took.
func fullCheckWait(took time.Duration, reported, viewed bool) time.Duration {
	if reported {
		return min(max(took*watchReportedCost, watchReportedMin), watchReportedMax)
	}
	wait := min(max(took*watchWalkCost, watchPollInterval), watchPollMax)
	if viewed {
		wait = min(wait, max(took*watchViewedCost, watchViewed))
	}
	return wait
}

// freshen looks at every folder whose own time moved and at the folder on screen. It answers how long to rest after it.
func (w *rootWatcher) freshen(screen string, now time.Time) time.Duration {
	start := time.Now()
	for dir, f := range w.folders {
		if w.timeOf(dir) != f.mtime {
			w.mark(dir, false)
		}
	}
	w.markKnown(screen, false)
	w.round(now)
	took := time.Since(start)
	return took + max(took*watchViewedNames, watchViewed)
}

// timeOf is a folder's own time, zero when it cannot be looked at.
func (w *rootWatcher) timeOf(dir string) int64 {
	mtime, _ := folderTime(w.path(dir))
	return mtime
}

// watchPages has the pages a live stream shows looked at on their own, until the returned function is called.
func (w *rootWatcher) watchPages(pages []string) func() {
	w.mu.Lock()
	for _, rel := range pages {
		w.open[rel]++
		if w.open[rel] == 1 {
			w.opened = append(w.opened, rel)
		}
	}
	w.mu.Unlock()
	poke(w.wake)
	return func() {
		w.mu.Lock()
		defer w.mu.Unlock()
		for _, rel := range pages {
			w.open[rel]--
			if w.open[rel] == 0 {
				delete(w.open, rel)
			}
		}
	}
}

func (w *rootWatcher) openPages() (pages, opened []string) {
	w.mu.Lock()
	defer w.mu.Unlock()
	opened, w.opened = w.opened, nil
	return slices.Collect(maps.Keys(w.open)), opened
}

// watchList keeps the dashboard's list of this folder fresh, until the returned function is called.
func (w *rootWatcher) watchList() func() {
	w.mu.Lock()
	w.views++
	w.mu.Unlock()
	poke(w.wake)
	return func() {
		w.mu.Lock()
		defer w.mu.Unlock()
		w.views--
	}
}

// showFolder has a folder looked at now, and makes it the one on the dashboard's screen.
func (w *rootWatcher) showFolder(rel string) {
	w.mu.Lock()
	w.screen = rel
	w.mu.Unlock()
	w.lookNow(rel)
}

// lookNow has a folder looked at now.
func (w *rootWatcher) lookNow(rel string) {
	w.mu.Lock()
	w.asks = append(w.asks, rel)
	w.mu.Unlock()
	poke(w.wake)
}

// dashboard reports whether somebody looks at the list of a folder that nothing reports changes in, the folder on their
// screen, and the folders somebody asked for since the last call.
func (w *rootWatcher) dashboard() (viewed bool, screen string, asks []string) {
	w.mu.Lock()
	defer w.mu.Unlock()
	asks, w.asks = w.asks, nil
	return w.views > 0 && !w.informed(), w.screen, asks
}

// watchTree is every name of a served folder that was reported, and the cursor of the last frame that is in it.
type watchTree struct {
	Root    string `json:"root"`
	Cursor  string `json:"cursor"`
	Missing bool   `json:"missing"`
	// Entries are path, "d" or "f", size and time in milliseconds.
	Entries [][4]any `json:"entries"`
}

// tree is the index as the stream has told it. Links are left out.
func (w *rootWatcher) tree() watchTree {
	w.index.Lock()
	defer w.index.Unlock()
	tree := watchTree{Root: w.rootID, Cursor: w.events.currentCursor(), Missing: w.away || w.folders[""] == nil, Entries: [][4]any{}}
	if tree.Missing {
		return tree
	}
	for dir, f := range w.folders {
		for name, kid := range f.kids {
			if kid.link {
				continue
			}
			rel, kind := childOf(dir, name), "f"
			if kid.kind == watchDir {
				kind = "d"
			}
			size, mtime := w.sizeAndTime(rel, kid)
			tree.Entries = append(tree.Entries, [4]any{rel, kind, size, mtime})
		}
	}
	return tree
}

// sizeAndTime is what the dashboard's list shows of a name, the time in milliseconds.
func (w *rootWatcher) sizeAndTime(rel string, entry watchEntry) (size, mtime int64) {
	mtime = entry.mtime
	if entry.kind == watchDir {
		if f := w.folders[rel]; f != nil {
			mtime = f.mtime
		} else {
			mtime = w.timeOf(rel)
		}
	}
	return entry.size, mtime / int64(time.Millisecond)
}

// lookAtPages looks at each open page on its own. A page that is not there is left to a look at its folder, which can tell
// a page that went from a whole folder that did, and so is one that is back.
func (w *rootWatcher) lookAtPages(pages []string, now time.Time) {
	for _, rel := range pages {
		if w.away || watcherIgnored(rel) {
			continue
		}
		dir, name := parentOf(rel), nameOf(rel)
		seen, err := lookAt(w.path(rel))
		if err != nil {
			continue
		}
		if there := seen.kind == watchFile; there == w.missing[rel] {
			w.missing[rel] = !there
			w.markKnown(dir, false)
			continue
		}
		f := w.folders[dir]
		if w.missing[rel] || f == nil || f.kids[name].kind != watchFile {
			continue
		}
		if held, ok := f.pending[name]; ok && held.entry.kind != watchFile {
			continue
		}
		w.look(dir, f, name, seen, now)
	}
}

// learn takes the folder as it is, reporting nothing.
func (w *rootWatcher) learn() {
	w.listen()
	w.folders = make(map[string]*watchFolder)
	w.dirty = make(map[string]bool)
	w.due = make(map[string]time.Time)
	w.unheard = make(map[string]bool)
	w.away = !w.present()
	for todo := []string{""}; len(todo) > 0 && !w.away; {
		dir := todo[len(todo)-1]
		todo = todo[:len(todo)-1]
		mtime := w.timeOf(dir)
		listed, err := w.list(dir)
		if err != nil {
			w.away = dir == ""
			continue
		}
		f := &watchFolder{kids: make(map[string]watchEntry, len(listed)), mtime: mtime}
		w.folders[dir] = f
		for _, seen := range listed {
			if seen.unread {
				continue
			}
			f.kids[seen.name] = seen.watchEntry
			if seen.kind == watchDir {
				todo = append(todo, childOf(dir, seen.name))
			}
		}
	}
}

// examine is one full check. It answers how long the look took.
func (w *rootWatcher) examine(now time.Time) time.Duration {
	start := time.Now()
	w.mark("", true)
	w.round(now)
	return time.Since(start)
}

func (w *rootWatcher) mark(dir string, deep bool) {
	w.dirty[dir] = w.dirty[dir] || deep
}

// round looks at every folder that is marked, parents first, and publishes what has settled.
func (w *rootWatcher) round(now time.Time) {
	if w.away {
		if _, err := listFolder(w.baseDir); err != nil || !w.present() {
			clear(w.dirty)
			return
		}
		w.logf("watch %s: the folder is back", w.baseDir)
		if w.folders[""] == nil {
			w.learn()
			if !w.away {
				w.events.folderFrame(w.rootID, true)
			}
			return
		}
		w.away = false
		w.events.folderFrame(w.rootID, true)
		w.mark("", true)
	}
	// A server that cannot be reached lets each look at it wait, so it gets watchRetry in each round and not that for every
	// folder on it.
	lost := map[string]time.Duration{}
	for len(w.dirty) > 0 && !w.halted() {
		marked := w.dirty
		w.dirty = make(map[string]bool)
		for _, dir := range slices.Sorted(maps.Keys(marked)) {
			deep := marked[dir] || w.dirty[dir]
			delete(w.dirty, dir)
			server := ""
			if w.unheard[dir] {
				server = w.serverOf(dir)
			}
			if w.halted() || server != "" && lost[server] >= watchRetry {
				continue
			}
			began := time.Now()
			if !w.check(dir, deep, now) && server != "" {
				lost[server] += time.Since(began)
			}
		}
	}
	w.publishFound()
}

func (w *rootWatcher) halted() bool {
	select {
	case <-w.halt:
		return true
	default:
		return false
	}
}

// present reports whether the served folder is at its path. An empty folder that is not the one that was there is a mount
// point whose drive is gone, or a name that is about to be filled again.
func (w *rootWatcher) present() bool {
	root, err := lookAt(w.baseDir)
	if err != nil || root.kind != watchDir {
		return false
	}
	if f := w.folders[""]; f != nil && len(f.kids) > 0 && root.id != w.root.id {
		if listed, err := listFolder(w.baseDir); err != nil || len(listed) == 0 {
			return false
		}
	}
	w.root = root
	return true
}

// leave pauses a root whose folder is gone. The index stays as it is, so the full check that follows its return reports
// what changed meanwhile and nothing else. Change times and folder ids are forgotten, because a drive that is plugged in
// again may number its files anew.
func (w *rootWatcher) leave() {
	w.logf("watch %s: the folder is gone; nothing in it is reported as deleted, and it is looked for every %v", w.baseDir, watchRetry)
	w.events.folderFrame(w.rootID, false)
	w.away = true
	clear(w.dirty)
	clear(w.due)
	for dir, f := range w.folders {
		w.ignore(dir)
		if !w.reported(dir) {
			delete(w.folders, dir)
			continue
		}
		f.pending = nil
		for name, kid := range f.kids {
			kid.ctime, kid.id = 0, 0
			f.kids[name] = kid
		}
	}
}

// check looks at one folder and at every name in it, and with deep at every folder below it. It is false when the folder
// could not be listed.
func (w *rootWatcher) check(dir string, deep bool, now time.Time) bool {
	if w.away || !w.shown(dir) {
		return true
	}
	if dir == "" && !w.present() {
		w.leave()
		return true
	}
	f := w.folders[dir]
	began := time.Now()
	mtime := w.timeOf(dir)
	listed, err := w.list(dir)
	if err != nil {
		switch {
		case dir == "":
			w.leave()
		case nothingThere(err):
			if f != nil {
				w.mark(parentOf(dir), false)
			}
		case !w.unheard[dir]:
			w.lookAgain(dir, now.Add(watchRetry))
		}
		return false
	}
	if f == nil {
		f = &watchFolder{kids: make(map[string]watchEntry, len(listed))}
		w.folders[dir] = f
	}
	f.mtime = mtime
	w.compare(dir, f, listed, deep, now)
	f.restUntil = w.clock().Add(min(watchBusyCost*time.Since(began), watchBusyMax))
	return true
}

func (w *rootWatcher) compare(dir string, f *watchFolder, listed []watchName, deep bool, now time.Time) {
	here := make(map[string]bool, len(listed))
	for _, seen := range listed {
		here[seen.name] = true
		if seen.unread {
			if _, waiting := f.pending[seen.name]; waiting {
				w.lookAgain(dir, now.Add(watchRetry))
			}
			continue
		}
		w.look(dir, f, seen.name, seen.watchEntry, now)
		if deep && seen.kind == watchDir {
			w.mark(childOf(dir, seen.name), true)
		}
	}
	for name := range f.kids {
		if !here[name] {
			w.look(dir, f, name, watchEntry{}, now)
		}
	}
	for name := range f.pending {
		if !here[name] {
			w.look(dir, f, name, watchEntry{}, now)
		}
	}
}

// look compares one name with the index. What differs is held until it has looked the same for long enough, and is then
// taken into the index and reported.
func (w *rootWatcher) look(dir string, f *watchFolder, name string, seen watchEntry, now time.Time) {
	known := f.kids[name]
	held, waiting := f.pending[name]
	before := known
	if waiting {
		before = held.entry
	}
	child := childOf(dir, name)
	switch {
	case seen.kind == watchDir && (before.kind != watchDir || before.id != seen.id || before.moved(seen) || w.folders[child] == nil):
		w.mark(child, true)
	case seen.kind != watchDir && known.kind != watchDir && before.kind == watchDir:
		w.forget(child)
	}
	if known.same(seen) {
		delete(f.pending, name)
		if seen.kind != watchNothing {
			seen.owed = known.owed
			f.kids[name] = seen
		}
		return
	}
	wait := watchStability
	if known.size > 0 && seen.kind == watchFile && seen.size == 0 {
		wait = watchEmptied
	}
	if !waiting || !held.entry.same(seen) {
		if f.pending == nil {
			f.pending = make(map[string]watchPending)
		}
		// Not now: a name reached late in a long check would be held for less than its time.
		held = watchPending{entry: seen, since: w.clock()}
		f.pending[name] = held
	}
	if at := held.since.Add(wait); at.After(now) {
		w.lookAgain(dir, at)
		return
	}
	if !w.reported(dir) {
		return
	}
	delete(f.pending, name)
	w.accept(f, name, child, known, seen)
}

func (w *rootWatcher) lookAgain(dir string, at time.Time) {
	if due, ok := w.due[dir]; !ok || at.Before(due) {
		w.due[dir] = at
	}
}

func (w *rootWatcher) accept(f *watchFolder, name, child string, known, seen watchEntry) {
	touched := known.kind == seen.kind && known.size == seen.size && known.mtime == seen.mtime && !known.owed
	seen.owed = seen.remote && !touched
	if known.kind == seen.kind {
		f.kids[name] = seen
		w.found = append(w.found, watchReport{event: "change", rel: child, entry: seen, touched: touched})
		return
	}
	if known.kind != watchNothing {
		delete(f.kids, name)
		w.remove(child, known)
	}
	switch seen.kind {
	case watchFile:
		f.kids[name] = seen
		w.found = append(w.found, watchReport{event: "add", rel: child, entry: seen})
	case watchDir:
		f.kids[name] = seen
		w.found = append(w.found, watchReport{event: "addDir", rel: child, entry: seen})
		w.mark(child, false)
	}
}

// remove reports a name as gone, and with a folder everything that was reported in it.
func (w *rootWatcher) remove(rel string, entry watchEntry) {
	event := "unlink"
	if entry.kind == watchDir {
		event = "unlinkDir"
		if f := w.folders[rel]; f != nil {
			for name, kid := range f.kids {
				w.remove(childOf(rel, name), kid)
			}
			w.forget(rel)
		}
	}
	w.found = append(w.found, watchReport{event: event, rel: rel, entry: entry})
}

// forget drops a folder that was never reported, or whose content was just reported as gone.
func (w *rootWatcher) forget(dir string) {
	f := w.folders[dir]
	if f == nil {
		return
	}
	delete(w.folders, dir)
	delete(w.due, dir)
	w.ignore(dir)
	for name, held := range f.pending {
		if held.entry.kind == watchDir {
			w.forget(childOf(dir, name))
		}
	}
}

// shown reports whether dir was a folder at the last look at its parent.
func (w *rootWatcher) shown(dir string) bool {
	if dir == "" {
		return true
	}
	parent := w.folders[parentOf(dir)]
	if parent == nil {
		return false
	}
	if held, ok := parent.pending[nameOf(dir)]; ok {
		return held.entry.kind == watchDir
	}
	return parent.kids[nameOf(dir)].kind == watchDir
}

// reported is a folder everybody has been told about, so that a name in it can be reported too.
func (w *rootWatcher) reported(dir string) bool {
	if dir == "" {
		return true
	}
	parent := w.folders[parentOf(dir)]
	return parent != nil && parent.kids[nameOf(dir)].kind == watchDir
}

// publishFound publishes what one round settled: what is gone first, children before their folder, then the rest, folders
// before what is in them.
func (w *rootWatcher) publishFound() {
	found := w.found
	w.found = nil
	if len(found) > 0 {
		w.doubt()
	}
	slices.SortFunc(found, func(a, b watchReport) int {
		if a.gone() != b.gone() {
			if a.gone() {
				return -1
			}
			return 1
		}
		if a.gone() {
			return cmp.Compare(b.rel, a.rel)
		}
		return cmp.Compare(a.rel, b.rel)
	})
	for _, report := range found {
		w.publish(report)
	}
}

func (r watchReport) gone() bool { return r.event == "unlink" || r.event == "unlinkDir" }

// stands reports whether a page may be read and judged as it was reported.
func (r watchReport) stands(seen watchEntry) bool {
	return !seen.remote && seen.size == r.entry.size && seen.mtime == r.entry.mtime
}

// isWatchedAssetName reports whether rel is a script or stylesheet whose changes open tabs hear
// about.
func isWatchedAssetName(rel string) bool {
	switch strings.ToLower(filepath.Ext(rel)) {
	case ".js", ".mjs", ".css":
		return true
	}
	return false
}

// shownOf is what a change's frame says for the dashboard's list.
func (w *rootWatcher) shownOf(report watchReport) []kv {
	if report.gone() {
		return nil
	}
	if report.entry.link {
		return []kv{{Key: "link", Value: true}}
	}
	size, mtime := w.sizeAndTime(report.rel, report.entry)
	return []kv{{Key: "size", Value: size}, {Key: "mtime", Value: mtime}}
}

// publish appends the change's frame at once and leaves the slow part, telling
// open tabs and judging a page somebody else wrote, to judge.
func (w *rootWatcher) publish(report watchReport) {
	w.events.changeFrame(w.rootID, report.event, report.rel, w.shownOf(report)...)
	if report.entry.kind != watchFile || !isDocumentName(report.rel) && !isWatchedAssetName(report.rel) {
		return
	}
	w.mu.Lock()
	w.reports = append(w.reports, report)
	w.mu.Unlock()
	poke(w.toJudge)
}

// shownLocked reports whether an open tab may show what changed: its page, or any script or stylesheet. The caller holds
// the lock.
func (w *rootWatcher) shownLocked(report watchReport) bool {
	return w.open[report.rel] > 0 || len(w.open) > 0 && isWatchedAssetName(report.rel)
}

func (w *rootWatcher) judge(halt <-chan struct{}) {
	for {
		w.judgeWaiting(halt)
		select {
		case <-halt:
			return
		case <-w.toJudge:
		}
	}
}

// judgeWaiting judges every report that waits: first what an open tab shows, then the rest, each in the order they were
// published. With the service one page takes about 20 ms, so behind 2,000 pages a tab would wait 40 seconds for its own.
func (w *rootWatcher) judgeWaiting(halt <-chan struct{}) {
	for {
		select {
		case <-halt:
			return
		default:
		}
		w.mu.Lock()
		if len(w.reports) == 0 {
			w.mu.Unlock()
			return
		}
		next := max(slices.IndexFunc(w.reports, w.shownLocked), 0)
		report := w.reports[next]
		copy(w.reports[1:next+1], w.reports[:next])
		w.reports = w.reports[1:]
		w.mu.Unlock()
		w.judgeReport(report)
	}
}

// judgeReport tells the open tabs about a script or stylesheet. For a document someone else
// wrote it runs the data-loss guard's outside-edit pass, which reaches the tabs
// through the root's live channel. Root-observer's saved-lane broadcast is the
// full-host stage's: the adoption classifier that decides it is not ported yet.
// With a service attached, the room's own observation follows: the service
// judges the edit as Local's observer does (observeOutside).
func (w *rootWatcher) judgeReport(report watchReport) {
	if isWatchedAssetName(report.rel) {
		if w.fileChanged != nil && !report.touched {
			w.fileChanged(report.event, report.rel, report.entry)
		}
		return
	}
	if report.event != "unlink" && !w.judgePage(report) {
		return
	}
	if w.observe != nil {
		w.observe(report.event, report.rel)
	}
}

// judgePage reports whether the page is still as it was reported, so that it is judged once and never halfway through the
// next write: a page that moved on is reported again when it settles. A page whose bytes are not on this disk is not
// judged, because reading it would download it.
func (w *rootWatcher) judgePage(report watchReport) bool {
	path := w.path(report.rel)
	settled := func() bool {
		seen, err := lookAt(path)
		return err == nil && report.stands(seen)
	}
	if !settled() {
		return false
	}
	// Root-observer runs the guard for a changed document only: an added one
	// has no last-seen bytes to lose.
	if report.event != "change" {
		return true
	}
	stored, err := readPage(path)
	news := !report.touched || err == nil && w.differs != nil && w.differs(report.rel, stored)
	if !settled() {
		return false
	}
	// A page that another program keeps locked is still told to the service, which reads it itself.
	if err != nil {
		return news
	}
	// The guard knows by itself whether it saw these bytes before, also from before a restart.
	catchUpOutsideEdit(w.baseDir, report.rel, stored, string(stored), w.guardLive)
	return news
}
