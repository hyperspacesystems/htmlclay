package served

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/panphora/htmlclay/internal/dataguard"
	"github.com/panphora/htmlclay/internal/filewatch"
)

// watcherDocument is a document with a rules tag over one item list, so losing
// an item is a loss the guard judges.
func watcherDocument(items ...string) string {
	var list strings.Builder
	for _, item := range items {
		list.WriteString("\n      <li>" + item + "</li>")
	}
	return strings.Join([]string{
		"<!doctype html>",
		"<html lang=\"en\">",
		"  <head>",
		"    <meta charset=\"utf-8\">",
		"    <title>Reading list</title>",
		"    <script type=\"application/json\" data-rules-name=\"api\" data-rules-version=\"1\">{\"items\":\"ul.items li[]\"}</script>",
		"  </head>",
		"  <body>",
		"    <ul class=\"items\">" + list.String(),
		"    </ul>",
		"  </body>",
		"</html>",
		"",
	}, "\n")
}

// watcherFrames is every frame of one type the ring holds for one relative name.
func watcherFrames(t *testing.T, ring *eventRing, rel, kind string) []map[string]any {
	t.Helper()
	frames := make([]map[string]any, 0, 1)
	for _, body := range ring.heldFrames() {
		frame := map[string]any{}
		if err := json.Unmarshal([]byte(body), &frame); err != nil {
			t.Fatalf("frame %q is not JSON: %v", body, err)
		}
		if frame["rel"] == rel && frame["type"] == kind {
			frames = append(frames, frame)
		}
	}
	return frames
}

// watcherCommit writes one document through the control API, the way Local's
// own save does, and fails unless it landed.
func watcherCommit(t *testing.T, server *httptest.Server, opID, kind, name, html string) {
	t.Helper()
	status, answer := controlJSON(t, server, controlSecret, http.MethodPost, "/v1/commit", map[string]any{
		"opId":  opID,
		"root":  "root-a",
		"name":  name,
		"kind":  kind,
		"bytes": map[string]any{"encoding": "utf8", "data": html},
	})
	if status != http.StatusOK || answer["outcome"] != "committed" {
		t.Fatalf("%s %s answered %d: %v", kind, name, status, answer)
	}
}

// lookAndJudge is one full check at now, and the judging of what it reported.
func lookAndJudge(watcher *rootWatcher, now time.Time) {
	watcher.clock = func() time.Time { return now }
	watcher.examine(now)
	watcher.judgeWaiting(nil)
}

// turnAt is every look that is due at now.
func turnAt(watcher *rootWatcher, now time.Time) time.Duration {
	watcher.clock = func() time.Time { return now }
	return watcher.turn(now)
}

// watcherWrite puts one file on disk behind the host's back.
func watcherWrite(t *testing.T, dir, rel, content string) string {
	t.Helper()
	path := filepath.Join(dir, filepath.FromSlash(rel))
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
	return path
}

// watcherHeard is every change frame the ring holds, as "event rel".
func watcherHeard(t *testing.T, ring *eventRing) []string {
	t.Helper()
	heard := []string{}
	for _, frame := range eventFrames(t, ring) {
		if frame["type"] == "change" {
			heard = append(heard, frame["event"].(string)+" "+frame["rel"].(string))
		}
	}
	return heard
}

// lossRaised reports whether a page has a data-loss event waiting for the person.
func lossRaised(t *testing.T, site *controlRoot, rel string) bool {
	t.Helper()
	guard, err := readGuard(site.baseDir, rel)
	if err != nil {
		t.Fatal(err)
	}
	return guard != nil && guard.Event != nil
}

