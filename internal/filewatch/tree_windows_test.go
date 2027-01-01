package filewatch

import (
	"errors"
	"fmt"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"golang.org/x/sys/windows"
)

func openTestTree(t *testing.T, root string) (*Tree, *treeLog) {
	t.Helper()
	said := &treeLog{}
	tree, err := WatchTree(root, TreeOptions{Skip: func(rel string) bool { return strings.HasPrefix(rel, "node_modules") }, Logf: said.add})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(tree.Close)
	return tree, said
}

// heard collects hints until enough of them came, or for the time a report takes when enough is nil.
func heard(t *testing.T, tree *Tree, what string, enough func(Hints) bool) Hints {
	t.Helper()
	all, wait := Hints{Folders: map[string]bool{}}, 10*time.Second
	if enough == nil {
		wait = 5 * driveRest
	}
	for late := time.After(wait); ; {
		select {
		case <-tree.Wake():
			hints := tree.Take()
			all.All = all.All || hints.All
			maps.Copy(all.Folders, hints.Folders)
		case <-late:
			if enough != nil {
				t.Fatalf("%s: no such report in %v, only %+v", what, wait, all)
			}
			return all
		}
		if enough != nil && enough(all) {
			return all
		}
	}
}

func shortPath(t *testing.T, path string) string {
	t.Helper()
	name, err := windows.UTF16PtrFromString(path)
	if err != nil {
		t.Fatal(err)
	}
	short := make([]uint16, windows.MAX_LONG_PATH)
	if _, err := windows.GetShortPathName(name, &short[0], uint32(len(short))); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(windows.UTF16ToString(short), "~") {
		t.Skip("this drive has no short names")
	}
	return windows.UTF16ToString(short)
}

// Somebody edits a page and a neighbour of the served folder changes too. Catches: a report leads to the wrong folder or to
// none because the program wrote through capitals or through short names; the bytes of an online-only page that arrive go
// unnoticed; and what happens outside the served folder wakes Hyperclay Desktop.
func TestTreeNamesTheFolder(t *testing.T) {
	above := filepath.Join(t.TempDir(), "My web pages")
	root := filepath.Join(above, "The first site")
	put(t, root, "area", "page.html")
	put(t, above, "new area", "page.html")
	put(t, above, "The first site 2", "page.html")
	put(t, root, "node_modules", "lib", "index.js")
	for _, test := range []struct {
		name, folder string
		do           func()
	}{
		{"a page", "area", func() { put(t, root, "area", "page.html") }},
		{"a page at the top", "", func() { put(t, root, "index.html") }},
		{"through capitals", "area", func() { put(t, strings.ToUpper(root), "area", "page.html") }},
		{"through short names", "area", func() { put(t, shortPath(t, root), "area", "page.html") }},
		{"a page saved by rename", "area", func() {
			put(t, above, "saving")
			move(t, filepath.Join(above, "saving"), filepath.Join(root, "area", "page.html"))
		}},
		{"a folder moved in", "", func() { move(t, filepath.Join(above, "new area"), filepath.Join(root, "new area")) }},
		{"a new mark on a page", "area", func() {
			page, _ := windows.UTF16PtrFromString(filepath.Join(root, "area", "page.html"))
			if err := windows.SetFileAttributes(page, windows.FILE_ATTRIBUTE_OFFLINE); err != nil {
				t.Fatal(err)
			}
		}},
	} {
		t.Run(test.name, func(t *testing.T) {
			tree, _ := openTestTree(t, root)
			test.do()
			if hints := heard(t, tree, test.name, names(test.folder)); hints.All {
				t.Error("everything is looked at")
			}
		})
	}
	tree, _ := openTestTree(t, root)
	put(t, above, "The first site 2", "page.html")
	put(t, above, "The first", "page.html")
	put(t, root, "node_modules", "lib", "index.js")
	if hints := heard(t, tree, "", nil); hints.All || len(hints.Folders) > 0 {
		t.Errorf("a neighbour changed and an ignored folder did, and that led to %+v", hints)
	}
}

// Somebody renames the served folder or one above it, and later gives it its name back. Catches: Windows refuses the rename;
// nobody hears that the folder went or came back; and Windows gives the folder another short name on its return, so what is
// written through that one is missed.
func TestTreeWhoseFolderIsRenamed(t *testing.T) {
	top := filepath.Join(t.TempDir(), "My web pages")
	root := filepath.Join(top, "Site of the month", "Home page")
	put(t, root, "page.html")
	tree, _ := openTestTree(t, root)
	for _, folder := range []string{root, filepath.Dir(root), top} {
		aside := filepath.Join(filepath.Dir(folder), "aside")
		before := shortPath(t, folder)
		move(t, folder, aside)
		heard(t, tree, folder+" went", everything)
		put(t, folder+" in the way", "page.html")
		move(t, aside, folder)
		heard(t, tree, folder+" is back", everything)
		after := shortPath(t, folder)
		if before == after {
			t.Fatalf("%s kept its short name", folder)
		}
		put(t, after, strings.TrimPrefix(root, folder), "page.html")
		heard(t, tree, "an edit through a new short name of "+folder, names(""))
	}
	if err := os.RemoveAll(top); err != nil {
		t.Fatal(err)
	}
	heard(t, tree, "the folder was deleted", everything)
}

