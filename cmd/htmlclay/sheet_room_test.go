package main

import (
	"bufio"
	"context"
	"encoding/json"
	"io"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/panphora/htmlclay/internal/appcore"
	"github.com/panphora/htmlclay/internal/platform"
	"github.com/panphora/htmlclay/internal/specwire"
)

// sheetFrameScript prints the frame a tab sends for its first edit of a Sheet file, read with the
// sheet codec the service ships: this package has no codec of its own to compute what the edit saw.
const sheetFrameScript = `
const fs = require('fs');
const region = require('@panphora/clayjs/src/live-room/region.js');
const grid = require('@panphora/clayjs/src/vendor/sap-grid.vendor.js').default;
const codec = grid.setup({ app: { diag: { warn() {} } } }, {}).api.grid.roomCodec;
const { doc, record } = codec.read(region.commitRegion(fs.readFileSync(process.argv[1], 'utf8')).inner);
const action = { v: 1, t: 'set', sheet: 's1', cells: [['r2', 'c1', 'Rent from ana']] };
console.log(JSON.stringify({ k: 'req', gen: record.gen, c: 'ana', n: 1, p: 0, b: record.epoch, e: 'ana:1', action, saw: codec.seen(doc, action) }));
`

// sheetTab is one tab's live stream on a served Sheet: the data of every \`room\` event it hears,
// and of every unnamed frame (a file push).
type sheetTab struct {
	rooms  chan string
	frames chan string
	cancel context.CancelFunc
}

func openSheetTab(t *testing.T, server *httptest.Server, host, document, clientID string) *sheetTab {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	query := url.Values{"document-url": {document}, "client-id": {clientID}}
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, server.URL+"/_/sync?"+query.Encode(), nil)
	if err != nil {
		t.Fatal(err)
	}
	request.Host = host
	request.Header.Set("Sec-Fetch-Site", "same-origin")
	response, err := http.DefaultClient.Do(request)
	if err != nil {
		t.Fatalf("the live stream: %v", err)
	}
	if response.StatusCode != http.StatusOK {
		response.Body.Close()
		t.Fatalf("the live stream answered %d, want 200", response.StatusCode)
	}
	tab := &sheetTab{rooms: make(chan string, 64), frames: make(chan string, 64), cancel: cancel}
	connected := make(chan struct{})
	go func() {
		defer response.Body.Close()
		lines := bufio.NewScanner(response.Body)
		lines.Buffer(make([]byte, 0, 64<<10), 4<<20)
		told, named, room := false, false, false
		for lines.Scan() {
			line := lines.Text()
			if !told && line == ": connected" {
				told = true
				close(connected)
			}
			if name, ok := strings.CutPrefix(line, "event: "); ok {
				named, room = true, name == "room"
				continue
			}
			if data, ok := strings.CutPrefix(line, "data: "); ok {
				switch {
				case room:
					tab.rooms <- data
				case !named:
					tab.frames <- data
				}
			}
			if line == "" {
				named, room = false, false
			}
		}
	}()
	select {
	case <-connected:
	case <-time.After(10 * time.Second):
		t.Fatal("the service did not connect the tab to its live stream")
	}
	return tab
}

func sheetRoomCall(t *testing.T, server *httptest.Server, host, document, method, target, body string, headers map[string]string) (int, map[string]any) {
	t.Helper()
	var reader io.Reader
	if body != "" {
		reader = strings.NewReader(body)
	}
	request, err := http.NewRequest(method, server.URL+target, reader)
	if err != nil {
		t.Fatal(err)
	}
	request.Host = host
	request.Header.Set("Document-URL", document)
	request.Header.Set("Sec-Fetch-Site", "same-origin")
	request.Header.Set("Origin", "http://"+host)
	for name, value := range headers {
		request.Header.Set(name, value)
	}
	response, err := http.DefaultClient.Do(request)
	if err != nil {
		t.Fatalf("%s %s: %v", method, target, err)
	}
	defer response.Body.Close()
	raw, _ := io.ReadAll(response.Body)
	answer := map[string]any{}
	if err := json.Unmarshal(raw, &answer); err != nil {
		t.Fatalf("%s %s answered %d %q, which is not JSON", method, target, response.StatusCode, raw)
	}
	return response.StatusCode, answer
}