// TestWatcherOutsideEdit is the watcher's two jobs: an outside edit that loses
// data is one change frame after the file settles plus the guard's outside-edit
// pass, and the host's own write is a commit frame with no outside-edit run.
func TestWatcherOutsideEdit(t *testing.T) {
	site := controlTestRoot(t, "root-a")
	server := controlTestServer(t, site)
	watcher := site.watcher
	base := time.Now()

	// The outside edit that loses data: three items on disk, then a person's
	// editor rewrites the file in place.
	watcherCommit(t, server, "a1a1a1a1a1a1a1a1", "browser-save", "lose.html", watcherDocument("alpha", "bravo", "charlie"))
	watcher.learn()

	lose := filepath.Join(site.baseDir, "lose.html")
	for step, content := range []string{
		watcherDocument("alpha"),
		watcherDocument("alpha", "bravo"),
		watcherDocument("alpha"),
	} {
		if err := os.WriteFile(lose, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
		lookAndJudge(watcher, base.Add(time.Duration(step)*900*time.Millisecond))
	}

	// The writer pauses for most of a second between its three writes, so the file
	// is still moving as far as the threshold is concerned: nothing is published yet.
	lookAndJudge(watcher, base.Add(2700*time.Millisecond))
	if frames := watcherFrames(t, site.events, "lose.html", "change"); len(frames) != 0 {
		t.Fatalf("a file younger than the threshold was published: %v", frames)
	}

	lookAndJudge(watcher, base.Add(2900*time.Millisecond))
	lookAndJudge(watcher, base.Add(3000*time.Millisecond))
	lookAndJudge(watcher, base.Add(5000*time.Millisecond))

	frames := watcherFrames(t, site.events, "lose.html", "change")
	if len(frames) != 1 {
		t.Fatalf("the outside edit made %d frames (%v), want one", len(frames), frames)
	}
	if frames[0]["type"] != "change" || frames[0]["event"] != "change" || frames[0]["cursor"] == "" {
		t.Fatalf("the outside edit's frame is %v, want one change frame with a cursor", frames[0])
	}
	guard, err := readGuard(site.baseDir, "lose.html")
	if err != nil {
		t.Fatalf("the outside edit left no guard record: %v", err)
	}
	if guard == nil || guard.Event == nil {
		t.Fatalf("the outside edit raised no data-loss event: %+v", guard)
	}
	if guard.Event.LossSummary.Provenance != dataguard.External {
		t.Fatalf("the data-loss event's provenance is %q, want external", guard.Event.LossSummary.Provenance)
	}

	// The host's own write is a commit frame, and the outside-edit pass must not
	// judge it: a guard run on these bytes would raise an external event.
	watcherCommit(t, server, "b2b2b2b2b2b2b2b2", "browser-save", "own.html", watcherDocument("alpha", "bravo", "charlie"))
	watcher.learn()
	watcherCommit(t, server, "c3c3c3c3c3c3c3c3", "create", "own.html", watcherDocument("alpha"))
	lookAndJudge(watcher, base.Add(6*time.Second))
	lookAndJudge(watcher, base.Add(7*time.Second))

	commits := watcherFrames(t, site.events, "own.html", "commit")
	changes := watcherFrames(t, site.events, "own.html", "change")
	if len(commits) != 2 || commits[1]["kind"] != "create" {
		t.Fatalf("the host's own writes made the commit frames %v, want the save and the create", commits)
	}
	if len(changes) != 1 {
		t.Fatalf("the host's own write made the change frames %v, want one", changes)
	}
	ownGuard, err := readGuard(site.baseDir, "own.html")
	if err != nil {
		t.Fatalf("the host's write left no guard record: %v", err)
	}
	if ownGuard == nil || ownGuard.Event != nil {
		t.Fatalf("the watcher ran the outside-edit pass on the host's own bytes: %+v", ownGuard)
	}
}

// Many editors move a page aside while they save it. Catches: the removal is published at once, so the save arrives as a
// new page, which nobody checks for lost data.
func TestPageMovedAsideWhileItIsSaved(t *testing.T) {
	site := controlTestRoot(t, "root-a")
	server := controlTestServer(t, site)
	base := time.Now()
	watcherCommit(t, server, "a1a1a1a1a1a1a1a1", "browser-save", "lose.html", watcherDocument("alpha", "bravo", "charlie"))
	site.watcher.learn()

	page := filepath.Join(site.baseDir, "lose.html")
	if err := os.Rename(page, page+"~"); err != nil {
		t.Fatal(err)
	}
	lookAndJudge(site.watcher, base)
	if err := os.Remove(page + "~"); err != nil {
		t.Fatal(err)
	}
	watcherWrite(t, site.baseDir, "lose.html", watcherDocument("alpha"))
	lookAndJudge(site.watcher, base.Add(300*time.Millisecond))
	lookAndJudge(site.watcher, base.Add(1400*time.Millisecond))

	if heard := watcherHeard(t, site.events); !slices.Equal(heard, []string{"change lose.html"}) {
		t.Fatalf("the save was reported as %v, want one change", heard)
	}
	if !lossRaised(t, site, "lose.html") {
		t.Fatal("two of three items were lost by an outside save and nobody was told")
	}
}

// `node build.js > page.html` empties the page, builds for a few seconds, then writes it. Catches: the empty page is
// reported, so sync puts an empty page online and the person is told that all their data is lost.
func TestEmptiedPageIsNotReportedBeforeItIsWritten(t *testing.T) {
	site := controlTestRoot(t, "root-a")
	server := controlTestServer(t, site)
	base := time.Now()
	watcherCommit(t, server, "a1a1a1a1a1a1a1a1", "browser-save", "built.html", watcherDocument("alpha"))
	site.watcher.learn()

	watcherWrite(t, site.baseDir, "built.html", "")
	for _, after := range []time.Duration{0, 1100 * time.Millisecond, 5 * time.Second} {
		lookAndJudge(site.watcher, base.Add(after))
	}
	if heard := watcherHeard(t, site.events); len(heard) != 0 || lossRaised(t, site, "built.html") {
		t.Fatalf("a page that is still being built was reported: %v, data loss raised: %v", heard, lossRaised(t, site, "built.html"))
	}
	watcherWrite(t, site.baseDir, "built.html", watcherDocument("alpha", "bravo"))
	lookAndJudge(site.watcher, base.Add(6*time.Second))
	lookAndJudge(site.watcher, base.Add(7*time.Second))
	if heard := watcherHeard(t, site.events); !slices.Equal(heard, []string{"change built.html"}) {
		t.Fatalf("the built page was reported as %v, want one change", heard)
	}

	watcherWrite(t, site.baseDir, "built.html", "")
	lookAndJudge(site.watcher, base.Add(20*time.Second))
	lookAndJudge(site.watcher, base.Add(31*time.Second))
	if heard := watcherHeard(t, site.events); len(heard) != 2 {
		t.Fatalf("a page that stays empty was reported as %v, want a second change", heard)
	}
}

// Catches: a served folder that is renamed, or on a drive that is unplugged, is reported as every file deleted; and on its
// return as every file new, so that an edit made meanwhile is never checked for lost data.
func TestServedFolderThatIsGoneIsPaused(t *testing.T) {
	site := controlTestRoot(t, "root-a")
	server := controlTestServer(t, site)
	base := time.Now()
	for _, name := range []string{"kept.html", "edited.html", "area/deleted.html"} {
		watcherCommit(t, server, newOpID(), "browser-save", name, watcherDocument("alpha", "bravo", "charlie"))
	}
	site.watcher.learn()

	away := site.baseDir + " away"
	if err := os.Rename(site.baseDir, away); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(away) })
	site.watcher.fullAt = base.Add(time.Hour)
	site.watcher.takeHints(filewatch.Hints{All: true})
	if wait := turnAt(site.watcher, base); wait > watchRetry {
		t.Fatalf("the folder that went away is looked for again in %v, want %v", wait, watchRetry)
	}
	for _, after := range []time.Duration{0, 2 * time.Second, 4 * time.Second} {
		lookAndJudge(site.watcher, base.Add(after))
	}
	// What a drive leaves behind on Linux when it goes: its mount point, empty.
	if err := os.Mkdir(site.baseDir, 0o755); err != nil {
		t.Fatal(err)
	}
	for _, after := range []time.Duration{6 * time.Second, 8 * time.Second} {
		lookAndJudge(site.watcher, base.Add(after))
	}
	if heard := watcherHeard(t, site.events); len(heard) != 0 {
		t.Fatalf("a folder that went away was reported as %v", heard)
	}

	watcherWrite(t, away, "edited.html", watcherDocument("alpha"))
	// A drive that is plugged in again can give every file a new record.
	if err := os.Chmod(filepath.Join(away, "kept.html"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.RemoveAll(filepath.Join(away, "area")); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(site.baseDir); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(away, site.baseDir); err != nil {
		t.Fatal(err)
	}
	for _, after := range []time.Duration{10 * time.Second, 12 * time.Second} {
		lookAndJudge(site.watcher, base.Add(after))
	}
	want := []string{"unlink area/deleted.html", "unlinkDir area", "change edited.html"}
	if heard := watcherHeard(t, site.events); !slices.Equal(heard, want) {
		t.Fatalf("after its return the folder reported %v, want %v", heard, want)
	}
	if !lossRaised(t, site, "edited.html") {
		t.Fatal("the edit made while the folder was away lost two items and nobody was told")
	}
}

// Catches: an edit that puts the page's old time back is never noticed; and a tag or permission put on a page is taken for
// an edit, so a person who only opened the page from Finder is told that it changed.
func TestEditThatKeepsTheOldTime(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("a folder listing on Windows carries no change time")
	}
	site := controlTestRoot(t, "root-a")
	server := controlTestServer(t, site)
	base := time.Now()
	watcherCommit(t, server, "a1a1a1a1a1a1a1a1", "browser-save", "page.html", watcherDocument("alpha", "bravo"))
	site.watcher.learn()
	page := filepath.Join(site.baseDir, "page.html")
	observed := 0
	site.watcher.observe = func(string, string) { observed++ }

	if err := os.Chmod(page, 0o600); err != nil {
		t.Fatal(err)
	}
	lookAndJudge(site.watcher, base)
	lookAndJudge(site.watcher, base.Add(2*time.Second))
	if observed != 0 {
		t.Fatal("a new permission was taken for an edit")
	}

	before, err := os.Stat(page)
	if err != nil {
		t.Fatal(err)
	}
	watcherWrite(t, site.baseDir, "page.html", watcherDocument("alpha", "BRAVO"))
	if err := os.Chtimes(page, time.Time{}, before.ModTime()); err != nil {
		t.Fatal(err)
	}
	lookAndJudge(site.watcher, base.Add(4*time.Second))
	lookAndJudge(site.watcher, base.Add(6*time.Second))
	if observed != 1 {
		t.Fatalf("the edit was judged %d times, want once", observed)
	}
}

