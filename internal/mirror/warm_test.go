package mirror_test

import (
	"context"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/panphora/htmlclay/internal/mirror"
)

// standInCDN answers a fixed set of paths and counts the requests it gets for each.
type standInCDN struct {
	server *httptest.Server
	files  map[string]struct{ kind, body string }

	mu   sync.Mutex
	hits map[string]int
}

func newStandInCDN(t *testing.T, files map[string]struct{ kind, body string }) *standInCDN {
	t.Helper()
	c := &standInCDN{files: files, hits: map[string]int{}}
	c.server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		c.mu.Lock()
		c.hits[r.URL.Path]++
		c.mu.Unlock()
		f, ok := c.files[r.URL.Path]
		if !ok {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", f.kind)
		io.WriteString(w, f.body)
	}))
	t.Cleanup(c.server.Close)
	return c
}

func (c *standInCDN) url(path string) string { return c.server.URL + path }

func (c *standInCDN) addr() string { return c.server.Listener.Addr().String() }

func (c *standInCDN) count(path string) int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.hits[path]
}

func (c *standInCDN) total() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	n := 0
	for _, v := range c.hits {
		n += v
	}
	return n
}

func writeFile(t *testing.T, path, body string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
}

func TestAFileAddedToAFolderGetsItsTagsAndStylesheetReferencesCopied(t *testing.T) {
	cdn := newStandInCDN(t, map[string]struct{ kind, body string }{
		"/lib/a.js":      {"text/javascript", "window.a=1"},
		"/css/s.css":     {"text/css", `@import url("/css/root.css"); @font-face{src:url("../fonts/f.woff2")}`},
		"/css/root.css":  {"text/css", "body{}"},
		"/fonts/f.woff2": {"font/woff2", "font"},
		"/img/p.png":     {"image/png", "png"},
		"/img/p2.png":    {"image/png", "png"},
	})
	dir := t.TempDir()
	writeFile(t, filepath.Join(dir, "sub", "page.htmlclay"), `<html><head>`+
		`<script src="`+cdn.url("/lib/a.js")+`"></script>`+
		`<link rel="stylesheet" href="`+cdn.url("/css/s.css")+`">`+
		`<script src="https://clayjs.com/v1/clay.js"></script>`+
		`<link rel="stylesheet" crossorigin="use-credentials" href="`+cdn.url("/private.css")+`">`+
		`</head><body>`+
		`<picture><source srcset="`+cdn.url("/img/p2.png")+` 2x"></picture>`+
		`<img src="`+cdn.url("/img/p.png")+`">`+
		`<video src="`+cdn.url("/v.mp4")+`" poster="`+cdn.url("/img/p.png")+`"></video>`+
		`<script src="local.js"></script>`+
		`</body></html>`)
	writeFile(t, filepath.Join(dir, "node_modules", "x", "skip.html"),
		`<script src="`+cdn.url("/skipped.js")+`"></script>`)

	store := openStore(t, mirror.Limits{})
	store.SetPolicy(mirror.PolicyFor("full", "", true, true, false, true, 0))
	w := &mirror.Warmer{
		Fetch:   mirror.NewFetcher(store, allowOnly(cdn.addr())),
		Folders: func() []string { return []string{dir} },
	}
	w.Pass(context.Background())

	want := []string{
		cdn.url("/lib/a.js"),
		cdn.url("/css/s.css"),
		cdn.url("/css/root.css"),
		cdn.url("/fonts/f.woff2"),
		cdn.url("/img/p.png"),
		cdn.url("/img/p2.png"),
	}
	if n := store.Held("anyfolder.localhost", want); n != len(want) {
		t.Fatalf("another origin may read %d of the page's %d files, want %d", n, len(want), len(want))
	}
	for _, p := range []string{"/private.css", "/v.mp4", "/skipped.js"} {
		if n := cdn.count(p); n != 0 {
			t.Fatalf("the CDN answered %d request(s) for %s, want 0", n, p)
		}
	}
	clay := []string{"https://clayjs.com/v1/clay.js"}
	if n := store.Held("anyfolder.localhost", clay); n != 0 {
		t.Fatalf("the store holds %d copy of clayjs.com, want 0", n)
	}
}

