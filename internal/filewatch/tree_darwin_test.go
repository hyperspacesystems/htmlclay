//go:build darwin && cgo

package filewatch

import (
	"maps"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"golang.org/x/sys/unix"
)

// macStandIn is fseventsd as the test wants it: real reports, unless they are held back, and calls that can hang.
type macStandIn struct {
	mu sync.Mutex
	// deaf holds back the reports of the first so many streams.
	deaf    int
	opened  int
	open    int
	chirped int
	hang    chan struct{}
	number  func() uint64
	// say reports something as fseventsd, on the newest stream.
	say macReport
}

func (s *macStandIn) system() macSystem {
	return macSystem{
		open: func(folders []string, report macReport) (func(), error) {
			s.wait()
			s.mu.Lock()
			s.opened++
			s.open++
			mine := s.opened
			s.say = report
			s.mu.Unlock()
			stop, err := fsevents.open(folders, func(paths []string, flags []uint32) {
				s.mu.Lock()
				deaf := mine <= s.deaf
				if mine == 1 {
					for _, path := range paths {
						if strings.HasSuffix(path, "/canary/") {
							s.chirped++
						}
					}
				}
				s.mu.Unlock()
				if !deaf {
					report(paths, flags)
				}
			})
			return func() {
				s.wait()
				stop()
				s.mu.Lock()
				s.open--
				s.mu.Unlock()
			}, err
		},
		number: func() uint64 {
			s.wait()
			if s.number != nil {
				return s.number()
			}
			return fsevents.number()
		},
	}
}

func (s *macStandIn) wait() {
	s.mu.Lock()
	hang := s.hang
	s.mu.Unlock()
	if hang != nil {
		<-hang
	}
}

func (s *macStandIn) set(change func()) {
	s.mu.Lock()
	defer s.mu.Unlock()
	change()
}

func (s *macStandIn) counts() (opened, open, chirped int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.opened, s.open, s.chirped
}

// macPaceTest never tests the stream by itself. Each test shortens what it is about.
func macPaceTest() macPace {
	return macPace{first: time.Second, call: time.Second, silent: time.Hour, idle: time.Hour, doubt: 0,
		answer: []time.Duration{time.Second, time.Second}, retry: []time.Duration{50 * time.Millisecond}}
}

type treeLog struct {
	mu    sync.Mutex
	lines []string
}

func (l *treeLog) add(format string, _ ...any) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.lines = append(l.lines, format)
}

func openTestTree(t *testing.T, root string, pace macPace, system macSystem) (*Tree, *treeLog) {
	t.Helper()
	said := &treeLog{}
	tree, err := watchMac(root, TreeOptions{
		Canary: filepath.Join(t.TempDir(), "canary"),
		Skip:   func(rel string) bool { return strings.HasPrefix(rel, "node_modules") },
		Logf:   said.add,
	}, pace, system)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(tree.Close)
	return tree, said
}

// hintsUntil collects hints until they are enough.
func hintsUntil(t *testing.T, tree *Tree, what string, enough func(Hints) bool) Hints {
	t.Helper()
	all := Hints{Folders: map[string]bool{}}
	for late := time.After(10 * time.Second); ; {
		select {
		case <-tree.Wake():
			hints := tree.Take()
			all.All = all.All || hints.All
			maps.Copy(all.Folders, hints.Folders)
		case <-late:
			t.Fatalf("%s: no such report in 10 s, only %+v", what, all)
		}
		if enough(all) {
			return all
		}
	}
}

func names(rel string) func(Hints) bool {
	return func(h Hints) bool { _, named := h.Folders[rel]; return named }
}

func everything(h Hints) bool { return h.All }

// settle waits until the reports about what the test did so far have come.
func settle(tree *Tree) {
	for {
		select {
		case <-tree.Wake():
			tree.Take()
		case <-time.After(300 * time.Millisecond):
			return
		}
	}
}

func put(t *testing.T, parts ...string) {
	t.Helper()
	path := filepath.Join(parts...)
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(time.Now().String()), 0o644); err != nil {
		t.Fatal(err)
	}
}

