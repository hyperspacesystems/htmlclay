package filewatch

import (
	"errors"
	"fmt"
	"maps"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"golang.org/x/sys/unix"
)

// openLinuxTree opens the reports about root and about every folder in it, as the watcher does.
func openLinuxTree(t *testing.T, root string, most int) (*Tree, *treeLog) {
	t.Helper()
	said := &treeLog{}
	tree, err := watchLinux(root, TreeOptions{Skip: func(rel string) bool { return strings.Contains("/"+rel, "/.") }, Logf: said.add}, most)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(tree.Close)
	listAll(t, tree, root, "")
	return tree, said
}

func listAll(t *testing.T, tree *Tree, root, rel string) {
	t.Helper()
	if !tree.Listing(rel) {
		t.Fatalf("%q gets no reports", rel)
	}
	entries, err := os.ReadDir(filepath.Join(root, rel))
	if err != nil {
		t.Fatal(err)
	}
	for _, entry := range entries {
		if entry.IsDir() {
			listAll(t, tree, root, filepath.Join(rel, entry.Name()))
		}
	}
}

// watched is how many watches Linux counts for a tree, without the ones on the folders above it.
func watched(t *testing.T, tree *Tree) int {
	t.Helper()
	l := tree.system.(*linuxTree)
	info, err := os.ReadFile(fmt.Sprintf("/proc/self/fdinfo/%d", l.inotify))
	if err != nil {
		t.Fatal(err)
	}
	return strings.Count(string(info), "inotify wd:") - strings.Count(l.root, "/")
}

// Catches: an edit, a save by rename or a new folder is not reported, or under a name the watcher does not know; and a program
// that writes to a log all day, or to a file nobody looks at, wakes the watcher each time.
func TestTreeNamesTheFolder(t *testing.T) {
	base := t.TempDir()
	root := filepath.Join(base, "My Site")
	put(t, root, "area", "page.html")
	put(t, root, "area", "old.html")
	link := filepath.Join(base, "link")
	if err := os.Symlink(root, link); err != nil {
		t.Fatal(err)
	}
	tree, _ := openLinuxTree(t, link, math.MaxInt)
	log, err := os.Create(filepath.Join(root, "area", "server.log"))
	if err != nil {
		t.Fatal(err)
	}
	settle(tree)

	fmt.Fprintln(log, "a line")
	put(t, root, "area", ".page.tmp")
	time.Sleep(3 * linuxGather)
	if hints := tree.Take(); hints.All || len(hints.Folders) != 0 {
		t.Errorf("a line in a log and a hidden file were reported as %+v", hints)
	}
	for what, change := range map[string]func(){
		"a page was written":         func() { put(t, root, "area", "page.html") },
		"a page was saved by rename": func() { move(t, filepath.Join(root, "area", ".page.tmp"), filepath.Join(root, "area", "page.html")) },
		"the log was closed":         func() { log.Close() },
		"a page was deleted": func() {
			if err := os.Remove(filepath.Join(root, "area", "old.html")); err != nil {
				t.Fatal(err)
			}
		},
		"a page has its old time back": func() {
			if err := os.Chtimes(filepath.Join(root, "area", "page.html"), time.Unix(1, 0), time.Unix(1, 0)); err != nil {
				t.Fatal(err)
			}
		},
	} {
		change()
		hints := hintsUntil(t, tree, what, names("area"))
		if want := map[string]bool{"area": false}; hints.All || !maps.Equal(hints.Folders, want) {
			t.Errorf("%s: reported as %+v, want %v", what, hints, want)
		}
		settle(tree)
	}
	put(t, root, "new", "page.html")
	hintsUntil(t, tree, "a new folder", names(""))
}

// Somebody drags a folder into another one and goes on working in it. Catches: its edits are reported under the old name alone,
// where nothing is any more; or the watch ends when the old name leaves the index, a second after the move.
func TestTreeWithAMovedFolder(t *testing.T) {
	root := t.TempDir()
	put(t, root, "a", "deep", "page.html")
	tree, _ := openLinuxTree(t, root, math.MaxInt)
	before := watched(t, tree)
	move(t, filepath.Join(root, "a"), filepath.Join(root, "b"))
	hintsUntil(t, tree, "a folder was moved", names(""))
	listAll(t, tree, root, "b")
	for _, old := range []string{"a/deep", "a"} {
		tree.Forget(old)
	}
	settle(tree)
	put(t, root, "b", "deep", "page.html")
	if hints := hintsUntil(t, tree, "an edit in the moved folder", names("b/deep")); len(hints.Folders) != 1 {
		t.Errorf("the edit was reported as %+v, want b/deep alone", hints)
	}
	if now := watched(t, tree); now != before {
		t.Errorf("there are %d watches, want %d as before the move", now, before)
	}
	for _, rel := range []string{"b/deep", "b"} {
		tree.Forget(rel)
	}
	if now := watched(t, tree); now != 1 {
		t.Errorf("one folder is left and Linux keeps %d watches", now)
	}
}

