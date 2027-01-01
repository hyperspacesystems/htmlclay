package served

import (
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/panphora/htmlclay/internal/filewatch"
	"github.com/panphora/htmlclay/internal/served/assets"
)

// Somebody serves a folder and edits a page nobody has open. Catches: the host never asks the system for reports, or its
// stream names folders in a way the watcher does not take, so the edit shows up at the next full check, 10 minutes later;
// and the app's log does not say why a folder is checked at intervals.
func TestHostFollowsTheSystemsReports(t *testing.T) {
	var mu sync.Mutex
	var said strings.Builder
	host := NewHost(Options{
		Assets:          assets.ProductFS(),
		CompileTailwind: func(string) (string, error) { return "", nil },
		InternalDir:     t.TempDir(),
		Logf: func(format string, args ...any) {
			mu.Lock()
			defer mu.Unlock()
			fmt.Fprintf(&said, format+"\n", args...)
		},
	})
	t.Cleanup(host.Close)
	dir := t.TempDir()
	page, written := "caf\u00e9/page.html", "cafe\u0301/page.html"
	watcherWrite(t, dir, page, "<p>one</p>")
	if _, err := os.Lstat(filepath.Join(dir, written)); err != nil {
		written = page
	}
	handler, err := host.AddRoot(RootSpec{ID: "a", Path: dir, PublicHost: "a.htmlclay.localhost:1212"})
	if err != nil {
		t.Fatal(err)
	}
	control := handler.(*rootServer).control
	host.Start()

	tree, unsupported := filewatch.WatchTree(dir, filewatch.TreeOptions{Skip: watcherIgnored, Logf: t.Logf})
	if tree != nil {
		tree.Close()
	}
	mu.Lock()
	explained := strings.Contains(said.String(), filewatch.ErrNoReports.Error())
	mu.Unlock()
	if none := errors.Is(unsupported, filewatch.ErrNoReports); none != explained || none == (control.watcher.source != nil) {
		t.Fatalf("the system reports nothing: %v, the log says so: %v, the watcher has a source: %v", none, explained, control.watcher.source != nil)
	}
	watcherWrite(t, dir, written, "<p>two!</p>")
	for deadline := time.Now().Add(10 * time.Second); !hostRingHas(t, control.events, page, "change"); time.Sleep(20 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatal("the edit was not reported in 10 seconds")
		}
	}
	if err := renameSoon(t, dir, dir+" away"); err != nil {
		t.Fatal(err)
	}
	for deadline := time.Now().Add(10 * time.Second); ; time.Sleep(20 * time.Millisecond) {
		mu.Lock()
		told := strings.Contains(said.String(), "the folder is gone")
		mu.Unlock()
		if told {
			return
		}
		if time.Now().After(deadline) {
			t.Fatal("the app's log does not say that the folder is gone")
		}
	}
}

