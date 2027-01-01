package served

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"iter"
	"net/http"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"

	"github.com/panphora/htmlclay/internal/logging"
	"github.com/panphora/htmlclay/internal/pagecall"
	"github.com/panphora/htmlclay/internal/specwire"
	"github.com/panphora/htmlclay/internal/wire"
)

// Options is what a Host needs from the program that runs it.
type Options struct {
	// Assets is Local's static files in Local's own layout (assets/, src/main/templates/,
	// src/main/assets/, src/main/offline-runtime/).
	Assets fs.FS
	// CompileTailwind turns one document into its stylesheet. Nil means the Node compile
	// over LocalSource.
	CompileTailwind func(html string) (string, error)
	// LocalSource is the Local checkout the Node Tailwind compile reads. Only the trial sets it.
	LocalSource string
	// PersonName is the name written into new versions' author field, as --person-name does today.
	PersonName string
	// Service makes the host consult a live-room service. It starts with no peer,
	// so semantic writes answer 503 until SetServicePeer.
	Service bool
	// Dashboard is the workspace's origin, such as http://htmlclay.localhost:1212:
	// the only page that may frame a document loaded with workspace-frame.
	Dashboard string
	// WorkspaceEntry answers the address that opens a root in the workspace, or
	// "" when the workspace cannot open it now. A top-level page load of a root's
	// "/" goes there; everything else keeps the folder listing.
	WorkspaceEntry func(rootID string) string
	// OnPageLoad hears about a served document that answered a top-level page
	// load, which is a page a person asked the browser for. An asset, an API read
	// and a watcher event never reach it. Nil hears nothing.
	OnPageLoad func(rootID, rel string)
	// OnUnsavedReport hears an open tab of a served document say whether it
	// holds edits not saved yet (unsaved-report-v1), with the document's
	// absolute path. inApp is a tab inside a Hyperclay Desktop app window. Nil hears
	// nothing.
	OnUnsavedReport func(absPath, tab string, seq int64, unsaved, frozen, inApp bool)
	// BeforePage hears about a top-level page load of a served document before
	// any of the page is written, with the document's absolute path, so the app
	// can bind the document's programs before the page's first request. Nil
	// hears nothing.
	BeforePage func(rootID, absPath string)
	// OnStructure hears about each structure step that moved a name, so a
	// record that follows a document by its path can follow the move. Nil hears
	// nothing.
	OnStructure func(rootID, from, to string, isDir bool)
	// OnCreate hears about a document the workspace created in a served
	// folder, so the app can record it as the person's own. Nil hears nothing.
	OnCreate func(rootID, rel string)
	// OnCopy hears about each completed duplicate, with the names it came from
	// and went to, so a record that follows a document by its path can start
	// the copy with the source's facts. Nil hears nothing.
	OnCopy func(rootID, from, to string)
	// Stranger reports a document nobody vouches for. Its page is served with
	// its scripts off, because this origin can read the whole folder. Nil
	// counts no document as one. A linked document lies outside the folder and a
	// link in the folder leads to it.
	Stranger func(absPath string, linked bool) bool
	// OnStranger hears that such a page was opened, so the app can ask about it.
	// A framed page may be in the dashboard, and any website can load the same
	// address in a frame. Nil hears nothing.
	OnStranger func(absPath string, framed bool)
	// OfflineBoot adds the offline copies boot script to a document load and returns
	// a new slice, never writing into its input. Nil adds nothing.
	OfflineBoot func(html []byte) []byte
	// OnRetire hears about each structure step that retired a name, a trash
	// move, so a record that follows a document by its path can forget what it
	// held there. Nil hears nothing.
	OnRetire func(rootID, name string, isDir bool)
	// InternalDir is the app's own data folder. Nothing under it, and nothing
	// under a dot-prefixed folder of a root, is a wire target.
	InternalDir string
	// HTMLFileApp says what the page menu offers for running a document as its
	// own app: "install", "open" or "". inApp is a request from the app's own
	// window, which gets neither.
	HTMLFileApp func(absPath string, inApp bool) string
	// AppServed is asked for each document response to a Hyperclay Desktop app window.
	// It records the code the served bytes hold and returns the nonce for
	// X-Clay-Served and, when the document declares full-access, the window's
	// script policy. Both are "" when no installed app opens absPath.
	AppServed func(absPath string, stored, served []byte, documentURL string) (nonce, policy string)
	// DocumentPolicy is asked for every document response, tab or window: the
	// network limit of an installed app from somewhere else, or "".
	DocumentPolicy func(absPath, documentURL string) string
	// AppScripts rewrites classic outside scripts in an installed app's
	// served HTML onto Hyperclay Desktop's local cached copies before AppServed reads it.
	AppScripts func(ctx context.Context, absPath string, served []byte, documentURL string) []byte
	// AppID returns the installed app's id when absPath is an installed app's
	// HTML file, so document GETs stamp data-clay-app="<id>" on <html>. Nil or
	// "" stamps nothing.
	AppID func(absPath string) string
	// KeptApart lists the documents in the served folder rootID names that are HTML file apps
	// installed from somewhere else, by their slash path inside the folder. Such an app may load
	// only its own uploads (AppLens), so it hears about changes to nothing else. Nil lists none.
	KeptApart func(rootID string) []string
	// InstallApp asks the person, installs the document as its own app and
	// opens it; OpenApp opens the app already installed. A non-empty refusal is
	// a sentence the page shows as written.
	InstallApp func(absPath string) (refusal string, err error)
	OpenApp    func(absPath string) (refusal string, err error)
	// NewDocument writes html, a blank copy the page built of the document at
	// absPath, beside it and answers the address it serves at. A non-empty
	// refusal is a sentence the page shows as written. Nil hides the action.
	NewDocument func(absPath string, html []byte) (href, refusal string, err error)
	// OpenPath is a page's safe action: kind is "reveal", "folder" or "document"
	// and path is what the page sent, which the hook resolves against pageFile's
	// folder. It answers at once: refusal is a sentence for the page, "" when the
	// request was taken. What the disk says never reaches the page. Nil hides the
	// action.
	OpenPath func(pageFile, kind, path string) (refusal string)
	// PageCall and PageEvents are a page's commands (page scripts P2), with the
	// served folder as the Ref's Root. Nil hides both.
	PageCall   func(ctx context.Context, page pagecall.Ref, body []byte) (status int, reply []byte)
	PageEvents func(ctx context.Context, page pagecall.Ref, send func(line []byte) bool)
	// AgentOffered answers the agent program absPath is linked to and whether
	// its page may message it. It names the program, never the session. Nil
	// offers nothing.
	AgentOffered func(absPath string) (label string, ok bool)
	// AgentSend is one Send to Agent from a page's tab. Nil hides the route.
	AgentSend func(ctx context.Context, page pagecall.Ref, body []byte) (status int, reply []byte)
	// ServiceCall and ServiceEvents are a page's calls to installed background
	// services (headless services M5), with the served folder as the Ref's Root.
	// Nil hides both.
	ServiceCall   func(ctx context.Context, page pagecall.Ref, body []byte) (status int, reply []byte)
	ServiceEvents func(ctx context.Context, page pagecall.Ref, send func(line []byte) bool)
	// HeldCopy answers where sync kept the server's version of rel while a
	// conflict over it is held: the record's remoteCopy, relative to the root.
	// GET /_/sync/theirs/<rel> serves it. Nil serves nothing there.
	HeldCopy func(rootID, rel string) (string, bool)
	// OnBeforeWrite hears the bytes this host is about to place on disk
	// immediately before the atomic rename lands, so direct file watchers
	// recognize the write as Hyperclay Desktop's own before any disk event arrives.
	OnBeforeWrite func(absPath string, data []byte)
	// OnExternalWrite hears the bytes a program or sync wrote into a served
	// document. Nil ignores them.
	OnExternalWrite func(absPath string, data []byte)
	// Logf writes one line to the app's log. Nil uses the standard logger.
	Logf func(format string, args ...any)
	// OnPageTokens hears every change to what PageTokens returns for any root:
	// removed is a token that ended. It is called with a lock held, so it must
	// not block or take a lock. Nil hears nothing.
	OnPageTokens func(removed bool)
}

