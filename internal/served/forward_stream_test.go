package served

import (
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"
)

// Catches: the listener's write limit, a minute in the app, cuts a tab's live stream, and every tab connects again.
func TestForwardedStreamOutlivesTheWriteLimit(t *testing.T) {
	service := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		for _, line := range []string{": one\n\n", ": two\n\n", "data: done\n\n"} {
			io.WriteString(w, line)
			http.NewResponseController(w).Flush()
			time.Sleep(250 * time.Millisecond)
		}
	}))
	t.Cleanup(service.Close)
	host := switchTestHost(t)
	dir := consultTestRoot(t)
	consultWriteFile(t, dir, "page.html", []byte(consultSavePage))
	handler, err := host.AddRoot(RootSpec{ID: "stream", Path: dir, PublicHost: guardV2Host})
	if err != nil {
		t.Fatal(err)
	}
	if err := host.SetServicePeer(service.URL, strings.Repeat("ab", 32), "0123456789abcdef"); err != nil {
		t.Fatal(err)
	}
	server := httptest.NewUnstartedServer(handler)
	server.Config.WriteTimeout = 200 * time.Millisecond
	server.Config.ReadTimeout = 200 * time.Millisecond
	server.Start()
	t.Cleanup(server.Close)

	get, err := http.NewRequest(http.MethodGet, server.URL+"/_/sync?document-url="+url.QueryEscape("http://"+guardV2Host+"/page.html"), nil)
	if err != nil {
		t.Fatal(err)
	}
	get.Host = guardV2Host
	get.Header.Set("Accept", "text/event-stream")
	get.Header.Set("Sec-Fetch-Site", "same-origin")
	answer, err := http.DefaultClient.Do(get)
	if err != nil {
		t.Fatal(err)
	}
	defer answer.Body.Close()
	if stream, err := io.ReadAll(answer.Body); err != nil || string(stream) != ": one\n\n: two\n\ndata: done\n\n" {
		t.Fatalf("the stream carried %q, then %v", stream, err)
	}
}
