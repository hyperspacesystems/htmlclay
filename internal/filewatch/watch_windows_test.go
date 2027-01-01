package filewatch

import (
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
)

// Somebody installed a page as an app and later renames a folder above it. Catches: Windows refuses, because Hyperclay Desktop holds
// the page's folder open; or the page is not watched any more when the folder has its old name again.
func TestFolderAboveAnInstalledAppIsRenamed(t *testing.T) {
	top := filepath.Join(canonicalWatchPath(t.TempDir()), "top")
	page := filepath.Join(top, "site", "app.html")
	put(t, page)
	w, err := Watch(page)
	if err != nil {
		t.Fatal(err)
	}
	defer w.Close()
	if w.plat.tree == nil {
		t.Fatal("nothing reports changes in the page's folder")
	}
	move(t, top, top+" 2")
	if ev := waitEvent(t, w); ev.Kind != Missing {
		t.Fatalf("the folder went and that was told as %+v", ev)
	}
	move(t, top+" 2", top)
	if ev := waitEvent(t, w); ev.Kind != Changed {
		t.Fatalf("the folder came back and that was told as %+v", ev)
	}
	put(t, page)
	if ev := waitEvent(t, w); ev.Kind != Changed {
		t.Fatalf("an edit after that was told as %+v", ev)
	}
}

// Catches: an installed page on a drive that can be ejected is not watched at all, because nothing reports changes there.
func TestInstalledAppWithoutReports(t *testing.T) {
	real, junction := t.TempDir(), filepath.Join(t.TempDir(), "junction")
	put(t, real, "app.html")
	if out, err := exec.Command("cmd", "/c", "mklink", "/J", junction, real).CombinedOutput(); err != nil {
		t.Fatalf("mklink: %v %s", err, out)
	}
	w, err := Watch(filepath.Join(junction, "app.html"))
	if err != nil {
		t.Fatal(err)
	}
	defer w.Close()
	if w.plat.tree != nil {
		t.Fatal("something reports changes behind a junction")
	}
	put(t, real, "app.html")
	if ev := waitEvent(t, w); ev.Kind != Changed {
		t.Fatalf("an edit was told as %+v", ev)
	}
	move(t, filepath.Join(real, "app.html"), filepath.Join(real, "new name.html"))
	if ev := waitEvent(t, w); ev.Kind != Moved || filepath.Base(ev.Path) != "new name.html" {
		t.Fatalf("a new name was told as %+v", ev)
	}
}

// Catches: an app whose page was deleted moves to another page, because its disk gives every file the same number; or it
// moves to one of two names of the same file.
func TestDeletedAppStaysWhereItWas(t *testing.T) {
	dir := canonicalWatchPath(t.TempDir())
	put(t, dir, "app.html")
	put(t, dir, "other.html")
	w := &Watcher{stopCh: make(chan struct{})}
	app, other := filepath.Join(dir, "app.html"), filepath.Join(dir, "other.html")
	was := stampOf(app)
	if !was.file.known() || was.file == stampOf(other).file {
		t.Fatalf("the numbers are %+v and %+v", was.file, stampOf(other).file)
	}
	for _, number := range [][2]uint64{{}, {math.MaxUint64}, {math.MaxUint64, math.MaxUint64}} {
		if (fileID{disk: was.file.disk, number: number}).known() {
			t.Errorf("%x counts as a file's number", number)
		}
	}
	if name, _ := w.renamedTo(filepath.Join(dir, "gone.html"), was); name != app {
		t.Errorf("the page has a new name and is followed to %q", name)
	}
	if err := os.Link(app, filepath.Join(dir, "second name.html")); err != nil {
		t.Fatal(err)
	}
	if name, _ := w.renamedTo(filepath.Join(dir, "gone.html"), was); name != "" {
		t.Errorf("one of two names was followed: %s", name)
	}
}