// TestSheetRoomThroughGo proves a served Sheet's ordered room end to end, with Go and the real
// service: two tabs join, the first edit's establishing commit is written by Go, and one tab's
// frame reaches the other tab's stream. Go then writes the room's edit to the file when both tabs
// close, and when Hyperclay Desktop quits while they are still open; refuses a whole-page save that is not
// the room's next commit; and keeps the room's edit as a recovered copy when another program
// writes the file.
func TestSheetRoomThroughGo(t *testing.T) {
	t.Run("the last tab closes", func(t *testing.T) {
		a, path, ana, ben := sheetRoomWithEdit(t)
		ana.cancel()
		ben.cancel()
		deadline := time.Now().Add(10 * time.Second)
		for {
			if data, _ := os.ReadFile(path); strings.Contains(string(data), "Rent from ana") {
				break
			}
			if time.Now().After(deadline) {
				t.Fatal("the room's edit never reached the file after both tabs closed")
			}
			time.Sleep(50 * time.Millisecond)
		}
		for deadline := time.Now().Add(5 * time.Second); a.served.UnconfirmedCount() != 0; time.Sleep(20 * time.Millisecond) {
			if time.Now().After(deadline) {
				t.Fatalf("%d documents still wait for the service to confirm them, want the room's writes confirmed", a.served.UnconfirmedCount())
			}
		}
	})
	t.Run("Hyperclay Desktop quits with both tabs open", func(t *testing.T) {
		a, path, _, _ := sheetRoomWithEdit(t)
		var asked []string
		a.rt.confirmQuit = func(_, message string, _ platform.ConfirmLabels) (platform.ConfirmChoice, error) {
			asked = append(asked, message)
			return platform.ConfirmDismissed, nil
		}
		if !a.confirmQuit() || len(asked) != 0 {
			t.Fatalf("the tray's Quit asked %q, want it to quit at once with every room saved", asked)
		}
		if data, _ := os.ReadFile(path); !strings.Contains(string(data), "Rent from ana") {
			t.Fatal("the tray's Quit went ahead but the file lacks the room's edit")
		}
	})
	t.Run("a tab that missed the room saves the whole page", func(t *testing.T) {
		a, path, _, _ := sheetRoomWithEdit(t)
		before, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		saved := servedPageSave(t, a, servedHostName("sheets", servedTestPort), "budget.html", sheetFixture(t), nil)
		answer := map[string]any{}
		_ = json.Unmarshal(saved.Body.Bytes(), &answer)
		if saved.Code != http.StatusConflict || answer["code"] != "not-next-commit" || saved.Header().Get("ETag") != specwire.Etag(before) {
			t.Fatalf("the stale save = %d %s (ETag %q), want 409 not-next-commit naming the file's ETag", saved.Code, saved.Body.String(), saved.Header().Get("ETag"))
		}
		if after, _ := os.ReadFile(path); string(after) != string(before) {
			t.Fatal("the stale save changed the file")
		}
	})
	t.Run("another program writes the file while the room holds an edit", func(t *testing.T) {
		_, path, ana, ben := sheetRoomWithEdit(t)
		outside := strings.Replace(sheetFixture(t), "</body>", "<!-- written by another program -->\n</body>", 1)
		writeTestFile(t, path, outside)
		recovered := filepath.Join(filepath.Dir(path), ".hyperclay", "recovered")
		for deadline := time.Now().Add(10 * time.Second); !sheetRecovered(recovered, "Rent from ana"); time.Sleep(50 * time.Millisecond) {
			if time.Now().After(deadline) {
				t.Fatal("no recovered copy holds the room's edit after another program wrote the file")
			}
		}
		ana.cancel()
		ben.cancel()
		// Longer than the host's first final save, 1 s after the last tab leaves (FINAL_RETRY_MS).
		time.Sleep(2 * time.Second)
		if data, _ := os.ReadFile(path); string(data) != outside {
			t.Fatal("after both tabs closed the file no longer holds the other program's write")
		}
	})
}

func sheetFixture(t *testing.T) string {
	t.Helper()
	sheet, err := os.ReadFile(filepath.Join("..", "..", "service", "test", "fixtures", "sheet.html"))
	if err != nil {
		t.Fatal(err)
	}
	return string(sheet)
}

