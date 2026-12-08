package pagegate

import (
	"context"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/panphora/htmlclay/internal/htmlfileapps"
	"github.com/panphora/htmlclay/internal/pagecall"
)

type fakeHost struct {
	mu        sync.Mutex
	canonical func(string) string
	installed map[string]htmlfileapps.Owner
	shared    map[string]bool
	owner     htmlfileapps.Owner
	mark      string
	decideErr error

	pages      []string
	complete   bool
	pagesCalls int
	onScan     func(root string) ([]string, bool)
	unaskable  map[string]bool
	ask        func(ctx context.Context, path, why string) bool
	askCalls   []string

	unpinned   []string
	unpinnedOK bool
	fetchCalls []bool
	pinnedPath []string
}

func (h *fakeHost) CanonicalPath(path string) string {
	if h.canonical != nil {
		return h.canonical(path)
	}
	return path
}

func (h *fakeHost) InstalledAppOwner(path string) (htmlfileapps.Owner, bool) {
	h.mu.Lock()
	defer h.mu.Unlock()
	owner, ok := h.installed[path]
	return owner, ok
}

func (h *fakeHost) SharedOn(path string) bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.shared[path]
}

func (h *fakeHost) DecideOwner(path string) (htmlfileapps.Owner, string, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.owner == "" {
		return htmlfileapps.OwnerYours, h.mark, h.decideErr
	}
	return h.owner, h.mark, h.decideErr
}

func (h *fakeHost) DownloadedPages(root string) ([]string, bool) {
	h.mu.Lock()
	h.pagesCalls++
	fn := h.onScan
	pages := append([]string(nil), h.pages...)
	complete := h.complete
	h.mu.Unlock()
	if fn != nil {
		return fn(root)
	}
	return pages, complete
}

func (h *fakeHost) ClaimAskable(path string) bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	return !h.unaskable[path]
}

func (h *fakeHost) AskClaimFor(ctx context.Context, path, why string) bool {
	h.mu.Lock()
	h.askCalls = append(h.askCalls, path)
	fn := h.ask
	h.mu.Unlock()
	if fn == nil {
		return false
	}
	return fn(ctx, path, why)
}

func (h *fakeHost) PageUnpinned(ctx context.Context, path, documentURL string, fetch bool) ([]string, bool) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.pinnedPath = append(h.pinnedPath, path)
	h.fetchCalls = append(h.fetchCalls, fetch)
	return h.unpinned, h.unpinnedOK
}

func newTestGate(h *fakeHost) *Gate {
	g := New(h)
	g.Now = func() time.Time { return time.Unix(1000, 0) }
	return g
}

func page(root string) pagecall.Ref {
	return pagecall.Ref{Path: "/folder/page.html", Root: root, DocumentURL: "http://localhost/page.html"}
}