// RootSpec is one served folder.
type RootSpec struct {
	ID         string
	Path       string
	PublicHost string
	// WirePolicy turns the wire on for this root and decides what it grants.
	// Nil leaves /_/wire/ unanswered, as before.
	WirePolicy wire.Policy
	// WireError writes the wire's refusals, so they have the loose host's bytes.
	WireError func(w http.ResponseWriter, status int, message string)
	// WireLogger receives the wire's log lines. Nil uses logging.NewStdout().
	WireLogger *logging.Logger
}

// Host owns every served folder's handler, the shared event ring, the watchers and the
// snapshot sweep.
type Host struct {
	cfg   config
	mu    sync.Mutex
	roots []*rootServer
	byID  map[string]*rootServer
	// stopSweep stops the snapshot sweep Start began.
	stopSweep func()
	// started is whether Start has begun the roots' watchers, so a root added
	// afterwards starts its own.
	started bool
}

func NewHost(o Options) *Host {
	cfg := config{
		localSource:     o.LocalSource,
		assets:          o.Assets,
		compileTailwind: o.CompileTailwind,
		personName:      o.PersonName,
		dashboard:       o.Dashboard,
		workspaceEntry:  o.WorkspaceEntry,
		onPageLoad:      o.OnPageLoad,
		onUnsavedReport: o.OnUnsavedReport,
		beforePage:      o.BeforePage,
		onStructure:     o.OnStructure,
		onCreate:        o.OnCreate,
		stranger:        o.Stranger,
		onStranger:      o.OnStranger,
		offlineBoot:     o.OfflineBoot,
		onCopy:          o.OnCopy,
		onRetire:        o.OnRetire,
		internalDir:     o.InternalDir,
		heldCopy:        o.HeldCopy,
		onBeforeWrite:   o.OnBeforeWrite,
		onExternalWrite: o.OnExternalWrite,
		onPageTokens:    o.OnPageTokens,
		htmlFileApp:     o.HTMLFileApp,
		appServed:       o.AppServed,
		documentPolicy:  o.DocumentPolicy,
		appScripts:      o.AppScripts,
		appID:           o.AppID,
		keptApart:       o.KeptApart,
		installApp:      o.InstallApp,
		openApp:         o.OpenApp,
		newDocument:     o.NewDocument,
		openPath:        o.OpenPath,
		pageCall:        o.PageCall,
		pageEvents:      o.PageEvents,
		agentOffered:    o.AgentOffered,
		agentSend:       o.AgentSend,
		serviceCall:     o.ServiceCall,
		serviceEvents:   o.ServiceEvents,
		logf:            o.Logf,
		events:          newEventRing(),
	}
	if o.Service {
		cfg.service = newServiceLink(cfg.events, servicePeer{})
	}
	return newHostFromConfig(cfg)
}