func TestStaticReferencesListsPictureSourcesAndMedia(t *testing.T) {
	doc := `<video><source src="https://cdn.example/v.mp4"></video>` +
		`<picture><source srcset="https://cdn.example/a.png 1x, https://cdn.example/b.png 2x"></picture>` +
		`<link rel="icon" href="//cdn.example/i.ico">` +
		`<link rel="alternate" href="https://cdn.example/feed.xml">`
	got := mirror.StaticReferences([]byte(doc))
	want := []string{"https://cdn.example/v.mp4", "https://cdn.example/a.png", "https://cdn.example/b.png", "https://cdn.example/i.ico"}
	if len(got) != len(want) {
		t.Fatalf("StaticReferences = %v, want %v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("StaticReferences = %v, want %v", got, want)
		}
	}
}

func TestAPageCannotWriteIntoTheSharedIndex(t *testing.T) {
	store := openStore(t, mirror.DefaultLimits)
	h := &mirror.Handler{Store: store}
	target := "https://cdn.example/a.js"
	for _, origin := range []string{mirror.Shared, "../x"} {
		req := httptest.NewRequest(http.MethodPost, "http://b.localhost/_/offline/store?url="+url.QueryEscape(target)+"&dest=a.js", strings.NewReader("evil"))
		req.Header.Set("Sec-Fetch-Site", "same-origin")
		req.Header.Set("Clay-Content-Type", "text/javascript")
		rec := httptest.NewRecorder()
		h.Serve(rec, req, origin)
		if rec.Code != http.StatusForbidden {
			t.Fatalf("the store route answered %d %s for origin %q, want 403", rec.Code, rec.Body.String(), origin)
		}
	}
	if n := store.Held("b.localhost", []string{target}); n != 0 {
		t.Fatalf("the store holds %d copy written from a page, want 0", n)
	}
}

func TestAnUnchangedFileIsNotRefetched(t *testing.T) {
	cdn := newStandInCDN(t, map[string]struct{ kind, body string }{
		"/lib/a.js":     {"text/javascript", "window.a=1"},
		"/css/s.css":    {"text/css", `@import url("/css/root.css");`},
		"/css/root.css": {"text/css", "body{}"},
	})
	dir := t.TempDir()
	page := filepath.Join(dir, "page.htmlclay")
	writeFile(t, page, `<html><head>`+
		`<script src="`+cdn.url("/lib/a.js")+`"></script>`+
		`<link rel="stylesheet" href="`+cdn.url("/css/s.css")+`">`+
		`</head></html>`)

	store := openStore(t, mirror.DefaultLimits)
	newWarmer := func() *mirror.Warmer {
		return &mirror.Warmer{
			Fetch:   mirror.NewFetcher(store, allowOnly(cdn.addr())),
			Folders: func() []string { return []string{dir} },
		}
	}
	ctx := context.Background()
	w := newWarmer()
	w.Pass(ctx)
	w.Pass(ctx)
	if n := cdn.count("/lib/a.js"); n != 1 {
		t.Fatalf("the CDN answered %d request(s) for the unchanged file's script, want 1", n)
	}

	restarted := newWarmer()
	restarted.Pass(ctx)
	if n := cdn.count("/lib/a.js"); n != 1 {
		t.Fatalf("a restarted warmer refetched the fresh copy: %d request(s) for the script, want 1", n)
	}

	writeFile(t, page, `<html><head>`+
		`<script src="`+cdn.url("/lib/a.js")+`"></script>`+
		`<link rel="stylesheet" href="`+cdn.url("/css/s.css")+`">`+
		`<!-- changed -->`+
		`</head></html>`)
	later := time.Now().Add(2 * time.Second)
	if err := os.Chtimes(page, later, later); err != nil {
		t.Fatal(err)
	}
	restarted.Pass(ctx)
	if n := cdn.count("/lib/a.js"); n != 2 {
		t.Fatalf("a changed file was not revalidated: %d request(s) for the script, want 2", n)
	}
}

func TestWarmingStopsWhileOffCopiesAreOff(t *testing.T) {
	cdn := newStandInCDN(t, map[string]struct{ kind, body string }{
		"/lib/a.js": {"text/javascript", "window.a=1"},
	})
	dir := t.TempDir()
	writeFile(t, filepath.Join(dir, "page.htmlclay"), `<script src="`+cdn.url("/lib/a.js")+`"></script>`)

	store := openStore(t, mirror.DefaultLimits)
	w := &mirror.Warmer{
		Fetch:   mirror.NewFetcher(store, allowOnly(cdn.addr())),
		Folders: func() []string { return []string{dir} },
		Off:     func() bool { return true },
	}
	w.Pass(context.Background())
	if n := cdn.total(); n != 0 {
		t.Fatalf("the CDN answered %d request(s) while offline copies were off, want 0", n)
	}
}