// Somebody drags a folder into the wrong one and undoes it at once. The watcher saw it at the new place and never missed it at
// the old one. Catches: the watch ends with the name it had for a moment, and no edit in the folder is reported any more.
func TestTreeWithAFolderThatWasBrieflyElsewhere(t *testing.T) {
	root := t.TempDir()
	put(t, root, "a", "page.html")
	put(t, root, "b", "page.html")
	tree, _ := openLinuxTree(t, root, math.MaxInt)
	move(t, filepath.Join(root, "a"), filepath.Join(root, "b", "a"))
	listAll(t, tree, root, "b/a")
	move(t, filepath.Join(root, "b", "a"), filepath.Join(root, "a"))
	tree.Forget("b/a")
	settle(tree)
	put(t, root, "a", "page.html")
	hintsUntil(t, tree, "an edit in the folder that is back", names("a"))
}

// A build deletes its folder and makes it again, and ext4 gives the new one the number of the old one. Or somebody drags a
// folder out and puts another one in its place. Catches: nothing tells that the watch went with the old folder, or the watch
// is not renewed because the name has one already, so no edit in the new folder is ever reported.
func TestTreeWithAFolderMadeAgain(t *testing.T) {
	root := t.TempDir()
	number := func() uint64 {
		var folder unix.Stat_t
		if err := unix.Stat(filepath.Join(root, "dist"), &folder); err != nil {
			t.Fatal(err)
		}
		return folder.Ino
	}
	dist, elsewhere := filepath.Join(root, "dist"), filepath.Join(t.TempDir(), "dist")
	if err := os.Mkdir(dist, 0o755); err != nil {
		t.Fatal(err)
	}
	tree, _ := openLinuxTree(t, root, math.MaxInt)
	old := number()
	if err := errors.Join(os.Remove(dist), os.Mkdir(dist, 0o755)); err != nil {
		t.Fatal(err)
	}
	t.Logf("the new folder has the number of the old one: %v", number() == old)
	hintsUntil(t, tree, "the folder was made again", names("dist"))
	listAll(t, tree, root, "dist")
	settle(tree)
	put(t, dist, "page.html")
	hintsUntil(t, tree, "an edit in the new folder", names("dist"))

	move(t, dist, elsewhere)
	put(t, dist, "page.html")
	listAll(t, tree, root, "dist")
	settle(tree)
	put(t, elsewhere, "page.html")
	put(t, root, "page.html")
	if hints := hintsUntil(t, tree, "an edit beside it", names("")); len(hints.Folders) != 1 {
		t.Errorf("an edit in the folder that was moved out was reported as %+v", hints)
	}
	put(t, dist, "page.html")
	hintsUntil(t, tree, "an edit in the folder that took its place", names("dist"))
}

// Somebody serves a folder with more folders than Linux allows. Catches: Hyperclay Desktop takes every watch there is, so an editor or
// a build tool does not start; or two served folders take a share each; or a folder without a watch is said to have one; or it
// never gets one when others are gone.
func TestTreeBeyondTheLimit(t *testing.T) {
	root := t.TempDir()
	tree, said := openLinuxTree(t, root, 2)
	put(t, root, "a", "page.html")
	put(t, root, "b", "page.html")
	for range 2 {
		if !tree.Listing("a") || tree.Listing("b") {
			t.Fatal("of three folders not exactly the first two get reports")
		}
	}
	if len(said.lines) != 1 || !strings.Contains(said.lines[0], "fs.inotify.max_user_watches") {
		t.Errorf("the log says %q, want the name of the setting once", said.lines)
	}
	tree.Forget("a")
	if !tree.Listing("b") {
		t.Error("a watch is free again and the folder that needs one does not get it")
	}
	if now := watched(t, tree); now != 2 {
		t.Errorf("there are %d watches, want 2", now)
	}

	other := t.TempDir()
	second, err := watchLinux(other, TreeOptions{Logf: said.add}, 2)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(second.Close)
	if second.Listing("") {
		t.Error("a second served folder takes watches of its own beyond the limit for both")
	}
	tree.Close()
	if !second.Listing("") {
		t.Error("the first served folder is closed and its watches are not free")
	}
	setting, err := os.ReadFile("/proc/sys/fs/inotify/max_user_watches")
	if err != nil {
		t.Fatal(err)
	}
	if limit, _ := strconv.Atoi(strings.TrimSpace(string(setting))); linuxShare() != limit/4 {
		t.Errorf("Hyperclay Desktop takes %d of %d watches, want a quarter", linuxShare(), limit)
	}
}