// renameSoon tries for a second. Right after an outside edit Hyperclay Desktop keeps a copy of the page in its folder, and Windows
// refuses to rename the folder until the copy is written.
func renameSoon(t *testing.T, from, to string) error {
	t.Helper()
	for tries := 0; ; tries++ {
		err := os.Rename(from, to)
		if err == nil || tries == 100 {
			if tries > 0 {
				t.Logf("%s: refused %d times", filepath.Base(from), tries)
			}
			return err
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// A Mac that is overloaded loses reports many times a second. Catches: a large folder is checked in full each time, one check
// after the other, on a computer that is too busy already; or the first loss waits for the next full check.
func TestLostReportsDoNotKeepTheDiskBusy(t *testing.T) {
	site := controlTestRoot(t, "root-a")
	watcher := site.watcher
	watcher.learn()
	for _, lost := range []filewatch.Hints{{All: true}, {Folders: map[string]bool{"": true}}} {
		now := time.Now()
		watcher.took = 400 * time.Millisecond
		watcher.checkedAt, watcher.fullAt = now.Add(-time.Minute), now.Add(time.Hour)
		watcher.takeHints(lost)
		if watcher.fullAt.After(now) {
			t.Errorf("%+v: the first full check waits %v", lost, watcher.fullAt.Sub(now))
		}
		watcher.checkedAt, watcher.fullAt = now, now.Add(time.Hour)
		watcher.takeHints(lost)
		if rest := watcher.fullAt.Sub(now); rest != 4*time.Second || len(watcher.dirty) != 0 {
			t.Errorf("%+v: the next full check comes after %v, want 4s; folders to look at now: %v", lost, rest, watcher.dirty)
		}
	}
}

// Catches: a page that is edited while Hyperclay Desktop starts, after its folder was listed and before the system reports anything,
// is found by the first full check, 10 minutes later.
func TestReportsStartBeforeTheFolderIsListed(t *testing.T) {
	site := controlTestRoot(t, "root-a")
	watcherWrite(t, site.baseDir, "page.html", "<p>one</p>")
	var edited watchEntry
	site.watcher.openSource = func() (treeSource, error) {
		var err error
		edited, err = lookAt(watcherWrite(t, site.baseDir, "page.html", "<p>two!</p>"))
		return &testTreeSource{}, err
	}
	site.watcher.learn()
	if known := site.watcher.folders[""].kids["page.html"]; !known.same(edited) {
		t.Fatal("an edit made just before the reports began is not in the index, and nobody will report it")
	}
}

// On Linux every folder needs a watch of its own. Catches: the watch goes on after the folder was listed, so a page that was
// saved between the two is found by the next full check, up to an hour later.
func TestWatchGoesOnBeforeTheFolderIsListed(t *testing.T) {
	site := controlTestRoot(t, "root-a")
	watcherWrite(t, site.baseDir, "area/page.html", "<p>one</p>")
	source := &testTreeSource{listing: func(rel string) bool {
		if rel != "" {
			watcherWrite(t, site.baseDir, rel+"/page.html", "<p>two!</p>")
		}
		return true
	}}
	watcher := site.watcher
	watcher.source = source
	watcher.learn()
	base := time.Now()
	watcher.fullAt = base.Add(time.Hour)
	if err := os.Mkdir(filepath.Join(site.baseDir, "new"), 0o755); err != nil {
		t.Fatal(err)
	}
	watcher.takeHints(filewatch.Hints{Folders: map[string]bool{"": false}})
	turnAt(watcher, base)
	source.listing = nil
	for rel, known := range map[string]watchEntry{
		"area/page.html": watcher.folders["area"].kids["page.html"],
		"new/page.html":  watcher.folders["new"].pending["page.html"].entry,
	} {
		if written, err := lookAt(watcher.path(rel)); err != nil || !known.same(written) {
			t.Errorf("%s was written just after the watch went on, and the listing does not have it", rel)
		}
	}
}

// Catches: the watch on a folder that is gone is kept, until Linux has none left for anybody; or the watches of a served
// folder that was renamed stay on the folder at its new place.
func TestWatchesEndWithTheirFolders(t *testing.T) {
	site := controlTestRoot(t, "root-a")
	watcherWrite(t, site.baseDir, "area/deep/page.html", "<p>one</p>")
	source := &testTreeSource{}
	watcher := site.watcher
	watcher.source = source
	watcher.learn()
	now := time.Now()
	at := func(rel string) string { return filepath.Join(site.baseDir, filepath.FromSlash(rel)) }
	step := func(what string, change error, want ...string) {
		t.Helper()
		if change != nil {
			t.Fatal(change)
		}
		watcher.fullAt = now
		turnAt(watcher, now)
		now = now.Add(watchStability)
		if have := slices.Sorted(maps.Keys(source.watched)); !slices.Equal(have, want) {
			t.Errorf("%s: watches on %q, want %q", what, have, want)
		}
	}
	step("at the start", nil, "", "area", "area/deep")
	watcherWrite(t, site.baseDir, "brief/inner/page.html", "<p>one</p>")
	step("a new folder", nil, "", "area", "area/deep", "brief", "brief/inner")
	step("it went before it was reported", os.RemoveAll(at("brief")), "", "area", "area/deep")
	source.listing = func(rel string) bool { return rel != "flash" || os.Remove(at(rel)) == nil }
	step("a new folder went before it was listed", os.Mkdir(at("flash"), 0o755), "", "area", "area/deep")
	source.listing = nil
	step("a folder was deleted a moment ago", os.RemoveAll(at("area")), "", "area", "area/deep")
	step("a second later", nil, "")
	watcherWrite(t, site.baseDir, "area/page.html", "<p>one</p>")
	step("made again", nil, "", "area")
	step("the served folder is gone", os.Rename(site.baseDir, site.baseDir+" away"))
	step("the served folder is back", os.Rename(site.baseDir+" away", site.baseDir), "", "area")
}

// Somebody serves more folders than Linux lets them watch, or has a server mounted in one of them. Catches: a page in a folder
// that gets no reports is looked at up to an hour later, or every folder is looked at as often as those few.
func TestFolderThatGetsNoReports(t *testing.T) {
	site := controlTestRoot(t, "root-a")
	pages := []string{"far/deep/page.html", "far/page.html", "near/page.html"}
	for _, page := range pages {
		watcherWrite(t, site.baseDir, page, "<p>one</p>")
	}
	source := &testTreeSource{listing: func(rel string) bool { return !strings.HasPrefix(rel, "far") }}
	watcher := site.watcher
	watcher.source = source
	watcher.learn()
	base := time.Now()
	watcher.fullAt = base.Add(time.Hour)
	edit := func(text string) {
		for _, page := range pages {
			watcherWrite(t, site.baseDir, page, text)
		}
	}
	later := func(after time.Duration) (rest time.Duration) {
		base = base.Add(after)
		return turnAt(watcher, base) - time.Until(base)
	}
	later(0)
	if rest := later(watchPollMax); rest > watchPollMax {
		t.Fatalf("the watcher rests %v while two folders get no reports", rest)
	}
	for _, text := range []string{"<p>two!</p>", "<p>three!</p>"} {
		edit(text)
		later(watchPollMax)
		later(watchStability)
	}
	want := []string{"change far/deep/page.html", "change far/page.html", "change far/deep/page.html", "change far/page.html"}
	if heard := watcherHeard(t, site.events); !slices.Equal(heard, want) {
		t.Fatalf("heard %q, want the pages in far twice and the page in near never", heard)
	}

	source.listing = nil
	later(watchPollMax)
	if rest := later(watchPollMax); rest <= watchPollMax {
		t.Errorf("every folder gets reports by now and the watcher rests only %v", rest)
	}
}

// Hyperclay Desktop starts at login and the drive with the served folder is plugged in later. Catches: that folder never gets
// reports, or nobody listens to them; and a folder that is no longer served keeps its stream.
func TestServedFolderThatAppearsLater(t *testing.T) {
	site := controlTestRoot(t, "root-a")
	drive := t.TempDir()
	watcherWrite(t, drive, "page.html", "<p>one</p>")
	if err := os.Remove(site.baseDir); err != nil {
		t.Fatal(err)
	}
	source := &testTreeSource{wake: make(chan struct{}, 1), hints: filewatch.Hints{Folders: map[string]bool{"": false}}}
	opened := make(chan struct{})
	site.watcher.openSource = func() (treeSource, error) {
		if _, err := os.Stat(site.baseDir); err != nil {
			return nil, err
		}
		close(opened)
		return source, nil
	}
	site.watcher.start()
	if err := os.Rename(drive, site.baseDir); err != nil {
		t.Fatal(err)
	}
	select {
	case <-opened:
	case <-time.After(10 * time.Second):
		t.Fatal("nothing reports changes in the folder that came later")
	}
	time.Sleep(2 * watchPollInterval)
	watcherWrite(t, site.baseDir, "page.html", "<p>two!</p>")
	source.wake <- struct{}{}
	for deadline := time.Now().Add(10 * time.Second); !hostRingHas(t, site.events, "page.html", "change"); time.Sleep(20 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatal("a report about the folder that came later was not taken")
		}
	}
	site.watcher.stop()
	if source.closed.Load() != 1 {
		t.Fatal("the folder is not served any more and its reports go on")
	}
}

// Somebody moves a folder out, edits a page in it and moves it back, all before the watcher looks. Catches: the folder looks
// the same as before, so the edit is found by the next full check, up to an hour later.
func TestFolderThatCameBackBeforeAnybodyLooked(t *testing.T) {
	site := controlTestRoot(t, "root-a")
	watcherWrite(t, site.baseDir, "area/deep/page.html", "<p>one</p>")
	watcher := site.watcher
	watcher.learn()
	base := time.Now()
	watcher.fullAt = base.Add(time.Hour)
	area, aside := filepath.Join(site.baseDir, "area"), filepath.Join(t.TempDir(), "area")
	if err := os.Rename(area, aside); err != nil {
		t.Fatal(err)
	}
	watcherWrite(t, aside, "deep/page.html", "<p>two!</p>")
	if err := os.Rename(aside, area); err != nil {
		t.Fatal(err)
	}
	watcher.takeHints(filewatch.Hints{Folders: map[string]bool{"": false}})
	turnAt(watcher, base)
	turnAt(watcher, base.Add(2*watchStability))
	if heard := watcherHeard(t, site.events); !slices.Equal(heard, []string{"change area/deep/page.html"}) {
		t.Fatalf("the edit was reported as %v", heard)
	}
}

// A page saved by rename changes its folder's times too. Catches: every such save has everything below that folder looked at
// when something else changes next to it.
func TestSaveByRenameIsNoReasonToLookDeep(t *testing.T) {
	site := controlTestRoot(t, "root-a")
	watcherWrite(t, site.baseDir, "area/deep/page.html", "<p>one</p>")
	watcher := site.watcher
	watcher.learn()
	base := time.Now()
	watcher.fullAt = base.Add(time.Hour)
	saved := watcherWrite(t, site.baseDir, "area/.saving", "<p>new</p>")
	if err := os.Rename(saved, filepath.Join(site.baseDir, "area", "page.html")); err != nil {
		t.Fatal(err)
	}
	watcherWrite(t, site.baseDir, "area/deep/page.html", "<p>two!</p>")
	watcher.takeHints(filewatch.Hints{Folders: map[string]bool{"": false}})
	turnAt(watcher, base)
	if deep := watcher.folders["area/deep"]; len(deep.pending) != 0 {
		t.Fatal("a folder below the one that was saved in was looked at")
	}
}

// A program writes through another spelling of a folder's name, and the system reports that one. Catches: the watcher does
// not know the name, looks at the parent, finds nothing new there, and the edit waits for the next full check.
func TestReportThatSpellsAFolderDifferently(t *testing.T) {
	for _, spelled := range []string{"cafe\u0301", "CAF\u00c9"} {
		t.Run(spelled, func(t *testing.T) {
			site := controlTestRoot(t, "root-a")
			watcherWrite(t, site.baseDir, "caf\u00e9/menu/page.html", "<p>one</p>")
			if _, err := os.Lstat(filepath.Join(site.baseDir, spelled)); err != nil {
				t.Skip("on this disk that is another folder")
			}
			watcher := site.watcher
			watcher.learn()
			base := time.Now()
			watcher.fullAt = base.Add(time.Hour)
			watcherWrite(t, site.baseDir, "caf\u00e9/menu/page.html", "<p>two!</p>")
			watcher.takeHints(filewatch.Hints{Folders: map[string]bool{spelled + "/menu": false}})
			turnAt(watcher, base)
			turnAt(watcher, base.Add(2*watchStability))
			if heard := watcherHeard(t, site.events); !slices.Equal(heard, []string{"change caf\u00e9/menu/page.html"}) {
				t.Fatalf("the edit was reported as %v", heard)
			}
		})
	}
}

// A build writes into a folder of thousands of files for minutes. Catches: every report has the whole folder listed again, or
// the last report during a rest is dropped.
func TestFolderThatKeepsChangingRests(t *testing.T) {
	site := controlTestRoot(t, "root-a")
	for i := range 1000 {
		watcherWrite(t, site.baseDir, fmt.Sprintf("dist/%d.js", i), "x")
	}
	watcher := site.watcher
	watcher.learn()
	base := time.Now()
	watcher.fullAt = base.Add(time.Hour)
	report := filewatch.Hints{Folders: map[string]bool{"dist": false}}
	dist, rest := watcher.folders["dist"], time.Duration(0)
	// On Windows the clock moves in steps of half a millisecond, and a listing can fall between two.
	for tries := 0; tries < 1000 && rest <= 0; tries++ {
		watcher.takeHints(report)
		turnAt(watcher, base)
		rest = dist.restUntil.Sub(base)
	}
	if rest < time.Millisecond || rest > watchBusyMax {
		t.Fatalf("a folder of 1,000 files rests %v", rest)
	}
	watcherWrite(t, site.baseDir, "dist/0.js", "changed")
	watcher.takeHints(report)
	turnAt(watcher, base.Add(rest/2))
	if len(dist.pending) != 0 {
		t.Error("the folder was listed again before its rest was over")
	}
	turnAt(watcher, base.Add(rest))
	if len(dist.pending) != 1 {
		t.Error("the change reported during the rest was not looked for after it")
	}
}

// watchedInABubble runs a watcher under a clock that jumps whenever everybody waits. behindOurBack edits a page and no source
// reports it. The answer is how long the watcher took to publish it, at most limit.
func watchedInABubble(t *testing.T, limit time.Duration, behindOurBack func(w *rootWatcher, source *testTreeSource, edit func())) time.Duration {
	site := controlTestRoot(t, "root-a")
	watcherWrite(t, site.baseDir, "page.html", "<p>one</p>")
	source := &testTreeSource{wake: make(chan struct{}, 1)}
	site.watcher.source = source
	start := time.Time{}
	behindOurBack(site.watcher, source, func() {
		watcherWrite(t, site.baseDir, "page.html", "<p>two!</p>")
		start = time.Now()
	})
	defer site.watcher.stop()
	for time.Since(start) < limit && len(watcherHeard(t, site.events)) == 0 {
		time.Sleep(100 * time.Millisecond)
		synctest.Wait()
	}
	return time.Since(start)
}

// Catches: a source that stopped reporting is still relied on, so an edit is found up to an hour later.
func TestSilentSourceMeansFullChecks(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		took := watchedInABubble(t, 10*time.Minute, func(w *rootWatcher, source *testTreeSource, edit func()) {
			w.start()
			time.Sleep(time.Minute)
			source.silent.Store(true)
			source.wake <- struct{}{}
			time.Sleep(time.Second)
			edit()
		})
		if took > 5*time.Second {
			t.Fatalf("with a silent source an edit was found after %v", took)
		}
	})
}