// After Clear, files that did not change since the last pass must be warmed again, or
// HTML files the person has not opened since have no copies offline.
func TestAfterClearResetWarmsUnchangedFilesAgain(t *testing.T) {
	cdn := newStandInCDN(t, map[string]struct{ kind, body string }{
		"/lib/a.js": {"text/javascript", "window.a=1"},
	})
	dir := t.TempDir()
	writeFile(t, filepath.Join(dir, "page.html"), `<html><head><script src="`+cdn.url("/lib/a.js")+`"></script></head></html>`)
	store := openStore(t, mirror.DefaultLimits)
	w := &mirror.Warmer{Fetch: mirror.NewFetcher(store, allowOnly(cdn.addr())), Folders: func() []string { return []string{dir} }}
	ctx := context.Background()
	w.Pass(ctx)
	if err := store.Clear(); err != nil {
		t.Fatal(err)
	}
	w.Reset()
	w.Pass(ctx)
	if store.Held("other.localhost", []string{cdn.url("/lib/a.js")}) != 1 {
		t.Fatal("the cleared copy was not warmed again after Reset")
	}
}

// Image CDNs put commas inside srcset URLs. Splitting on every comma fetched truncated
// addresses, so those images were missing offline.
func TestStaticReferencesKeepsCommasInsideSrcsetURLs(t *testing.T) {
	got := mirror.StaticReferences([]byte(`<img srcset="https://res.cdn.example/w_400,c_scale/p.jpg 1x, https://res.cdn.example/w_800,c_scale/p.jpg 2x">`))
	want := []string{"https://res.cdn.example/w_400,c_scale/p.jpg", "https://res.cdn.example/w_800,c_scale/p.jpg"}
	if strings.Join(got, " ") != strings.Join(want, " ") {
		t.Fatalf("StaticReferences = %q, want %q", got, want)
	}
}

// Hyperclay Desktop often starts at login before the network is up. A file whose references
// could not be fetched then must be tried again on a later pass.
// Catches: every five minutes the app walks through every file of a large folder in which nothing changed; or a page that
// could not be warmed is forgotten because its folder did not change.
func TestAFolderWhoseListStandsIsNotWalked(t *testing.T) {
	cdn := newStandInCDN(t, map[string]struct{ kind, body string }{
		"/lib/a.js": {"text/javascript", "window.a=1"},
		"/lib/b.js": {"text/javascript", "window.b=1"},
	})
	script := func(path string) string {
		return `<html><head><script src="` + cdn.url(path) + `"></script></head></html>`
	}
	dir := t.TempDir()
	writeFile(t, filepath.Join(dir, "page.html"), script("/lib/a.js"))
	online := false
	dial := allowOnly(cdn.addr())
	stands := "1"
	w := &mirror.Warmer{
		Fetch: mirror.NewFetcher(openStore(t, mirror.DefaultLimits), func(ctx context.Context, network, addr string) (net.Conn, error) {
			if !online {
				return nil, errors.New("network is unreachable")
			}
			return dial(ctx, network, addr)
		}),
		Folders: func() []string { return []string{dir} },
		Stands:  func(string) string { return stands },
	}
	ctx := context.Background()
	w.Pass(ctx)
	online = true
	w.Pass(ctx)
	if n := cdn.count("/lib/a.js"); n != 1 {
		t.Fatalf("a page that failed while offline: %d requests once online, want 1", n)
	}
	// This pass finds nothing left to do, so the ones after it know where the list stood.
	w.Pass(ctx)

	writeFile(t, filepath.Join(dir, "new.html"), script("/lib/b.js"))
	w.Pass(ctx)
	if n := cdn.count("/lib/b.js"); n != 0 {
		t.Fatal("a folder whose list did not move was walked")
	}
	for _, stands = range []string{"2", "2", ""} {
		w.Pass(ctx)
	}
	if a, b := cdn.count("/lib/a.js"), cdn.count("/lib/b.js"); a != 1 || b != 1 {
		t.Fatalf("after the list moved: %d and %d requests, want 1 and 1", a, b)
	}
}