// Catches: Linux drops events when too many wait, and the folders they were about are looked at up to an hour later.
func TestTreeThatLostReports(t *testing.T) {
	limit, err := os.ReadFile("/proc/sys/fs/inotify/max_queued_events")
	if err != nil {
		t.Fatal(err)
	}
	most, err := strconv.Atoi(strings.TrimSpace(string(limit)))
	if err != nil {
		t.Fatal(err)
	}
	root := t.TempDir()
	tree, _ := openLinuxTree(t, root, math.MaxInt)
	system := tree.system.(*linuxTree)
	system.mu.Lock()
	for i := range 2 * most {
		name := filepath.Join(root, strconv.Itoa(i%100))
		if err := os.WriteFile(name, nil, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	system.mu.Unlock()
	hintsUntil(t, tree, "more events than Linux keeps", everything)
}

// Somebody renames the folder their sites are in. Catches: the served folder goes along without an event of its own, so the
// dashboard shows files that are not there any more for up to an hour.
func TestTreeWhoseFolderIsRenamed(t *testing.T) {
	base := t.TempDir()
	root := filepath.Join(base, "Work", "site")
	put(t, root, "page.html")
	tree, _ := openLinuxTree(t, root, math.MaxInt)
	for _, name := range []string{"Work/site", "Work"} {
		settle(tree)
		move(t, filepath.Join(base, name), filepath.Join(base, name+" old"))
		hintsUntil(t, tree, name+" was renamed", names(""))
		move(t, filepath.Join(base, name+" old"), filepath.Join(base, name))
		hintsUntil(t, tree, name+" has its name back", names(""))
	}
}

// Catches: a folder on a server or a cloud drive is trusted to report what others do there, so their edits show up to an hour
// late. /dev is on a disk that reports, and /dev/pts in it is on one that is not known to.
func TestTreeOnADiskThatIsNotHeard(t *testing.T) {
	if _, err := watchLinux("/proc/self", TreeOptions{}, math.MaxInt); !errors.Is(err, ErrNoReports) {
		t.Errorf("/proc is taken for a disk that reports: %v", err)
	}
	tree, err := watchLinux("/dev", TreeOptions{Skip: func(string) bool { return true }}, math.MaxInt)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(tree.Close)
	if !tree.Listing("") || tree.Listing("pts") {
		t.Error("/dev reports nothing, or /dev/pts on another disk does")
	}
	if now := watched(t, tree); now != 1 {
		t.Errorf("there are %d watches, want the one on /dev", now)
	}
}

// A drive or a server is mounted where a served folder is, or in it, and unmounted again. Catches: nobody looks at what is there
// now, because inotify is silent about it; or a watch keeps the drive busy.
func TestTreeWithADrive(t *testing.T) {
	root := filepath.Join(t.TempDir(), "my site")
	put(t, root, "area", "page.html")
	drive := func(at string) {
		if out, err := exec.Command("mount", "-t", "tmpfs", "drive", at).CombinedOutput(); err != nil {
			t.Skipf("only root can mount: %v %s", err, out)
		}
		t.Cleanup(func() { _ = exec.Command("umount", at).Run() })
	}
	tree, _ := openLinuxTree(t, root, math.MaxInt)
	for _, at := range []string{filepath.Join(root, "area"), root, filepath.Dir(root)} {
		settle(tree)
		drive(at)
		hintsUntil(t, tree, "a drive at "+at, everything)
		if at != filepath.Dir(root) {
			put(t, at, "deep", "page.html")
			listAll(t, tree, root, "")
		}
		if out, err := exec.Command("umount", at).CombinedOutput(); err != nil {
			t.Fatalf("the drive at %s cannot be unmounted: %v %s", at, err, out)
		}
		hintsUntil(t, tree, "no drive at "+at, everything)
	}
}