// Catches: a cloud client that takes a file's bytes off this disk, or brings them back, is reported as an edit, and the
// report makes sync read the file, which downloads it again.
func TestOnlineOnlyIsNotAnEdit(t *testing.T) {
	here := watchEntry{kind: watchFile, size: 10, mtime: 1, ctime: 1}
	evicted := watchEntry{kind: watchFile, size: 10, mtime: 1, ctime: 2, remote: true}
	// Without a change time, as on Windows.
	arrived := watchEntry{kind: watchFile, size: 10, mtime: 1}
	fetched := watchEntry{kind: watchFile, size: 10, mtime: 1, ctime: 3}
	edited := watchEntry{kind: watchFile, size: 12, mtime: 4, ctime: 4, remote: true}
	if !here.same(evicted) {
		t.Error("a file whose bytes went was taken for an edited one")
	}
	if evicted.same(fetched) || evicted.same(arrived) {
		t.Error("a file whose bytes arrived is not read, so an edit from another computer stays unseen")
	}
	if here.same(fetched) {
		t.Error("a new change time on a file that was here all along was missed")
	}
	if evicted.same(edited) {
		t.Error("an edit made on another computer was missed")
	}
}

// Catches: in a large folder an edit of the page somebody is looking at waits for the next full check, up to 15 seconds.
func TestOpenPageIsLookedAtOnItsOwn(t *testing.T) {
	site := controlTestRoot(t, "root-a")
	watcherWrite(t, site.baseDir, "area/open.html", "<p>one</p>")
	watcherWrite(t, site.baseDir, "area/closed.html", "<p>one</p>")
	watcher := site.watcher
	watcher.learn()
	base := time.Now()
	watcher.fullAt = base.Add(time.Hour)
	closePage := watcher.watchPages([]string{"area/open.html"})
	turnAt(watcher, base)

	watcherWrite(t, site.baseDir, "area/open.html", "<p>two!</p>")
	watcherWrite(t, site.baseDir, "area/closed.html", "<p>two!</p>")
	turnAt(watcher, base.Add(watchOpenLook))
	turnAt(watcher, base.Add(2*watchOpenLook+watchStability))
	if heard := watcherHeard(t, site.events); !slices.Contains(heard, "change area/open.html") {
		t.Fatalf("the open page's edit was not reported: %v", heard)
	}

	closePage()
	turnAt(watcher, base.Add(10*time.Second))
	if wait := turnAt(watcher, base.Add(20*time.Second)); wait < time.Minute {
		t.Fatalf("with no page open the next look is %v away, want the next full check", wait)
	}
}

