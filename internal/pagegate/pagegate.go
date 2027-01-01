// Package pagegate holds the shared caller and served-folder security gate for
// browser-tab capabilities: P2 tab commands, live agent session actions, and
// headless service calls.
package pagegate

import (
	"context"
	"fmt"
	"path/filepath"
	"sync"
	"time"

	"github.com/panphora/htmlclay/internal/htmlfileapps"
	"github.com/panphora/htmlclay/internal/pagecall"
)

const (
	// FolderScanKeep is how long a served folder's downloaded-pages walk is reused.
	FolderScanKeep = 10 * time.Second
	// FolderAskMax is how many downloaded HTML files a served folder may hold
	// and still be asked about one by one.
	FolderAskMax = 3
	// DefaultQuietFor is how long a refused served folder stays quiet before
	// raising another folder claim dialog.
	DefaultQuietFor = time.Minute
)

const (
	DefaultFolderWhyText       = "A page in this folder wants to use a local capability. Access stays off here while the downloaded HTML file %s is in the folder. Confirm it is yours if you made it."
	DefaultFolderManyText      = "Access is off in this folder while it holds %d downloaded HTML files. Move them out, or keep the page in another folder."
	DefaultFolderTooBigText    = "This folder is too big to check for downloaded HTML files, so its pages can't use this capability. Move the page to a smaller folder."
	DefaultFolderRefusedText   = "Access is off in this folder while it holds a downloaded HTML file you did not confirm as yours."
	DefaultFolderCannotAskText = "Access is off in this folder while it holds %s, a downloaded file Hyperclay Desktop cannot ask you about. Move it out of the folder to continue here."
	DefaultFolderAppText       = "Access is off in this folder while it holds %s, an app you installed from elsewhere. Move it out of the folder to continue here."
	DefaultSharedFolderText    = "Access is off for pages in this folder while Hyperclay Desktop asks before new code here runs, because someone else can change the files. Turn that off in Settings › Folders to continue."
	DefaultInstalledAppText    = "This HTML file is an installed app, so it runs only through its own app rules."
	DefaultUnpinnedText        = "This page loads %s from another site in a way Hyperclay Desktop cannot keep a copy of. Load it with a plain script tag from an https address, or save it beside the page."
)

// Need declares the admission checks required by one browser-tab capability.
type Need struct {
	Capability     string // "commands" | "agent.notify" | "agent.remote" | "agent.turn" | "agent.list" | "service" | "service.probe"
	RefuseApps     bool   // refuse files that are installed HTML file apps
	RefuseShared   bool   // refuse folders with the shared switch on
	NeedTrusted    bool   // refuse unclaimed downloaded files (OwnerElsewhere) immediately with no prompt
	FolderRule     bool   // run served-folder downloaded-sibling check when page.Root != ""
	AskFolderClaim bool   // when FolderRule finds <= FolderAskMax foreign siblings, ask This File Is Mine; false refuses silently
	Pinned         bool   // refuse pages with unpinned outside scripts
	FetchPinned    bool   // cache pinned outside scripts when Pinned passes

	FolderWhyText       string
	FolderManyText      string
	FolderTooBigText    string
	FolderRefusedText   string
	FolderCannotAskText string
	FolderAppText       string
	SharedFolderText    string
	InstalledAppText    string
	UnpinnedText        string
}

// Host supplies the host queries and dialogs Gate relies on.
type Host interface {
	CanonicalPath(path string) string
	InstalledAppOwner(path string) (owner htmlfileapps.Owner, installed bool)
	SharedOn(path string) bool
	DecideOwner(path string) (owner htmlfileapps.Owner, mark string, err error)
	DownloadedPages(root string) (files []string, complete bool)
	ClaimAskable(path string) bool
	AskClaimFor(ctx context.Context, path, why string) bool
	PageUnpinned(ctx context.Context, path, documentURL string, fetch bool) (unpinned []string, ok bool)
}

// Result is the canonical caller metadata established by Check.
type Result struct {
	Path  string
	Owner htmlfileapps.Owner
	Mark  string
}

type folderScan struct {
	files    []string
	complete bool
	at       time.Time
}

// Gate enforces shared browser-tab caller admission and served-folder rules.
type Gate struct {
	host     Host
	Now      func() time.Time
	QuietFor time.Duration
	ScanKeep time.Duration

	mu      sync.Mutex
	gen     uint64
	asking  map[string]chan struct{}
	quiet   map[string]time.Time
	folders map[string]folderScan
}

// New constructs a Gate backed by host.
func New(host Host) *Gate {
	if host == nil {
		panic("pagegate: nil Host")
	}
	return &Gate{
		host:     host,
		Now:      time.Now,
		QuietFor: DefaultQuietFor,
		ScanKeep: FolderScanKeep,
		asking:   map[string]chan struct{}{},
		quiet:    map[string]time.Time{},
		folders:  map[string]folderScan{},
	}
}

