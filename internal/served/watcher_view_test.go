package served

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"
)

// treeRows is a tree by path, each row as "kind size time".
func treeRows(tree watchTree) map[string]string {
	rows := make(map[string]string, len(tree.Entries))
	for _, row := range tree.Entries {
		rows[row[0].(string)] = fmt.Sprint(row[1:]...)
	}
	return rows
}

// followTree applies the frames after the tree's cursor to its rows, the way the dashboard's list does.
func followTree(t *testing.T, ring *eventRing, tree watchTree) map[string]string {
	t.Helper()
	rows := treeRows(tree)
	passed := strings.HasSuffix(tree.Cursor, ":0")
	for _, frame := range eventFrames(t, ring) {
		if !passed {
			passed = frame["cursor"] == tree.Cursor
			continue
		}
		rel, kind := frame["rel"].(string), "f"
		switch frame["event"] {
		case "unlink", "unlinkDir":
			delete(rows, rel)
			continue
		case "addDir":
			kind = "d"
		}
		if frame["link"] == true {
			delete(rows, rel)
			continue
		}
		rows[rel] = fmt.Sprint(kind, int64(frame["size"].(float64)), int64(frame["mtime"].(float64)))
	}
	return rows
}

// Catches: a link, or what is in an ignored folder, in the dashboard's list; a page or a folder that this user may not read
// missing from it; and a folder that is not served answered as an empty one.
func TestTreeListsWhatIsInTheFolder(t *testing.T) {
	site := controlTestRoot(t, "root-a")
	server := controlTestServer(t, site)
	at := time.UnixMilli(1700000000123)
	page := watcherWrite(t, site.baseDir, "area/page.html", "<p>one</p>")
	watcherWrite(t, site.baseDir, "locked/inside.html", "<p>one</p>")
	watcherWrite(t, site.baseDir, "node_modules/x.js", "x")
	watcherWrite(t, site.baseDir, ".trash/old.html", "x")
	if runtime.GOOS != "windows" {
		if err := os.Symlink("area/page.html", filepath.Join(site.baseDir, "link.html")); err != nil {
			t.Fatal(err)
		}
		for _, path := range []string{page, filepath.Join(site.baseDir, "locked")} {
			if err := os.Chmod(path, 0); err != nil {
				t.Fatal(err)
			}
		}
		t.Cleanup(func() { os.Chmod(filepath.Join(site.baseDir, "locked"), 0o755) })
	}
	for _, path := range []string{page, filepath.Join(site.baseDir, "area"), filepath.Join(site.baseDir, "locked")} {
		if err := os.Chtimes(path, at, at); err != nil {
			t.Fatal(err)
		}
	}
	site.watcher.learn()

	status, answer := controlJSON(t, server, controlSecret, http.MethodGet, "/v1/tree?root=root-a", nil)
	if status != http.StatusOK || answer["root"] != "root-a" || answer["missing"] != false || answer["cursor"] != site.events.currentCursor() {
		t.Fatalf("GET /v1/tree = %d %v", status, answer)
	}
	rows := []string{}
	for _, entry := range answer["entries"].([]any) {
		row := entry.([]any)
		rows = append(rows, fmt.Sprint(row[0], " ", row[1], " ", int64(row[2].(float64)), " ", int64(row[3].(float64))))
	}
	want := []string{"area d 0 1700000000123", "area/page.html f 10 1700000000123", "locked d 0 1700000000123"}
	if runtime.GOOS == "windows" || os.Geteuid() == 0 {
		rows = slices.DeleteFunc(rows, func(row string) bool { return strings.HasPrefix(row, "locked/") })
	}
	if !slices.Equal(rows, want) {
		t.Fatalf("the list is %q, want %q", rows, want)
	}
	if status, answer := controlJSON(t, server, controlSecret, http.MethodGet, "/v1/tree?root=root-b", nil); status != http.StatusBadRequest {
		t.Fatalf("a folder that is not served answered %d %v", status, answer)
	}
}

// Catches: a change that falls between the list and its cursor, which the dashboard then never shows, or shows twice.
func TestTreeAndItsCursorMatchWhileFilesChange(t *testing.T) {
	site := controlTestRoot(t, "root-a")
	site.watcher.start()
	defer site.watcher.stop()

	const files = 400
	go func() {
		for i := range files {
			os.WriteFile(filepath.Join(site.baseDir, fmt.Sprintf("page-%03d.html", i)), []byte("<p>one</p>"), 0o644)
			time.Sleep(time.Millisecond)
		}
	}()
	var trees []watchTree
	for deadline := time.Now().Add(15 * time.Second); ; {
		tree := site.watcher.tree()
		if len(trees) == 0 || len(tree.Entries) != len(trees[len(trees)-1].Entries) {
			trees = append(trees, tree)
		}
		if len(tree.Entries) == files {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("%d of %d files are in the list", len(tree.Entries), files)
		}
	}
	added := map[string]int{}
	for i, frame := range eventFrames(t, site.events) {
		added[frame["cursor"].(string)] = i + 1
	}
	for _, tree := range trees {
		if len(tree.Entries) != added[tree.Cursor] {
			t.Fatalf("a list of %d files has the cursor of frame %d", len(tree.Entries), added[tree.Cursor])
		}
	}
	if len(trees) < 3 {
		t.Fatalf("only %d lists were taken while files were made", len(trees))
	}
}

