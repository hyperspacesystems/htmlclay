package main

import (
	"bytes"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/panphora/htmlclay/internal/versions"
)

// What may go wrong with a page Claude wrote while people add data to it: programs that write it slowly, twice or in
// another encoding, a page that is deleted, a folder on two computers, and a folder that cannot be written.

var voteIn = regexp.MustCompile(`"votes/(\w+)":\{"n":(\d+)\}`)

var saveToken = regexp.MustCompile(`savetoken="([^"]+)"`)

// votes lists the entries of a page with their values: "ann=1 bob=1".
func votes(text string) string {
	found := []string{}
	for _, each := range voteIn.FindAllStringSubmatch(text, -1) {
		found = append(found, each[1]+"="+each[2])
	}
	return strings.Join(found, " ")
}

// change sends one operation from a tab: a value for an entry, or none to take it out.
func (a *artifactApp) change(t *testing.T, client, name, value string) {
	t.Helper()
	_, state := a.data(t, client)
	a.votes++
	op := fmt.Sprintf(`{"op":"del","path":["docs","votes/%s"]}`, name)
	if value != "" {
		op = fmt.Sprintf(`{"op":"set","path":["docs","votes/%s"],"value":%s}`, name, value)
	}
	body := fmt.Sprintf(`{"conn":%q,"epoch":%q,"name":"claude","n":%d,"ops":[%s]}`, state["conn"], state["epoch"], a.votes, op)
	status, answer := sheetRoomCall(t, a.server, a.host, a.document(), http.MethodPost, "/_/sync/data?client-id="+client, body, map[string]string{"Content-Type": "application/json"})
	if status != http.StatusOK || answer["seq"] == nil {
		t.Fatalf("the change of %s = %d %v", name, status, answer)
	}
}

// voted has one tab add entries, and waits until the file holds them and the tab is gone.
func (a *artifactApp) voted(t *testing.T, client string, names ...string) {
	t.Helper()
	leave := a.visit(t, client)
	for _, name := range names {
		a.vote(t, client, name)
	}
	leave()
	within(t, 4*time.Second, "the votes never reached the file", func() bool { return holds(a.file(t), names...) })
}

// visit opens the page in one tab, in a served folder or by itself.
func (a *artifactApp) visit(t *testing.T, client string) (leave func()) {
	t.Helper()
	a.shown(t)
	if strings.HasPrefix(a.host, "team.") {
		return openSheetTab(t, a.server, a.host, a.document(), client).cancel
	}
	_, leave = a.listen(t, client)
	time.Sleep(200 * time.Millisecond)
	return leave
}

// inPieces writes a page the way a program does that prints it bit by bit, and does something in the middle.
func inPieces(t *testing.T, path, page, cut string, middle func()) {
	t.Helper()
	out, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	defer out.Close()
	half := strings.Index(page, cut)
	if _, err := out.WriteString(page[:half]); err != nil {
		t.Fatal(err)
	}
	middle()
	if _, err := out.WriteString(page[half:]); err != nil {
		t.Fatal(err)
	}
}

// holding lists the versions of the page that hold text.
func (a *artifactApp) holding(t *testing.T, text string) (names []string) {
	t.Helper()
	if !strings.HasPrefix(a.host, "team.") {
		key := versions.Key(a.path, []byte(a.file(t)))
		entries, err := a.rt.versions.List(key, a.path)
		if err != nil {
			t.Fatal(err)
		}
		for _, entry := range entries {
			if data, err := a.rt.versions.Read(key, a.path, entry.Name); err == nil && strings.Contains(string(data), text) {
				names = append(names, entry.Name)
			}
		}
		return names
	}
	folder := filepath.Join(filepath.Dir(a.path), ".hyperclay", "versions", "lunch")
	entries, err := os.ReadDir(folder)
	if err != nil {
		t.Fatal(err)
	}
	for _, entry := range entries {
		data, _ := os.ReadFile(filepath.Join(folder, entry.Name()))
		if !strings.HasPrefix(entry.Name(), ".") && strings.Contains(string(data), text) {
			names = append(names, entry.Name())
		}
	}
	return names
}

func TestArtifactWrittenSlowly(t *testing.T) {
	// The page is cut after its first call to Claude, and before it: then the first half asks for no data at all.
	for name, cut := range map[string]string{"after its first call": "const user", "before its script": "<script"} {
		t.Run(name, func(t *testing.T) {
			a := newArtifacts(t)
			a.voted(t, "ana", "ann")
			leave := a.visit(t, "ben")
			a.vote(t, "ben", "bob")

			// Catches: half a page that stays for ever, because the save of a vote replaced the file a program was still
			// writing. And an open page that can keep nothing meanwhile.
			inPieces(t, a.path, artifactPage("second"), cut, func() {
				time.Sleep(time.Second)
				a.vote(t, "ben", "cy")
				leave()
				time.Sleep(2 * time.Second)
				if half := a.file(t); strings.Contains(half, "votes/") {
					t.Errorf("half a page was written back:\n%s", half)
				}
			})
			a.settled(t, "second", "ann", "bob", "cy")
		})
	}
}