// Catches: the dashboard is open while the system has stopped reporting, and its list is kept as if every change were
// still reported.
func TestDashboardWhileTheSourceIsSilent(t *testing.T) {
	watcher := controlTestRoot(t, "root-a").watcher
	source := &testTreeSource{}
	watcher.source = source
	defer watcher.watchList()()
	for _, silent := range []bool{false, true} {
		source.silent.Store(silent)
		if viewed, _, _ := watcher.dashboard(); viewed != silent {
			t.Errorf("with a silent source (%v) the list is kept fresh by looks: %v", silent, viewed)
		}
	}
}

// A laptop is opened in the morning. Catches: Go's clock stood still all night, so the next full check is still most of an
// hour away, and nothing tests whether reports survived the night.
func TestComputerThatSlept(t *testing.T) {
	if strings.Contains(controlTestRoot(t, "root-a").watcher.wall().String(), " m=") {
		t.Error("the watcher's clock stands still while the computer sleeps")
	}
	synctest.Test(t, func(t *testing.T) {
		var asleep atomic.Int64
		var source *testTreeSource
		took := watchedInABubble(t, 10*time.Minute, func(w *rootWatcher, s *testTreeSource, edit func()) {
			source = s
			w.wall = func() time.Time { return time.Now().Round(0).Add(time.Duration(asleep.Load())) }
			w.start()
			time.Sleep(time.Minute)
			if s.doubts.Load() != 0 {
				t.Error("the computer was awake and the source was doubted")
			}
			edit()
			asleep.Store(int64(8 * time.Hour))
		})
		if took > watchNap+5*time.Second {
			t.Fatalf("an edit made in the night was found %v after the computer woke", took)
		}
		if source.doubts.Load() < 2 {
			t.Fatalf("the source was doubted %d times, want once for the night and once for the edit nobody reported", source.doubts.Load())
		}
	})
}

