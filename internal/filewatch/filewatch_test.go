package filewatch

import (
	"os"
	"path/filepath"
	"runtime"
	"testing"
	"time"
)

func waitEvent(t *testing.T, w *Watcher) Event {
	t.Helper()
	select {
	case ev, ok := <-w.Events():
		if !ok {
			t.Fatal("watcher closed before delivering an event")
		}
		return ev
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for filewatch event")
		return Event{}
	}
}

// assertQuiet proves no event arrives. It always outwaits the longest delay
// the watcher can hold an event (a burst, or a file seen empty mid-write), so
// a late event cannot slip past a shorter wait.
func assertQuiet(t *testing.T, w *Watcher, wait time.Duration) {
	t.Helper()
	if floor := maxBurstDelay + emptySettleDelay + 50*time.Millisecond; wait < floor {
		wait = floor
	}
	select {
	case ev, ok := <-w.Events():
		if ok {
			t.Fatalf("unexpected event %+v during quiet check", ev)
		}
	case <-time.After(wait):
	}
}

func atomicSave(t *testing.T, path, content string) {
	t.Helper()
	tmp := filepath.Join(filepath.Dir(path), ".tmp-"+filepath.Base(path))
	if err := os.WriteFile(tmp, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(tmp, path); err != nil {
		t.Fatal(err)
	}
}

// TestWatchAtomicSaveAndInPlaceWriteFireOnce: an AI-style temp-file + rename
// save (twice in a row, replacing the inode each time) and a non-atomic
// truncate + write save each emit exactly one Changed event, while sibling
// temp files in the same folder emit nothing. Bugs that fail it: failing to
// re-open the file watch onto the new inode after the first rename-save (so
// the second save or a later rename is missed), firing on parent-folder writes
// without gating on the target file's (dev, ino, size, mtimeNano) stamp, or
// emitting two events for a single truncate-then-write save.
func TestWatchAtomicSaveAndInPlaceWriteFireOnce(t *testing.T) {
	dir := t.TempDir()
	doc := canonicalWatchPath(filepath.Join(dir, "timer.htmlclay"))
	if err := os.WriteFile(doc, []byte("<html><body>v0</body></html>"), 0o644); err != nil {
		t.Fatal(err)
	}
	w, err := Watch(doc)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = w.Close() })

	// Sibling temp file activity in the parent folder must not fire for doc.
	sibling := filepath.Join(dir, "other.tmp")
	if err := os.WriteFile(sibling, []byte("noise"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(sibling); err != nil {
		t.Fatal(err)
	}
	assertQuiet(t, w, 120*time.Millisecond)

	// First atomic temp-file + rename save.
	atomicSave(t, doc, "<html><body>v1</body></html>")
	if ev := waitEvent(t, w); ev.Kind != Changed || ev.Path != doc {
		t.Fatalf("first atomic save = %+v, want Changed at %s", ev, doc)
	}
	assertQuiet(t, w, 100*time.Millisecond)

	// Second atomic temp-file + rename save proves the watcher re-armed on the new inode.
	atomicSave(t, doc, "<html><body>v2</body></html>")
	if ev := waitEvent(t, w); ev.Kind != Changed || ev.Path != doc {
		t.Fatalf("second atomic save = %+v, want Changed at %s", ev, doc)
	}
	assertQuiet(t, w, 100*time.Millisecond)

	// In-place truncate + write save emits one Changed event, not one for empty and one for content.
	if err := os.WriteFile(doc, []byte("<html><body>v3-inplace</body></html>"), 0o644); err != nil {
		t.Fatal(err)
	}
	if ev := waitEvent(t, w); ev.Kind != Changed || ev.Path != doc {
		t.Fatalf("in-place write = %+v, want Changed at %s", ev, doc)
	}
	assertQuiet(t, w, 100*time.Millisecond)
}

// TestWatchFollowsRenameAndStopsAtTrashOrDelete: renaming the watched file in
// its folder (and on macOS moving it into another folder) emits one Moved
// event with OldPath and Path, updates Path(), and keeps watching the file at
// its new path; moving it into .Trash or deleting it emits Missing instead of
// following it into the Trash. Bugs that fail it: reporting Missing on rename,
// following F_GETPATH into .Trash, or leaving dirFD on the old folder after a
// cross-folder move so an atomic save at the new path goes unheard.
func TestWatchFollowsRenameAndStopsAtTrashOrDelete(t *testing.T) {
	root := t.TempDir()
	dir := filepath.Join(root, "work")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	doc := canonicalWatchPath(filepath.Join(dir, "notes.htmlclay"))
	if err := os.WriteFile(doc, []byte("<html><body>notes</body></html>"), 0o644); err != nil {
		t.Fatal(err)
	}
	w, err := Watch(doc)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = w.Close() })

	// Same-folder rename.
	renamed := canonicalWatchPath(filepath.Join(dir, "journal.htmlclay"))
	if err := os.Rename(doc, renamed); err != nil {
		t.Fatal(err)
	}
	if ev := waitEvent(t, w); ev.Kind != Moved || ev.OldPath != doc || ev.Path != renamed {
		t.Fatalf("same-folder rename = %+v, want Moved %s -> %s", ev, doc, renamed)
	}
	if got := w.Path(); got != renamed {
		t.Fatalf("w.Path() = %s, want %s", got, renamed)
	}
	assertQuiet(t, w, 100*time.Millisecond)

	cur := renamed
	if runtime.GOOS == "darwin" {
		// Cross-folder Finder move on macOS (resolved via F_GETPATH).
		sub := filepath.Join(root, "archive")
		if err := os.MkdirAll(sub, 0o755); err != nil {
			t.Fatal(err)
		}
		moved := canonicalWatchPath(filepath.Join(sub, "journal-2026.htmlclay"))
		if err := os.Rename(cur, moved); err != nil {
			t.Fatal(err)
		}
		if ev := waitEvent(t, w); ev.Kind != Moved || ev.OldPath != cur || ev.Path != moved {
			t.Fatalf("cross-folder move = %+v, want Moved %s -> %s", ev, cur, moved)
		}
		cur = moved
	}

	// Atomic save at the renamed/moved path is still heard.
	atomicSave(t, cur, "<html><body>updated after move</body></html>")
	if ev := waitEvent(t, w); ev.Kind != Changed || ev.Path != cur {
		t.Fatalf("save after move = %+v, want Changed at %s", ev, cur)
	}

	// Moving into .Trash counts as Missing, never Moved.
	trashDir := filepath.Join(root, ".Trash")
	if err := os.MkdirAll(trashDir, 0o755); err != nil {
		t.Fatal(err)
	}
	trashed := filepath.Join(trashDir, filepath.Base(cur))
	if err := os.Rename(cur, trashed); err != nil {
		t.Fatal(err)
	}
	if ev := waitEvent(t, w); ev.Kind != Missing || ev.Path != cur {
		t.Fatalf("move to .Trash = %+v, want Missing at %s", ev, cur)
	}
	if got := w.Path(); got != cur {
		t.Fatalf("watcher followed into Trash: Path() = %s, want %s", got, cur)
	}
	assertQuiet(t, w, 100*time.Millisecond)
}