// TestCheckEnforcesNeedFlags guards each Need flag: dropping any one check in
// Check admits a caller that capability must refuse.
func TestCheckEnforcesNeedFlags(t *testing.T) {
	t.Run("RefuseApps", func(t *testing.T) {
		h := &fakeHost{installed: map[string]htmlfileapps.Owner{"/folder/page.html": htmlfileapps.OwnerElsewhere}, unpinnedOK: true}
		g := newTestGate(h)
		if _, code, _ := g.Check(context.Background(), page(""), Need{RefuseApps: true}); code != "invalid" {
			t.Fatalf("code = %q, want invalid for an installed app", code)
		}
		if _, code, _ := g.Check(context.Background(), page(""), Need{}); code != "" {
			t.Fatalf("code = %q, want no refusal when RefuseApps is off", code)
		}
	})

	t.Run("RefuseShared", func(t *testing.T) {
		h := &fakeHost{shared: map[string]bool{"/folder/page.html": true}}
		g := newTestGate(h)
		if _, code, _ := g.Check(context.Background(), page(""), Need{RefuseShared: true}); code != "shared_folder" {
			t.Fatalf("code = %q, want shared_folder", code)
		}
		if _, code, _ := g.Check(context.Background(), page(""), Need{}); code != "" {
			t.Fatalf("code = %q, want no refusal when RefuseShared is off", code)
		}
	})

	t.Run("NeedTrusted", func(t *testing.T) {
		h := &fakeHost{owner: htmlfileapps.OwnerElsewhere, complete: true,
			pages: []string{"/folder/other.html", "/folder/page.html"}}
		g := newTestGate(h)
		need := Need{NeedTrusted: true, FolderRule: true, AskFolderClaim: true}
		if _, code, _ := g.Check(context.Background(), page("/folder"), need); code != "caller_untrusted" {
			t.Fatalf("code = %q, want caller_untrusted", code)
		}
		if h.pagesCalls != 0 || len(h.askCalls) != 0 {
			t.Fatalf("an untrusted caller scanned the folder (%d) or asked (%v)", h.pagesCalls, h.askCalls)
		}
		h.pages, h.owner = nil, htmlfileapps.OwnerYours
		if _, code, _ := g.Check(context.Background(), page(""), need); code != "" {
			t.Fatalf("code = %q, want a trusted page to pass", code)
		}
	})

	t.Run("PassiveFolderRule", func(t *testing.T) {
		h := &fakeHost{owner: htmlfileapps.OwnerYours, complete: true,
			pages: []string{"/folder/other.html", "/folder/page.html"},
			ask:   func(context.Context, string, string) bool { return true }}
		g := newTestGate(h)
		for _, need := range []Need{AgentListNeed(), ServiceProbeNeed()} {
			if _, code, _ := g.Check(context.Background(), page("/folder"), need); code != "folder_downloads" {
				t.Fatalf("%s: code = %q, want folder_downloads", need.Capability, code)
			}
			if len(h.askCalls) != 0 {
				t.Fatalf("%s: asked %v during a passive check", need.Capability, h.askCalls)
			}
		}
		if _, code, _ := g.Check(context.Background(), page("/folder"), AgentNotifyNeed()); code != "" {
			t.Fatalf("code = %q after a passive probe, want the active check to still ask", code)
		}
		if len(h.askCalls) != 1 {
			t.Fatalf("ask calls = %v, want the passive probe to leave no quiet timer behind", h.askCalls)
		}
	})

	t.Run("Pinned", func(t *testing.T) {
		h := &fakeHost{unpinned: []string{"https://cdn.example/x.js"}, unpinnedOK: true}
		g := newTestGate(h)
		_, code, message := g.Check(context.Background(), page(""), Need{Pinned: true, FetchPinned: true})
		if code != "unpinned_script" || !strings.Contains(message, "https://cdn.example/x.js") {
			t.Fatalf("code = %q message = %q, want unpinned_script naming the script", code, message)
		}
		if len(h.fetchCalls) != 1 || !h.fetchCalls[0] {
			t.Fatalf("fetch calls = %v, want FetchPinned passed through", h.fetchCalls)
		}
		h.fetchCalls = nil
		if _, code, _ := g.Check(context.Background(), page(""), Need{Pinned: true}); code != "unpinned_script" {
			t.Fatalf("code = %q, want unpinned_script without fetching", code)
		}
		if len(h.fetchCalls) != 1 || h.fetchCalls[0] {
			t.Fatalf("fetch calls = %v, want no fetch when FetchPinned is off", h.fetchCalls)
		}
		h.unpinnedOK = false
		if _, code, _ := g.Check(context.Background(), page(""), Need{Pinned: true}); code != "io_error" {
			t.Fatalf("code = %q, want io_error when the page cannot be read", code)
		}
	})
}

