package main

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/panphora/htmlclay/internal/appcore"
	"github.com/panphora/htmlclay/internal/server"
	"github.com/panphora/htmlclay/internal/versions"
)

// artifactPage is a page as Claude writes it: it keeps votes through window.claude and knows nothing of Hyperclay Desktop.
func artifactPage(heading string) string {
	return "<!doctype html>\r\n<html lang=\"en\">\n<head><meta charset=\"utf-8\"><title>Lunch</title></head>\n<body>\n<h1>" + heading + "</h1>\n" +
		"<script type=\"module\">\nconst db = await window.claude.use(\"db\");\nconst user = await window.claude.use(\"user\");\n</script>\n</body>\n</html>\n  "
}

// artifactLines are the two lines the host adds, with the line break in front of each.
var artifactLines = regexp.MustCompile(`\n<script type="application/json" merge="claude"[^>]*>[^<]*</script>|\n<script src="https://clayjs\.com/v1/artifact\.js"[^>]*></script>`)

type artifactApp struct {
	*app
	server *httptest.Server
	host   string
	path   string
	url    string
	votes  int
}

// openArtifacts serves a folder with one artifact in it. dir may hold the page already, as after a restart.
func openArtifacts(t *testing.T, home, dir, cfg string) *artifactApp {
	t.Helper()
	path := filepath.Join(dir, "lunch.html")
	if _, err := os.Stat(path); err != nil {
		writeTestFile(t, path, artifactPage("Lunch"))
	}
	a := newServiceTestApp(t, home, cfg)
	serveThroughDo(t, a, "serve-1", dir, "team")
	waitForServiceState(t, a, appcore.ServiceRunning, 20*time.Second)
	server := httptest.NewServer(http.HandlerFunc(a.serveHost))
	t.Cleanup(server.Close)
	host := servedHostName("team", servedTestPort)
	return &artifactApp{app: a, server: server, host: host, path: path, url: "http://" + host + "/lunch.html"}
}

func newArtifacts(t *testing.T) *artifactApp {
	t.Helper()
	serviceRepoTarget(t)
	home := evalTempHome(t)
	return openArtifacts(t, home, filepath.Join(home, "team"), t.TempDir())
}

func (a *artifactApp) document() string { return a.url }

