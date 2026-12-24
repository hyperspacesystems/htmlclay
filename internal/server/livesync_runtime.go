package server

import (
	"time"

	"github.com/panphora/htmlclay/internal/logging"
	"github.com/panphora/htmlclay/internal/session"
	"github.com/panphora/htmlclay/internal/versions"
)

// LiveSync bundles the process-wide live-sync machinery: the pub/sub hub, the
// file watcher, and the coordinator that keeps their membership in step. One
// LiveSync is shared by every per-tree site. It keys all state by absolute file
// path, and absolute paths are unique across the single home directory, so
// sharing one instance never collides between sites.
type LiveSync struct {
	hub     *hub
	watcher *watcher
	coord   *streamCoordinator
	data    *fileDataStore
}

// NewLiveSync builds the shared live-sync runtime. It takes the backup store
// rather than a path because both halves need it: the hub persists its sequence
// high-water mark beside the backups, and the watcher versions the external
// changes it confirms.
func NewLiveSync(store *versions.Store, logger *logging.Logger) *LiveSync {
	h := newHub(SeqPath(store))
	wt := newWatcher(store, logger)
	co := newStreamCoordinator(h, wt)
	wt.coord = co
	h.startJanitor()
	data := &fileDataStore{open: map[*session.File]*openFileData{}, known: map[*session.File]lookedAt{}, versioned: map[*session.File]time.Time{}}
	wt.afterExternalWrite(func(f *session.File, _ string, _ []byte) { data.changedOutside(f) })
	return &LiveSync{hub: h, watcher: wt, coord: co, data: data}
}

// Shutdown stops the watcher and closes every SSE stream across all sites. Call
// it once at process exit, before shutting down the per-site HTTP servers, so
// graceful shutdown does not wait on open SSE connections.
func (ls *LiveSync) Shutdown() {
	ls.hub.shutdown()
	ls.watcher.shutdown()
}

// DropSubscribers closes every SSE stream for path, across every site. Used by
// revocation: a live stream resolved its *session.File once and would otherwise
// loop forever after the registration died. Each stopped stream unwinds through
// its handler's deferred coordinator remove, which drops the watcher reference
// and hub membership idempotently — teardown by eviction, not a second
// bookkeeping path.
func (ls *LiveSync) DropSubscribers(path string) {
	ls.hub.dropSubscribers(path)
}

// Poke hints to the live-sync watcher that path finished changing on disk so
// subscribed tabs need not wait out the full quiet interval.
func (ls *LiveSync) Poke(path string) {
	ls.coord.mu.Lock()
	defer ls.coord.mu.Unlock()
	ls.watcher.poke(path)
}
