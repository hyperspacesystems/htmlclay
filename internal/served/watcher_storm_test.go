package served

import (
	"fmt"
	"io/fs"
	"maps"
	"math/rand/v2"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/panphora/htmlclay/internal/filewatch"
)

// watchStorm makes random changes in one folder.
type watchStorm struct {
	random *rand.Rand
	base   string
	disk   map[string]watchEntry
}

var stormNames = []string{"index.html", "Index.html", "notes.html", "style.css", "caf\u00e9", "cafe\u0301", "a", "b", "c", "node_modules", ".hidden"}

func (s *watchStorm) pick() string {
	rel := ""
	for range s.random.IntN(4) + 1 {
		rel = childOf(rel, stormNames[s.random.IntN(len(stormNames))])
	}
	return rel
}

func (s *watchStorm) change() {
	a, b := s.pick(), s.pick()
	at := func(rel string) string { return filepath.Join(s.base, filepath.FromSlash(rel)) }
	text := func() []byte { return []byte(fmt.Sprint(s.random.Uint64()))[:s.random.IntN(12)] }
	switch s.random.IntN(12) {
	case 0, 1, 2:
		_ = os.WriteFile(at(a), text(), 0o644)
	case 3:
		_ = os.WriteFile(at(a)+".tmp", text(), 0o644)
		_ = os.Rename(at(a)+".tmp", at(a))
	case 4, 5:
		_ = os.MkdirAll(at(a), 0o755)
	case 6:
		_ = os.RemoveAll(at(a))
	case 7, 8:
		_ = os.Rename(at(a), at(b))
	case 9:
		_ = os.Rename(at(a), at(a)+".old")
		_ = os.Rename(at(b), at(a))
		_ = os.RemoveAll(at(a) + ".old")
	case 10:
		_ = os.MkdirAll(at(a+"/x/y"), 0o755)
		_ = os.WriteFile(at(a+"/x/y/deep.html"), text(), 0o644)
	case 11:
		_ = os.Symlink("index.html", at(a))
	}
}

// reports names the folders a name changed in since the last call, as a system reports them: a folder that was moved or
// made shows up in its parent, and nothing is said about what is in it.
func (s *watchStorm) reports(t *testing.T) map[string]bool {
	before, after := s.disk, stormDisk(t, s.base)
	s.disk = after
	folders := map[string]bool{}
	same := func(rel string) bool {
		was, is := before[rel], after[rel]
		if was.kind == watchDir && is.kind == watchDir {
			return was.id == is.id && !was.moved(is)
		}
		return was == is
	}
	note := func(rel string) {
		dir := parentOf(rel)
		if !same(rel) && (dir == "" || before[dir].kind == watchDir && before[dir].id == after[dir].id) {
			folders[dir] = false
		}
	}
	for rel := range before {
		note(rel)
	}
	for rel := range after {
		note(rel)
	}
	return folders
}