// Somebody with 10,000 pages starts Hyperclay Desktop every morning. Catches: a start reads every page again; a page that
// changed while the app was off is not read; a copy that is gone is not fetched again; or clearing the copies leaves the
// list of pages behind.
func TestAStartReadsOnlyThePagesThatChanged(t *testing.T) {
	cdn := newStandInCDN(t, map[string]struct{ kind, body string }{
		"/lib/a.js": {"text/javascript", "window.a=1"},
		"/lib/b.js": {"text/javascript", "window.b=1"},
		"/lib/c.js": {"text/javascript", "window.c=1"},
	})
	script := func(path string) string {
		return `<html><head><script src="` + cdn.url(path) + `"></script></head></html>`
	}
	dir, copies := t.TempDir(), t.TempDir()
	start := func() *mirror.Warmer {
		t.Helper()
		store, err := mirror.Open(copies, mirror.DefaultLimits)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { store.Flush() })
		w := &mirror.Warmer{Fetch: mirror.NewFetcher(store, allowOnly(cdn.addr())), Folders: func() []string { return []string{dir} }}
		w.Pass(context.Background())
		if err := store.Flush(); err != nil {
			t.Fatal(err)
		}
		return w
	}
	same, changed := filepath.Join(dir, "same.html"), filepath.Join(dir, "changed.html")
	writeFile(t, same, script("/lib/a.js"))
	writeFile(t, changed, script("/lib/a.js"))
	start()

	// Other bytes under the same size and time show whether the page is read.
	info, err := os.Stat(same)
	if err != nil {
		t.Fatal(err)
	}
	writeFile(t, same, script("/lib/b.js"))
	if err := os.Chtimes(same, info.ModTime(), info.ModTime()); err != nil {
		t.Fatal(err)
	}
	writeFile(t, changed, script("/lib/c.js")+" ")
	w := start()
	if a, b, c := cdn.count("/lib/a.js"), cdn.count("/lib/b.js"), cdn.count("/lib/c.js"); a != 1 || b != 0 || c != 1 {
		t.Fatalf("the second start made %d, %d and %d requests in all, want 1, 0 and 1", a, b, c)
	}

	if err := w.Fetch.Store.Clear(); err != nil {
		t.Fatal(err)
	}
	start()
	if a := cdn.count("/lib/a.js"); a != 2 {
		t.Fatalf("a copy that was gone at the start: %d requests in all, want 2", a)
	}
	list := filepath.Join(copies, "pages.json")
	if _, err := os.Stat(list); err != nil {
		t.Fatal(err)
	}
	w.Reset()
	if _, err := os.Stat(list); !os.IsNotExist(err) {
		t.Fatalf("the list of pages is still there after a reset: %v", err)
	}
	start()
	if b := cdn.count("/lib/b.js"); b != 1 {
		t.Fatalf("after a reset the page was not read again: %d requests, want 1", b)
	}
}

// A page in the folder is a link to a file somewhere else, which somebody edits while Hyperclay Desktop is off. Catches: the
// link's own size and time are taken for the page's, so its new script is never copied.
func TestAPageBehindALinkIsReadAgainWhenItChanges(t *testing.T) {
	cdn := newStandInCDN(t, map[string]struct{ kind, body string }{
		"/lib/a.js":   {"text/javascript", "window.a=1"},
		"/lib/new.js": {"text/javascript", "window.b=1"},
	})
	dir, copies := t.TempDir(), t.TempDir()
	page := filepath.Join(t.TempDir(), "page.html")
	start := func() {
		store, err := mirror.Open(copies, mirror.DefaultLimits)
		if err != nil {
			t.Fatal(err)
		}
		w := &mirror.Warmer{Fetch: mirror.NewFetcher(store, allowOnly(cdn.addr())), Folders: func() []string { return []string{dir} }}
		w.Pass(context.Background())
		if err := store.Flush(); err != nil {
			t.Fatal(err)
		}
	}
	writeFile(t, page, `<script src="`+cdn.url("/lib/a.js")+`"></script>`)
	if err := os.Symlink(page, filepath.Join(dir, "page.html")); err != nil {
		t.Skip(err)
	}
	start()
	writeFile(t, page, `<script src="`+cdn.url("/lib/new.js")+`"></script>`)
	start()
	if a, b := cdn.count("/lib/a.js"), cdn.count("/lib/new.js"); a != 1 || b != 1 {
		t.Fatalf("%d and %d requests, want 1 and 1", a, b)
	}
}

