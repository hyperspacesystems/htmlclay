package served

import (
	"cmp"
	"log"
	"maps"
	"os"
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
)

// treeSource reports the folders something may have happened in. Wake receives
// when there is something to take. A nil source means the system reports
// nothing here, and full checks find everything.
type treeSource interface {
	Wake() <-chan struct{}
	Take() filewatch.Hints
}

// watchPending is what a name has looked like since it stopped matching the index.
type watchPending struct {
	entry watchEntry
	since time.Time
}

type watchFolder struct {
	kids    map[string]watchEntry
	pending map[string]watchPending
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
	source  treeSource
	// clock is time.Now, or a test's own time.
	clock func() time.Time

	// The index. Only the goroutine that watches touches it.
	folders map[string]*watchFolder
	root    watchEntry
	away    bool
	dirty   map[string]bool
	due     map[string]time.Time
	found   []watchReport
	fullAt  time.Time
	openAt  time.Time
	// missing is the open pages that were not there at the last look.
	missing map[string]bool

	mu      sync.Mutex
	open    map[string]int
	opened  []string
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
		clock:     time.Now,
		missing:   make(map[string]bool),
		open:      make(map[string]int),
		wake:      make(chan struct{}, 1),
		toJudge:   make(chan struct{}, 1),
	}
}

// start takes the root's current state without reporting it (chokidar's
// ignoreInitial) and watches from there. It is a no-op on a running watcher.
func (w *rootWatcher) start() {
	if w.halt != nil {
		return
	}
	w.learn()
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
	w.halt = nil
}

func poke(signal chan<- struct{}) {
	select {
	case signal <- struct{}{}:
	default:
	}
}

func (w *rootWatcher) watch(halt <-chan struct{}) {
	var reported <-chan struct{}
	if w.source != nil {
		reported = w.source.Wake()
	}
	w.fullAt = time.Now().Add(fullCheckWait(0, w.source != nil))
	timer := time.NewTimer(watchPollInterval)
	defer timer.Stop()
	for {
		select {
		case <-halt:
			return
		case <-reported:
			w.takeHints(w.source.Take())
		case <-w.wake:
		case <-timer.C:
		}
		timer.Reset(w.turn(time.Now()))
	}
}

// turn does every look that is due at now and answers how long until the next one.
func (w *rootWatcher) turn(now time.Time) time.Duration {
	pages, opened := w.openPages()
	for _, rel := range opened {
		w.markKnown(parentOf(rel), false)
	}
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
	if w.fullAt.After(now) {
		w.round(now)
	} else {
		took := w.examine(now)
		w.fullAt = time.Now().Add(fullCheckWait(took, w.source != nil))
	}
	if w.away {
		w.fullAt = now.Add(watchRetry)
	}
	next := w.fullAt
	if len(pages) > 0 && !w.away && w.openAt.Before(next) {
		next = w.openAt
	}
	for _, at := range w.due {
		if at.Before(next) {
			next = at
		}
	}
	return max(time.Until(next), time.Millisecond)
}

// fullCheckWait is how long to wait after a full check that took took.
func fullCheckWait(took time.Duration, reported bool) time.Duration {
	if reported {
		return min(max(took*watchReportedCost, watchReportedMin), watchReportedMax)
	}
	return min(max(took*watchWalkCost, watchPollInterval), watchPollMax)
}

// takeHints marks the folders a source named.
func (w *rootWatcher) takeHints(hints filewatch.Hints) {
	if hints.All {
		w.mark("", true)
	}
	for rel, deep := range hints.Folders {
		if watcherIgnored(rel) {
			continue
		}
		w.markKnown(rel, deep)
	}
}

// markKnown marks a folder. One the index does not know is new, or named in another way than on the disk, so its nearest
// known parent is looked at and finds it.
func (w *rootWatcher) markKnown(dir string, deep bool) {
	for dir != "" && w.folders[dir] == nil {
		dir = parentOf(dir)
	}
	w.mark(dir, deep)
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
	w.folders = make(map[string]*watchFolder)
	w.dirty = make(map[string]bool)
	w.due = make(map[string]time.Time)
	w.away = !w.present()
	for todo := []string{""}; len(todo) > 0 && !w.away; {
		dir := todo[len(todo)-1]
		todo = todo[:len(todo)-1]
		listed, err := listFolder(w.path(dir))
		if err != nil {
			w.away = dir == ""
			continue
		}
		f := &watchFolder{kids: make(map[string]watchEntry, len(listed))}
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
		log.Printf("watch %s: the folder is back", w.baseDir)
		if w.folders[""] == nil {
			w.learn()
			return
		}
		w.away = false
		w.mark("", true)
	}
	for len(w.dirty) > 0 {
		marked := w.dirty
		w.dirty = make(map[string]bool)
		for _, dir := range slices.Sorted(maps.Keys(marked)) {
			deep := marked[dir] || w.dirty[dir]
			delete(w.dirty, dir)
			w.check(dir, deep, now)
		}
	}
	w.publishFound()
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
	log.Printf("watch %s: the folder is gone; nothing in it is reported as deleted, and it is looked for every %v", w.baseDir, watchRetry)
	w.away = true
	clear(w.dirty)
	clear(w.due)
	for dir, f := range w.folders {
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

// check looks at one folder and at every name in it, and with deep at every folder below it.
func (w *rootWatcher) check(dir string, deep bool, now time.Time) {
	if w.away || !w.shown(dir) {
		return
	}
	if dir == "" && !w.present() {
		w.leave()
		return
	}
	f := w.folders[dir]
	listed, err := listFolder(w.path(dir))
	if err != nil {
		switch {
		case dir == "":
			w.leave()
		case nothingThere(err):
			if f != nil {
				w.mark(parentOf(dir), false)
			}
		default:
			w.lookAgain(dir, now.Add(watchRetry))
		}
		return
	}
	if f == nil {
		f = &watchFolder{kids: make(map[string]watchEntry, len(listed))}
		w.folders[dir] = f
	}
	w.compare(dir, f, listed, deep, now)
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
	case seen.kind == watchDir && (before.kind != watchDir || before.id != seen.id || w.folders[child] == nil):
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

// publish appends the change's frame at once and leaves the slow part, telling
// open tabs and judging a page somebody else wrote, to judge.
func (w *rootWatcher) publish(report watchReport) {
	w.events.changeFrame(w.rootID, report.event, report.rel)
	if report.entry.kind != watchFile || !isDocumentName(report.rel) && !isWatchedAssetName(report.rel) {
		return
	}
	w.mu.Lock()
	w.reports = append(w.reports, report)
	w.mu.Unlock()
	poke(w.toJudge)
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

// judgeWaiting judges every report that waits, in the order they were published.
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
		report := w.reports[0]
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
	stored, err := os.ReadFile(path)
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