func stormDisk(t *testing.T, base string) map[string]watchEntry {
	t.Helper()
	disk := map[string]watchEntry{}
	err := filepath.WalkDir(base, func(path string, entry fs.DirEntry, err error) error {
		if err != nil || path == base {
			return err
		}
		rel, _ := filepath.Rel(base, path)
		rel = filepath.ToSlash(rel)
		if watcherIgnored(rel) {
			if entry.IsDir() {
				return fs.SkipDir
			}
			return nil
		}
		disk[rel], err = lookAt(path)
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	return disk
}

// stormReplay follows the published frames from the folder's first state and fails on one that makes no sense where it
// stands: a name added twice or before its folder, or changed or removed when it is not there.
func stormReplay(t *testing.T, ring *eventRing, names map[string]watchKind) {
	t.Helper()
	for i, frame := range eventFrames(t, ring) {
		event, rel := frame["event"].(string), frame["rel"].(string)
		kind, there := names[rel]
		switch event {
		case "add", "addDir":
			if parent := parentOf(rel); there || parent != "" && names[parent] != watchDir {
				t.Fatalf("frame %d is %s %s; already there: %v, its folder: %v", i, event, rel, there, names[parent])
			}
			names[rel] = watchFile
			if event == "addDir" {
				names[rel] = watchDir
			}
		case "change":
			if kind != watchFile {
				t.Fatalf("frame %d changes %s, which is %v", i, rel, kind)
			}
		default:
			if parent := parentOf(rel); !there || (kind == watchDir) != (event == "unlinkDir") || parent != "" && names[parent] != watchDir {
				t.Fatalf("frame %d is %s %s, which is %v", i, event, rel, kind)
			}
			delete(names, rel)
		}
	}
}

// Catches: any order of edits, renames, swaps and removals after which the watcher believes something else than the disk
// says, or tells its listeners something else than it believes. The clock is the test's own, so nothing waits.
func TestWatcherStorm(t *testing.T) {
	for _, mode := range []struct {
		name     string
		reported bool
		lost     float64
		system   bool
	}{{name: "full checks"}, {name: "reports", reported: true}, {name: "reports, a third of them lost", reported: true, lost: 0.33}, {name: "reports from the system", system: true}} {
		t.Run(mode.name, func(t *testing.T) {
			for seed := range uint64(20) {
				storm := &watchStorm{random: rand.New(rand.NewPCG(seed, 7)), base: filepath.Join(t.TempDir(), "root")}
				if err := os.Mkdir(storm.base, 0o755); err != nil {
					t.Fatal(err)
				}
				for range 60 {
					storm.change()
				}
				ring := newEventRing()
				watcher := newRootWatcher("root-a", storm.base, ring, nil)
				asked := &testTreeSource{}
				asked.listing = func(rel string) bool {
					folder, err := lookAt(watcher.path(rel))
					return err == nil && folder.kind == watchDir
				}
				watcher.source = asked
				if mode.system {
					watcher.source = nil
					watcher.useReports("")
				}
				watcher.learn()
				if mode.system && watcher.source == nil {
					t.Skip("this system reports nothing yet")
				}
				storm.reports(t)
				names := map[string]watchKind{}
				for rel, entry := range storm.disk {
					names[rel] = entry.kind
				}
				closePages := watcher.watchPages([]string{"index.html", "a/index.html", "a/b/notes.html"})

				now := time.Now()
				look := func(after time.Duration, lost bool) {
					now = now.Add(after)
					watcher.fullAt = now
					if mode.system {
						watcher.fullAt = now.Add(time.Hour)
						watcher.takeHints(watcher.source.Take())
					}
					if mode.reported {
						watcher.fullAt = now.Add(time.Hour)
						folders := storm.reports(t)
						for _, dir := range slices.Sorted(maps.Keys(folders)) {
							if storm.random.Float64() < mode.lost {
								delete(folders, dir)
							}
						}
						watcher.takeHints(filewatch.Hints{Folders: folders, All: lost})
					}
					turnAt(watcher, now)
				}
				var tree watchTree
				listedAt := storm.random.IntN(120)
				for step := range 120 {
					if step == listedAt {
						tree = watcher.tree()
					}
					for range storm.random.IntN(4) {
						storm.change()
					}
					look(time.Duration(storm.random.IntN(700))*time.Millisecond, false)
				}
				closePages()
				settle := func() {
					for quiet := mode.system; quiet; {
						select {
						case <-watcher.source.Wake():
							look(0, false)
						case <-time.After(300 * time.Millisecond):
							quiet = false
						}
					}
					for i, after := range []time.Duration{0, watchStability, watchStability, watchEmptied, watchStability} {
						look(after, mode.lost > 0 && i == 0)
					}
				}
				settle()
				agree := func(when string) map[string]watchEntry {
					t.Helper()
					disk, index := stormDisk(t, storm.base), map[string]watchEntry{}
					for dir, f := range watcher.folders {
						for name, entry := range f.kids {
							index[childOf(dir, name)] = entry
						}
					}
					for rel, entry := range disk {
						if known := index[rel]; !known.same(entry) {
							t.Fatalf("seed %d, %s: %s is %+v on disk and %+v in the index", seed, when, rel, entry, known)
						}
					}
					if len(index) != len(disk) {
						t.Fatalf("seed %d, %s: %d names on disk and %d in the index", seed, when, len(disk), len(index))
					}
					return index
				}
				agree("after the storm")
				// Every folder that is left has to have kept its reports. The new page has each of them looked at again, which
				// would hide what the storm left wrong.
				for rel := range watcher.folders {
					if err := os.WriteFile(filepath.Join(watcher.path(rel), "last.html"), []byte("last"), 0o644); err != nil {
						t.Fatal(err)
					}
				}
				settle()
				watcher.hangUp()
				if want, known := slices.Sorted(maps.Keys(asked.watched)), slices.Sorted(maps.Keys(watcher.folders)); !mode.system && !slices.Equal(want, known) {
					t.Fatalf("seed %d: the watcher wants reports about %q and knows %q", seed, want, known)
				}

				index := agree("after one more page in each folder")
				stormReplay(t, ring, names)
				checkStormList(t, seed, ring, tree, storm.base)
				told := map[string]watchKind{}
				for rel, entry := range index {
					told[rel] = entry.kind
				}
				if !maps.Equal(told, names) {
					t.Fatalf("seed %d: the frames add up to %d names, the index holds %d", seed, len(names), len(told))
				}
			}
		})
	}
}
