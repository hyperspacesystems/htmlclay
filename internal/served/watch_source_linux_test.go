package served

import (
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"golang.org/x/sys/unix"
)

// Somebody serves 2,000 folders on a computer where Linux allows 500 watches and an editor has 400 of them. It needs that
// limit: sudo sysctl fs.inotify.max_user_watches=500. Catches: a folder that Linux refuses is taken for one that reports, so
// its pages wait for a full check; the watches that the editor gives back are never used; or the log does not name the setting.
func TestWatcherBeyondTheWatchLimit(t *testing.T) {
	setting, err := os.ReadFile("/proc/sys/fs/inotify/max_user_watches")
	if err != nil {
		t.Fatal(err)
	}
	if limit, _ := strconv.Atoi(strings.TrimSpace(string(setting))); limit > 1000 {
		t.Skipf("Linux allows %d watches here", limit)
	}
	site := controlTestRoot(t, "root-a")
	editor, err := unix.InotifyInit1(unix.IN_CLOEXEC)
	if err != nil {
		t.Fatal(err)
	}
	page := func(i int) string { return fmt.Sprintf("area/%d/page.html", i) }
	for i := range 2000 {
		dir := filepath.Dir(watcherWrite(t, site.baseDir, page(i), "<p>one</p>"))
		if i < 400 {
			_, _ = unix.InotifyAddWatch(editor, dir, unix.IN_CREATE)
		}
	}
	var said []string
	watcher := site.watcher
	watcher.logf = func(format string, args ...any) { said = append(said, fmt.Sprintf(format, args...)) }
	watcher.useReports("")
	watcher.start()
	defer watcher.stop()
	unheard := func() int {
		watcher.index.Lock()
		defer watcher.index.Unlock()
		return len(watcher.unheard)
	}
	before := unheard()
	if before < 1900 || before > 2002 {
		t.Fatalf("%d of 2,002 folders get no reports", before)
	}
	if !strings.Contains(strings.Join(said, "\n"), "fs.inotify.max_user_watches") {
		t.Errorf("the log says %q and not which setting ends the watching", said)
	}
	began := time.Now()
	waitFor := func(what string, done func() bool) {
		t.Helper()
		for ; !done(); time.Sleep(20 * time.Millisecond) {
			if time.Since(began) > 25*time.Second {
				t.Fatalf("not in 25 seconds: %s", what)
			}
		}
		t.Logf("after %v: %s", time.Since(began).Round(10*time.Millisecond), what)
	}
	for i := 0; i < 2000; i += 100 {
		watcherWrite(t, site.baseDir, page(i), "<p>two!</p>")
	}
	for i := 0; i < 2000; i += 100 {
		waitFor("an edit of "+page(i)+" is reported", func() bool { return hostRingHas(t, site.events, page(i), "change") })
	}
	unix.Close(editor)
	began = time.Now()
	waitFor("the editor's watches are used", func() bool { return unheard() < before-50 })
}
