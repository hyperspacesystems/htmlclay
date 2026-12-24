package pagecall

import (
	"bufio"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

// The answer a page waits for is often the last line for 15 seconds. WebKit may
// hold its last bytes until more arrive, so the stream has to send more by itself.
func TestStreamSendsMoreAfterALastLine(t *testing.T) {
	done := make(chan struct{})
	answer := strings.Repeat("a", 5000)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		Stream(w, func(send func([]byte) bool) {
			if !send([]byte("hello")) || !send([]byte(answer)) {
				t.Error("a line was not sent")
			}
			<-done
		})
	}))
	defer server.Close()
	defer close(done)
	res, err := http.Get(server.URL)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	lines := make(chan string)
	go func() {
		for read := bufio.NewScanner(res.Body); read.Scan(); {
			lines <- read.Text()
		}
	}()
	next := func() string {
		select {
		case line := <-lines:
			return line
		case <-time.After(10 * time.Second):
			t.Fatal("nothing came after the last line")
			return ""
		}
	}
	if got := next(); got != "hello" {
		t.Fatalf("the first line is %q", got)
	}
	got := next()
	for got == "" {
		got = next()
	}
	if got != answer {
		t.Fatalf("the answer arrived as %d bytes", len(got))
	}
	for range pushes {
		if got := next(); got != "" {
			t.Fatalf("%q came after the answer", got)
		}
	}
}