// A person renames index.html to Index.html while it is open, on a disk that takes both for one name. Catches: the look at
// the open page finds a file at the old name, so the old name is never reported as gone.
func TestOpenPageRenamedToAnotherCase(t *testing.T) {
	site := controlTestRoot(t, "root-a")
	page := watcherWrite(t, site.baseDir, "index.html", "<p>one</p>")
	watcher := site.watcher
	watcher.learn()
	base := time.Now()
	watcher.fullAt = base.Add(time.Hour)
	defer watcher.watchPages([]string{"index.html"})()
	turnAt(watcher, base)

	if err := os.Rename(page, filepath.Join(site.baseDir, "Index.html")); err != nil {
		t.Fatal(err)
	}
	watcher.takeHints(filewatch.Hints{Folders: map[string]bool{"": false}})
	for after := watchOpenLook; after <= 3*watchStability; after += watchOpenLook {
		turnAt(watcher, base.Add(after))
	}
	if heard := watcherHeard(t, site.events); !slices.Equal(heard, []string{"unlink index.html", "add Index.html"}) {
		t.Fatalf("the rename was reported as %v", heard)
	}
}

// Catches: a folder that was moved out and back within a second is taken for unchanged, and the edit made in it meanwhile
// is found by the next full check, which with reports is up to an hour away.
func TestFolderMovedAwayAndBack(t *testing.T) {
	site := controlTestRoot(t, "root-a")
	watcherWrite(t, site.baseDir, "area/page.html", "<p>one</p>")
	watcher := site.watcher
	watcher.learn()
	base := time.Now()
	watcher.fullAt = base.Add(time.Hour)
	area, aside := filepath.Join(site.baseDir, "area"), filepath.Join(t.TempDir(), "area")

	if err := os.Rename(area, aside); err != nil {
		t.Fatal(err)
	}
	watcher.takeHints(filewatch.Hints{Folders: map[string]bool{"": false}})
	turnAt(watcher, base)
	watcherWrite(t, aside, "page.html", "<p>two!</p>")
	if err := os.Rename(aside, area); err != nil {
		t.Fatal(err)
	}
	watcher.takeHints(filewatch.Hints{Folders: map[string]bool{"": false}})
	turnAt(watcher, base.Add(watchStability/2))
	turnAt(watcher, base.Add(2*watchStability))
	if heard := watcherHeard(t, site.events); !slices.Equal(heard, []string{"change area/page.html"}) {
		t.Fatalf("the folder's return was reported as %v, want the page that was edited", heard)
	}
}

// Catches: a folder that cannot be read for a moment is reported as emptied; and what changed in it is not looked at again
// once it can be read.
func TestFolderThatCannotBeRead(t *testing.T) {
	if runtime.GOOS == "windows" || os.Geteuid() == 0 {
		t.Skip("needs permissions that keep this user out")
	}
	site := controlTestRoot(t, "root-a")
	page := watcherWrite(t, site.baseDir, "area/page.html", "<p>one</p>")
	watcher := site.watcher
	watcher.learn()
	base := time.Now()
	watcher.fullAt = base.Add(time.Hour)

	if err := os.WriteFile(page, []byte("<p>two!</p>"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(filepath.Dir(page), 0); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.Chmod(filepath.Dir(page), 0o755) })
	watcher.takeHints(filewatch.Hints{All: true})
	turnAt(watcher, base)
	turnAt(watcher, base.Add(3*time.Second))
	if heard := watcherHeard(t, site.events); len(heard) != 0 {
		t.Fatalf("a folder that could not be read was reported as %v", heard)
	}
	if err := os.Chmod(filepath.Dir(page), 0o755); err != nil {
		t.Fatal(err)
	}
	turnAt(watcher, base.Add(5*time.Second))
	turnAt(watcher, base.Add(7*time.Second))
	if heard := watcherHeard(t, site.events); !slices.Equal(heard, []string{"change area/page.html"}) {
		t.Fatalf("once it could be read the folder reported %v, want the edit", heard)
	}
}

// Catches: the change that comes after a slow judgement waits for it. Judging one page can take seconds, when the service
// writes it back.
func TestSlowJudgingDoesNotHoldBackTheNextChange(t *testing.T) {
	site := controlTestRoot(t, "root-a")
	watcherWrite(t, site.baseDir, "slow.html", "<p>one</p>")
	watcherWrite(t, site.baseDir, "next.html", "<p>one</p>")
	watcher := site.watcher
	judging, release := make(chan struct{}, 2), make(chan struct{})
	watcher.observe = func(string, string) { judging <- struct{}{}; <-release }
	watcher.start()
	defer watcher.stop()
	defer close(release)

	watcherWrite(t, site.baseDir, "slow.html", "<p>two!</p>")
	select {
	case <-judging:
	case <-time.After(10 * time.Second):
		t.Fatal("the first edit was never judged")
	}
	watcherWrite(t, site.baseDir, "next.html", "<p>two!</p>")
	for deadline := time.Now().Add(10 * time.Second); len(watcherFrames(t, site.events, "next.html", "change")) == 0; {
		if time.Now().After(deadline) {
			t.Fatal("the next edit was not reported while the first was judged")
		}
		time.Sleep(20 * time.Millisecond)
	}
}