// TestFolderGateClaimSequence guards the asking path: accepted claims drop the
// folder's scan cache, refusals go quiet for QuietFor, and folders that can
// never be asked about are refused with their own text.
func TestFolderGateClaimSequence(t *testing.T) {
	t.Run("AcceptedClaimInvalidatesScan", func(t *testing.T) {
		h := &fakeHost{complete: true, unpinnedOK: true, pages: []string{"/folder/other.html", "/folder/page.html"}}
		h.ask = func(_ context.Context, path, why string) bool {
			if !strings.Contains(why, "other.html") {
				t.Fatalf("claim question %q does not name other.html", why)
			}
			h.pages = []string{"/folder/page.html"}
			return true
		}
		g := newTestGate(h)
		if _, code, _ := g.Check(context.Background(), page("/folder"), AgentTurnNeed()); code != "" {
			t.Fatalf("code = %q, want the claim to allow the caller", code)
		}
		if _, code, _ := g.Check(context.Background(), page("/folder"), AgentTurnNeed()); code != "" {
			t.Fatalf("code = %q after the claim, want the cleaned folder to pass", code)
		}
		if len(h.askCalls) != 1 {
			t.Fatalf("ask calls = %v, want exactly one claim", h.askCalls)
		}
	})

	t.Run("RefusalGoesQuiet", func(t *testing.T) {
		clock := time.Unix(1000, 0)
		h := &fakeHost{complete: true, unpinnedOK: true, pages: []string{"/folder/other.html", "/folder/page.html"},
			ask: func(context.Context, string, string) bool { return false }}
		g := New(h)
		g.Now = func() time.Time { return clock }
		if _, code, _ := g.Check(context.Background(), page("/folder"), AgentTurnNeed()); code != "folder_downloads" {
			t.Fatalf("code = %q, want folder_downloads", code)
		}
		if _, code, _ := g.Check(context.Background(), page("/folder"), AgentTurnNeed()); code != "folder_downloads" {
			t.Fatalf("code = %q, want the quiet folder refused", code)
		}
		if len(h.askCalls) != 1 {
			t.Fatalf("ask calls = %v, want a refused folder to stay quiet", h.askCalls)
		}
		clock = clock.Add(DefaultQuietFor + time.Second)
		g.Check(context.Background(), page("/folder"), AgentTurnNeed())
		if len(h.askCalls) != 2 {
			t.Fatalf("ask calls = %v, want the folder asked again after QuietFor", h.askCalls)
		}
	})

	t.Run("ManyRequestsRefuse", func(t *testing.T) {
		h := &fakeHost{complete: true, unpinnedOK: true, pages: []string{"/folder/a.html", "/folder/b.html", "/folder/c.html", "/folder/d.html", "/folder/page.html"},
			ask: func(context.Context, string, string) bool { return true }}
		g := newTestGate(h)
		_, code, message := g.Check(context.Background(), page("/folder"), AgentTurnNeed())
		if code != "folder_downloads" || !strings.Contains(message, "4") {
			t.Fatalf("code = %q message = %q, want folder_downloads naming 4 files", code, message)
		}
		if len(h.askCalls) != 0 {
			t.Fatalf("ask calls = %v, want no questions for too many files", h.askCalls)
		}
	})

	t.Run("IncompleteWalkRefuses", func(t *testing.T) {
		h := &fakeHost{complete: false, unpinnedOK: true, pages: []string{"/folder/page.html"}}
		g := newTestGate(h)
		_, code, message := g.Check(context.Background(), page("/folder"), AgentTurnNeed())
		if code != "folder_downloads" || !strings.Contains(message, "too big") {
			t.Fatalf("code = %q message = %q, want the too-big refusal", code, message)
		}
	})

	t.Run("InstalledAppRefuses", func(t *testing.T) {
		h := &fakeHost{complete: true, unpinnedOK: true, pages: []string{"/folder/other.html", "/folder/page.html"},
			installed: map[string]htmlfileapps.Owner{"/folder/other.html": htmlfileapps.OwnerElsewhere}}
		g := newTestGate(h)
		_, code, message := g.Check(context.Background(), page("/folder"), AgentTurnNeed())
		if code != "folder_downloads" || !strings.Contains(message, "other.html") {
			t.Fatalf("code = %q message = %q, want a refusal naming the installed app", code, message)
		}
		if len(h.askCalls) != 0 {
			t.Fatalf("ask calls = %v, want an installed app never asked about", h.askCalls)
		}
	})

	t.Run("UnaskableRefuses", func(t *testing.T) {
		h := &fakeHost{complete: true, unpinnedOK: true, pages: []string{"/folder/other.html", "/folder/page.html"},
			unaskable: map[string]bool{"/folder/other.html": true}}
		g := newTestGate(h)
		_, code, message := g.Check(context.Background(), page("/folder"), AgentTurnNeed())
		if code != "folder_downloads" || !strings.Contains(message, "other.html") {
			t.Fatalf("code = %q message = %q, want a refusal naming the unaskable file", code, message)
		}
	})
}

