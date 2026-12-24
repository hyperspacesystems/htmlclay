package served

import (
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// The managed trial host's watcher, ported from Local's
// src/main/root-observer.js: the same ignored paths, the same awaitWriteFinish
// stabilization, and the same outside-edit pass for a document someone else
// wrote. Local's observer is chokidar; this one polls, because the host has no
// inotify binding and the walk is what chokidar's own poller does anyway.

const (
	// watchPollInterval is SYNC_CONFIG.FILE_STABILIZATION.pollInterval, the
	// shortest wait between walks.
	watchPollInterval = 100 * time.Millisecond

	// watchWalkCost and watchPollMax keep a large folder's idle cost down: after
	// each walk the next waits watchWalkCost times as long as that walk took,
	// between watchPollInterval and watchPollMax. A walk of 50,000 files kept a full
	// core busy at a fixed 100 ms; the factor is 150 rather than the 50 that walking
	// alone would need, because each walk's garbage is collected on other threads
	// (measured: 60 left 2.9 percent of one core). Small folders still poll every
	// 100 ms; the largest notice an outside edit within about 15 seconds.
	watchWalkCost = 150
	watchPollMax  = 15 * time.Second

	// watchStability is SYNC_CONFIG.FILE_STABILIZATION.stabilityThreshold: a
	// path is reported only after it has looked the same for this long, so the
	// halfway state of a slow write is never published and an outside edit is
	// judged once.
	watchStability = 1000 * time.Millisecond
)

// watchIgnoredNames is root-observer's IGNORED list, which names folders and
// files a served root may hold but never reports; every leading-dot path is
// covered by the dot rule below.
var watchIgnoredNames = map[string]bool{
	"node_modules":   true,
	"sites-versions": true,
	"tailwindcss":    true,
	"Thumbs.db":      true,
}

// watcherIgnored is root-observer's ignored test for one root-relative name.
func watcherIgnored(rel string) bool {
	for _, segment := range strings.Split(rel, "/") {
		if segment == "" {
			continue
		}
		if strings.HasPrefix(segment, ".") || watchIgnoredNames[segment] {
			return true
		}
	}
	return false
}

// watchEntry is what one path looked like: enough to tell a rewrite from a new
// file, and to know a write has settled.
type watchEntry struct {
	isDir bool
	size  int64
	mtime int64
}

// watchPending is a change that has not been stable for long enough to publish.
type watchPending struct {
	entry watchEntry
	event string
	since time.Time
}

// rootWatcher polls one served root and reports what changed.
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
	known       map[string]watchEntry
	pending     map[string]watchPending
	halt        chan struct{}
	done        chan struct{}
}

func newRootWatcher(rootID, baseDir string, events *eventRing, guardLive guardLive) *rootWatcher {
	return &rootWatcher{
		rootID:    rootID,
		baseDir:   baseDir,
		events:    events,
		guardLive: guardLive,
		known:     make(map[string]watchEntry),
		pending:   make(map[string]watchPending),
	}
}

// start takes the root's current state without reporting it (chokidar's
// ignoreInitial) and polls from there. It is a no-op on a running watcher.
func (w *rootWatcher) start() {
	if w.halt != nil {
		return
	}
	w.known = w.snapshot()
	halt := make(chan struct{})
	done := make(chan struct{})
	w.halt = halt
	w.done = done
	go func() {
		defer close(done)
		timer := time.NewTimer(watchPollInterval)
		defer timer.Stop()
		for {
			select {
			case <-halt:
				return
			case now := <-timer.C:
				timer.Reset(nextWalkWait(w.examine(now)))
			}
		}
	}()
}

// nextWalkWait is how long to wait after a walk that took took.
func nextWalkWait(took time.Duration) time.Duration {
	return min(max(took*watchWalkCost, watchPollInterval), watchPollMax)
}