// Catches: an open tab that shows an edit only after thousands of other pages are judged, when an agent changes them all.
// With the real service 2,000 pages held it back for 38 seconds.
func TestOpenPageIsJudgedBeforeTheOthers(t *testing.T) {
	site := controlTestRoot(t, "root-a")
	judged := []string{}
	site.watcher.observe = func(event, rel string) { judged = append(judged, event+" "+rel) }
	site.watcher.fileChanged = func(event, rel string, _ watchEntry) { judged = append(judged, event+" "+rel) }
	defer site.watcher.watchPages([]string{"open.html"})()
	add := func(event, rel string) {
		entry := watchEntry{}
		if event != "unlink" {
			watcherWrite(t, site.baseDir, rel, rel)
			var err error
			if entry, err = lookAt(site.watcher.path(rel)); err != nil {
				t.Fatal(err)
			}
		}
		entry.kind = watchFile
		site.watcher.publish(watchReport{event: event, rel: rel, entry: entry})
	}
	for _, rel := range []string{"a.html", "b.html", "style.css", "open.html"} {
		add("add", rel)
	}
	add("unlink", "open.html")
	site.watcher.judgeWaiting(nil)
	want := []string{"add style.css", "add open.html", "unlink open.html", "add a.html", "add b.html"}
	if !slices.Equal(judged, want) {
		t.Fatalf("judged in the order %v, want %v", judged, want)
	}
}

type testTreeSource struct {
	wake   chan struct{}
	hints  filewatch.Hints
	silent atomic.Bool
	doubts atomic.Int32
	closed atomic.Int32
	// watched is the folders the watcher wants reports about.
	watched map[string]bool
	// listing answers for Listing, nil means every folder gets reports.
	listing func(rel string) bool
}

func (s *testTreeSource) Wake() <-chan struct{} { return s.wake }
func (s *testTreeSource) Take() filewatch.Hints { return s.hints }
func (s *testTreeSource) Live() bool            { return !s.silent.Load() }
func (s *testTreeSource) Doubt()                { s.doubts.Add(1) }
func (s *testTreeSource) Forget(rel string)     { delete(s.watched, rel) }
func (s *testTreeSource) Listing(rel string) bool {
	if s.listing != nil && !s.listing(rel) {
		return false
	}
	if s.watched == nil {
		s.watched = make(map[string]bool)
	}
	s.watched[rel] = true
	return true
}
func (s *testTreeSource) Close() { s.closed.Add(1) }

// Catches: what the system reports is never taken, so with full checks ten minutes apart an edit is seen ten minutes late.
func TestReportLeadsToALook(t *testing.T) {
	site := controlTestRoot(t, "root-a")
	watcherWrite(t, site.baseDir, "area/page.html", "<p>one</p>")
	source := &testTreeSource{wake: make(chan struct{}, 1), hints: filewatch.Hints{Folders: map[string]bool{"area": false}}}
	site.watcher.source = source
	site.watcher.start()
	defer site.watcher.stop()

	watcherWrite(t, site.baseDir, "area/page.html", "<p>two!</p>")
	source.wake <- struct{}{}
	for deadline := time.Now().Add(10 * time.Second); len(watcherFrames(t, site.events, "area/page.html", "change")) == 0; {
		if time.Now().After(deadline) {
			t.Fatal("a folder was reported and its changed page was not")
		}
		time.Sleep(20 * time.Millisecond)
	}
}

// A full check of a large folder reaches some names long after it began. Catches: such a name is held from the beginning of
// the check, so half of a page that is written in two parts is published.
func TestNameReachedLateInACheckIsHeldForItsWholeTime(t *testing.T) {
	site := controlTestRoot(t, "root-a")
	watcherWrite(t, site.baseDir, "page.html", "<p>one</p>")
	watcher := site.watcher
	watcher.learn()
	base := time.Now()
	reached := base.Add(400 * time.Millisecond)

	watcherWrite(t, site.baseDir, "page.html", "<p>half")
	watcher.clock = func() time.Time { return reached }
	watcher.examine(base)
	watcher.examine(base.Add(watchStability + 100*time.Millisecond))
	if heard := watcherHeard(t, site.events); len(heard) != 0 {
		t.Fatalf("700 ms after it was seen the page was reported as %v", heard)
	}
	watcher.examine(reached.Add(watchStability))
	if heard := watcherHeard(t, site.events); !slices.Equal(heard, []string{"change page.html"}) {
		t.Fatalf("the page was reported as %v, want one change", heard)
	}
}