func newHostFromConfig(cfg config) *Host {
	return &Host{cfg: cfg, byID: make(map[string]*rootServer)}
}

func (h *Host) AddRoot(spec RootSpec) (http.Handler, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.cfg.compileTailwind == nil && defaultTailwindCompile == nil {
		return nil, errors.New("served: no Tailwind compiler; set Options.CompileTailwind")
	}
	if _, taken := h.byID[spec.ID]; taken {
		return nil, fmt.Errorf("root %q is served twice", spec.ID)
	}
	server, err := newRootServer(rootSpec{id: spec.ID, path: spec.Path, publicHost: spec.PublicHost}, h.cfg)
	if err != nil {
		return nil, err
	}
	server.wirePolicy = spec.WirePolicy
	if server.control != nil {
		server.control.wirePolicy = spec.WirePolicy
		server.control.onExternalWrite = h.cfg.onExternalWrite
		server.control.watcher.useReports(h.cfg.internalDir)
		if h.cfg.logf != nil {
			server.control.watcher.logf = h.cfg.logf
		}
	}
	server.internalDir = h.cfg.internalDir
	if spec.WirePolicy != nil {
		logger := spec.WireLogger
		if logger == nil {
			logger = logging.NewStdout()
		}
		writeError := spec.WireError
		if writeError == nil {
			writeError = func(w http.ResponseWriter, status int, message string) { http.Error(w, message, status) }
		}
		server.wire = wire.NewCore(&wireDocuments{root: server, internalDir: server.internalDir}, spec.WirePolicy, logger, writeError)
		server.wireMux = server.wire.WireMux()
		server.commit.relayBlocked = func(absPath string, data []byte) bool {
			return server.wire.RelayBlockedFor(realOrSame(absPath), data)
		}
	}
	h.roots = append(h.roots, server)
	h.byID[spec.ID] = server
	if h.started {
		server.control.watcher.start()
	}
	return server, nil
}