// TestWatchSetPathAndCloseEndCleanly: SetPath switches a Missing watcher onto
// a newly located file without firing a spurious event on switch, hears saves
// at that new file, and Close wakes the OS wait immediately and closes Events.
// Bugs that fail it: SetPath leaving the old stamp so the switch fires Changed
// before any edit, or Close hanging in Kevent/Poll/WaitForMultipleObjects.
func TestWatchSetPathAndCloseEndCleanly(t *testing.T) {
	dir := t.TempDir()
	first := canonicalWatchPath(filepath.Join(dir, "a.htmlclay"))
	second := canonicalWatchPath(filepath.Join(dir, "b.htmlclay"))
	if err := os.WriteFile(first, []byte("<html>a</html>"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(second, []byte("<html>b</html>"), 0o644); err != nil {
		t.Fatal(err)
	}
	w, err := Watch(first)
	if err != nil {
		t.Fatal(err)
	}

	if err := os.Remove(first); err != nil {
		t.Fatal(err)
	}
	if ev := waitEvent(t, w); ev.Kind != Missing || ev.Path != first {
		t.Fatalf("remove first = %+v, want Missing at %s", ev, first)
	}

	w.SetPath(second)
	assertQuiet(t, w, 100*time.Millisecond)

	atomicSave(t, second, "<html>b2</html>")
	if ev := waitEvent(t, w); ev.Kind != Changed || ev.Path != second {
		t.Fatalf("save second = %+v, want Changed at %s", ev, second)
	}

	closed := make(chan struct{})
	go func() {
		_ = w.Close()
		close(closed)
	}()
	select {
	case <-closed:
	case <-time.After(2 * time.Second):
		t.Fatal("Close hung instead of waking the OS watch loop")
	}
	if _, ok := <-w.Events(); ok {
		t.Fatal("Events channel stayed open after Close")
	}
}

// TestWindowsOverlappedErrorRecoveryPlan guards watch_windows's recovery after
// a GetOverlappedResult error (including ERROR_NOTIFY_ENUM_DIR): the loop must
// arm a settle timer to re-open the folder handle instead of continuing with a
// closed handle and an infinite wait, and buffer overflow must flag overflow so
// inspectWindows emits Changed. Bug that fails it: closing dirHandle and
// continuing without arming settle, or dropping notifyOverflow.
func TestWindowsOverlappedErrorRecoveryPlan(t *testing.T) {
	overflow := planWindowsOverlappedError(true)
	if !overflow.closeDir || !overflow.reopenAfter || !overflow.markOverflow || !overflow.armSettleTimer {
		t.Fatalf("overflow recovery = %+v, want closeDir+reopenAfter+markOverflow+armSettleTimer", overflow)
	}
	gone := planWindowsOverlappedError(false)
	if !gone.closeDir || !gone.reopenAfter || gone.markOverflow || !gone.armSettleTimer {
		t.Fatalf("folder-error recovery = %+v, want closeDir+reopenAfter+armSettleTimer without overflow", gone)
	}
}
