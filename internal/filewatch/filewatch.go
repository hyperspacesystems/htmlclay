package filewatch

import (
	"path/filepath"
	"strings"
	"sync"
	"time"
)

// Kind names what happened to a watched file on disk.
type Kind string

const (
	// Changed means the file at Path was written or atomically replaced.
	Changed Kind = "changed"
	// Moved means the watched file moved from OldPath to Path (outside the Trash).
	Moved Kind = "moved"
	// Missing means the watched file was deleted or moved into the Trash.
	Missing Kind = "missing"
)

// Event is one settled disk change on a watched file.
type Event struct {
	Kind    Kind
	Path    string
	OldPath string
}

const (
	settleDelay      = 25 * time.Millisecond
	emptySettleDelay = 150 * time.Millisecond
	maxBurstDelay    = 150 * time.Millisecond
)

// Watcher watches one HTML file and its parent folder directly and delivers one
// Event per settled change on Events().
type Watcher struct {
	events chan Event
	stopCh chan struct{}
	done   chan struct{}
	once   sync.Once

	mu        sync.Mutex
	wakeMu    sync.Mutex
	curPath   string
	nextPath  string
	hasTarget bool
	queue     []Event
	queueWake chan struct{}

	plat platformState
}

// Watch starts watching path and its parent folder directly. OS watch handles
// are armed before Watch returns so edits immediately after Watch are heard.
func Watch(path string) (*Watcher, error) {
	clean := canonicalWatchPath(path)
	w := &Watcher{
		events:    make(chan Event, 16),
		stopCh:    make(chan struct{}),
		done:      make(chan struct{}),
		curPath:   clean,
		queueWake: make(chan struct{}, 1),
	}
	if err := w.initPlatform(clean); err != nil {
		return nil, err
	}
	var deliverDone sync.WaitGroup
	deliverDone.Add(1)
	go func() {
		defer deliverDone.Done()
		w.deliverLoop()
	}()
	go func() {
		defer func() {
			w.wakeDeliver()
			deliverDone.Wait()
			close(w.events)
			close(w.done)
		}()
		w.runPlatform()
	}()
	return w, nil
}

// Events returns the channel of settled file events. It closes when Close completes.
func (w *Watcher) Events() <-chan Event { return w.events }

// Path returns the path currently being watched, including any Moved updates.
func (w *Watcher) Path() string {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.curPath
}

// SetPath points the watcher at path without emitting an event for the switch.
func (w *Watcher) SetPath(path string) {
	clean := canonicalWatchPath(path)
	w.mu.Lock()
	if w.stoppingLocked() {
		w.mu.Unlock()
		return
	}
	if clean == w.curPath && !w.hasTarget {
		w.mu.Unlock()
		return
	}
	w.curPath = clean
	w.nextPath = clean
	w.hasTarget = true
	w.mu.Unlock()
	w.wakePlatform()
}

// Close stops the watcher, releases its OS descriptors, and waits for its
// background goroutines to exit.
func (w *Watcher) Close() error {
	w.once.Do(func() {
		w.mu.Lock()
		close(w.stopCh)
		w.mu.Unlock()
		w.wakePlatform()
		w.wakeDeliver()
		<-w.done
	})
	return nil
}

func (w *Watcher) stopping() bool {
	select {
	case <-w.stopCh:
		return true
	default:
		return false
	}
}

func (w *Watcher) stoppingLocked() bool {
	select {
	case <-w.stopCh:
		return true
	default:
		return false
	}
}

func (w *Watcher) takeRetarget() (string, bool) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if !w.hasTarget {
		return "", false
	}
	p := w.nextPath
	w.nextPath = ""
	w.hasTarget = false
	return p, true
}

func (w *Watcher) setCurrentPath(path string) {
	w.mu.Lock()
	if !w.hasTarget {
		w.curPath = path
	}
	w.mu.Unlock()
}

func (w *Watcher) enqueue(ev Event) {
	w.mu.Lock()
	if w.stoppingLocked() {
		w.mu.Unlock()
		return
	}
	w.queue = append(w.queue, ev)
	w.mu.Unlock()
	w.wakeDeliver()
}

func (w *Watcher) wakeDeliver() {
	select {
	case w.queueWake <- struct{}{}:
	default:
	}
}

func (w *Watcher) deliverLoop() {
	for {
		w.mu.Lock()
		if w.stoppingLocked() {
			w.queue = nil
			w.mu.Unlock()
			return
		}
		if len(w.queue) == 0 {
			w.mu.Unlock()
			select {
			case <-w.stopCh:
				return
			case <-w.queueWake:
				continue
			}
		}
		ev := w.queue[0]
		w.queue = w.queue[1:]
		w.mu.Unlock()

		select {
		case <-w.stopCh:
			return
		case w.events <- ev:
		}
	}
}

// canonicalWatchPath resolves symlinks on path, or on its parent folder when
// path does not exist yet, so OS descriptor paths and caller paths agree.
func canonicalWatchPath(path string) string {
	if path == "" {
		return ""
	}
	abs, err := filepath.Abs(path)
	if err == nil {
		path = abs
	}
	if real, err := filepath.EvalSymlinks(path); err == nil {
		return filepath.Clean(real)
	}
	dir := filepath.Dir(path)
	if realDir, err := filepath.EvalSymlinks(dir); err == nil {
		return filepath.Join(filepath.Clean(realDir), filepath.Base(path))
	}
	return filepath.Clean(path)
}

// inTrashPath reports whether path sits inside a system Trash or Recycle Bin.
func inTrashPath(path string) bool {
	slashed := strings.ReplaceAll(filepath.ToSlash(path), `\`, "/")
	low := strings.ToLower(slashed)
	return strings.Contains(slashed, "/.Trash/") ||
		strings.Contains(slashed, "/.Trashes/") ||
		strings.Contains(slashed, "/Trash/files/") ||
		strings.Contains(slashed, "/.Trash-") ||
		strings.Contains(low, "/$recycle.bin/")
}

// windowsOverlappedRecovery decides how watch_windows recovers after a
// GetOverlappedResult error: always close and re-open the folder handle after a
// settle (never continuing without arming a settle timer), and mark overflow on
// ERROR_NOTIFY_ENUM_DIR so the post-settle inspect emits Changed even when the
// file's metadata stamp looks unchanged.
type windowsOverlappedRecovery struct {
	closeDir       bool
	reopenAfter    bool
	markOverflow   bool
	armSettleTimer bool
}

func planWindowsOverlappedError(isOverflow bool) windowsOverlappedRecovery {
	return windowsOverlappedRecovery{
		closeDir:       true,
		reopenAfter:    true,
		markOverflow:   isOverflow,
		armSettleTimer: true,
	}
}