// Catches: the dashboard goes on listing a folder that is not there, or stays empty when it is back, also when it was
// missing from the start.
func TestTreeOfAFolderThatIsGone(t *testing.T) {
	site := controlTestRoot(t, "root-a")
	watcherWrite(t, site.baseDir, "page.html", "<p>one</p>")
	away := site.baseDir + " away"
	move := func(from, to string) {
		t.Helper()
		if err := os.Rename(from, to); err != nil {
			t.Fatal(err)
		}
	}
	t.Cleanup(func() { os.RemoveAll(away) })
	listed := func(what string, want bool) {
		t.Helper()
		tree := site.watcher.tree()
		if tree.Missing == want || (len(tree.Entries) > 0) != want {
			t.Fatalf("%s: missing is %v with %d entries", what, tree.Missing, len(tree.Entries))
		}
	}

	move(site.baseDir, away)
	site.watcher.learn()
	base := time.Now()
	listed("missing from the start", false)
	move(away, site.baseDir)
	turnAt(site.watcher, base)
	listed("appeared", true)
	move(site.baseDir, away)
	lookAndJudge(site.watcher, base.Add(2*time.Second))
	listed("gone", false)
	move(away, site.baseDir)
	lookAndJudge(site.watcher, base.Add(4*time.Second))
	listed("back", true)

	told := []any{}
	for _, frame := range eventFrames(t, site.events) {
		if frame["type"] != "folder" || frame["root"] != "root-a" {
			t.Fatalf("the folder reported %v", frame)
		}
		told = append(told, frame["present"])
	}
	if want := []any{true, false, true}; !slices.Equal(told, want) {
		t.Fatalf("the list was told %v, want %v", told, want)
	}
}

// With 100,000 files a full check comes every 8 seconds at best. Catches: a new name, or a new size in the folder on the
// screen, waits for it; and a dashboard that was closed keeps the disk busy.
func TestWatcherViewKeepsTheListFresh(t *testing.T) {
	site := controlTestRoot(t, "root-a")
	for _, rel := range []string{"area/deep/page.html", "shown/page.html", "other/page.html"} {
		watcherWrite(t, site.baseDir, rel, "<p>one</p>")
	}
	base := time.Now()
	deep := filepath.Join(site.baseDir, "area", "deep")
	if err := os.Chtimes(deep, base.Add(-time.Hour), base.Add(-time.Hour)); err != nil {
		t.Fatal(err)
	}
	watcher := site.watcher
	watcher.learn()
	watcher.took = time.Second
	watcher.fullAt = base.Add(time.Hour)

	woken := func(what string) {
		t.Helper()
		select {
		case <-watcher.wake:
		default:
			t.Errorf("the watcher sleeps on after %s", what)
		}
	}
	closeList := watcher.watchList()
	woken("a dashboard opened")
	watcher.showFolder("shown")
	woken("a folder was opened in it")
	if wait := turnAt(watcher, base); wait > watchViewed+time.Second {
		t.Errorf("with a dashboard open the next look is %v away", wait)
	}
	watcherWrite(t, site.baseDir, "area/deep/new.html", "<p>new</p>")
	watcherWrite(t, site.baseDir, "shown/page.html", "<p>two!</p>")
	watcherWrite(t, site.baseDir, "other/page.html", "<p>two!</p>")
	turnAt(watcher, base.Add(watchViewed+100*time.Millisecond))
	turnAt(watcher, base.Add(watchViewed+100*time.Millisecond+watchStability))
	want := []string{"add area/deep/new.html", "change shown/page.html"}
	if heard := watcherHeard(t, site.events); !slices.Equal(heard, want) {
		t.Fatalf("three seconds later the list heard %v, want %v", heard, want)
	}
	folder, err := os.Stat(deep)
	if err != nil {
		t.Fatal(err)
	}
	if row, want := treeRows(watcher.tree())["area/deep"], fmt.Sprint("d", 0, folder.ModTime().UnixMilli()); row != want {
		t.Fatalf("the folder with the new page is listed as %q, want %q", row, want)
	}

	closeList()
	turnAt(watcher, base.Add(10*time.Second))
	if wait := turnAt(watcher, base.Add(10*time.Second)); wait < watchViewed {
		t.Fatalf("with the dashboard closed the next look is %v away, want the next full check", wait)
	}
}

