//go:build !windows

package platform

import (
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"
)

// openTestDownloads opens a table for a Downloads folder in the test's own
// folder and makes it the one MarkDigest reads, as WatchDownloads does.
func openTestDownloads(t *testing.T) (*downloadsTable, string, string) {
	t.Helper()
	root, _ := filepath.EvalSymlinks(t.TempDir())
	dl, elsewhere := filepath.Join(root, "Downloads"), filepath.Join(root, "Documents")
	for _, d := range []string{dl, elsewhere} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	table := filepath.Join(root, "config", "apps", "downloads-seen.json")
	tab, err := openDownloads(table, dl)
	if err != nil {
		t.Fatal(err)
	}
	setDownloads(tab)
	t.Cleanup(func() { setDownloads(nil) })
	return tab, dl, elsewhere
}

// A file first seen in Downloads keeps its mark when it is moved out before
// Hyperclay Desktop opens it, because the table knows it by device and inode; an edit
// in place and a save through a temp file that keeps the mark keep the digest,
// and saving again and again keeps one row; a copy is known too, and so is
// the file it was copied from; the table survives a restart. Bugs that fail
// it: looking the file up by where it is now, a save through a temp file
// dropping the first sight, a save adding a row the old inode keeps (the table
// grows at every save, and a reused inode reads as downloaded), or a copy
// taking the row from the file it copied.
func TestDownloadsWatchKnowsAMovedFile(t *testing.T) {
	tab, dl, elsewhere := openTestDownloads(t)
	landed := filepath.Join(dl, "timer.html")
	if err := os.WriteFile(landed, []byte("<p>v1</p>"), 0o644); err != nil {
		t.Fatal(err)
	}
	tab.note(landed)
	first, err := seenMark(landed)
	if err != nil || first == "" {
		t.Fatalf("a file noted in Downloads: %q, %v", first, err)
	}
	moved := filepath.Join(elsewhere, "timer.html")
	if err := os.Rename(landed, moved); err != nil {
		t.Fatal(err)
	}
	if got, err := seenMark(moved); err != nil || got != first {
		t.Fatalf("moved out of Downloads: %q, %v, want %q", got, err, first)
	}
	if err := os.WriteFile(moved, []byte("<p>v2, edited in place</p>"), 0o644); err != nil {
		t.Fatal(err)
	}
	if got, _ := seenMark(moved); got != first {
		t.Fatalf("an edit in place changed the digest: %q, want %q", got, first)
	}
	for i := range 3 {
		tmp := filepath.Join(elsewhere, ".timer.html.tmp")
		if err := os.WriteFile(tmp, []byte(fmt.Sprintf("<p>v%d, saved by Hyperclay Desktop</p>", i+3)), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := KeepDownloadMarkForSave(moved, tmp); err != nil {
			t.Fatal(err)
		}
		if err := os.Rename(tmp, moved); err != nil {
			t.Fatal(err)
		}
		if got, _ := seenMark(moved); got != first {
			t.Fatalf("a save through a temp file changed the digest: %q, want %q", got, first)
		}
	}
	if len(tab.files) != 1 {
		t.Fatalf("three saves left %d rows, want 1", len(tab.files))
	}
	copied := filepath.Join(elsewhere, "timer copy.html")
	if err := os.WriteFile(copied, []byte("<p>copy</p>"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := KeepDownloadMark(moved, copied); err != nil {
		t.Fatal(err)
	}
	for _, p := range []string{moved, copied} {
		if got, _ := seenMark(p); got != first {
			t.Fatalf("after a copy, %s: %q, want %q", filepath.Base(p), got, first)
		}
	}
	again, err := openDownloads(tab.path, dl)
	if err != nil {
		t.Fatal(err)
	}
	setDownloads(again)
	if got, _ := seenMark(moved); got != first {
		t.Fatalf("after a restart: %q, want %q", got, first)
	}
}

// A file still in Downloads that was never noted is noted at its first sight,
// once, also when Hyperclay Desktop reaches Downloads through a symlink; a file that
// never was in Downloads, and a file there that is not HTML, have no mark; a
// first sight older than 90 days is forgotten at the next write. Bugs that
// fail it: noting every file Hyperclay Desktop looks at, comparing a path that goes
// through a symlink with the resolved Downloads folder, or never dropping old
// rows.
func TestDownloadsWatchFirstSight(t *testing.T) {
	tab, dl, elsewhere := openTestDownloads(t)
	waiting := filepath.Join(dl, "notes.htmlclay")
	mine := filepath.Join(elsewhere, "mine.html")
	archive := filepath.Join(dl, "photos.zip")
	for _, p := range []string{waiting, mine, archive} {
		if err := os.WriteFile(p, []byte("x"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	first, err := seenMark(waiting)
	if err != nil || first == "" {
		t.Fatalf("first sight in Downloads: %q, %v", first, err)
	}
	if again, _ := seenMark(waiting); again != first {
		t.Fatalf("a second look made a new first sight: %q, want %q", again, first)
	}
	link := filepath.Join(filepath.Dir(dl), "link")
	if err := os.Symlink(dl, link); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dl, "linked.html"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	if got, err := seenMark(filepath.Join(link, "linked.html")); err != nil || got == "" {
		t.Fatalf("a file in Downloads reached through a symlink: %q, %v", got, err)
	}
	for _, p := range []string{mine, archive} {
		if got, err := seenMark(p); err != nil || got != "" {
			t.Fatalf("%s: %q, %v, want no mark", filepath.Base(p), got, err)
		}
	}
	old := filepath.Join(dl, "old.html")
	if err := os.WriteFile(old, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	tab.now = func() time.Time { return time.Now().Add(-91 * 24 * time.Hour) }
	tab.note(old)
	tab.now = time.Now
	newer := filepath.Join(dl, "newer.html")
	if err := os.WriteFile(newer, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	tab.note(newer)
	reopened, err := openDownloads(tab.path, dl)
	if err != nil {
		t.Fatal(err)
	}
	oldStat, _ := statPath(old)
	if _, ok := reopened.find(oldStat); ok {
		t.Fatal("a first sight older than 90 days was kept")
	}
	waitingStat, _ := statPath(waiting)
	if _, ok := reopened.find(waitingStat); !ok {
		t.Fatal("a recent first sight was dropped")
	}
}

// The Downloads folder is the one user-dirs.dirs names, in either form the
// file allows, and ~/Downloads when it, or the environment, names none or
// names the home folder itself. Bugs that fail it: reading the value without
// expanding $HOME, which watches a folder that does not exist, or taking the
// home folder as Downloads, which makes every HTML file there a download.
func TestDownloadsWatchReadsUserDirs(t *testing.T) {
	home := "/home/sam"
	cases := map[string]string{
		"XDG_DESKTOP_DIR=\"$HOME/Desktop\"\nXDG_DOWNLOAD_DIR=\"$HOME/Téléchargements\"\n": "/home/sam/Téléchargements",
		"XDG_DOWNLOAD_DIR=\"/data/dl\"\n": "/data/dl",
		"XDG_DOWNLOAD_DIR=\"$HOME\"\n":    "/home/sam/Downloads",
		"XDG_DOWNLOAD_DIR=\"/\"\n":        "/home/sam/Downloads",
		"# no downloads line\n":           "/home/sam/Downloads",
	}
	for file, want := range cases {
		if got := downloadsDirIn(home, file); got != want {
			t.Errorf("downloadsDirIn(%q) = %q, want %q", file, got, want)
		}
	}
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	for env, want := range map[string]string{"/data/dl/": "/data/dl", home: "/home/sam/Downloads", "/home/sam/": "/home/sam/Downloads"} {
		t.Setenv("XDG_DOWNLOAD_DIR", env)
		if got := DownloadsDir(home); got != want {
			t.Errorf("DownloadsDir with XDG_DOWNLOAD_DIR=%q = %q, want %q", env, got, want)
		}
	}
}

// The walk of Downloads notes HTML files in folders inside it down to three
// folders deep, where an unpacked archive puts an app, and no deeper. Bug that
// fails it: noting only the top level, so an app unpacked into a folder in
// Downloads and moved out installs as the person's own.
func TestDownloadsWatchNotesSubfolders(t *testing.T) {
	tab, dl, _ := openTestDownloads(t)
	files := map[string]bool{
		filepath.Join(dl, "top.html"):                        true,
		filepath.Join(dl, "pomodoro", "app.html"):            true,
		filepath.Join(dl, "a", "b", "c", "deep.htmlclay"):    true,
		filepath.Join(dl, "a", "b", "c", "d", "deeper.html"): false,
		filepath.Join(dl, "pomodoro", "readme.txt"):          false,
	}
	for p := range files {
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte("x"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	var watched []string
	tab.noteTree(dl, 0, func(dir string, _ int) { watched = append(watched, dir) })
	for p, want := range files {
		st, _ := statPath(p)
		if _, noted := tab.find(st); noted != want {
			t.Errorf("%s: noted %v, want %v", p[len(dl):], noted, want)
		}
	}
	if len(watched) != 5 {
		t.Errorf("watched %d folders, want Downloads and the 4 within three folders: %v", len(watched), watched)
	}
}

// TestCarryAppDownloadMarkAcrossRenameSave: when an external AI tool saves an
// installed app inside Downloads via temp-file + rename (replacing its inode
// after the watch already noted the new inode), CarryAppDownloadMark moves the
// app's recorded seen row onto the new inode and drops the fresh row so
// seenMark keeps returning recordMark, while leaving unrelated marks alone.
// Bug that fails it: treating the new inode as a fresh first sight.
func TestCarryAppDownloadMarkAcrossRenameSave(t *testing.T) {
	tab, dl, elsewhere := openTestDownloads(t)
	appFile := filepath.Join(dl, "pomodoro.html")
	if err := os.WriteFile(appFile, []byte("<html>v1</html>"), 0o644); err != nil {
		t.Fatal(err)
	}
	tab.note(appFile)
	origMark, err := seenMark(appFile)
	if err != nil || origMark == "" {
		t.Fatalf("initial seenMark = %q, %v", origMark, err)
	}

	// Copy the downloaded file elsewhere; saving the original must never delete the copy's mark.
	copied := filepath.Join(elsewhere, "pomodoro copy.html")
	if err := os.WriteFile(copied, []byte("<html>v1</html>"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := KeepDownloadMark(appFile, copied); err != nil {
		t.Fatal(err)
	}
	if got, _ := seenMark(copied); got != origMark {
		t.Fatalf("copied mark before save = %q, want %q", got, origMark)
	}

	// Made before the rename below frees appFile's first inode, so Linux cannot hand that
	// inode to this file and make it look like the original download.
	unrelated := filepath.Join(elsewhere, "unrelated.html")
	if err := os.WriteFile(unrelated, []byte("<html>other</html>"), 0o644); err != nil {
		t.Fatal(err)
	}

	// Simulate an AI tool writing a temp file and renaming over appFile, and the
	// Downloads watch noting the new inode before C4.2 runs.
	tmp := filepath.Join(dl, ".pomodoro.html.ai-tmp")
	if err := os.WriteFile(tmp, []byte("<html>v2</html>"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(tmp, appFile); err != nil {
		t.Fatal(err)
	}
	tab.note(appFile)
	if freshMark, _ := seenMark(appFile); freshMark == origMark {
		t.Fatal("rename-save did not mint a new inode mark before CarryAppDownloadMark")
	}

	if CarryAppDownloadMark(appFile, "non-existent-mark") {
		t.Fatal("CarryAppDownloadMark matched an unknown mark")
	}
	// An unrelated file in another folder must not receive the mark while appFile is alive.
	if CarryAppDownloadMark(unrelated, origMark) {
		t.Fatal("CarryAppDownloadMark carried mark onto an unrelated file")
	}
	if !CarryAppDownloadMark(appFile, origMark) {
		t.Fatal("CarryAppDownloadMark did not carry the recorded mark")
	}
	if got, err := seenMark(appFile); err != nil || got != origMark {
		t.Fatalf("seenMark after CarryAppDownloadMark = %q, %v, want %q", got, err, origMark)
	}
	if got, err := seenMark(copied); err != nil || got != origMark {
		t.Fatalf("copied mark after saving original = %q, %v, want %q (must not wipe other file's mark)", got, err, origMark)
	}
	if len(tab.files) != 2 {
		t.Fatalf("table holds %d rows after carry, want 2 (original + copy)", len(tab.files))
	}

	// A downloaded app moved out of ~/Downloads and saved via temp-file+rename keeps its mark.
	dl2 := filepath.Join(dl, "second.htmlclay")
	if err := os.WriteFile(dl2, []byte("<script>v=1</script>"), 0o644); err != nil {
		t.Fatal(err)
	}
	tab.note(dl2)
	mark2, _ := seenMark(dl2)
	movedOut := filepath.Join(elsewhere, "second.htmlclay")
	if err := os.Rename(dl2, movedOut); err != nil {
		t.Fatal(err)
	}
	tmp2 := filepath.Join(elsewhere, ".second.tmp")
	if err := os.WriteFile(tmp2, []byte("<script>v=2</script>"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(tmp2, movedOut); err != nil {
		t.Fatal(err)
	}
	if !CarryAppDownloadMark(movedOut, mark2) {
		t.Fatal("CarryAppDownloadMark refused a downloaded app moved out of Downloads")
	}
	if got, _ := seenMark(movedOut); got != mark2 {
		t.Fatalf("seenMark on movedOut after rename-save = %q, want %q", got, mark2)
	}
}

// FileDownloadMark checks only an operating-system download attribute on the
// file itself, never the Linux Downloads-folder first-sight table, so a file
// Hyperclay Desktop itself created inside ~/Downloads is not mistaken for a download.
// Bug that fails it: fileMarkDigest falling back to seenMark on Linux.
func TestFileDownloadMarkIgnoresDownloadsTable(t *testing.T) {
	tab, dl, _ := openTestDownloads(t)
	made := filepath.Join(dl, "mine.htmlclay")
	if err := os.WriteFile(made, []byte("<html></html>"), 0o644); err != nil {
		t.Fatal(err)
	}
	tab.note(made)
	if got, err := seenMark(made); err != nil || got == "" {
		t.Fatalf("seenMark(made) = %q, %v; want non-empty table mark", got, err)
	}
	if FileDownloadMark(made) {
		t.Fatal("FileDownloadMark(made) = true for a file with no OS download attribute")
	}
}