func TestArtifactQuitWhileItIsWritten(t *testing.T) {
	serviceRepoTarget(t)
	page := artifactPage("second")

	// Catches: the votes since the last save, lost because the app quit while a program had written half of the page.
	served := func(t *testing.T, half string) {
		home, cfg := evalTempHome(t), t.TempDir()
		a := openArtifacts(t, home, filepath.Join(home, "team"), cfg)
		a.voted(t, "ana", "ann")
		a.visit(t, "ben")
		a.vote(t, "ben", "bob")
		writeTestFile(t, a.path, half)
		time.Sleep(time.Second)
		a.stop()
		writeTestFile(t, a.path, page)
		a = openArtifacts(t, home, filepath.Join(home, "team"), cfg)
		a.settled(t, "second", "ann", "bob")
	}
	t.Run("in a served folder", func(t *testing.T) { served(t, page[:strings.Index(page, "const user")]) })
	t.Run("in a served folder, before its script", func(t *testing.T) { served(t, page[:strings.Index(page, "<script")]) })
	t.Run("by itself", func(t *testing.T) {
		half := page[:strings.Index(page, "const user")]
		home := evalTempHome(t)
		a := openArtifactByItself(t, home, nil)
		a.voted(t, "ana", "ann")
		a.visit(t, "ben")
		a.vote(t, "ben", "bob")
		writeTestFile(t, a.path, half)
		store := a.rt.versions
		a.stop()
		if a.file(t) != half {
			t.Fatalf("half a page was written back:\n%s", a.file(t))
		}
		writeTestFile(t, a.path, page)
		time.Sleep(1200 * time.Millisecond)
		a = openArtifactByItself(t, home, store)
		a.shown(t)
		a.settled(t, "second", "ann", "bob")
	})
}

func TestArtifactDeletedAndWrittenAgain(t *testing.T) {
	a := newArtifacts(t)
	a.voted(t, "ana", "ann")
	os.Remove(a.path)
	time.Sleep(1300 * time.Millisecond)
	writeTestFile(t, a.path, artifactPage("second"))

	// Catches: a page nobody can vote on until the app is started again.
	a.settled(t, "second", "ann")
	a.voted(t, "ben", "bob")
	if got := votes(a.file(t)); got != "ann=1 bob=1" {
		t.Fatalf("the file holds %q", got)
	}
}

func TestArtifactInAnotherEncoding(t *testing.T) {
	serviceRepoTarget(t)
	// What Python writes on Windows when nobody names an encoding.
	page := strings.Replace(artifactPage("second"), "Lunch", "caf\xe9 \x96 M\xfcller", 1)
	check := func(t *testing.T, a *artifactApp) {
		a.voted(t, "ana", "ann")
		leave := a.visit(t, "ben")
		a.vote(t, "ben", "bob")
		writeTestFile(t, a.path, page)
		time.Sleep(1500 * time.Millisecond)
		leave()
		a.shown(t)
		time.Sleep(1500 * time.Millisecond)
		// Catches: a page whose letters are replaced by the sign for "unknown", with no copy of it left.
		if a.file(t) != page {
			t.Fatalf("the page was written again:\n%q", a.file(t))
		}
		// Catches: votes that are gone for good because one version could not hold them.
		writeTestFile(t, a.path, artifactPage("third"))
		time.Sleep(1200 * time.Millisecond)
		a.shown(t)
		a.settled(t, "third", "ann", "bob")
	}
	t.Run("in a served folder", func(t *testing.T) { check(t, newArtifacts(t)) })
	t.Run("by itself", func(t *testing.T) { check(t, openArtifactByItself(t, evalTempHome(t), nil)) })
}

