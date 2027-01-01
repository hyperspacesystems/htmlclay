package served

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"golang.org/x/sys/windows"

	"github.com/panphora/htmlclay/internal/platform"
	"github.com/panphora/htmlclay/internal/served/assets"
)

// Somebody has a page open and renames, moves or deletes its folder or one above it. Catches: Windows refuses because Hyperclay
// Desktop holds something below that folder open; and after the return Hyperclay Desktop does not see what was edited meanwhile, or
// what is edited from then on.
func TestServedFolderCanBeRenamed(t *testing.T) {
	top := filepath.Join(t.TempDir(), "My web pages")
	dir := filepath.Join(top, "Site of the month", "Home page")
	edits := 0
	both := []string{"page.html", "closed.html"}
	// An edit in an open page leads to a look at its folder, so only an edit in the other one needs a report.
	closed := both[1:]
	edit := func(dir string, names []string) {
		t.Helper()
		edits++
		for _, name := range names {
			watcherWrite(t, dir, name, fmt.Sprintf("<p>edit %0*d</p>", edits, edits))
		}
	}
	edit(dir, both)
	var gone atomic.Int32
	host := NewHost(Options{
		Assets:          assets.ProductFS(),
		CompileTailwind: func(string) (string, error) { return "", nil },
		InternalDir:     t.TempDir(),
		Logf: func(format string, args ...any) {
			if strings.Contains(format, "the folder is gone") {
				gone.Add(1)
			}
		},
	})
	t.Cleanup(host.Close)
	handler, err := host.AddRoot(RootSpec{ID: "a", Path: dir, PublicHost: "a.htmlclay.localhost:1212"})
	if err != nil {
		t.Fatal(err)
	}
	control := handler.(*rootServer).control
	host.Start()
	if control.watcher.source == nil {
		t.Fatal("nothing reports changes in this folder")
	}
	defer control.watcher.watchPages([]string{"page.html"})()

	until := func(what string, done func() bool) {
		t.Helper()
		for deadline := time.Now().Add(15 * time.Second); !done(); time.Sleep(20 * time.Millisecond) {
			if time.Now().After(deadline) {
				t.Fatalf("not in 15 seconds: %s", what)
			}
		}
	}
	reported := func(what string, names []string, act func()) {
		t.Helper()
		before := len(watcherHeard(t, control.events))
		act()
		until(what, func() bool {
			heard := watcherHeard(t, control.events)
			heard = heard[min(before, len(heard)):]
			return !slices.ContainsFunc(names, func(name string) bool { return !slices.Contains(heard, "change "+name) })
		})
	}
	ren := func(path, name string) error {
		out, err := exec.Command("cmd", "/c", "ren", path, name).CombinedOutput()
		if err == nil && len(out) > 0 {
			return fmt.Errorf("%s", out)
		}
		return err
	}
	for _, test := range []struct {
		name, folder, aside string
		rename              func(t *testing.T, from, to string) error
	}{
		{"the served folder", dir, "other name", renameSoon},
		{"the folder above", filepath.Dir(dir), "other name", renameSoon},
		{"two folders above", top, "other name", renameSoon},
		{"the served folder, moved", dir, "../../moved", renameSoon},
		{"the folder above, by another program", filepath.Dir(dir), "other name", func(t *testing.T, from, to string) error { return ren(from, filepath.Base(to)) }},
	} {
		aside := filepath.Join(filepath.Dir(test.folder), test.aside)
		before := gone.Load()
		if err := test.rename(t, test.folder, aside); err != nil {
			t.Fatalf("%s: %v", test.name, err)
		}
		until(test.name+" went and Hyperclay Desktop does not know", func() bool { return gone.Load() > before })
		edit(filepath.Join(aside, strings.TrimPrefix(dir, test.folder)), both)
		reported(test.name+" is back with an edit", both, func() {
			if err := test.rename(t, aside, test.folder); err != nil {
				t.Fatalf("%s, back: %v", test.name, err)
			}
		})
		reported("an edit after "+test.name+" came back", closed, func() { edit(dir, closed) })
	}

	for _, folder := range []string{dir, filepath.Dir(dir)} {
		if err := ren(folder, strings.ToUpper(filepath.Base(folder))); err != nil {
			t.Fatalf("other letter case: %v", err)
		}
		reported("an edit after "+folder+" was given capitals", both, func() { edit(dir, both) })
		reported("a second one, which no check after the rename can find", closed, func() { edit(dir, closed) })
	}

	before := gone.Load()
	if err := os.RemoveAll(top); err != nil {
		t.Fatalf("delete: %v", err)
	}
	until("the folder was deleted and Hyperclay Desktop does not know", func() bool { return gone.Load() > before })
	reported("the folder was made again", both, func() { edit(dir, both) })
	for _, heard := range watcherHeard(t, control.events) {
		if strings.HasPrefix(heard, "unlink") {
			t.Errorf("a folder that went was reported as %s", heard)
		}
	}
}