// A build elsewhere on the drive makes so many files that Windows cannot keep all reports. Catches: the edit that was among
// the lost ones waits for the next full check.
func TestTreeThatLostReports(t *testing.T) {
	root, elsewhere := t.TempDir(), t.TempDir()
	tree, _ := openTestTree(t, root)
	drive := tree.system.(*winTree).drive
	drive.mu.Lock()
	for i := range driveBuffer / 1000 {
		put(t, elsewhere, fmt.Sprintf("%0200d", i))
	}
	drive.mu.Unlock()
	heard(t, tree, "lost reports", everything)
	put(t, root, "area", "page.html")
	heard(t, tree, "an edit after the loss", names("area"))
}

// Catches: every served folder reads the whole drive for itself; one that is closed takes the reports of the others with it;
// and the drive stays open after the last one.
func TestTreesShareTheirDrive(t *testing.T) {
	one, other := t.TempDir(), t.TempDir()
	first, _ := openTestTree(t, one)
	second, _ := openTestTree(t, other)
	drive := first.system.(*winTree).drive
	if second.system.(*winTree).drive != drive || len(drives.open) != 1 {
		t.Fatalf("two folders on one drive opened %d", len(drives.open))
	}
	first.Close()
	put(t, other, "area", "page.html")
	heard(t, second, "an edit after the other folder was closed", names("area"))
	second.Close()
	if len(drives.open) != 0 || drive.handle != windows.InvalidHandle {
		t.Fatal("nobody watches a folder on the drive and it is still open")
	}
}

// Catches: a drive that stops reporting is relied on for ever, or never asked again; and nobody says so in the log.
func TestTreeWhoseDriveStopsReporting(t *testing.T) {
	defer func(was time.Duration) { driveRetry = was }(driveRetry)
	driveRetry = time.Second
	root := t.TempDir()
	tree, said := openTestTree(t, root)
	drive := tree.system.(*winTree).drive
	for tries := 0; tree.Live(); tries++ {
		if tries == 1000 {
			t.Fatal("a drive that reports nothing is relied on")
		}
		drive.mu.Lock()
		windows.CancelIoEx(drive.handle, nil)
		drive.mu.Unlock()
		time.Sleep(10 * time.Millisecond)
	}
	heard(t, tree, "the reports stopped", everything)
	heard(t, tree, "the reports are back", func(h Hints) bool { return h.All && tree.Live() })
	put(t, root, "area", "page.html")
	heard(t, tree, "an edit after that", names("area"))
	said.mu.Lock()
	defer said.mu.Unlock()
	if len(said.lines) != 2 {
		t.Errorf("the log says %q", said.lines)
	}
}

// Catches: a report about a folder that is reached through a junction or another drive letter never comes, and it is relied
// on; or Hyperclay Desktop keeps a drive open that somebody wants to eject. HTMLCLAY_OTHER_DRIVES names folders on such drives.
func TestFoldersWithoutReports(t *testing.T) {
	real := t.TempDir()
	put(t, real, "site", "page.html")
	junction := filepath.Join(t.TempDir(), "junction")
	if out, err := exec.Command("cmd", "/c", "mklink", "/J", junction, real).CombinedOutput(); err != nil {
		t.Fatalf("mklink: %v %s", err, out)
	}
	folders := append(filepath.SplitList(os.Getenv("HTMLCLAY_OTHER_DRIVES")), junction, filepath.Join(junction, "site"))
	if out, err := exec.Command("subst", "Q:", real).CombinedOutput(); err != nil {
		t.Logf("subst: %v %s", err, out)
	} else {
		defer exec.Command("subst", "Q:", "/D").Run()
		folders = append(folders, `Q:\site`, `Q:\`)
	}
	link := filepath.Join(t.TempDir(), "link")
	if err := os.Symlink(real, link); err != nil {
		t.Logf("only an administrator or a developer makes links: %v", err)
	} else {
		folders = append(folders, link, filepath.Join(link, "site"))
	}
	for _, folder := range folders {
		tree, err := WatchTree(folder, TreeOptions{Skip: func(string) bool { return false }, Logf: t.Logf})
		if tree != nil {
			tree.Close()
		}
		if !errors.Is(err, ErrNoReports) {
			t.Errorf("%s: %v", folder, err)
		}
		t.Logf("%s: %v", folder, err)
	}
	if len(drives.open) != 0 {
		t.Error("a drive is still open")
	}
}