// Two computers share a folder through Dropbox, and Hyperclay Desktop runs on both.
func TestArtifactInASharedFolder(t *testing.T) {
	serviceRepoTarget(t)
	homeHere, homeThere := evalTempHome(t), evalTempHome(t)
	here := openArtifacts(t, homeHere, filepath.Join(homeHere, "team"), t.TempDir())
	there := openArtifacts(t, homeThere, filepath.Join(homeThere, "team"), t.TempDir())
	here.voted(t, "ana", "ann", "bob")
	time.Sleep(time.Second)
	writeTestFile(t, there.path, here.file(t))
	time.Sleep(1500 * time.Millisecond)
	leave := there.visit(t, "ben")
	there.change(t, "ben", "ann", `{"n":2}`)
	leave()
	within(t, 4*time.Second, "the change never reached the file", func() bool { return votes(there.file(t)) == "ann=2 bob=1" })

	// Catches: a computer that puts back the value it knows, which the other one answers, and so on without end.
	writeTestFile(t, here.path, there.file(t))
	here.quiet(t, 4000)
	if got := votes(here.file(t)); got != "ann=2 bob=1" {
		t.Fatalf("the file of the other computer became %q", got)
	}
	if docs, _ := here.data(t, "ana"); fmt.Sprint(docs["votes/ann"]) != "map[n:2]" {
		t.Fatalf("the page shows %v", docs)
	}
}

func TestArtifactTakenOut(t *testing.T) {
	serviceRepoTarget(t)
	check := func(t *testing.T, a *artifactApp) {
		a.voted(t, "ana", "ann")
		a.voted(t, "ben", "bob")
		// Catches: a history that holds only votes, because each visit makes a version.
		time.Sleep(time.Second)
		if found := a.holding(t, "votes/bob"); len(found) != 0 {
			t.Fatalf("the second vote made a version within the hour: %v", found)
		}
		leave := a.visit(t, "cy")
		a.change(t, "cy", "ann", "")
		a.change(t, "cy", "bob", "")
		leave()
		within(t, 4*time.Second, "the votes stay in the file", func() bool { return votes(a.file(t)) == "" })
		time.Sleep(500 * time.Millisecond)
		// Catches: entries somebody clears by mistake and finds in no version.
		if len(a.holding(t, "votes/bob")) == 0 {
			t.Fatal("no version holds the last vote that was taken out")
		}
	}
	t.Run("in a served folder", func(t *testing.T) { check(t, newArtifacts(t)) })
	t.Run("by itself", func(t *testing.T) { check(t, openArtifactByItself(t, evalTempHome(t), nil)) })
}

func TestArtifactRestored(t *testing.T) {
	serviceRepoTarget(t)
	home, cfg := evalTempHome(t), t.TempDir()
	a := openArtifacts(t, home, filepath.Join(home, "team"), cfg)
	a.voted(t, "ana", "ann")
	time.Sleep(1500 * time.Millisecond)
	writeTestFile(t, a.path, artifactPage("second"))
	a.settled(t, "second", "ann")
	leave := a.visit(t, "ben")
	a.vote(t, "ben", "bob")
	a.change(t, "ben", "ann", "")
	leave()
	within(t, 4*time.Second, "the changes never reached the file", func() bool { return votes(a.file(t)) == "bob=1" })

	// Without a room that remembers what was taken out.
	a.stop()
	a = openArtifacts(t, home, filepath.Join(home, "team"), cfg)
	old := ""
	for _, name := range a.holding(t, "<h1>Lunch</h1>") {
		data, _ := os.ReadFile(filepath.Join(filepath.Dir(a.path), ".hyperclay", "versions", "lunch", name))
		if holds(string(data), "ann") {
			old = name
		}
	}
	token := saveToken.FindStringSubmatch(a.shown(t))[1]
	status, answer := sheetRoomCall(t, a.server, a.host, a.document(), http.MethodPost, "/_/restore/"+token+"/"+old, "", map[string]string{"Save-Token": token, "Content-Type": "application/json"})
	if old == "" || status != http.StatusOK {
		t.Fatalf("the restore of %q = %d %v", old, status, answer)
	}
	// Catches: an older page that brings its old votes back over those of today.
	within(t, 3*time.Second, "the older page never came", func() bool { return strings.Contains(a.file(t), "<h1>Lunch</h1>") })
	time.Sleep(time.Second)
	if got := votes(a.file(t)); got != "bob=1" {
		t.Fatalf("the older page came with %q, want the votes of today", got)
	}
}