// Somebody renames a folder at the moment Hyperclay Desktop looks at something in it. Catches: Windows refuses, although it can wait
// for the look to end.
func TestFolderIsRenamedDuringALook(t *testing.T) {
	top := filepath.Join(t.TempDir(), "top")
	watcherWrite(t, top, "site/page.html", "<p>one</p>")
	for _, test := range []struct {
		looked, renamed string
		access          uint32
	}{
		{"site", "site", windows.FILE_LIST_DIRECTORY},
		{"site", "", windows.FILE_LIST_DIRECTORY},
		{"site/page.html", "site/page.html", windows.FILE_READ_ATTRIBUTES},
		{"site/page.html", "", windows.FILE_READ_ATTRIBUTES},
		{"site/page.html", "", windows.GENERIC_READ},
	} {
		l, err := beginLook(filepath.Join(top, test.looked), test.access, 0)
		if err != nil {
			t.Fatal(err)
		}
		renamed := make(chan error, 1)
		go func() {
			folder := filepath.Join(top, test.renamed)
			err := os.Rename(folder, folder+" 2")
			renamed <- errors.Join(err, os.Rename(folder+" 2", folder))
		}()
		time.Sleep(300 * time.Millisecond)
		l.end()
		if err := <-renamed; err != nil {
			t.Errorf("during a look at %s: %v", test.looked, err)
		}
	}
	served, err := platform.OpenShared(filepath.Join(top, "site"))
	if err != nil {
		t.Fatal(err)
	}
	defer served.Close()
	if err := os.Rename(filepath.Join(top, "site"), filepath.Join(top, "site 2")); err != nil {
		t.Error(err)
	}
}