// Versions reads one page of a served document's kept versions, newest first,
// in the same item shape the loose store answers. rel is the document's path
// under the root. A document that is gone still answers its history, and the
// read creates nothing: no version, no folder and no document.
func (h *Host) Versions(rootID, rel, before string, limit int) ([]VersionRow, error) {
	h.mu.Lock()
	server, ok := h.byID[rootID]
	h.mu.Unlock()
	if !ok {
		return nil, fmt.Errorf("served: root %q is not served", rootID)
	}
	return server.versions(rel, before, limit)
}

// RemoveRoot stops serving one root: its watcher stops and Handler no longer finds it.
// Requests already inside its handler finish on their own; the caller ends long-lived
// ones (live streams) by cancelling the contexts it handed them.
func (h *Host) RemoveRoot(id string) bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	server, ok := h.byID[id]
	if !ok {
		return false
	}
	delete(h.byID, id)
	for i, root := range h.roots {
		if root == server {
			h.roots = append(h.roots[:i], h.roots[i+1:]...)
			break
		}
	}
	if h.started {
		server.control.watcher.stop()
	}
	if server.wire != nil {
		server.wire.Shutdown()
	}
	if h.cfg.service != nil {
		h.cfg.service.dropRoot(id)
	}
	return true
}

// Wire answers a served root's wire core, or false when the root is not served
// or carries no wire.
func (h *Host) Wire(rootID string) (*wire.Core, bool) {
	h.mu.Lock()
	server, ok := h.byID[rootID]
	h.mu.Unlock()
	if !ok || server.wire == nil {
		return nil, false
	}
	return server.wire, true
}

func (h *Host) Handler(id string) (http.Handler, bool) {
	h.mu.Lock()
	defer h.mu.Unlock()
	server, ok := h.byID[id]
	if !ok {
		return nil, false
	}
	return server, true
}

// MovePageToken rebinds a served document's minted save token after an external
// rename or move inside the same served folder, so an open window keeps saving
// to the moved file and cannot write to a replacement created at the old path.
func (h *Host) MovePageToken(rootID, fromRel, toRel string) {
	h.mu.Lock()
	server, ok := h.byID[rootID]
	h.mu.Unlock()
	if !ok || server.tokens == nil {
		return
	}
	server.tokens.move(fromRel, toRel, false)
}

// TransferPageToken moves a served document's minted save token from one served
// folder to another (used when an installed app moves between two served
// folders while keeping its permanent word address).
func (h *Host) TransferPageToken(fromRootID, fromRel, toRootID, toRel string) {
	h.mu.Lock()
	fromSrv := h.byID[fromRootID]
	toSrv := h.byID[toRootID]
	h.mu.Unlock()
	if fromSrv == nil || fromSrv.tokens == nil {
		return
	}
	tok := fromSrv.tokens.take(fromRel)
	if tok == "" || toSrv == nil {
		return
	}
	toSrv.tokenStore().adopt(tok, toRel, fromRel)
}

// PageToken returns a served document's minted save token without retiring it.
func (h *Host) PageToken(rootID, rel string) string {
	h.mu.Lock()
	server, ok := h.byID[rootID]
	h.mu.Unlock()
	if !ok || server.tokens == nil {
		return ""
	}
	return server.tokens.peek(rel)
}

// PageTokens returns every page save token one served folder holds, for the
// record that carries them across a restart or an update.
func (h *Host) PageTokens(rootID string) []PageToken {
	h.mu.Lock()
	server, ok := h.byID[rootID]
	h.mu.Unlock()
	if !ok || server.tokens == nil {
		return nil
	}
	return server.tokens.snapshot()
}

// RestorePageTokens gives one served folder back the page save tokens a
// restart or an update carried, so a tab left open keeps saving, and answers
// how many came back. A page whose file is gone is skipped.
func (h *Host) RestorePageTokens(rootID string, pages []PageToken) int {
	h.mu.Lock()
	server, ok := h.byID[rootID]
	h.mu.Unlock()
	if !ok || server.publicHost == "" {
		return 0
	}
	return server.tokenStore().restore(pages)
}

// TakePageToken retires and returns a served document's minted save token when
// the document leaves the served folder.
func (h *Host) TakePageToken(rootID, rel string) string {
	h.mu.Lock()
	server, ok := h.byID[rootID]
	h.mu.Unlock()
	if !ok || server.tokens == nil {
		return ""
	}
	return server.tokens.take(rel)
}