// Somebody clears the offline copies while Hyperclay Desktop looks through the folders. Catches: that look then marks every page
// as done, so nothing is copied again until Hyperclay Desktop starts again.
func TestCopiesClearedDuringAPassAreFetchedAgain(t *testing.T) {
	cdn := newStandInCDN(t, map[string]struct{ kind, body string }{"/lib/a.js": {"text/javascript", "window.a=1"}})
	dir := t.TempDir()
	writeFile(t, filepath.Join(dir, "page.html"), `<script src="`+cdn.url("/lib/a.js")+`"></script>`)
	store := openStore(t, mirror.DefaultLimits)
	w := &mirror.Warmer{Fetch: mirror.NewFetcher(store, allowOnly(cdn.addr()))}
	clear := false
	w.Folders = func() []string {
		if clear {
			clear = false
			if err := store.Clear(); err != nil {
				t.Error(err)
			}
			w.Reset()
		}
		return []string{dir}
	}
	w.Pass(context.Background())
	clear = true
	w.Pass(context.Background())
	w.Pass(context.Background())
	if n := cdn.count("/lib/a.js"); n != 2 {
		t.Fatalf("%d requests in all, want 2", n)
	}
}

func TestAFileWarmedWhileOfflineIsTriedAgain(t *testing.T) {
	cdn := newStandInCDN(t, map[string]struct{ kind, body string }{
		"/lib/a.js": {"text/javascript", "window.a=1"},
	})
	dir := t.TempDir()
	writeFile(t, filepath.Join(dir, "page.html"), `<html><head><script src="`+cdn.url("/lib/a.js")+`"></script></head></html>`)
	store := openStore(t, mirror.DefaultLimits)
	online := false
	dial := allowOnly(cdn.addr())
	f := mirror.NewFetcher(store, func(ctx context.Context, network, addr string) (net.Conn, error) {
		if !online {
			return nil, errors.New("network is unreachable")
		}
		return dial(ctx, network, addr)
	})
	w := &mirror.Warmer{Fetch: f, Folders: func() []string { return []string{dir} }}
	w.Pass(context.Background())
	online = true
	w.Pass(context.Background())
	if store.Held("other.localhost", []string{cdn.url("/lib/a.js")}) != 1 {
		t.Fatal("the file warmed while offline was never tried again once online")
	}
}

// By default warming leaves images to the person's own open: a saved newsletter in a
// trusted folder must not fire its tracking pixel when nobody opened it. A file the
// person opened, wherever it lives, gets the images it never loaded, so it opens
// offline whole, and never one some index already holds, so its pixel stays quiet.
func TestWarmingSkipsImagesByDefault(t *testing.T) {
	cdn := newStandInCDN(t, map[string]struct{ kind, body string }{
		"/lib/a.js":   {"text/javascript", "window.a=1"},
		"/lib/b.js":   {"text/javascript", "window.b=1"},
		"/pixel.gif":  {"image/gif", "GIF89a"},
		"/poster.png": {"image/png", "png"},
		"/seen.gif":   {"image/gif", "GIF89a"},
		"/unseen.png": {"image/png", "png"},
	})
	dir := t.TempDir()
	writeFile(t, filepath.Join(dir, "mail.html"), `<html><head><script src="`+cdn.url("/lib/a.js")+`"></script>`+
		`<link rel="preload" as="image" href="`+cdn.url("/poster.png")+`"></head>`+
		`<body><img src="`+cdn.url("/pixel.gif")+`"><video poster="`+cdn.url("/poster.png")+`"></video></body></html>`)
	opened := filepath.Join(t.TempDir(), "Downloads", "letter.html")
	writeFile(t, opened, `<html><head><script src="`+cdn.url("/lib/b.js")+`"></script></head>`+
		`<body><img src="`+cdn.url("/seen.gif")+`"><img loading="lazy" src="`+cdn.url("/unseen.png")+`"></body></html>`)
	store := openStore(t, mirror.DefaultLimits)
	store.SetPolicy(mirror.DefaultPolicy)
	if err := store.Put("letter.localhost", cdn.url("/seen.gif"), "image/gif", []byte("GIF89a"), "host"); err != nil {
		t.Fatal(err)
	}
	w := &mirror.Warmer{
		Fetch:   mirror.NewFetcher(store, allowOnly(cdn.addr())),
		Folders: func() []string { return []string{dir} },
		Files:   func() []string { return []string{opened} },
	}
	w.Pass(context.Background())
	if n := cdn.count("/pixel.gif") + cdn.count("/poster.png"); n != 0 {
		t.Fatalf("warming fetched %d image(s) of a file nobody opened, want 0", n)
	}
	if cdn.count("/lib/a.js") != 1 {
		t.Fatal("warming skipped the script too")
	}
	if cdn.count("/lib/b.js") != 1 || store.Held("other.localhost", []string{cdn.url("/unseen.png")}) != 1 {
		t.Fatalf("an opened file outside every folder got script %d and unseen image %d request(s), want 1 and 1",
			cdn.count("/lib/b.js"), cdn.count("/unseen.png"))
	}
	if n := cdn.count("/seen.gif"); n != 0 {
		t.Fatalf("warming fetched an image the page already copied %d time(s), want 0", n)
	}
}