// Catches: a dashboard that opens just after a full check of a large folder waits 15 seconds for the next.
func TestWatcherViewBringsTheFullCheckForward(t *testing.T) {
	site := controlTestRoot(t, "root-a")
	page := watcherWrite(t, site.baseDir, "area/page.html", "<p>one</p>")
	watcher := site.watcher
	watcher.learn()
	watcher.took = 200 * time.Millisecond
	base := time.Now()
	watcher.fullAt = base.Add(watchPollMax)
	defer watcher.watchList()()
	turnAt(watcher, base)

	if err := os.WriteFile(page, []byte("<p>two!</p>"), 0o644); err != nil {
		t.Fatal(err)
	}
	turnAt(watcher, base.Add(4*time.Second))
	turnAt(watcher, base.Add(5*time.Second))
	if heard := watcherHeard(t, site.events); !slices.Equal(heard, []string{"change area/page.html"}) {
		t.Fatalf("five seconds after the dashboard opened it heard %v, want the edit", heard)
	}
}

// Catches: a folder somebody opens in the dashboard is not looked at, or the top folder, whose name is empty, is taken for
// no folder; and a view that does not end with its stream.
func TestWatcherViewRoutes(t *testing.T) {
	site := controlTestRoot(t, "root-a")
	server := httptest.NewServer(newControlHandler(controlSecret, testControlRoots{site}, site.events, newServiceLink(site.events, servicePeer{})))
	t.Cleanup(server.Close)
	watcherWrite(t, site.baseDir, "area/page.html", "<p>one</p>")
	watcherWrite(t, site.baseDir, "page.html", "<p>one</p>")
	watcher := site.watcher
	watcher.learn()
	base := time.Now()
	watcher.fullAt = base.Add(time.Hour)

	for step, folder := range []string{"area", ""} {
		at := base.Add(time.Duration(step) * 10 * time.Second)
		page := childOf(folder, "page.html")
		watcherWrite(t, site.baseDir, page, "<p>two!</p>")
		if status, answer := controlJSON(t, server, controlSecret, http.MethodPost, "/v1/look", map[string]string{"root": "root-a", "folder": folder}); status != http.StatusOK {
			t.Fatalf("POST /v1/look for %q = %d %v", folder, status, answer)
		}
		turnAt(watcher, at)
		turnAt(watcher, at.Add(watchStability))
		if heard := watcherHeard(t, site.events); !slices.Contains(heard, "change "+page) {
			t.Fatalf("after a look at %q the list heard %v", folder, heard)
		}
	}

	ctx, closeStream := context.WithCancel(context.Background())
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, server.URL+"/v1/events?view=root-a", nil)
	if err != nil {
		t.Fatal(err)
	}
	request.Header.Set("Authorization", "Bearer "+controlSecret)
	response, err := http.DefaultClient.Do(request)
	if err != nil {
		t.Fatal(err)
	}
	defer response.Body.Close()
	if viewed, _, _ := watcher.dashboard(); !viewed {
		t.Fatal("an open stream with a view is not a view")
	}
	closeStream()
	for deadline := time.Now().Add(5 * time.Second); ; time.Sleep(5 * time.Millisecond) {
		if viewed, _, _ := watcher.dashboard(); !viewed {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("the stream is closed and its view goes on")
		}
	}
}

// stormList is what the dashboard should list of a storm's folder.
func stormList(t *testing.T, base string) map[string]string {
	t.Helper()
	rows := map[string]string{}
	for rel, entry := range stormDisk(t, base) {
		switch {
		case entry.link:
		case entry.kind == watchDir:
			rows[rel] = "d"
		default:
			rows[rel] = fmt.Sprint("f", entry.size, entry.mtime/int64(time.Millisecond))
		}
	}
	return rows
}

// checkStormList fails unless a list that was taken during the storm and followed the frames since is what is on disk. A
// folder's own time is not compared: it has no frame.
func checkStormList(t *testing.T, seed uint64, ring *eventRing, tree watchTree, base string) {
	t.Helper()
	rows := followTree(t, ring, tree)
	for rel, row := range rows {
		if strings.HasPrefix(row, "d") {
			rows[rel] = "d"
		}
	}
	disk := stormList(t, base)
	for rel, row := range disk {
		if rows[rel] != row {
			t.Fatalf("seed %d: %s is listed as %q, want %q", seed, rel, rows[rel], row)
		}
	}
	if len(rows) != len(disk) {
		t.Fatalf("seed %d: %d names are listed, want %d", seed, len(rows), len(disk))
	}
}
