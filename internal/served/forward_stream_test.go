package served

import (
	"bufio"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

// A proxied event stream outlives the listener's WriteTimeout: the host sets one,
// and without keepStreamOpen the first write after it expires kills the connection.
func TestKeepStreamOpenOutlivesWriteTimeout(t *testing.T) {
	srv := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		keepStreamOpen(w, r)
		w.Header().Set("Content-Type", "text/event-stream")
		for i := 0; i < 3; i++ {
			if i > 0 {
				time.Sleep(250 * time.Millisecond)
			}
			if _, err := w.Write([]byte(": keepalive\n\n")); err != nil {
				return
			}
			http.NewResponseController(w).Flush()
		}
		w.Write([]byte("data: done\n\n"))
	}))
	srv.Config.WriteTimeout = 200 * time.Millisecond
	srv.Config.ReadTimeout = 200 * time.Millisecond
	srv.Start()
	defer srv.Close()

	req, _ := http.NewRequest(http.MethodGet, srv.URL, nil)
	req.Header.Set("Accept", "text/event-stream")
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	var lines []string
	sc := bufio.NewScanner(res.Body)
	for sc.Scan() {
		if line := sc.Text(); line != "" {
			lines = append(lines, line)
		}
	}
	if err := sc.Err(); err != nil {
		t.Fatalf("stream cut after %q: %v", lines, err)
	}
	if got := strings.Join(lines, "|"); got != ": keepalive|: keepalive|: keepalive|data: done" {
		t.Fatalf("stream carried %q", got)
	}
}