// A served folder can hold a mount whose server is gone, which is listed and cannot be looked at. Catches: that one name
// stops the watching of everything beside it, or is reported as deleted.
func TestNameThatCannotBeLookedAt(t *testing.T) {
	site := controlTestRoot(t, "root-a")
	watcherWrite(t, site.baseDir, "page.html", "<p>one</p>")
	watcherWrite(t, site.baseDir, "mount/inside.html", "<p>one</p>")
	watcher := site.watcher
	watcher.learn()
	base := time.Now()
	f := watcher.folders[""]

	watcherWrite(t, site.baseDir, "page.html", "<p>two!</p>")
	listed, err := listFolder(site.baseDir)
	if err != nil {
		t.Fatal(err)
	}
	broken := false
	for i, seen := range listed {
		if seen.name == "mount" {
			listed[i], broken = watchName{name: "mount", unread: true}, true
		}
	}
	if !broken {
		t.Fatal("the mount is not in the listing")
	}
	for _, after := range []time.Duration{0, 2 * time.Second} {
		watcher.clock = func() time.Time { return base.Add(after) }
		watcher.compare("", f, listed, false, base.Add(after))
	}
	f.pending = map[string]watchPending{"mount": {entry: watchEntry{kind: watchFile}, since: base}}
	watcher.due = map[string]time.Time{}
	watcher.compare("", f, listed, false, base)
	if watcher.due[""].IsZero() {
		t.Error("a name that changed and could not be looked at again waits for the next full check")
	}
	watcher.publishFound()
	if heard := watcherHeard(t, site.events); !slices.Equal(heard, []string{"change page.html"}) {
		t.Fatalf("beside a name that cannot be looked at the watcher reported %v, want the edit", heard)
	}
}