func move(t *testing.T, from, to string) {
	t.Helper()
	if err := os.Rename(from, to); err != nil {
		t.Fatal(err)
	}
}

// Somebody serves a folder through a link, or typed its name in small letters. Catches: reports name the real folder, so
// none of them fits, and every edit leads to a full check or to nothing; and work in node_modules wakes the watcher.
func TestTreeNamesTheFolder(t *testing.T) {
	base := t.TempDir()
	root := filepath.Join(base, "My Site")
	put(t, root, "area", "page.html")
	put(t, root, "node_modules", "x.js")
	link := filepath.Join(base, "link")
	if err := os.Symlink(filepath.Join(base, "my site"), link); err != nil {
		t.Fatal(err)
	}
	tree, _ := openTestTree(t, link, macPaceTest(), fsevents)
	settle(tree)

	put(t, root, "node_modules", "x.js")
	time.Sleep(300 * time.Millisecond)
	if len(tree.Wake()) != 0 {
		t.Error("a change in an ignored folder wakes the watcher")
	}
	put(t, root, "area", "page.html")
	hints := hintsUntil(t, tree, "a page was written", names("area"))
	put(t, root, "area", ".page.tmp")
	move(t, filepath.Join(root, "area", ".page.tmp"), filepath.Join(root, "area", "page.html"))
	renamed := hintsUntil(t, tree, "a page was saved by rename", names("area"))
	for _, hints := range []Hints{hints, renamed} {
		if want := map[string]bool{"area": false}; hints.All || !maps.Equal(hints.Folders, want) {
			t.Errorf("one edit was reported as %+v, want %v", hints, want)
		}
	}
	put(t, root, "new", "deeper", "page.html")
	hintsUntil(t, tree, "a new folder", names(""))
}

// Catches: after the served folder was away and back, as on a drive that is plugged in again, or was renamed only in letter
// case, no edit in it is reported any more. macOS sends nothing for the second one until a new stream is opened.
func TestTreeWhoseFolderIsRenamed(t *testing.T) {
	base := t.TempDir()
	root := filepath.Join(base, "Site")
	put(t, root, "area", "page.html")
	mac := &macStandIn{}
	tree, _ := openTestTree(t, root, macPaceTest(), mac.system())
	settle(tree)
	for i, other := range []string{"elsewhere", "site"} {
		move(t, root, filepath.Join(base, other))
		hintsUntil(t, tree, "renamed to "+other, everything)
		settle(tree)
		if other == "elsewhere" {
			move(t, filepath.Join(base, other), root)
			hintsUntil(t, tree, "put back", everything)
			settle(tree)
		}
		put(t, root, "area", "page.html")
		hintsUntil(t, tree, "an edit after "+other, names("area"))
		if opened, _, _ := mac.counts(); opened != i+2 {
			t.Errorf("after %s there were %d streams, want %d: a stream from before the move is relied on", other, opened, i+2)
		}
	}
}

// fseventsd stops reporting without an error, as in December 2026. Catches: nobody notices, or the edits made meanwhile are
// not looked for, or the folder is not checked at intervals while no stream works, or it still is when one does again.
func TestTreeThatFallsSilent(t *testing.T) {
	root := t.TempDir()
	mac := &macStandIn{}
	pace := macPaceTest()
	pace.silent = 200 * time.Millisecond
	pace.answer = []time.Duration{150 * time.Millisecond, 150 * time.Millisecond}
	tree, said := openTestTree(t, root, pace, mac.system())
	settle(tree)

	mac.set(func() { mac.deaf = 1 })
	put(t, root, "page.html")
	hintsUntil(t, tree, "the first stream is silent", everything)
	if opened, open, _ := mac.counts(); opened != 2 || open != 1 || !tree.Live() {
		t.Fatalf("%d streams were opened and %d are open, reports can be used: %v; want 2, 1 and true", opened, open, tree.Live())
	}
	settle(tree)
	put(t, root, "area", "page.html")
	hintsUntil(t, tree, "an edit on the new stream", names(""))

	mac.set(func() { mac.deaf = 1 << 30 })
	put(t, root, "page.html")
	hintsUntil(t, tree, "every stream is silent", everything)
	if tree.Live() {
		t.Fatal("no stream reports anything and the folder is not checked at intervals")
	}
	mac.set(func() { mac.deaf = 0 })
	hintsUntil(t, tree, "a stream works again", everything)
	if !tree.Live() {
		t.Fatal("a stream reports again and the folder is still checked at intervals")
	}
	said.mu.Lock()
	defer said.mu.Unlock()
	want := []string{"%v; opening a new stream", "the new stream reports", "%v; opening a new stream", "%v; checking at intervals until reports are back", "reports are back"}
	if !slices.Equal(said.lines, want) {
		t.Fatalf("the log says %q, want %q", said.lines, want)
	}
}