func (a *artifactApp) file(t *testing.T) string {
	t.Helper()
	data, err := os.ReadFile(a.path)
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

// shown is the page as a browser loads it.
func (a *artifactApp) shown(t *testing.T) string {
	t.Helper()
	rec := servedRequest(t, a.app, http.MethodGet, a.host, strings.TrimPrefix(a.url, "http://"+a.host), "", map[string]string{"Sec-Fetch-Dest": "document", "Sec-Fetch-Mode": "navigate"})
	if rec.Code != http.StatusOK {
		t.Fatalf("the page = %d %s", rec.Code, rec.Body.String())
	}
	return rec.Body.String()
}

// taken is the page as the download page reads it, to pack it.
func (a *artifactApp) taken(t *testing.T) string {
	t.Helper()
	opened := map[string]string{"Sec-Fetch-Dest": "document", "Sec-Fetch-Mode": "navigate", "Sec-Fetch-Site": "none"}
	for _, path := range []string{"/_/download?page=%2Flunch.html", "/_/download.js"} {
		if rec := servedRequest(t, a.app, http.MethodGet, a.host, path, "", opened); rec.Code != http.StatusOK {
			t.Fatalf("%s = %d %s", path, rec.Code, rec.Body.String())
		}
	}
	rec := servedRequest(t, a.app, http.MethodGet, a.host, strings.TrimPrefix(a.url, "http://"+a.host), "", map[string]string{"Sec-Fetch-Dest": "empty", "Sec-Fetch-Mode": "cors", "Sec-Fetch-Site": "same-origin", "Clay-Source": "1", "Clay-Lines": "1"})
	if rec.Code != http.StatusOK {
		t.Fatalf("the page to download = %d %s", rec.Code, rec.Body.String())
	}
	return rec.Body.String()
}

// data is what a tab reads when it joins: the entries of the page's room.
func (a *artifactApp) data(t *testing.T, client string) (docs map[string]any, state map[string]any) {
	t.Helper()
	status, state := sheetRoomCall(t, a.server, a.host, a.document(), http.MethodGet, "/_/sync/data?client-id="+client, "", nil)
	stores, _ := state["stores"].(map[string]any)
	claude, _ := stores["claude"].(map[string]any)
	value, _ := claude["value"].(map[string]any)
	docs, ok := value["docs"].(map[string]any)
	if status != http.StatusOK || !ok {
		t.Fatalf("the room of the page = %d %v, want one with the data of the page", status, state)
	}
	return docs, state
}

// vote sends one entry from a tab, as artifact.js does.
func (a *artifactApp) vote(t *testing.T, client, name string) {
	t.Helper()
	_, state := a.data(t, client)
	a.votes++
	body, _ := json.Marshal(map[string]any{"conn": state["conn"], "epoch": state["epoch"], "name": "claude", "n": a.votes,
		"ops": []any{map[string]any{"op": "set", "path": []string{"docs", "votes/" + name}, "value": map[string]any{"n": 1}}}})
	status, answer := sheetRoomCall(t, a.server, a.host, a.document(), http.MethodPost, "/_/sync/data?client-id="+client, string(body), map[string]string{"Content-Type": "application/json"})
	if status != http.StatusOK || answer["seq"] == nil {
		t.Fatalf("the vote of %s = %d %v", name, status, answer)
	}
}

func within(t *testing.T, limit time.Duration, what string, ok func() bool) time.Duration {
	t.Helper()
	start := time.Now()
	for !ok() {
		if time.Since(start) > limit {
			t.Fatalf("after %v: %s", limit, what)
		}
		time.Sleep(50 * time.Millisecond)
	}
	return time.Since(start)
}

func (a *artifactApp) versions(t *testing.T) int {
	t.Helper()
	entries, _ := os.ReadDir(filepath.Join(filepath.Dir(a.path), ".hyperclay", "versions", "lunch"))
	count := 0
	for _, entry := range entries {
		if !strings.HasPrefix(entry.Name(), ".") {
			count++
		}
	}
	return count
}

func holds(text string, names ...string) bool {
	for _, name := range names {
		if !strings.Contains(text, "votes/"+name) {
			return false
		}
	}
	return true
}

func TestArtifactSaves(t *testing.T) {
	a := newArtifacts(t)
	page := a.file(t)

	// Catches: a page that is shown without the lines, or a file that changes because somebody opened it.
	if shown := a.shown(t); !strings.Contains(shown, `merge="claude" clay="live kept"`) || !strings.Contains(shown, `data-calls="db user"`) {
		t.Fatalf("the shown page lacks the lines:\n%s", shown)
	}
	// Catches: a download that is not there in a folder, or a copy that cannot keep data because nobody added any yet.
	if taken := a.taken(t); !strings.Contains(taken, `merge="claude" clay="live kept"`) || !strings.Contains(taken, `src="https://clayjs.com/v1/artifact.js"`) || a.file(t) != page {
		t.Fatalf("the page to download lacks the lines, or the file changed:\n%s", taken)
	}
	ana := openSheetTab(t, a.server, a.host, a.document(), "ana")
	if docs, _ := a.data(t, "ana"); len(docs) != 0 || a.file(t) != page {
		t.Fatalf("opening the page changed it, or its room holds %v", docs)
	}

	// Catches: a file that stays old while a tab is open, because only the last tab to leave saves it.
	a.vote(t, "ana", "ann")
	took := within(t, 12*time.Second, "the file lacks the vote while the tab is open", func() bool { return holds(a.file(t), "ann") })
	t.Logf("the file held the vote %v after it", took.Round(100*time.Millisecond))

	// Catches: a changed byte outside the tag and the script.
	if left := artifactLines.ReplaceAllString(a.file(t), ""); left != page {
		t.Fatalf("the file without its two lines is not the page Claude wrote:\n%q\n%q", left, page)
	}

	// Catches: a history that holds only votes, because every save of a vote makes a version.
	const before = 2 // the page as Claude wrote it, and the page with the first vote
	within(t, 3*time.Second, "the first vote made no version", func() bool { return a.versions(t) == before })
	a.vote(t, "ana", "bob")
	within(t, 12*time.Second, "the second vote never reached the file", func() bool { return holds(a.file(t), "ann", "bob") })
	time.Sleep(time.Second) // a version of this save would come a little after it
	if after := a.versions(t); after != before {
		t.Fatalf("a save with only new data made a version: %d, then %d", before, after)
	}

	// Catches: a vote that is lost when the tab closes before the save.
	a.vote(t, "ana", "cy")
	ana.cancel()
	within(t, 3*time.Second, "the last vote is lost with the tab", func() bool { return holds(a.file(t), "ann", "bob", "cy") })
}

// stop quits Hyperclay Desktop, as at the end of a day.
func (a *artifactApp) stop() {
	a.shutdown()
	a.served.Close()
	a.mu.Lock()
	a.service, a.served = nil, nil
	a.mu.Unlock()
}

func (a *artifactApp) settled(t *testing.T, heading string, names ...string) {
	t.Helper()
	within(t, 8*time.Second, "the new version lacks what people added", func() bool {
		return strings.Contains(a.file(t), "<h1>"+heading+"</h1>") && holds(a.file(t), names...)
	})
	if left := artifactLines.ReplaceAllString(a.file(t), ""); left != artifactPage(heading) {
		t.Fatalf("the new version without the two lines is not what Claude Code wrote:\n%q", left)
	}
}

// quiet fails when the file is written again: this app must not answer its own writes.
func (a *artifactApp) quiet(t *testing.T, ms time.Duration) {
	t.Helper()
	before, err := os.Stat(a.path)
	if err != nil {
		t.Fatal(err)
	}
	time.Sleep(ms * time.Millisecond)
	if after, err := os.Stat(a.path); err != nil || !after.ModTime().Equal(before.ModTime()) {
		t.Fatalf("the file was written again: %v, then %v (%v)", before.ModTime(), after.ModTime(), err)
	}
}

func recoveredCopies(a *artifactApp) int {
	entries, _ := os.ReadDir(filepath.Join(filepath.Dir(a.path), ".hyperclay", "recovered", "lunch"))
	return len(entries)
}

func TestArtifactOutsideRewrite(t *testing.T) {
	t.Run("while a tab is open", func(t *testing.T) {
		a := newArtifacts(t)
		openSheetTab(t, a.server, a.host, a.document(), "ana")
		a.vote(t, "ana", "ann")
		within(t, 12*time.Second, "the first vote never reached the file", func() bool { return holds(a.file(t), "ann") })

		// Catches: votes that are lost when Claude Code writes the file, the saved one and one that is only in the room.
		a.vote(t, "ana", "bob")
		writeTestFile(t, a.path, artifactPage("Lunch, second version"))
		a.settled(t, "Lunch, second version", "ann")
		a.vote(t, "ana", "cy")
		if docs, _ := a.data(t, "ana"); len(docs) != 3 {
			t.Fatalf("the room holds %v after the new version, want all three votes", docs)
		}
		within(t, 12*time.Second, "votes that were only in the room are lost", func() bool { return holds(a.file(t), "ann", "bob", "cy") })
		if copies := recoveredCopies(a); copies != 0 {
			t.Fatalf("%d recovered copies, want the votes joined and none", copies)
		}

		// Catches: an endless loop, where the app answers the file it has just written.
		a.quiet(t, 3000)

		// Catches: the older of two quick versions that comes back, or votes that only one of them gets.
		writeTestFile(t, a.path, artifactPage("Lunch, third version"))
		time.Sleep(300 * time.Millisecond)
		writeTestFile(t, a.path, artifactPage("Lunch, fourth version"))
		a.settled(t, "Lunch, fourth version", "ann", "bob", "cy")
		a.quiet(t, 2000)

		// Catches: a tab that is cut off, and its unsaved vote lost, because a program wrote a vote into the file itself.
		_, first := a.data(t, "ana")
		a.vote(t, "ana", "dee")
		writeTestFile(t, a.path, strings.Replace(a.file(t), `"votes/ann":`, `"votes/eve":{"n":1},"votes/ann":`, 1))
		within(t, 12*time.Second, "the vote in the file or the unsaved one is lost", func() bool { return holds(a.file(t), "ann", "bob", "cy", "dee", "eve") })
		if _, last := a.data(t, "ana"); last["epoch"] != first["epoch"] || recoveredCopies(a) != 0 {
			t.Fatalf("the tab got a new room (%v, then %v), or a recovered copy was made (%d)", first["epoch"], last["epoch"], recoveredCopies(a))
		}
	})

	t.Run("while the app was closed", func(t *testing.T) {
		serviceRepoTarget(t)
		home, cfg := evalTempHome(t), t.TempDir()
		dir := filepath.Join(home, "team")
		a := openArtifacts(t, home, dir, cfg)
		ana := openSheetTab(t, a.server, a.host, a.document(), "ana")
		a.vote(t, "ana", "ann")
		ana.cancel()
		within(t, 3*time.Second, "the vote never reached the file", func() bool { return holds(a.file(t), "ann") })
		a.stop()

		// Catches: votes that are lost when Claude Code writes the file while the app is closed and nobody opens the page.
		writeTestFile(t, a.path, artifactPage("Lunch, second version"))
		a = openArtifacts(t, home, dir, cfg)
		a.settled(t, "Lunch, second version", "ann")
		a.quiet(t, 2500)
		a.stop()

		// Catches: another page under the same name that gets the votes of the first one.
		other := strings.ReplaceAll(artifactPage("Another page, written with claude"), "window.claude.use", "fetch")
		writeTestFile(t, a.path, other)
		a = openArtifacts(t, home, dir, cfg)
		time.Sleep(3 * time.Second)
		if a.file(t) != other {
			t.Fatalf("a page that keeps no data was changed:\n%s", a.file(t))
		}
	})

	t.Run("a page that is written in two pieces", func(t *testing.T) {
		a := newArtifacts(t)
		ana := openSheetTab(t, a.server, a.host, a.document(), "ana")
		a.vote(t, "ana", "ann")
		ana.cancel()
		within(t, 3*time.Second, "the vote never reached the file", func() bool { return holds(a.file(t), "ann") })

		// Catches: half a page that is taken for a new version and written back, so that the other half is lost.
		page := artifactPage("Lunch, second version")
		slow, err := os.Create(a.path)
		if err != nil {
			t.Fatal(err)
		}
		defer slow.Close()
		half := strings.Index(page, "const user")
		if _, err := slow.WriteString(page[:half]); err != nil {
			t.Fatal(err)
		}
		time.Sleep(3 * time.Second)
		if a.file(t) != page[:half] {
			t.Fatalf("half a page was written back:\n%s", a.file(t))
		}
		if _, err := slow.WriteString(page[half:]); err != nil {
			t.Fatal(err)
		}
		a.settled(t, "Lunch, second version", "ann")
	})
}

// openArtifactByItself opens the page the way a double click does, in no served folder. store is the version history of
// an earlier run.
func openArtifactByItself(t *testing.T, home string, store *versions.Store) *artifactApp {
	t.Helper()
	path := filepath.Join(home, "Downloads", "lunch.html")
	if _, err := os.Stat(path); err != nil {
		writeTestFile(t, path, artifactPage("Lunch"))
	}
	a := newServiceTestApp(t, home, t.TempDir())
	if store != nil {
		a.rt.versions, a.rt.ls = store, server.NewLiveSync(store, a.rt.logger)
	}
	a.rt.ls.SetPageConverter(a.service.convertPage)
	a.rt.ls.SetFileData(a.service.keepFileData)
	opened := ""
	a.rt.launchBrowser = func(target string) error { opened = target; return nil }
	if refusal := a.openPath(path); refusal != nil {
		t.Fatalf("the page was not opened: %+v", refusal)
	}
	target, err := url.Parse(opened)
	if err != nil || target.Host == "" {
		t.Fatalf("the page opened at %q", opened)
	}
	host := httptest.NewServer(http.HandlerFunc(a.serveHost))
	t.Cleanup(host.Close)
	return &artifactApp{app: a, server: host, host: target.Host, path: path, url: "http://" + target.Host + target.EscapedPath()}
}

// listen opens the stream of one tab. heard gets the data of every named event the page listens to.
func (a *artifactApp) listen(t *testing.T, client string) (heard chan string, closeTab func()) {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	query := url.Values{"document-url": {a.document()}, "lane": {"live"}, "resume-id": {client}, "client-id": {client}}
	request, _ := http.NewRequestWithContext(ctx, http.MethodGet, a.server.URL+"/_/sync?"+query.Encode(), nil)
	request.Host = a.host
	request.Header.Set("Sec-Fetch-Site", "same-origin")
	response, err := http.DefaultClient.Do(request)
	if err != nil || response.StatusCode != http.StatusOK {
		t.Fatalf("the stream of a tab: %v %v", response, err)
	}
	heard = make(chan string, 64)
	go func() {
		defer response.Body.Close()
		lines := bufio.NewScanner(response.Body)
		for event := ""; lines.Scan(); {
			if name, ok := strings.CutPrefix(lines.Text(), "event: "); ok {
				event = name
			} else if data, ok := strings.CutPrefix(lines.Text(), "data: "); ok && strings.HasPrefix(event, "data") {
				heard <- data
			}
		}
	}()
	return heard, cancel
}

func TestArtifactOpenedByItself(t *testing.T) {
	serviceRepoTarget(t)
	home := evalTempHome(t)
	a := openArtifactByItself(t, home, nil)
	page := a.file(t)

	// Catches: a page that is shown without the lines, or a file that changes because somebody opened it.
	if shown := a.shown(t); !strings.Contains(shown, `merge="claude" clay="live kept"`) || !strings.Contains(shown, `data-calls="db user"`) || a.file(t) != page {
		t.Fatalf("the shown page lacks the lines, or the file changed:\n%s", shown)
	}
	if taken := a.taken(t); !strings.Contains(taken, `merge="claude" clay="live kept"`) || !strings.Contains(taken, `src="https://clayjs.com/v1/artifact.js"`) || a.file(t) != page {
		t.Fatalf("the page to download lacks the lines, or the file changed:\n%s", taken)
	}
	// Catches: a page that is told to keep its data in this browser, because the host does not say that it keeps it.
	_, meta := sheetRoomCall(t, a.server, a.host, a.document(), http.MethodGet, "/_/meta", "", nil)
	if document, _ := meta["document"].(map[string]any); !strings.Contains(fmt.Sprint(meta["extensions"]), "live-data") || document["writable"] != true {
		t.Fatalf("the host says %v, want live data that can be written", meta)
	}

	// Catches: two tabs of which one overwrites what the other added.
	_, closeAna := a.listen(t, "ana")
	ben, closeBen := a.listen(t, "ben")
	a.vote(t, "ana", "ann")
	a.vote(t, "ben", "bob")
	if docs, _ := a.data(t, "ana"); len(docs) != 2 {
		t.Fatalf("the room holds %v, want the votes of both tabs", docs)
	}
	// Catches: a tab that shows the votes of the other one only after a reload.
	select {
	case data := <-ben:
		if !holds(data, "ann") {
			t.Fatalf("the other tab heard %s, want the vote", data)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("the other tab never heard of the vote")
	}
	// Catches: a download without the votes of the last seconds.
	if taken := a.taken(t); !holds(taken, "ann", "bob") {
		t.Fatalf("the page to download lacks the votes:\n%s", taken)
	}
	within(t, 12*time.Second, "the file lacks the votes while the tabs are open", func() bool { return holds(a.file(t), "ann", "bob") })
	if left := artifactLines.ReplaceAllString(a.file(t), ""); left != page {
		t.Fatalf("the file without its two lines is not the page Claude wrote:\n%q", left)
	}

	// Catches: votes that are lost when Claude Code writes the file, the saved ones and one that is only in the room.
	a.vote(t, "ana", "cy")
	writeTestFile(t, a.path, artifactPage("Lunch, second version"))
	a.settled(t, "Lunch, second version", "ann", "bob")
	within(t, 12*time.Second, "a vote that was only in the room is lost", func() bool { return holds(a.file(t), "ann", "bob", "cy") })
	a.quiet(t, 3000)

	// Catches: a vote that is lost when the last tab closes before the save.
	store := a.rt.versions
	before, _, _ := store.Count(a.path, []byte(a.file(t)))
	a.vote(t, "ben", "dee")
	closeAna()
	closeBen()
	within(t, 3*time.Second, "the last vote is lost with the tabs", func() bool { return holds(a.file(t), "ann", "bob", "cy", "dee") })
	// Catches: a history that holds only votes, because every save of a vote makes a version.
	if after, _, _ := store.Count(a.path, []byte(a.file(t))); before < 2 || after != before {
		t.Fatalf("a save with only new data made a version: %d, then %d", before, after)
	}

	// Catches: votes that are lost when Claude Code writes the file while the app is closed.
	a.stop()
	writeTestFile(t, a.path, artifactPage("Lunch, third version"))
	time.Sleep(1200 * time.Millisecond)
	a = openArtifactByItself(t, home, store)
	if shown := a.shown(t); !holds(shown, "ann", "bob", "cy", "dee") || !strings.Contains(shown, "Lunch, third version") {
		t.Fatalf("the new version is shown without the votes:\n%s", shown)
	}
	a.settled(t, "Lunch, third version", "ann", "bob", "cy", "dee")

	// Catches: half a page that is taken for a new version and written back, because somebody opened it in the middle.
	next := artifactPage("Lunch, fourth version")
	writeTestFile(t, a.path, next[:strings.Index(next, "const user")])
	time.Sleep(1200 * time.Millisecond)
	a.shown(t)
	if holds(a.file(t), "ann") {
		t.Fatalf("half a page was written back:\n%s", a.file(t))
	}
	writeTestFile(t, a.path, next)
	time.Sleep(1200 * time.Millisecond)
	a.shown(t)
	a.settled(t, "Lunch, fourth version", "ann", "bob", "cy", "dee")
}