// TestCheckOwnerErrorIsIOError guards a page that cannot be read: Check reports
// io_error rather than admitting the caller.
func TestCheckOwnerErrorIsIOError(t *testing.T) {
	h := &fakeHost{decideErr: errors.New("unreadable")}
	g := newTestGate(h)
	if _, code, _ := g.Check(context.Background(), page(""), AgentTurnNeed()); code != "io_error" {
		t.Fatalf("code = %q, want io_error when the owner cannot be decided", code)
	}
}

// TestPassiveWalkCannotPoisonCacheAfterInvalidate guards the race between a
// passive folder scan and InvalidateFolder: a scan that started before a claim
// invalidated the cache must not store its stale file list afterward.
func TestPassiveWalkCannotPoisonCacheAfterInvalidate(t *testing.T) {
	inScan := make(chan struct{})
	release := make(chan struct{})
	var firstDone sync.Once

	h := &fakeHost{complete: true, unpinnedOK: true}
	h.onScan = func(root string) ([]string, bool) {
		var call int
		h.mu.Lock()
		call = h.pagesCalls
		h.mu.Unlock()
		if call == 1 {
			close(inScan)
			<-release
			return []string{"/folder/stale.html", "/folder/page.html"}, true
		}
		return []string{"/folder/page.html"}, true
	}
	g := newTestGate(h)

	done := make(chan string, 1)
	go func() {
		code, _ := g.FolderGate(context.Background(), "/folder/page.html", "/folder", AgentListNeed())
		done <- code
	}()
	<-inScan
	g.InvalidateFolder("/folder")
	close(release)

	if code := <-done; code != "folder_downloads" {
		t.Fatalf("in-flight scan returned %q, want folder_downloads", code)
	}
	firstDone.Do(func() {})
	if code, _ := g.FolderGate(context.Background(), "/folder/page.html", "/folder", AgentListNeed()); code != "" {
		t.Fatalf("next scan after InvalidateFolder returned %q, want stale walk discarded", code)
	}
}

// TestCanonicalRootAndPathNormalization guards symlink spellings across
// FolderGate, InvalidateFolder, and CheckPinned, plus empty root safety.
func TestCanonicalRootAndPathNormalization(t *testing.T) {
	h := &fakeHost{
		canonical: func(p string) string { return strings.Replace(p, "/link", "/real", 1) },
		complete:  true,
		unpinnedOK: true,
		pages:     []string{"/real/page.html"},
	}
	g := newTestGate(h)

	if code, _ := g.FolderGate(context.Background(), "/link/page.html", "", AgentTurnNeed()); code != "" {
		t.Fatalf("empty root returned %q, want no refusal", code)
	}
	if code, _ := g.FolderGate(context.Background(), "/link/page.html", "/link", AgentTurnNeed()); code != "" {
		t.Fatalf("symlink path/root returned %q, want caller not treated as foreign sibling", code)
	}
	h.mu.Lock()
	h.pages = []string{"/real/other.html", "/real/page.html"}
	h.mu.Unlock()
	g.InvalidateFolder("/link")
	if code, _ := g.FolderGate(context.Background(), "/real/page.html", "/real", AgentListNeed()); code != "folder_downloads" {
		t.Fatalf("after InvalidateFolder(/link), /real returned %q, want folder_downloads", code)
	}
	g.CheckPinned(context.Background(), page("/link"), "/link/page.html", false, "")
	if len(h.pinnedPath) != 1 || h.pinnedPath[0] != "/real/page.html" {
		t.Fatalf("CheckPinned saw %v, want canonical /real/page.html", h.pinnedPath)
	}
}