// stop ends the poll and waits for the walk in flight.
func (w *rootWatcher) stop() {
	if w.halt == nil {
		return
	}
	close(w.halt)
	<-w.done
	w.halt = nil
	w.done = nil
}

// snapshot walks the root into a map of root-relative names, skipping every
// ignored path and whole ignored folder.
func (w *rootWatcher) snapshot() map[string]watchEntry {
	entries := make(map[string]watchEntry)
	_ = filepath.WalkDir(w.baseDir, func(path string, entry os.DirEntry, err error) error {
		if err != nil {
			if path == w.baseDir {
				return err
			}
			return nil
		}
		if path == w.baseDir {
			return nil
		}
		rel, relErr := filepath.Rel(w.baseDir, path)
		if relErr != nil {
			return nil
		}
		rel = filepath.ToSlash(rel)
		if watcherIgnored(rel) {
			if entry.IsDir() {
				return fs.SkipDir
			}
			return nil
		}
		info, infoErr := entry.Info()
		if infoErr != nil {
			return nil
		}
		entries[rel] = watchEntry{isDir: entry.IsDir(), size: info.Size(), mtime: info.ModTime().UnixNano()}
		return nil
	})
	return entries
}

// examine is one poll: a path that has not been seen is an add, one whose stat
// moved is a change, and a published path keeps its place until it moves again.
// It answers how long the walk took, without the time its reports took: judging
// and writing back one page would otherwise put the next walk off for seconds.
func (w *rootWatcher) examine(now time.Time) time.Duration {
	start := time.Now()
	current := w.snapshot()
	took := time.Since(start)
	for rel, entry := range current {
		known, seen := w.known[rel]
		if seen && known == entry {
			delete(w.pending, rel)
			continue
		}
		waiting, waitingOK := w.pending[rel]
		if !waitingOK || waiting.entry != entry {
			w.pending[rel] = watchPending{entry: entry, event: watchEventName(seen, entry.isDir), since: now}
			continue
		}
		if now.Sub(waiting.since) < watchStability {
			continue
		}
		delete(w.pending, rel)
		w.known[rel] = entry
		w.publish(waiting.event, rel, entry)
	}
	for rel, known := range w.known {
		if _, ok := current[rel]; ok {
			continue
		}
		delete(w.known, rel)
		event := "unlink"
		if known.isDir {
			event = "unlinkDir"
		}
		w.publish(event, rel, known)
	}
	return took
}

// watchEventName is chokidar's name for an observation: a path it had not seen
// is added, one it had is changed.
func watchEventName(seen, isDir bool) string {
	if seen {
		return "change"
	}
	if isDir {
		return "addDir"
	}
	return "add"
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

// publish appends the observation's frame and, for a document someone else
// wrote, runs the data-loss guard's outside-edit pass, which reaches the tabs
// through the root's live channel. Root-observer's saved-lane broadcast is the
// full-host stage's: the adoption classifier that decides it is not ported yet.
// With a service attached, the room's own observation follows: the service
// judges the edit as Local's observer does (observeOutside).
func (w *rootWatcher) publish(event, rel string, entry watchEntry) {
	w.events.changeFrame(w.rootID, event, rel)
	if !entry.isDir && w.fileChanged != nil && isWatchedAssetName(rel) && (event == "add" || event == "change" || event == "unlink") {
		w.fileChanged(event, rel, entry)
	}
	if entry.isDir || !isDocumentName(rel) {
		return
	}
	// Root-observer runs the guard for a changed document only: an added one
	// has no last-seen bytes to lose.
	if event == "change" {
		if bytes, err := os.ReadFile(filepath.Join(w.baseDir, filepath.FromSlash(rel))); err == nil {
			catchUpOutsideEdit(w.baseDir, rel, bytes, string(bytes), w.guardLive)
		}
	}
	if w.observe != nil && (event == "add" || event == "change" || event == "unlink") {
		w.observe(event, rel)
	}
}