// ControlHandler answers the control listener. It looks the roots up per
// request, so a root added after it is called is found too.
func (h *Host) ControlHandler(secret string) http.Handler {
	return newControlHandler(secret, h, h.cfg.events, h.cfg.service)
}

// SetServicePeer points the link at a running service. The values must pass
// validServicePeer (boot.go).
func (h *Host) SetServicePeer(url, secret, epoch string) error {
	if h.cfg.service == nil {
		return errors.New("served: the host has no service link")
	}
	peer := servicePeer{URL: url, Secret: secret, Epoch: epoch}
	if !validServicePeer(peer) {
		return errors.New("served: not a service peer: a loopback address, a 64-hex secret and a 16-hex epoch")
	}
	h.cfg.service.setPeer(peer)
	return nil
}

// ErrServiceUnavailable is a service call that got no answer: no service
// attached, the link switched off, a refused connection or an expired deadline.
var ErrServiceUnavailable = errServiceUnavailable

// ErrNotSyncRoute refuses a CallService path outside /sync/v1/.
var ErrNotSyncRoute = errors.New("served: only /sync/v1/ routes may be called")

// syncRoute is one route name under /sync/v1/. No dot, so no ".." can walk the
// service's URL parser back to a control route.
var syncRoute = regexp.MustCompile(`^/sync/v1/[a-z][a-z-]*$`)

// CallService posts one JSON request to a route the service mounted under
// /sync/v1/ and decodes its answer, with the bearer and both epochs a control
// call carries. Only sync routes: every other route on that listener is the
// service's half of the document protocol, which only the host itself drives.
func (h *Host) CallService(ctx context.Context, path string, body, out any) error {
	if !syncRoute.MatchString(path) {
		return ErrNotSyncRoute
	}
	link := h.cfg.service.active()
	if link == nil {
		return ErrServiceUnavailable
	}
	return link.call(ctx, path, body, out)
}

// ClearServicePeer forgets the peer: the service is starting or restarting.
func (h *Host) ClearServicePeer() {
	if h.cfg.service == nil {
		return
	}
	h.cfg.service.setPeer(servicePeer{})
}

// DetachService switches the link off: every request runs Go's native lanes.
// It is a no-op without Options.Service.
func (h *Host) DetachService() {
	if h.cfg.service == nil {
		return
	}
	h.cfg.service.detached.Store(true)
}

// AttachService switches the link back on. It is a no-op without Options.Service.
func (h *Host) AttachService() {
	if h.cfg.service == nil {
		return
	}
	h.cfg.service.detached.Store(false)
}

// ServiceDetached reports the switch, for tests and the snapshot.
func (h *Host) ServiceDetached() bool {
	return h.cfg.service != nil && h.cfg.service.detached.Load()
}

// controlRoot is the control API's lookup for one root by its id.
func (h *Host) controlRoot(id string) (*controlRoot, bool) {
	h.mu.Lock()
	defer h.mu.Unlock()
	server, ok := h.byID[id]
	if !ok {
		return nil, false
	}
	return server.control, true
}

// controlRootList is every served root, in the order they were added.
func (h *Host) controlRootList() []*controlRoot {
	h.mu.Lock()
	defer h.mu.Unlock()
	sites := make([]*controlRoot, 0, len(h.roots))
	for _, root := range h.roots {
		sites = append(sites, root.control)
	}
	return sites
}

// Announce tells the dashboard's list of a file the app itself just wrote into a served folder, a second before the watcher
// is sure of it. The watcher's own report follows and changes nothing in the list.
func (h *Host) Announce(rootID, rel string, info fs.FileInfo) {
	if h == nil {
		return
	}
	if root, ok := h.controlRoot(rootID); ok && !watcherIgnored(rel) {
		root.events.changeFrame(rootID, "add", rel, kv{Key: "size", Value: info.Size()}, kv{Key: "mtime", Value: info.ModTime().UnixMilli()})
	}
}

func (h *Host) Epoch() string {
	return h.cfg.events.epoch
}

// Start begins every root's watcher: each root reports what changes on disk from here
// on, so a document written outside this host reaches its guard and the event stream.
// Start starts every root's watcher, so outside edits reach the guard and the
// event stream, and the sweep that drops snapshot entries nobody uploaded.
func (h *Host) Start() {
	h.mu.Lock()
	defer h.mu.Unlock()
	for _, root := range h.roots {
		root.control.watcher.start()
	}
	h.started = true
	h.stopSweep = startSnapshotSweep()
}