// TestFolderCleanupClearsQuietTimer guards moving a downloaded file out of a
// folder after declining a claim: once the scan sees no foreign files, active
// checks pass instead of staying refused for QuietFor.
func TestFolderCleanupClearsQuietTimer(t *testing.T) {
	clock := time.Unix(1000, 0)
	h := &fakeHost{
		complete:   true,
		unpinnedOK: true,
		pages:      []string{"/folder/other.html", "/folder/page.html"},
		ask:        func(context.Context, string, string) bool { return false },
	}
	g := New(h)
	g.Now = func() time.Time { return clock }

	if code, _ := g.FolderGate(context.Background(), "/folder/page.html", "/folder", AgentTurnNeed()); code != "folder_downloads" {
		t.Fatalf("initial refusal = %q, want folder_downloads", code)
	}
	h.mu.Lock()
	h.pages = []string{"/folder/page.html"}
	h.mu.Unlock()
	clock = clock.Add(FolderScanKeep + time.Second)
	if code, _ := g.FolderGate(context.Background(), "/folder/page.html", "/folder", AgentTurnNeed()); code != "" {
		t.Fatalf("after moving foreign file out = %q, want active gate to clear quiet and pass", code)
	}
}

// TestConcurrentActiveWaitersHonorRefusalAndCancel guards semaphore
// serialization under -race: a second waiter sees the first waiter's refusal
// without double-asking, and a canceled dialog leaves no quiet timer.
func TestConcurrentActiveWaitersHonorRefusalAndCancel(t *testing.T) {
	inAsk := make(chan struct{})
	release := make(chan struct{})
	h := &fakeHost{
		complete:   true,
		unpinnedOK: true,
		pages:      []string{"/folder/other.html", "/folder/page.html"},
		ask: func(ctx context.Context, path, why string) bool {
			select {
			case <-inAsk:
			default:
				close(inAsk)
			}
			<-release
			return false
		},
	}
	g := newTestGate(h)

	res1 := make(chan string, 1)
	res2 := make(chan string, 1)
	go func() {
		c, _ := g.FolderGate(context.Background(), "/folder/page.html", "/folder", AgentTurnNeed())
		res1 <- c
	}()
	<-inAsk
	go func() {
		c, _ := g.FolderGate(context.Background(), "/folder/page.html", "/folder", AgentTurnNeed())
		res2 <- c
	}()
	time.Sleep(15 * time.Millisecond)
	close(release)
	if c1, c2 := <-res1, <-res2; c1 != "folder_downloads" || c2 != "folder_downloads" {
		t.Fatalf("concurrent refusals = (%q, %q), want both folder_downloads", c1, c2)
	}
	h.mu.Lock()
	asks := len(h.askCalls)
	h.mu.Unlock()
	if asks != 1 {
		t.Fatalf("ask calls = %d, want second waiter to honor quiet timer without re-asking", asks)
	}

	g.ClearQuiet()
	canceledCtx, cancel := context.WithCancel(context.Background())
	h.mu.Lock()
	h.ask = func(ctx context.Context, path, why string) bool {
		cancel()
		return false
	}
	h.mu.Unlock()
	if c, _ := g.FolderGate(canceledCtx, "/folder/page.html", "/folder", AgentTurnNeed()); c != "folder_downloads" {
		t.Fatalf("canceled dialog = %q, want folder_downloads", c)
	}
	h.mu.Lock()
	h.ask = func(ctx context.Context, path, why string) bool { return true }
	h.mu.Unlock()
	if c, _ := g.FolderGate(context.Background(), "/folder/page.html", "/folder", AgentTurnNeed()); c != "" {
		t.Fatalf("call after canceled dialog = %q, want no quiet timer set on cancel", c)
	}
}