// Somebody has a server mounted in a served folder and loses the network, so every look at it waits. Catches: each folder on
// the server waits in turn, again and again, and edits in the rest of the folder, or on another server, are not found
// meanwhile; or the server is forgotten and not looked at any more when it is back.
func TestUnreachableServerHoldsUpNothing(t *testing.T) {
	if runtime.GOOS == "windows" || os.Geteuid() == 0 {
		t.Skip("a folder that cannot be listed needs a user who can be refused")
	}
	site := controlTestRoot(t, "root-a")
	for i := range 10 {
		watcherWrite(t, site.baseDir, fmt.Sprintf("client/%d/page.html", i), "<p>one</p>")
	}
	watcherWrite(t, site.baseDir, "other/page.html", "<p>one</p>")
	unreachable := false
	watcher := site.watcher
	watcher.source = &testTreeSource{listing: func(rel string) bool {
		client := strings.HasPrefix(rel, "client/")
		if client && unreachable {
			time.Sleep(watchRetry)
		}
		return rel != "client" && !client && rel != "other"
	}}
	watcher.learn()
	defer watcher.hangUp()
	reach := func(mode os.FileMode) {
		unreachable = mode == 0
		for i := range 10 {
			if err := os.Chmod(filepath.Join(site.baseDir, "client", strconv.Itoa(i)), mode); err != nil {
				t.Fatal(err)
			}
		}
	}
	found := func(rel string) bool {
		_, held := watcher.folders[parentOf(rel)].pending[nameOf(rel)]
		return held
	}

	reach(0)
	t.Cleanup(func() { reach(0o755) })
	watcherWrite(t, site.baseDir, "other/page.html", "<p>two!</p>")
	began := time.Now()
	watcher.lookAtUnheard(began)
	if took := time.Since(began); took > 4*watchRetry {
		t.Errorf("one look at everything without reports took %v", took)
	}
	if !found("other/page.html") {
		t.Error("an edit on the other server was not found")
	}
	for dir := range watcher.due {
		if dir != "other" {
			t.Errorf("%s is tried again in a second", dir)
		}
	}

	reach(0o755)
	watcherWrite(t, site.baseDir, "client/7/page.html", "<p>two!</p>")
	watcher.lookAtUnheard(time.Now())
	if !found("client/7/page.html") {
		t.Error("the server is back and is not looked at")
	}

	watcherWrite(t, site.baseDir, "client/3/page.html", "<p>two!</p>")
	watcher.halt = make(chan struct{})
	close(watcher.halt)
	watcher.lookAtUnheard(time.Now())
	if found("client/3/page.html") {
		t.Error("the watcher was told to stop and went on looking")
	}
}
