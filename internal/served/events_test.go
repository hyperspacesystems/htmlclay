package served

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
)

// eventFrames is every frame the ring currently holds, decoded.
func eventFrames(t *testing.T, ring *eventRing) []map[string]any {
	t.Helper()
	bodies := ring.heldFrames()
	frames := make([]map[string]any, 0, len(bodies))
	for _, body := range bodies {
		frame := map[string]any{}
		if err := json.Unmarshal([]byte(body), &frame); err != nil {
			t.Fatalf("frame %q is not JSON: %v", body, err)
		}
		frames = append(frames, frame)
	}
	return frames
}

// eventLine reads the stream's first line and closes the stream.
func eventLine(t *testing.T, server *httptest.Server, since string) map[string]any {
	t.Helper()
	request, err := http.NewRequest(http.MethodGet, server.URL+"/v1/events?since="+url.QueryEscape(since), nil)
	if err != nil {
		t.Fatal(err)
	}
	request.Header.Set("Authorization", "Bearer "+controlSecret)
	response, err := http.DefaultClient.Do(request)
	if err != nil {
		t.Fatal(err)
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		t.Fatalf("the stream answered %d", response.StatusCode)
	}
	reader := bufio.NewReader(response.Body)
	for {
		line, err := reader.ReadString('\n')
		if err != nil {
			t.Fatalf("the stream wrote no line for since=%q: %v", since, err)
		}
		line = strings.TrimSpace(line)
		if line == "{}" {
			continue
		}
		frame := map[string]any{}
		if err := json.Unmarshal([]byte(line), &frame); err != nil {
			t.Fatalf("the stream wrote %q, which is not JSON: %v", line, err)
		}
		return frame
	}
}

// slowEventReader is a client that stops reading after the first line until it is released.
type slowEventReader struct {
	header   http.Header
	mu       sync.Mutex
	got      bytes.Buffer
	stuck    chan struct{}
	released chan struct{}
}

func newSlowEventReader() *slowEventReader {
	return &slowEventReader{header: http.Header{}, stuck: make(chan struct{}), released: make(chan struct{})}
}

func (s *slowEventReader) Header() http.Header { return s.header }
func (s *slowEventReader) WriteHeader(int)     {}
func (s *slowEventReader) Write(line []byte) (int, error) {
	s.mu.Lock()
	first := s.got.Len() == 0
	s.got.Write(line)
	s.mu.Unlock()
	if first {
		close(s.stuck)
		<-s.released
	}
	return len(line), nil
}

// lines waits until the reader has the frame with the cursor last, and answers every frame it read.
func (s *slowEventReader) lines(t *testing.T, last string) []map[string]any {
	t.Helper()
	for deadline := time.Now().Add(20 * time.Second); ; time.Sleep(5 * time.Millisecond) {
		s.mu.Lock()
		text := s.got.String()
		s.mu.Unlock()
		if strings.HasSuffix(text, "\n") && strings.Contains(text, "\"cursor\":\""+last+"\"") {
			frames := []map[string]any{}
			for line := range strings.Lines(text) {
				frame := map[string]any{}
				if err := json.Unmarshal([]byte(line), &frame); err != nil {
					t.Fatalf("the stream wrote %q: %v", line, err)
				}
				frames = append(frames, frame)
			}
			return frames
		}
		if time.Now().After(deadline) {
			t.Fatalf("the reader never got the frame %s", last)
		}
	}
}

// Catches: a client that is a moment behind when a large folder is unpacked loses the changes the ring dropped, and is not
// told, so sync and the dashboard miss them for good.
func TestSlowEventReader(t *testing.T) {
	const burst = 2*eventRingFrames + 5
	for _, c := range []struct {
		name string
		late bool
		want int
	}{{"a moment behind", false, burst + 1}, {"minutes behind", true, eventRingFrames}} {
		t.Run(c.name, func(t *testing.T) {
			ring := newEventRing()
			reader := newSlowEventReader()
			ctx, cancel := context.WithCancel(context.Background())
			served := make(chan struct{})
			go func() {
				defer close(served)
				ring.serveEvents(reader, httptest.NewRequest(http.MethodGet, "/v1/events", nil).WithContext(ctx))
			}()
			defer func() { cancel(); <-served }()
			for deadline := time.Now().Add(10 * time.Second); ; time.Sleep(time.Millisecond) {
				ring.changeFrame("root-a", "add", "first.html")
				select {
				case <-reader.stuck:
				default:
					if time.Now().Before(deadline) {
						continue
					}
					t.Fatal("the stream never wrote")
				}
				break
			}
			last := ""
			for range burst {
				last = ring.changeFrame("root-a", "add", "page.html")
			}
			if c.late {
				ring.mu.Lock()
				for i := range ring.frames {
					ring.frames[i].at = ring.frames[i].at.Add(-2 * eventRingKeep)
				}
				ring.mu.Unlock()
				last = ring.changeFrame("root-a", "add", "page.html")
			}
			close(reader.released)

			missed, next := uint64(0), uint64(0)
			for _, frame := range reader.lines(t, last) {
				_, raw, _ := strings.Cut(frame["cursor"].(string), ":")
				seq, err := strconv.ParseUint(raw, 10, 64)
				if err != nil {
					t.Fatal(err)
				}
				if frame["type"] == "gap" {
					missed += seq + 1 - next
				} else if next != 0 && seq != next {
					t.Fatalf("frame %d came after frame %d and nothing said what was lost", seq, next-1)
				}
				next = seq + 1
			}
			if told := missed > 0; told != c.late {
				t.Fatalf("the reader was told it lost %d frames; late: %v", missed, c.late)
			}
			if held := len(ring.heldFrames()); held < c.want {
				t.Fatalf("the ring holds %d frames, want at least %d", held, c.want)
			}
		})
	}
}

