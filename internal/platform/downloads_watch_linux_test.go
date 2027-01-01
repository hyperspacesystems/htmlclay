//go:build linux

package platform

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

// While Hyperclay Desktop runs it notes a file a browser moves into Downloads (Chrome
// and Firefox write a .crdownload or .part file and rename it into place), one
// already there when the watch starts, one in a folder an archive tool moves
// in, and one written later into a folder made in Downloads, so MarkDigest and
// Downloaded still know each one after the person moves it out. Bugs that fail
// it: watching only new writes, which misses the browser's rename, watching
// only the top level, or MarkDigest or Downloaded on Linux never reading the
// table.
func TestDownloadsWatchNotesNewDownloads(t *testing.T) {
	root, _ := filepath.EvalSymlinks(t.TempDir())
	dl, docs := filepath.Join(root, "Downloads"), filepath.Join(root, "Documents")
	for _, d := range []string{dl, docs} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(dl, "before.html"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	stop, err := WatchDownloads(filepath.Join(root, "config", "apps", "downloads-seen.json"), dl)
	t.Cleanup(stop)
	if err != nil {
		t.Fatal(err)
	}
	part := filepath.Join(dl, "app.html.part")
	if err := os.WriteFile(part, []byte("<p>app</p>"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(part, filepath.Join(dl, "app.html")); err != nil {
		t.Fatal(err)
	}
	st, _ := statPath(filepath.Join(dl, "app.html"))
	noted := false
	for deadline := time.Now().Add(5 * time.Second); !noted && time.Now().Before(deadline); time.Sleep(10 * time.Millisecond) {
		tab := openedDownloads()
		tab.mu.Lock()
		_, noted = tab.find(st)
		tab.mu.Unlock()
	}
	if !noted {
		t.Fatal("the watch never noted a file renamed into Downloads")
	}
	unpacked := filepath.Join(docs, "pomodoro")
	if err := os.MkdirAll(filepath.Join(unpacked, "app"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(unpacked, "app", "timer.html"), []byte("<p>timer</p>"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(unpacked, filepath.Join(dl, "pomodoro")); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(filepath.Join(dl, "later"), 0o755); err != nil {
		t.Fatal(err)
	}
	waitNoted := func(path string) {
		t.Helper()
		for deadline := time.Now().Add(5 * time.Second); time.Now().Before(deadline); time.Sleep(10 * time.Millisecond) {
			st, ok := statPath(path)
			tab := openedDownloads()
			tab.mu.Lock()
			_, noted := tab.find(st)
			tab.mu.Unlock()
			if ok && noted {
				return
			}
		}
		t.Fatalf("the watch never noted %s", path)
	}
	waitNoted(filepath.Join(dl, "pomodoro", "app", "timer.html"))
	time.Sleep(100 * time.Millisecond)
	if err := os.WriteFile(filepath.Join(dl, "later", "notes.html"), []byte("<p>notes</p>"), 0o644); err != nil {
		t.Fatal(err)
	}
	waitNoted(filepath.Join(dl, "later", "notes.html"))
	for _, name := range []string{"before.html", "app.html", filepath.Join("pomodoro", "app", "timer.html"), filepath.Join("later", "notes.html")} {
		out := filepath.Join(docs, filepath.Base(name))
		if err := os.Rename(filepath.Join(dl, name), out); err != nil {
			t.Fatal(err)
		}
		if mark, err := MarkDigest(out); err != nil || mark == "" {
			t.Fatalf("%s moved out of Downloads: MarkDigest = %q, %v", name, mark, err)
		}
		if !Downloaded(out) {
			t.Fatalf("%s moved out of Downloads: Downloaded is false", name)
		}
	}
	mine := filepath.Join(docs, "mine.html")
	if err := os.WriteFile(mine, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	if mark, err := MarkDigest(mine); err != nil || mark != "" {
		t.Fatalf("a file made outside Downloads: MarkDigest = %q, %v", mark, err)
	}
}