// Catches: a listing misses names when a folder has more than fit in one answer, or takes an online-only page for a link, a
// junction for a folder, or one name's size, time or number for another's, so a page that nobody touched is reported.
func TestListingAgreesWithALook(t *testing.T) {
	dir := filepath.Join(t.TempDir(), strings.Repeat("a long name ", 16)+"!", "site")
	for _, name := range []string{"page.html", "caf\u00e9.html", "\U0001f600.html", "a page with a very long name that no old program could open.html", "locked.html", "online.html", "empty.css", "area/page.html", "other/page.html"} {
		watcherWrite(t, dir, name, strings.Repeat("x", len(name)%7*100))
	}
	for i := range 1500 {
		watcherWrite(t, dir, fmt.Sprintf("picture %d.png", i), "x")
	}
	online, _ := windows.UTF16PtrFromString(filepath.Join(dir, "online.html"))
	if err := windows.SetFileAttributes(online, windows.FILE_ATTRIBUTE_OFFLINE); err != nil {
		t.Fatal(err)
	}
	junction := filepath.Join(t.TempDir(), "junction")
	if out, err := exec.Command("cmd", "/c", "mklink", "/J", junction, t.TempDir()).CombinedOutput(); err != nil {
		t.Fatalf("mklink: %v %s", err, out)
	}
	if err := os.Rename(junction, filepath.Join(dir, "junction")); err != nil {
		t.Fatal(err)
	}
	locked, err := windows.UTF16PtrFromString(filepath.Join(dir, "locked.html"))
	if err != nil {
		t.Fatal(err)
	}
	lock, err := windows.CreateFile(locked, windows.GENERIC_READ|windows.GENERIC_WRITE, 0, nil, windows.OPEN_EXISTING, 0, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer windows.CloseHandle(lock)

	listed, err := listFolder(dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(listed) != 1500+10 {
		t.Errorf("%d names, want %d", len(listed), 1510)
	}
	for _, name := range listed {
		seen, err := lookAt(filepath.Join(dir, name.name))
		if err != nil || seen.kind == watchNothing || seen != name.watchEntry && !(seen.kind == watchDir && seen.id == name.id) {
			t.Fatalf("%s is listed as %+v and is %+v, %v", name.name, name.watchEntry, seen, err)
		}
		if remote, link, folder := name.name == "online.html", name.name == "junction", name.name == "area" || name.name == "other"; name.remote != remote || name.link != link || (name.kind == watchDir) != folder {
			t.Errorf("%s: online only %v, link %v, kind %v", name.name, name.remote, name.link, name.kind)
		}
	}
	for _, missing := range []string{"nothing", "page.html", "page.html/nothing"} {
		if _, err := listFolder(filepath.Join(dir, missing)); !nothingThere(err) {
			t.Errorf("the listing of %s: %v", missing, err)
		}
		if seen, err := lookAt(filepath.Join(dir, missing)); err != nil || seen.kind != watchNothing && missing != "page.html" {
			t.Errorf("a look at %s: %+v, %v", missing, seen, err)
		}
	}
}

// Catches: a long page is judged by its first part, or an empty one is taken for one that cannot be read.
func TestPageIsReadWhole(t *testing.T) {
	path := filepath.Join(t.TempDir(), "page.html")
	for _, size := range []int{0, 1, 64 << 10, 200_001} {
		page := strings.Repeat("0123456789", size/10+1)[:size]
		watcherWrite(t, filepath.Dir(path), "page.html", page)
		if stored, err := readPage(path); err != nil || string(stored) != page {
			t.Errorf("a page of %d bytes is read as %d bytes, %v", size, len(stored), err)
		}
	}
	if _, err := readPage(path + " 2"); !nothingThere(err) {
		t.Errorf("a page that is not there: %v", err)
	}
}

// An old program opens a page through the short names of its folders, and that is how Windows reports the save. Catches: the
// watcher does not know those names, so the edit waits for the next full check.
func TestReportWithShortNames(t *testing.T) {
	site := controlTestRoot(t, "root-a")
	watcherWrite(t, site.baseDir, "Pictures of the summer/All of them/page.html", "<p>one</p>")
	watcherWrite(t, site.baseDir, "Pictures of the winter/All of them/page.html", "<p>one</p>")
	watcher := site.watcher
	watcher.useReports("")
	watcher.start()
	defer watcher.stop()
	if watcher.source == nil {
		t.Fatal("nothing reports changes in this folder")
	}
	long, _ := windows.UTF16PtrFromString(filepath.Join(site.baseDir, "Pictures of the winter", "All of them"))
	name := make([]uint16, windows.MAX_LONG_PATH)
	if _, err := windows.GetShortPathName(long, &name[0], uint32(len(name))); err != nil {
		t.Fatal(err)
	}
	short := windows.UTF16ToString(name)
	if !strings.Contains(filepath.Base(short), "~") {
		t.Skip("this drive has no short names")
	}
	watcherWrite(t, short, "page.html", "<p>two!</p>")
	want := "Pictures of the winter/All of them/page.html"
	for deadline := time.Now().Add(10 * time.Second); !hostRingHas(t, site.events, want, "change"); time.Sleep(20 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatalf("an edit through %s was not reported", short)
		}
	}
}