// Catches: one name that cannot be looked at makes the whole listing fail, so its folder is taken for one that is gone. The
// name here is one whose full path is longer than the system takes.
func TestListingHoldsANameThatCannotBeLookedAt(t *testing.T) {
	longest := map[string]int{"darwin": 1024, "linux": 4096}[runtime.GOOS]
	if longest == 0 {
		t.Skip("needs a limit on the length of a path")
	}
	dir := t.TempDir()
	for len(dir) < longest-150 {
		dir = filepath.Join(dir, strings.Repeat("d", 100))
		if err := os.Mkdir(dir, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	t.Chdir(dir)
	for _, name := range []string{"page.html", strings.Repeat("n", 200)} {
		if err := os.WriteFile(name, []byte("<p>one</p>"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	listed, err := listFolder(dir)
	if err != nil || len(listed) != 2 {
		t.Fatalf("the listing holds %d names (%v), want 2", len(listed), err)
	}
	for _, seen := range listed {
		if seen.unread != (seen.name != "page.html") {
			t.Errorf("%.20s: unread is %v", seen.name, seen.unread)
		}
	}
}

// Catches: a page is judged halfway through the next write, so the person is told of a loss that is not one; and a page
// whose bytes are not on this disk is read, which downloads it.
func TestPageThatMovedOnIsNotJudged(t *testing.T) {
	site := controlTestRoot(t, "root-a")
	server := controlTestServer(t, site)
	whole := watcherDocument("alpha", "bravo")
	watcherCommit(t, server, "a1a1a1a1a1a1a1a1", "browser-save", "page.html", whole)
	watcher := site.watcher
	judged := 0
	watcher.observe = func(string, string) { judged++ }
	look := func() watchEntry {
		t.Helper()
		seen, err := lookAt(filepath.Join(site.baseDir, "page.html"))
		if err != nil {
			t.Fatal(err)
		}
		return seen
	}

	full := look()
	watcher.judgeReport(watchReport{event: "change", rel: "page.html", entry: full})
	if judged != 1 {
		t.Fatal("a page that is as it was reported was not judged")
	}
	remote := full
	remote.remote = true
	if (watchReport{entry: full}).stands(remote) {
		t.Error("a page whose bytes are not on this disk would be read")
	}

	watcherWrite(t, site.baseDir, "page.html", watcherDocument("alpha"))
	watcher.judgeReport(watchReport{event: "change", rel: "page.html", entry: full})
	if judged != 1 || lossRaised(t, site, "page.html") {
		t.Error("a page that moved on before it was read was judged")
	}
	watcher.differs = func(string, []byte) bool {
		watcherWrite(t, site.baseDir, "page.html", whole)
		return true
	}
	watcher.judgeReport(watchReport{event: "change", rel: "page.html", entry: look(), touched: true})
	if judged != 1 || lossRaised(t, site, "page.html") {
		t.Error("a page that was written while it was read was judged")
	}
}

// An agent makes a folder with a page in it and opens the page at once, or the system names only the new folder. Catches:
// the page waits for the next full check, because its folder is not known yet.
func TestPageInAFolderNobodyKnows(t *testing.T) {
	for name, tell := range map[string]func(*rootWatcher){
		"opened":   func(w *rootWatcher) { w.watchPages([]string{"new/deeper/app.html"}) },
		"reported": func(w *rootWatcher) { w.takeHints(filewatch.Hints{Folders: map[string]bool{"new/deeper": false}}) },
	} {
		t.Run(name, func(t *testing.T) {
			site := controlTestRoot(t, "root-a")
			watcher := site.watcher
			watcher.learn()
			base := time.Now()
			watcher.fullAt = base.Add(time.Hour)

			watcherWrite(t, site.baseDir, "new/deeper/app.html", "<p>one</p>")
			tell(watcher)
			for after := time.Duration(0); after <= 3*watchStability; after += watchOpenLook {
				turnAt(watcher, base.Add(after))
			}
			if heard := watcherHeard(t, site.events); !slices.Contains(heard, "add new/deeper/app.html") {
				t.Fatalf("after 3 s the page was reported as %v", heard)
			}
		})
	}
}

// Catches: a tab that opens does not wake the watcher, or the watcher's rest forgets the open page, so an edit shows only
// after the next full check.
func TestOpenPageWakesTheWatcher(t *testing.T) {
	site := controlTestRoot(t, "root-a")
	watcherWrite(t, site.baseDir, "area/page.html", "<p>one</p>")
	watcher := site.watcher
	watcher.source = &testTreeSource{wake: make(chan struct{})}
	watcher.start()
	defer watcher.stop()
	time.Sleep(2 * watchPollInterval)

	defer watcher.watchPages([]string{"area/page.html"})()
	time.Sleep(2 * watchOpenLook)
	watcherWrite(t, site.baseDir, "area/page.html", "<p>two!</p>")
	for deadline := time.Now().Add(10 * time.Second); len(watcherFrames(t, site.events, "area/page.html", "change")) == 0; {
		if time.Now().After(deadline) {
			t.Fatal("the open page's edit was not reported")
		}
		time.Sleep(20 * time.Millisecond)
	}
}

// Somebody edits a page on another computer, and its new size shows here before its bytes do. Catches: nobody hears of the
// edit when the bytes arrive, because by then nothing about the page looks new.
func TestEditWhoseBytesArriveLater(t *testing.T) {
	site := controlTestRoot(t, "root-a")
	watcherWrite(t, site.baseDir, "page.html", "<p>one</p>")
	watcher := site.watcher
	watcher.learn()
	judged := 0
	watcher.observe = func(string, string) { judged++ }
	base := time.Now()
	list := func(after time.Duration, remote bool) {
		t.Helper()
		listed, err := listFolder(site.baseDir)
		if err != nil {
			t.Fatal(err)
		}
		for i := range listed {
			listed[i].remote = remote
		}
		watcher.clock = func() time.Time { return base.Add(after) }
		watcher.compare("", watcher.folders[""], listed, false, base.Add(after))
		watcher.publishFound()
	}

	watcherWrite(t, site.baseDir, "page.html", "<p>two!</p>")
	list(0, true)
	list(2*time.Second, true)
	list(3*time.Second, true)
	if len(watcher.reports) != 1 {
		t.Fatalf("%d reports before the bytes arrived, want 1", len(watcher.reports))
	}
	watcher.reports = nil
	list(4*time.Second, false)
	list(6*time.Second, false)
	watcher.judgeWaiting(nil)
	if judged != 1 {
		t.Fatalf("the edit was judged %d times when its bytes arrived, want once", judged)
	}

	list(8*time.Second, true)
	list(10*time.Second, true)
	list(12*time.Second, false)
	list(14*time.Second, false)
	watcher.judgeWaiting(nil)
	if judged != 1 {
		t.Fatal("bytes that went away and came back were taken for an edit")
	}
}

// An unzip tool makes a folder and opens its permissions a moment later. Catches: its pages wait for the next full check.
func TestNewFolderThatCannotBeListedYet(t *testing.T) {
	if runtime.GOOS == "windows" || os.Geteuid() == 0 {
		t.Skip("needs a folder this user may not read")
	}
	site := controlTestRoot(t, "root-a")
	watcher := site.watcher
	watcher.learn()
	base := time.Now()
	watcher.fullAt = base.Add(time.Hour)

	watcherWrite(t, site.baseDir, "area/page.html", "<p>one</p>")
	area := filepath.Join(site.baseDir, "area")
	if err := os.Chmod(area, 0); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.Chmod(area, 0o755) })
	watcher.takeHints(filewatch.Hints{Folders: map[string]bool{"": false}})
	for after := time.Duration(0); after <= 6*watchRetry; after += watchRetry {
		if after == 3*watchRetry {
			if err := os.Chmod(area, 0o755); err != nil {
				t.Fatal(err)
			}
		}
		turnAt(watcher, base.Add(after))
	}
	if heard := watcherHeard(t, site.events); !slices.Contains(heard, "add area/page.html") {
		t.Fatalf("the folder's page was reported as %v", heard)
	}
}

// Catches: after a restart, the data loss guard sleeps through an edit that kept the page's size and time, and an open tab
// is not told of it.
func TestTouchedPageNobodyServedYet(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("a folder listing on Windows carries no change time")
	}
	site := controlTestRoot(t, "root-a")
	server := controlTestServer(t, site)
	base := time.Now()
	before := watcherDocument("alpha", "bravo")
	watcherCommit(t, server, "a1a1a1a1a1a1a1a1", "browser-save", "page.html", before)
	site.watcher.learn()
	clear(site.commit.store.observed)
	observed := 0
	site.watcher.observe = func(string, string) { observed++ }
	page := filepath.Join(site.baseDir, "page.html")
	info, err := os.Stat(page)
	if err != nil {
		t.Fatal(err)
	}

	if err := os.Chmod(page, 0o600); err != nil {
		t.Fatal(err)
	}
	lookAndJudge(site.watcher, base)
	lookAndJudge(site.watcher, base.Add(2*time.Second))
	if observed != 0 || lossRaised(t, site, "page.html") {
		t.Fatal("a new permission was taken for an edit")
	}

	item := "\n      <li>bravo</li>"
	watcherWrite(t, site.baseDir, "page.html", strings.Replace(before, item, strings.Repeat(" ", len(item)), 1))
	if err := os.Chtimes(page, time.Time{}, info.ModTime()); err != nil {
		t.Fatal(err)
	}
	lookAndJudge(site.watcher, base.Add(4*time.Second))
	lookAndJudge(site.watcher, base.Add(6*time.Second))
	if !lossRaised(t, site, "page.html") {
		t.Error("the item that was lost raised no data-loss event")
	}
	if observed != 0 {
		t.Error("a page no tab shows was told to the tabs")
	}
}

// A page in the dashboard comes from the service, so this host never served it. Catches: a Finder tag on it makes the tab
// say that the page was updated on disk, or an edit that kept its size and time is not told.
func TestTouchedPageInTheDashboard(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("a folder listing on Windows carries no change time")
	}
	site := controlTestRoot(t, "root-a")
	page := watcherWrite(t, site.baseDir, "page.html", watcherDocument("alpha"))
	site.watcher.learn()
	observed := 0
	site.watcher.observe = func(string, string) { observed++ }
	defer site.showPages([]string{"page.html"})()
	info, err := os.Stat(page)
	if err != nil {
		t.Fatal(err)
	}
	base := time.Now()

	if err := os.Chmod(page, 0o600); err != nil {
		t.Fatal(err)
	}
	lookAndJudge(site.watcher, base)
	lookAndJudge(site.watcher, base.Add(2*time.Second))
	if observed != 0 {
		t.Fatal("a new permission was taken for an edit")
	}
	watcherWrite(t, site.baseDir, "page.html", watcherDocument("ALPHA"))
	if err := os.Chtimes(page, time.Time{}, info.ModTime()); err != nil {
		t.Fatal(err)
	}
	lookAndJudge(site.watcher, base.Add(4*time.Second))
	lookAndJudge(site.watcher, base.Add(6*time.Second))
	if observed != 1 {
		t.Fatalf("the open tab was told %d times of the edit, want once", observed)
	}
}

// A clean build deletes a folder and writes it again seconds later while a page in it is open. Catches: the page that is
// back waits for the next full check.
func TestOpenPageThatComesBack(t *testing.T) {
	site := controlTestRoot(t, "root-a")
	watcherWrite(t, site.baseDir, "dist/app.html", "<p>one</p>")
	watcher := site.watcher
	watcher.learn()
	base := time.Now()
	watcher.fullAt = base.Add(time.Hour)
	defer watcher.watchPages([]string{"dist/app.html"})()
	turnAt(watcher, base)

	if err := os.RemoveAll(filepath.Join(site.baseDir, "dist")); err != nil {
		t.Fatal(err)
	}
	for after := watchOpenLook; after < 3*watchStability; after += watchOpenLook {
		turnAt(watcher, base.Add(after))
	}
	watcherWrite(t, site.baseDir, "dist/app.html", "<p>two!</p>")
	for after := 3 * watchStability; after <= 5*watchStability; after += watchOpenLook {
		turnAt(watcher, base.Add(after))
	}
	want := []string{"unlink dist/app.html", "unlinkDir dist", "addDir dist", "add dist/app.html"}
	if heard := watcherHeard(t, site.events); !slices.Equal(heard, want) {
		t.Fatalf("the rebuilt page was reported as %v, want %v", heard, want)
	}
}

// Catches: a new permission on a stylesheet reloads every open tab.
func TestTouchedStylesheetIsNotAnnounced(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("a folder listing on Windows carries no change time")
	}
	site := controlTestRoot(t, "root-a")
	path := watcherWrite(t, site.baseDir, "style.css", "p{}")
	watcher := site.watcher
	watcher.learn()
	announced := 0
	watcher.fileChanged = func(string, string, watchEntry) { announced++ }
	base := time.Now()
	if err := os.Chmod(path, 0o600); err != nil {
		t.Fatal(err)
	}
	lookAndJudge(watcher, base)
	lookAndJudge(watcher, base.Add(2*time.Second))
	if len(watcherHeard(t, site.events)) != 1 || announced != 0 {
		t.Fatalf("a new permission made %v and was announced %d times", watcherHeard(t, site.events), announced)
	}
	watcherWrite(t, site.baseDir, "style.css", "p{color:red}")
	lookAndJudge(watcher, base.Add(4*time.Second))
	lookAndJudge(watcher, base.Add(6*time.Second))
	if announced != 1 {
		t.Fatalf("an edit was announced %d times, want once", announced)
	}
}

func TestFullCheckWaitScalesWithTheCheck(t *testing.T) {
	cases := []struct {
		took     time.Duration
		reported bool
		viewed   bool
		want     time.Duration
	}{
		{0, false, false, watchPollInterval},
		{time.Millisecond, false, false, 150 * time.Millisecond},
		{100 * time.Microsecond, false, false, watchPollInterval},
		{10 * time.Millisecond, false, false, 1500 * time.Millisecond},
		{50 * time.Millisecond, false, false, 7500 * time.Millisecond},
		{time.Second, false, false, watchPollMax},
		{time.Millisecond, false, true, 150 * time.Millisecond},
		{50 * time.Millisecond, false, true, 2 * time.Second},
		{400 * time.Millisecond, false, true, 8 * time.Second},
		{time.Second, false, true, watchPollMax},
		{time.Millisecond, true, false, 10 * time.Minute},
		{300 * time.Millisecond, true, false, 30 * time.Minute},
		{time.Second, true, true, time.Hour},
	}
	for _, c := range cases {
		if got := fullCheckWait(c.took, c.reported, c.viewed); got != c.want {
			t.Errorf("fullCheckWait(%v, %v, %v) = %v, want %v", c.took, c.reported, c.viewed, got, c.want)
		}
	}
}