// TestEventsCursor is the frame stream: an HTTP save's commit frame and a
// control commit's, in the order they happened; the second replayed from the
// first's cursor; and a cursor from another process answered with a gap.
func TestEventsCursor(t *testing.T) {
	localSource := os.Getenv("MANAGED_TRIAL_LOCAL_SOURCE")
	if localSource == "" {
		t.Skip("MANAGED_TRIAL_LOCAL_SOURCE is unset: the HTTP save route reads that checkout's bundled runtime release")
	}
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	root, err := newRootHandler(rootSpec{id: "root-a", path: dir}, config{localSource: localSource, assets: os.DirFS(localSource)})
	if err != nil {
		t.Fatal(err)
	}
	site := root.control
	rootServer := httptest.NewServer(root)
	defer rootServer.Close()
	controlServer := controlTestServer(t, site)

	doc := "<!doctype html>\n<html lang=\"en\">\n<head>\n<meta charset=\"utf-8\">\n<title>Doc</title>\n</head>\n<body>\n<h1>One</h1>\n</body>\n</html>\n"
	request, err := http.NewRequest(http.MethodPost, rootServer.URL+"/_/save", strings.NewReader(doc))
	if err != nil {
		t.Fatal(err)
	}
	request.Header.Set("Document-URL", rootServer.URL+"/a.html")
	request.Header.Set("Content-Type", "text/plain")
	response, err := http.DefaultClient.Do(request)
	if err != nil {
		t.Fatal(err)
	}
	_, _ = io.Copy(io.Discard, response.Body)
	response.Body.Close()
	if response.StatusCode != http.StatusOK {
		t.Fatalf("the HTTP save answered %d", response.StatusCode)
	}

	status, answer := controlJSON(t, controlServer, controlSecret, http.MethodPost, "/v1/commit", map[string]any{
		"opId":  "8888888888888888",
		"root":  "root-a",
		"name":  "b.html",
		"kind":  "create",
		"bytes": map[string]any{"encoding": "utf8", "data": doc},
	})
	if status != http.StatusOK || answer["outcome"] != "committed" {
		t.Fatalf("the control commit answered %d: %v", status, answer)
	}

	frames := eventFrames(t, site.events)
	if len(frames) != 2 {
		t.Fatalf("the ring holds %d frames (%v), want the two commits", len(frames), frames)
	}
	saved := frames[0]
	if saved["type"] != "commit" || saved["kind"] != "browser-save" || saved["rel"] != "a.html" || saved["outcome"] != "committed" {
		t.Fatalf("the first frame is %v, want the HTTP save's commit frame", saved)
	}
	if saved["opId"] == "" || saved["opId"] == nil {
		t.Fatalf("the HTTP save's frame carries no opId: %v", saved)
	}
	created := frames[1]
	if created["type"] != "commit" || created["kind"] != "create" || created["rel"] != "b.html" || created["opId"] != "8888888888888888" {
		t.Fatalf("the second frame is %v, want the control commit's", created)
	}
	firstCursor, _ := saved["cursor"].(string)
	if firstCursor == "" {
		t.Fatalf("the first frame carries no cursor: %v", saved)
	}

	replayed := eventLine(t, controlServer, firstCursor)
	if replayed["type"] != "commit" || replayed["opId"] != "8888888888888888" {
		t.Fatalf("resuming from %q replayed %v, want the control commit", firstCursor, replayed)
	}

	status, op := controlJSON(t, controlServer, controlSecret, http.MethodGet, "/v1/op/"+saved["opId"].(string), nil)
	if status != http.StatusOK || op["state"] != "committed" {
		t.Fatalf("the HTTP save's op answers %d: %v, want committed", status, op)
	}

	// A version restore over HTTP is a write too. It reaches the commit core
	// through publishHostWrite rather than the save route, and the stream and
	// P3's counts must see it. Every frame names the root it happened in, so an
	// adapter for one root can ignore another root's frames.
	versions, err := os.ReadDir(filepath.Join(dir, ".hyperclay", "versions", "a"))
	if err != nil || len(versions) == 0 {
		t.Fatalf("the save left no version to restore: %v", err)
	}
	restore, err := http.NewRequest(http.MethodPost, rootServer.URL+"/_/restore/a.html/"+versions[0].Name(), nil)
	if err != nil {
		t.Fatal(err)
	}
	response, err = http.DefaultClient.Do(restore)
	if err != nil {
		t.Fatal(err)
	}
	_, _ = io.Copy(io.Discard, response.Body)
	response.Body.Close()
	if response.StatusCode != http.StatusOK {
		t.Fatalf("the HTTP restore answered %d", response.StatusCode)
	}
	frames = eventFrames(t, site.events)
	last := frames[len(frames)-1]
	if last["type"] != "commit" || last["kind"] != "restore" || last["rel"] != "a.html" || last["outcome"] != "committed" {
		t.Fatalf("the newest frame is %v, want the HTTP restore's commit frame", last)
	}
	for _, frame := range frames {
		if frame["root"] != "root-a" {
			t.Errorf("frame %v does not name root-a", frame)
		}
	}

	// A restart: another process, so another epoch, and the old cursor is not
	// resumable.
	restarted := newControlRoot("root-a", site.baseDir, site.registry, site.commit, newEventRing())
	restartedServer := controlTestServer(t, restarted)
	gap := eventLine(t, restartedServer, firstCursor)
	if gap["type"] != "gap" || gap["cursor"] == "" {
		t.Fatalf("after a restart since=%q answered %v, want a gap first", firstCursor, gap)
	}
}