// Catches: a look finds what no report named, and the source waits for its minute of silence before it tests itself.
func TestTreeInDoubt(t *testing.T) {
	root := t.TempDir()
	mac := &macStandIn{}
	pace := macPaceTest()
	pace.doubt = 300 * time.Millisecond
	pace.answer = []time.Duration{400 * time.Millisecond, 400 * time.Millisecond}
	tree, _ := openTestTree(t, root, pace, mac.system())
	settle(tree)
	put(t, root, "page.html")
	hintsUntil(t, tree, "an edit", names(""))
	tree.Doubt()
	time.Sleep(100 * time.Millisecond)
	if _, _, chirped := mac.counts(); chirped != 0 {
		t.Error("the stream had just reported something and was tested all the same")
	}
	time.Sleep(pace.doubt)
	mac.set(func() { mac.deaf = 1 })
	tree.Doubt()
	hintsUntil(t, tree, "the stream is deaf", everything)
	settle(tree)
	time.Sleep(pace.doubt)
	tree.Doubt()
	time.Sleep(time.Second)
	if opened, _, _ := mac.counts(); opened != 2 || !tree.Live() {
		t.Fatalf("%d streams were opened, want 2: a stream that works was replaced", opened)
	}
	if hints := tree.Take(); hints.All || len(hints.Folders) != 0 {
		t.Fatalf("a test of the stream had folders looked at: %+v", hints)
	}
}

// A big checkout makes more changes than fseventsd passes on, and it says so. Catches: that is taken for a report about one
// folder, so what was lost waits for the next full check.
func TestTreeThatLostReports(t *testing.T) {
	root := t.TempDir()
	mac := &macStandIn{}
	tree, _ := openTestTree(t, root, macPaceTest(), mac.system())
	settle(tree)
	real, err := diskPath(root)
	if err != nil {
		t.Fatal(err)
	}
	const everythingBelow, daemonLost, systemLost, numbersWrapped = 0x1, 0x2, 0x4, 0x8
	for _, said := range []struct {
		path string
		flag uint32
		want Hints
	}{
		{real + "/area/", 0, Hints{Folders: map[string]bool{"area": false}}},
		{real + "/area/", everythingBelow, Hints{Folders: map[string]bool{"area": true}}},
		{real + "/", everythingBelow | daemonLost, Hints{All: true}},
		{"/", everythingBelow | systemLost, Hints{All: true}},
		{tree.system.(*macTree).canary + "/", everythingBelow | systemLost, Hints{All: true}},
		{real + "/", numbersWrapped, Hints{All: true}},
		{"/another/name/for/it/", 0, Hints{Folders: map[string]bool{"": true}}},
	} {
		mac.say([]string{said.path}, []uint32{said.flag})
		if got := tree.Take(); got.All != said.want.All || !maps.Equal(got.Folders, said.want.Folders) {
			t.Errorf("%s with flag %#x became %+v, want %+v", said.path, said.flag, got, said.want)
		}
	}
}