// Close stops the sweep and then the watchers, in the order the trial has always
// stopped them.
func (h *Host) Close() {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.stopSweep != nil {
		h.stopSweep()
		h.stopSweep = nil
	}
	roots := append([]*rootServer(nil), h.roots...)
	// Together, because each may wait a second for a system that does not answer.
	var stopping sync.WaitGroup
	for _, root := range roots {
		stopping.Go(root.control.watcher.stop)
	}
	stopping.Wait()
	for _, root := range roots {
		if root.wire != nil {
			root.wire.Shutdown()
		}
	}
}

// UnconfirmedCount is how many page documents wait for the service to reconcile
// them, for tests and the snapshot.
func (h *Host) UnconfirmedCount() int {
	if h.cfg.service == nil {
		return 0
	}
	return len(h.cfg.service.unconfirmed.list())
}

// WroteLast reports whether data, the bytes a direct file watcher just read at
// absPath, are the last a page saved there through a served folder, so the
// watcher does not take this host's own save for an outside edit however late
// its event arrives.
func (h *Host) WroteLast(absPath string, data []byte) bool {
	if h == nil || absPath == "" {
		return false
	}
	target := realOrSame(absPath)
	for root, rel := range h.holding(target) {
		if root.commit == nil || root.commit.store == nil {
			continue
		}
		// The records are named by the path a save writes to, which has forward slashes on Windows.
		written, err := root.commit.resolveWrite(rel)
		if err != nil {
			continue
		}
		record, ok := root.commit.store.etag(written)
		if !ok || record.Writer != "save" || record.MtimeNs == nil {
			continue
		}
		// The same bytes written again later (an outside edit undone back to the
		// saved version) are a new write, not this save's late event.
		if now := mtimeNs(target); now == nil || *now != *record.MtimeNs {
			continue
		}
		logical, lErr := logicalBytes(root.baseDir, rel, data)
		if lErr != nil {
			logical = data
		}
		if record.Etag == specwire.Etag(logical) {
			return true
		}
	}
	return false
}

// LookAt has every served folder that the document at absPath is in look at it now, because Hyperclay Desktop heard of an outside
// edit itself. data is what it heard, so OnExternalWrite is not told of that again.
func (h *Host) LookAt(absPath string, data []byte) {
	if h == nil || absPath == "" {
		return
	}
	for root, rel := range h.holding(realOrSame(absPath)) {
		if isDocumentName(rel) && !watcherIgnored(rel) {
			root.control.noteHeard(rel, data)
			root.control.watcher.lookNow(parentOf(rel))
		}
	}
}

// CountDocuments counts the names that counts accepts in the served folder dir, or in a folder in one, from the list that is
// kept of it. known is false while that list is not there or is being renewed.
func (h *Host) CountDocuments(dir string, counts func(name string) bool) (n int, served, known bool) {
	if h == nil {
		return 0, false, false
	}
	for root, rel := range h.holding(realOrSame(dir)) {
		n, known = root.control.watcher.count(strings.TrimPrefix(rel, "."), counts)
		return n, true, known
	}
	return 0, false, false
}

// ListStands says where the list of the served folder that dir is, or is in, stands: it is another one after every change.
// Empty when the folder is not served, or its list is not there or being renewed.
func (h *Host) ListStands(dir string) string {
	if h == nil {
		return ""
	}
	for root, rel := range h.holding(realOrSame(dir)) {
		if root.control.watcher.holds(strings.TrimPrefix(rel, ".")) {
			return root.control.events.currentCursor()
		}
		return ""
	}
	return ""
}

// holding is every served folder that target is in, with target's path in it, "." for the folder itself. Served folders can
// be inside each other.
func (h *Host) holding(target string) iter.Seq2[*rootServer, string] {
	h.mu.Lock()
	roots := slices.Clone(h.roots)
	h.mu.Unlock()
	return func(yield func(*rootServer, string) bool) {
		for _, root := range roots {
			rel, err := filepath.Rel(root.baseDir, target)
			if err != nil || !filepath.IsLocal(rel) {
				continue
			}
			if !yield(root, filepath.ToSlash(rel)) {
				return
			}
		}
	}
}