// AgentNotifyNeed is the admission policy for Mode 1 live-session notify calls.
func AgentNotifyNeed() Need {
	return Need{
		Capability:     "agent.notify",
		RefuseApps:     true,
		RefuseShared:   true,
		NeedTrusted:    true,
		FolderRule:     true,
		AskFolderClaim: true,
	}
}

// RemoteNotifyNeed is the admission policy for a Send that came through
// hyperclay.com. It never asks: nobody may be at this computer, so a folder
// holding a download the person has not confirmed refuses instead of opening
// a This File Is Mine dialog.
func RemoteNotifyNeed() Need {
	return Need{
		Capability:     "agent.remote",
		RefuseApps:     true,
		RefuseShared:   true,
		NeedTrusted:    true,
		FolderRule:     true,
		AskFolderClaim: false,
	}
}

// AgentListNeed is the passive admission policy for listing sessions in Cmd+J.
// AskFolderClaim is false so opening the Cmd+J bar never pops a claim modal.
func AgentListNeed() Need {
	return Need{
		Capability:     "agent.list",
		RefuseApps:     true,
		RefuseShared:   true,
		NeedTrusted:    true,
		FolderRule:     true,
		AskFolderClaim: false,
	}
}

// AgentTurnNeed is the admission policy for Mode 2 Cmd+J live-session turns.
func AgentTurnNeed() Need {
	return Need{
		Capability:     "agent.turn",
		RefuseApps:     true,
		RefuseShared:   true,
		NeedTrusted:    true,
		FolderRule:     true,
		AskFolderClaim: true,
		Pinned:         true,
		FetchPinned:    true,
	}
}

// ServiceCallNeed is the admission policy for calling an installed headless service.
func ServiceCallNeed() Need {
	return Need{
		Capability:     "service",
		RefuseApps:     true,
		RefuseShared:   true,
		NeedTrusted:    true,
		FolderRule:     true,
		AskFolderClaim: true,
		Pinned:         true,
		FetchPinned:    false,
	}
}

// ServiceProbeNeed is the passive admission policy for clay.use("service:<slug>").
func ServiceProbeNeed() Need {
	return Need{
		Capability:     "service.probe",
		RefuseApps:     true,
		RefuseShared:   true,
		NeedTrusted:    true,
		FolderRule:     true,
		AskFolderClaim: false,
	}
}

func textOr(custom, fallback string) string {
	if custom != "" {
		return custom
	}
	return fallback
}

func (g *Gate) now() time.Time {
	if g.Now != nil {
		return g.Now()
	}
	return time.Now()
}

func (g *Gate) quietDuration() time.Duration {
	if g.QuietFor > 0 {
		return g.QuietFor
	}
	return DefaultQuietFor
}

func (g *Gate) scanKeepDuration() time.Duration {
	if g.ScanKeep > 0 {
		return g.ScanKeep
	}
	return FolderScanKeep
}

func (g *Gate) canonical(path string) string {
	return g.host.CanonicalPath(path)
}

func (g *Gate) askSem(key string) chan struct{} {
	g.mu.Lock()
	defer g.mu.Unlock()
	sem, ok := g.asking[key]
	if !ok {
		sem = make(chan struct{}, 1)
		g.asking[key] = sem
	}
	return sem
}

// ClearQuiet drops every folder quiet timer.
func (g *Gate) ClearQuiet() {
	g.mu.Lock()
	g.quiet = map[string]time.Time{}
	g.mu.Unlock()
}

// InvalidateFolder drops the cached downloaded-pages scan for root.
func (g *Gate) InvalidateFolder(root string) {
	if root == "" {
		return
	}
	root = g.canonical(root)
	g.mu.Lock()
	g.gen++
	delete(g.folders, root)
	g.mu.Unlock()
}

// InvalidateFolders drops every cached served-folder scan.
func (g *Gate) InvalidateFolders() {
	g.mu.Lock()
	g.gen++
	g.folders = map[string]folderScan{}
	g.mu.Unlock()
}

// Check runs all admission guards specified by need. When code is "", the page
// passed every check in need.
func (g *Gate) Check(ctx context.Context, page pagecall.Ref, need Need) (Result, string, string) {
	path := g.canonical(page.Path)
	res := Result{Path: path}

	if need.RefuseApps {
		if _, installed := g.host.InstalledAppOwner(path); installed {
			return res, "invalid", textOr(need.InstalledAppText, DefaultInstalledAppText)
		}
	}
	if need.RefuseShared && g.host.SharedOn(path) {
		return res, "shared_folder", textOr(need.SharedFolderText, DefaultSharedFolderText)
	}
	if need.NeedTrusted {
		owner, mark, err := g.host.DecideOwner(path)
		if err != nil {
			return res, "io_error", ""
		}
		res.Owner, res.Mark = owner, mark
		if owner != htmlfileapps.OwnerYours {
			return res, "caller_untrusted", ""
		}
	}
	if need.FolderRule && page.Root != "" {
		if code, message := g.FolderGate(ctx, path, page.Root, need); code != "" {
			return res, code, message
		}
	}
	if need.Pinned {
		if code, message := g.CheckPinned(ctx, page, path, need.FetchPinned, need.UnpinnedText); code != "" {
			return res, code, message
		}
	}
	return res, "", ""
}