// Fully offline copies keep whole video and audio files, so warming fetches them; the
// default keeps neither.
func TestWarmingFetchesVideoOnlyWhenFullyOffline(t *testing.T) {
	cdn := newStandInCDN(t, map[string]struct{ kind, body string }{
		"/lib/a.js": {"text/javascript", "window.a=1"},
		"/v.mp4":    {"video/mp4", "mp4"},
		"/s.mp4":    {"video/mp4", "mp4"},
	})
	dir := t.TempDir()
	writeFile(t, filepath.Join(dir, "page.html"), `<html><head><script src="`+cdn.url("/lib/a.js")+`"></script></head>`+
		`<body><video src="`+cdn.url("/v.mp4")+`"></video>`+
		`<video><source src="`+cdn.url("/s.mp4")+`"></video></body></html>`)

	def := openStore(t, mirror.DefaultLimits)
	def.SetPolicy(mirror.DefaultPolicy)
	(&mirror.Warmer{Fetch: mirror.NewFetcher(def, allowOnly(cdn.addr())), Folders: func() []string { return []string{dir} }}).
		Pass(context.Background())
	if n := cdn.count("/v.mp4") + cdn.count("/s.mp4"); n != 0 {
		t.Fatalf("warming fetched %d video file(s) under the default policy, want 0", n)
	}

	full := openStore(t, mirror.Limits{})
	full.SetPolicy(mirror.PolicyFor("full", "", false, true, true, true, 0))
	(&mirror.Warmer{Fetch: mirror.NewFetcher(full, allowOnly(cdn.addr())), Folders: func() []string { return []string{dir} }}).
		Pass(context.Background())
	for _, p := range []string{"/v.mp4", "/s.mp4"} {
		if n := cdn.count(p); n != 1 {
			t.Fatalf("the CDN answered %d request(s) for %s under the fully offline policy, want 1", n, p)
		}
		if n := full.Held(mirror.Shared, []string{cdn.url(p)}); n != 1 {
			t.Fatalf("the store holds %d copy of %s under the fully offline policy, want 1", n, p)
		}
	}
}

// A policy change in the middle of a file's references must stop that file's pass, or
// the kinds just switched off keep being fetched.
func TestAWarmPassStopsWhenThePolicyChanges(t *testing.T) {
	store := openStore(t, mirror.Limits{})
	store.SetPolicy(mirror.PolicyFor("full", "", false, true, true, true, 0))
	var mu sync.Mutex
	hits := map[string]int{}
	cdn := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		hits[r.URL.Path]++
		first := hits[r.URL.Path] == 1 && r.URL.Path == "/a.png"
		mu.Unlock()
		if first {
			store.SetPolicy(mirror.DefaultPolicy)
		}
		w.Header().Set("Content-Type", "image/png")
		io.WriteString(w, "png")
	}))
	defer cdn.Close()
	dir := t.TempDir()
	writeFile(t, filepath.Join(dir, "page.html"), `<img src="`+cdn.URL+`/a.png"><img src="`+cdn.URL+`/b.png">`)
	w := &mirror.Warmer{Fetch: mirror.NewFetcher(store, allowOnly(cdn.Listener.Addr().String())), Folders: func() []string { return []string{dir} }}
	w.Pass(context.Background())
	mu.Lock()
	defer mu.Unlock()
	if got := hits["/b.png"]; got != 0 {
		t.Fatalf("the stand-in server answered %d request(s) for the second image after the policy changed, want 0", got)
	}
}