func sheetRecovered(dir, text string) bool {
	found := false
	filepath.WalkDir(dir, func(file string, entry fs.DirEntry, err error) error {
		if err == nil && !entry.IsDir() {
			data, _ := os.ReadFile(file)
			found = found || strings.Contains(string(data), text)
		}
		return nil
	})
	return found
}

// sheetRoomWithEdit serves a folder holding the real Sheet, opens two tabs on it, establishes its
// room and has one tab send an edit the other tab hears. The edit is in the room, not yet the file.
func sheetRoomWithEdit(t *testing.T) (*app, string, *sheetTab, *sheetTab) {
	t.Helper()
	serviceRepoTarget(t)
	sheet := []byte(sheetFixture(t))
	home := evalTempHome(t)
	dir := filepath.Join(home, "sheets")
	path := filepath.Join(dir, "budget.html")
	writeTestFile(t, path, string(sheet))

	a := newServiceTestApp(t, home, t.TempDir())
	serveThroughDo(t, a, "serve-1", dir, "sheets")
	waitForServiceState(t, a, appcore.ServiceRunning, 20*time.Second)
	server := httptest.NewServer(http.HandlerFunc(a.serveHost))
	t.Cleanup(server.Close)
	host := servedHostName("sheets", servedTestPort)
	document := "http://" + host + "/budget.html"

	ana := openSheetTab(t, server, host, document, "ana")
	ben := openSheetTab(t, server, host, document, "ben")
	if status, answer := sheetRoomCall(t, server, host, document, http.MethodGet, "/_/sync/room?client-id=ana", "", nil); status != http.StatusOK || answer["gen"] != nil {
		t.Fatalf("the first join = %d %v, want 200 and no room yet", status, answer)
	}
	status, answer := sheetRoomCall(t, server, host, document, http.MethodPost, "/_/sync/room?op=establish", "", map[string]string{"If-Match": specwire.Etag(sheet)})
	if status != http.StatusOK {
		t.Fatalf("the establishing commit = %d %v, want 200", status, answer)
	}
	written, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if answer["etag"] != specwire.Etag(written) || string(written) == string(sheet) {
		t.Fatalf("the establishing commit answered %v and left the file unchanged: %v", answer["etag"], string(written) == string(sheet))
	}
	for heard := false; !heard; {
		select {
		case data := <-ben.frames:
			heard = strings.Contains(data, `"kind":"external-change"`) && strings.Contains(data, `"etag":"`+specwire.Etag(written)+`"`)
		case <-time.After(5 * time.Second):
			t.Fatal("ben never heard that the establishing commit changed the file")
		}
	}
	for _, id := range []string{"ana", "ben"} {
		if status, answer := sheetRoomCall(t, server, host, document, http.MethodGet, "/_/sync/room?client-id="+id, "", nil); status != http.StatusOK || answer["gen"] == nil {
			t.Fatalf("%s's join = %d %v, want the room", id, status, answer)
		}
	}

	script := exec.Command("node", "-e", sheetFrameScript, path)
	script.Dir = filepath.Join("..", "..", "service")
	frame, err := script.Output()
	if err != nil {
		t.Fatalf("building the frame: %v", err)
	}
	status, answer = sheetRoomCall(t, server, host, document, http.MethodPost, "/_/sync/room?client-id=ana", `{"frames":[`+strings.TrimSpace(string(frame))+`]}`, map[string]string{"Content-Type": "text/plain;charset=UTF-8"})
	if status != http.StatusOK || len(answer["answers"].([]any)) != 1 || answer["answers"].([]any)[0] != "ok" {
		t.Fatalf("ana's frame = %d %v, want it admitted", status, answer)
	}
	heard := false
	for deadline := time.After(5 * time.Second); !heard; {
		select {
		case data := <-ben.rooms:
			heard = strings.Contains(data, `"k":"act"`) && strings.Contains(data, "Rent from ana")
		case <-deadline:
			t.Fatal("ben's stream never heard ana's edit")
		}
	}

	if data, _ := os.ReadFile(path); strings.Contains(string(data), "Rent from ana") {
		t.Fatal("the file holds ana's edit while it is only in the room")
	}
	return a, path, ana, ben
}