// Catches: fseventsd hangs and takes HTML Clay's start or its end with it, or every new try leaves one more thread behind,
// or a stream that opens in the end stays open for ever.
func TestTreeWhenTheDaemonHangs(t *testing.T) {
	root := t.TempDir()
	mac := &macStandIn{hang: make(chan struct{})}
	pace := macPaceTest()
	pace.first, pace.call = 200*time.Millisecond, 20*time.Millisecond
	pace.retry = []time.Duration{10 * time.Millisecond}
	before := runtime.NumGoroutine()
	began := time.Now()
	tree, _ := openTestTree(t, root, pace, mac.system())
	if took := time.Since(began); took > 2*time.Second {
		t.Fatalf("the folder was opened after %v", took)
	}
	hintsUntil(t, tree, "nothing answers", everything)
	if tree.Live() {
		t.Fatal("nothing answers and the folder is not checked at intervals")
	}
	time.Sleep(500 * time.Millisecond)
	if now := runtime.NumGoroutine(); now > before+3 {
		t.Errorf("%d goroutines after many tries, %d before the first", now, before)
	}
	began = time.Now()
	tree.system.close()
	if took := time.Since(began); took > 2*time.Second {
		t.Errorf("closing took %v", took)
	}
	tree.system = noSystem{}
	close(mac.hang)
	for deadline := time.Now().Add(5 * time.Second); ; time.Sleep(10 * time.Millisecond) {
		opened, open, _ := mac.counts()
		if opened == 1 && open == 0 {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("%d streams were opened and %d are still open", opened, open)
		}
	}
}

type noSystem struct{}

func (noSystem) doubt() {}
func (noSystem) close() {}

// Catches: HTML Clay writes to an idle disk once a minute for ever, because the test of one folder's stream is news to the
// other folder's; or a stream on an idle Mac is never tested, although a dead fseventsd looks the same.
func TestTreeOnAnIdleMac(t *testing.T) {
	canary := filepath.Join(t.TempDir(), "canary")
	mac := &macStandIn{number: func() uint64 {
		var folder unix.Stat_t
		if err := unix.Stat(canary, &folder); err != nil {
			t.Error(err)
		}
		return uint64(folder.Ctim.Nano())
	}}
	pace := macPaceTest()
	pace.silent, pace.idle = 100*time.Millisecond, 2*time.Second
	for range 2 {
		tree, err := watchMac(t.TempDir(), TreeOptions{Canary: canary, Skip: func(string) bool { return false }, Logf: t.Logf}, pace, mac.system())
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(tree.Close)
	}
	time.Sleep(1500 * time.Millisecond)
	_, _, before := mac.counts()
	time.Sleep(4 * time.Second)
	_, _, after := mac.counts()
	if tests := after - before; tests < 1 || tests > 4 {
		t.Fatalf("%d tests in 4 idle seconds with one due every 2 seconds, want 1 to 4", tests)
	}
}

// Catches: the change number or the end of a stream is asked for without a time limit, so a daemon that hangs an hour after
// the start holds up the app when it quits.
func TestTreeWhenTheDaemonHangsLater(t *testing.T) {
	mac := &macStandIn{}
	pace := macPaceTest()
	pace.first, pace.call, pace.silent = 200*time.Millisecond, 20*time.Millisecond, 50*time.Millisecond
	tree, _ := openTestTree(t, t.TempDir(), pace, mac.system())
	settle(tree)
	hang := make(chan struct{})
	mac.set(func() { mac.hang = hang })
	time.Sleep(500 * time.Millisecond)

	system := tree.system
	tree.system = noSystem{}
	closed := make(chan struct{})
	go func() {
		system.close()
		close(closed)
	}()
	select {
	case <-closed:
	case <-time.After(2 * time.Second):
		t.Error("closing waits for a daemon that hangs")
	}
	close(hang)
	<-closed
	for deadline := time.Now().Add(5 * time.Second); ; time.Sleep(10 * time.Millisecond) {
		if _, open, _ := mac.counts(); open == 0 {
			return
		}
		if time.Now().After(deadline) {
			t.Fatal("the stream is still open")
		}
	}
}