func TestArtifactInAFolderThatCannotBeWritten(t *testing.T) {
	if runtime.GOOS == "windows" || os.Geteuid() == 0 {
		t.Skip("the mode of a folder stops nobody here")
	}
	serviceRepoTarget(t)
	a := openArtifactByItself(t, evalTempHome(t), nil)
	folder := filepath.Dir(a.path)
	t.Cleanup(func() { os.Chmod(folder, 0o755) })
	writable := func() any {
		_, meta := sheetRoomCall(t, a.server, a.host, a.document(), http.MethodGet, "/_/meta", "", nil)
		document, _ := meta["document"].(map[string]any)
		return document["writable"]
	}

	// Catches: a history that fills up with one page, because every try to write it makes a version.
	a.visit(t, "ana")
	a.vote(t, "ana", "ann")
	os.Chmod(folder, 0o555)
	time.Sleep(14 * time.Second)
	if found := a.holding(t, "<h1>Lunch</h1>"); len(found) > 2 {
		t.Fatalf("%d versions of a page that was never written", len(found))
	}
	os.Chmod(folder, 0o755)
	within(t, 70*time.Second, "the vote never reached the file after the folder could be written again", func() bool { return holds(a.file(t), "ann") })

	// Catches: votes that look kept in a folder where nothing can be.
	os.Chmod(folder, 0o555)
	b := openArtifactByItself(t, filepath.Dir(folder), a.rt.versions)
	b.shown(t)
	a = b
	if got := writable(); got != false {
		t.Fatalf("writable = %v in a folder that cannot be written", got)
	}
	status, _ := sheetRoomCall(t, a.server, a.host, a.document(), http.MethodGet, "/_/sync/data?client-id=ben", "", nil)
	if status != http.StatusForbidden {
		t.Fatalf("the room of the page = %d, want 403", status)
	}
}

// On Windows a file that another program holds open cannot be replaced. A folder that takes no new files stands for that.
func TestArtifactHeldByAnotherProgram(t *testing.T) {
	if runtime.GOOS == "windows" || os.Geteuid() == 0 {
		t.Skip("the mode of a folder stops nobody here")
	}
	for name, open := range map[string]bool{"while it is open": true, "while nobody has it open": false} {
		t.Run(name, func(t *testing.T) {
			a := newArtifacts(t)
			a.voted(t, "ana", "ann")
			if open {
				a.visit(t, "ben")
			}
			folder := filepath.Dir(a.path)
			t.Cleanup(func() { os.Chmod(folder, 0o755) })

			// Catches: a new version that stays without the votes, because the only try to write them was refused.
			os.Chmod(folder, 0o555)
			writeTestFile(t, a.path, artifactPage("second"))
			time.Sleep(4 * time.Second)
			if holds(a.file(t), "ann") {
				t.Fatal("the vote is in a file that could not be replaced")
			}
			os.Chmod(folder, 0o755)
			within(t, 12*time.Second, "the vote never came back after the file was free", func() bool { return holds(a.file(t), "ann") })
			a.settled(t, "second", "ann")
			if found := a.holding(t, "<h1>second</h1>"); len(found) > 3 {
				t.Fatalf("%d versions of one new page", len(found))
			}
		})
	}
}

func TestArtifactWrittenAgainAndAgain(t *testing.T) {
	a := newArtifacts(t)
	a.voted(t, "ana", "ann")
	page := artifactPage("second")
	for i := 0; i < 5; i++ {
		writeTestFile(t, a.path, page)
		a.settled(t, "second", "ann")
		time.Sleep(200 * time.Millisecond)
	}
	// Catches: this app and a program that puts the same file back each time, writing for ever.
	writeTestFile(t, a.path, page)
	a.quiet(t, 3000)
	if a.file(t) != page {
		t.Fatalf("the file was written back once more:\n%s", a.file(t))
	}
	// Catches: votes that are lost for good after that.
	a.voted(t, "ben", "bob")
	if got := votes(a.file(t)); got != "ann=1 bob=1" {
		t.Fatalf("the file holds %q", got)
	}
}

func TestArtifactAfterTheQuit(t *testing.T) {
	serviceRepoTarget(t)
	a := openArtifactByItself(t, evalTempHome(t), nil)
	a.visit(t, "ana")
	a.vote(t, "ana", "ann")
	service := a.service

	// Catches: the votes of the last seconds, lost because the quit does not save pages opened by themselves.
	a.shutdown()
	if !holds(a.file(t), "ann") {
		t.Fatal("the last vote is lost with the quit")
	}
	// Catches: a tab that starts the service again after the quit, which then writes a page nobody shows.
	page := []byte(artifactPage("second"))
	request, _ := http.NewRequest(http.MethodGet, a.server.URL+"/_/sync/data?client-id=ana", nil)
	request.Host = a.host
	request.Header.Set("Document-URL", a.document())
	request.Header.Set("Sec-Fetch-Site", "same-origin")
	answer, err := http.DefaultClient.Do(request)
	if err != nil {
		t.Fatal(err)
	}
	answer.Body.Close()
	if answer.StatusCode == http.StatusOK {
		t.Fatal("the room of the page still answers")
	}
	writeTestFile(t, a.path, string(page))
	time.Sleep(3 * time.Second)
	if data, _ := os.ReadFile(a.path); !bytes.Equal(data, page) || service.process() != nil {
		t.Fatalf("the service runs again (%v), or the page was changed:\n%s", service.process(), data)
	}
}