// CheckPinned refuses a page with an outside script Hyperclay Desktop cannot keep a
// copy of. When fetch is true, allowed copies are fetched and cached.
func (g *Gate) CheckPinned(ctx context.Context, page pagecall.Ref, path string, fetch bool, customText string) (string, string) {
	path = g.canonical(path)
	unpinned, ok := g.host.PageUnpinned(ctx, path, page.DocumentURL, fetch)
	if !ok {
		return "io_error", ""
	}
	if len(unpinned) > 0 {
		return "unpinned_script", fmt.Sprintf(textOr(customText, DefaultUnpinnedText), unpinned[0])
	}
	return "", ""
}

// FolderGate enforces the served-folder downloaded-sibling rule for root.
// When need.AskFolderClaim is true, it serializes one claim sequence per folder
// and keeps a refused folder quiet for QuietFor while foreign files remain.
// When false, any foreign downloaded sibling refuses immediately without
// prompting or mutating quiet.
func (g *Gate) FolderGate(ctx context.Context, path, root string, need Need) (string, string) {
	if root == "" {
		return "", ""
	}
	path = g.canonical(path)
	root = g.canonical(root)
	if !need.AskFolderClaim {
		files, complete := g.downloadedPagesCached(root)
		if !complete {
			return "folder_downloads", textOr(need.FolderTooBigText, DefaultFolderTooBigText)
		}
		for _, f := range files {
			if g.canonical(f) != path {
				return "folder_downloads", textOr(need.FolderRefusedText, DefaultFolderRefusedText)
			}
		}
		return "", ""
	}

	key := "folder\x00" + root
	sem := g.askSem(key)
	select {
	case sem <- struct{}{}:
	case <-ctx.Done():
		return "dismissed", ""
	}
	defer func() { <-sem }()

	code, message, refused := g.folderRule(ctx, path, root, key, need)
	if refused {
		g.mu.Lock()
		g.quiet[key] = g.now().Add(g.quietDuration())
		g.mu.Unlock()
	}
	return code, message
}

func (g *Gate) folderRule(ctx context.Context, path, root, key string, need Need) (code, message string, refused bool) {
	files, complete := g.downloadedPagesCached(root)
	if !complete {
		return "folder_downloads", textOr(need.FolderTooBigText, DefaultFolderTooBigText), false
	}
	var others []string
	for _, f := range files {
		if g.canonical(f) != path {
			others = append(others, f)
		}
	}
	if len(others) == 0 {
		g.mu.Lock()
		delete(g.quiet, key)
		g.mu.Unlock()
		return "", "", false
	}
	g.mu.Lock()
	until := g.quiet[key]
	g.mu.Unlock()
	if g.now().Before(until) {
		return "folder_downloads", textOr(need.FolderRefusedText, DefaultFolderRefusedText), false
	}
	if len(others) > FolderAskMax {
		return "folder_downloads", fmt.Sprintf(textOr(need.FolderManyText, DefaultFolderManyText), len(others)), false
	}
	for _, f := range others {
		if owner, installed := g.host.InstalledAppOwner(f); installed && owner != htmlfileapps.OwnerYours {
			return "folder_downloads", fmt.Sprintf(textOr(need.FolderAppText, DefaultFolderAppText), filepath.Base(f)), false
		}
		if !g.host.ClaimAskable(f) {
			return "folder_downloads", fmt.Sprintf(textOr(need.FolderCannotAskText, DefaultFolderCannotAskText), filepath.Base(f)), false
		}
	}
	for _, f := range others {
		why := fmt.Sprintf(textOr(need.FolderWhyText, DefaultFolderWhyText), filepath.Base(f))
		if !g.host.AskClaimFor(ctx, f, why) {
			return "folder_downloads", textOr(need.FolderRefusedText, DefaultFolderRefusedText), ctx.Err() == nil
		}
		g.InvalidateFolder(root)
	}
	return "", "", false
}

func (g *Gate) downloadedPagesCached(root string) ([]string, bool) {
	now := g.now()
	g.mu.Lock()
	scan, ok := g.folders[root]
	gen := g.gen
	g.mu.Unlock()
	if ok && now.Sub(scan.at) < g.scanKeepDuration() {
		return scan.files, scan.complete
	}
	files, complete := g.host.DownloadedPages(root)
	g.mu.Lock()
	if g.gen == gen {
		g.folders[root] = folderScan{files: files, complete: complete, at: g.now()}
	}
	g.mu.Unlock()
	return files, complete
}
