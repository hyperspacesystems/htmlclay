package served

import (
	"log"
	"net/url"
	"strings"

	"github.com/panphora/htmlclay/internal/clayruntime"
)

// Local's root-live: one root's projection of the process hub. A frame or an
// external-change notice goes to browsers, and a browser that receives a
// `https://clayjs.com/...` stylesheet href morphs it in and then fetches it,
// which fails offline. Both are projected the way a served document is, but
// without the descriptor: the receiving tab already holds one, and an inserted
// element would shift live sync's identity map.

// liveKeyFor is a channel's key in Go's own hub: the root's id and the
// relative path, so two served folders that both hold index.html never share a
// channel. A root with no id (a test's) keys by the relative path alone.
func liveKeyFor(rootID, rel string) string {
	if rootID == "" {
		return rel
	}
	return rootID + "\x00" + rel
}

// livePayload is broadcast's payload: the snapshot or document a tab adopts,
// the optional identity map it was made with, and the two stamps that ride the
// editing lane only.
type livePayload struct {
	HTML        string
	Sender      string
	IdentityMap any
	Etag        string
	By          any
}

type liveBroadcastWire struct {
	HTML        string `json:"html"`
	Sender      string `json:"sender"`
	Seq         int64  `json:"seq"`
	IdentityMap any    `json:"identityMap,omitempty"`
	Etag        string `json:"etag,omitempty"`
	By          any    `json:"by,omitempty"`
}

// frame is the payload as it goes on the wire, in Local's key order. A stamp
// rides the editing lane only: a viewer holds a whole document, makes no saves
// and has no version to answer for, and an author on a saved-lane frame would
// name a person to whoever may view the page.
func (p livePayload) frame(seq int64, lane string) []byte {
	wire := liveBroadcastWire{HTML: p.HTML, Sender: p.Sender, Seq: seq}
	if p.IdentityMap != nil {
		wire.IdentityMap = p.IdentityMap
	}
	if p.Etag != "" && lane == "live" {
		wire.Etag = p.Etag
	}
	if p.By != nil && lane == "live" {
		wire.By = p.By
	}
	encoded, err := jsonStringify(wire)
	if err != nil {
		log.Printf("[LiveSync] Refusing to broadcast an unencodable payload: %v", err)
		return []byte("null")
	}
	return encoded
}

// liveNotice is notify's payload: a toast, with the structured data a chip or a
// reload hint reads.
type liveNotice struct {
	MsgType string `json:"msgType"`
	Msg     string `json:"msg"`
	Action  string `json:"action"`
	Data    any    `json:"data"`
}

type liveNoticeWire struct {
	Type    string `json:"type"`
	MsgType string `json:"msgType"`
	Msg     string `json:"msg"`
	Action  string `json:"action,omitempty"`
	Data    any    `json:"data,omitempty"`
}

func (n liveNotice) frame() []byte {
	encoded, err := jsonStringify(liveNoticeWire{
		Type:    "notification",
		MsgType: n.MsgType,
		Msg:     n.Msg,
		Action:  n.Action,
		Data:    n.Data,
	})
	if err != nil {
		log.Printf("[LiveSync] Refusing to notify with an unencodable payload: %v", err)
		return []byte("null")
	}
	return encoded
}

// rootLive is createRootLive: one root's projection of the hub.
type rootLive struct {
	releases map[string]clayruntime.Release
	selected string
	// id is the root's id, part of every channel key.
	id string
	// notices is where a notification goes while a JS service is attached: the
	// service publishes to the tabs, so the hub here publishes nothing. attached
	// reports whether it is attached now; while it is detached the tabs' streams
	// are Go's own, so notices and broadcasts go to Go's hub.
	notices  func(name string, payload any)
	attached func() bool
	// keptApart lists the root's documents that are HTML file apps installed from somewhere else,
	// by root-relative path (Options.KeptApart). Nil means none.
	keptApart func() []string
}

func (l *rootLive) toService() bool {
	return l.notices != nil && (l.attached == nil || l.attached())
}

func (l *rootLive) key(rel string) string { return liveKeyFor(l.id, rel) }

func newRootLive(releases map[string]clayruntime.Release, selected string) *rootLive {
	return &rootLive{releases: releases, selected: selected}
}

// project points a payload's public runtime URLs at this host's copy of the
// bundled release. A payload with no runtime URL is passed through unchanged.
func (l *rootLive) project(html string) string {
	if html == "" {
		return html
	}
	result := clayruntime.ProjectRuntimeHTML([]byte(html), clayruntime.Options{
		Releases:        l.releases,
		SelectedVersion: l.selected,
		NoDescriptor:    true,
	})
	if len(result.Mappings) == 0 {
		return html
	}
	return result.HTML
}

func (l *rootLive) projectPayload(payload livePayload) livePayload {
	html := l.project(payload.HTML)
	if html == payload.HTML {
		return payload
	}
	payload.HTML = html
	return payload
}

func (l *rootLive) projectNotice(notice liveNotice) liveNotice {
	change, ok := notice.Data.(externalChange)
	if !ok || change.Kind != "external-change" || change.HTML == "" {
		return notice
	}
	html := l.project(change.HTML)
	if html == change.HTML {
		return notice
	}
	change.HTML = html
	notice.Data = change
	return notice
}

// session runs fn with the hub to itself, so a resume and the subscription that
// follows it cannot be split by a frame.
func (l *rootLive) session(fn func()) {
	live.session(fn)
}

func (l *rootLive) subscribe(rel string, sink liveSink, lane string) {
	live.subscribe(l.key(rel), sink, lane)
}

func (l *rootLive) unsubscribe(rel string, sink liveSink) {
	live.unsubscribe(l.key(rel), sink)
}

// subscribeLocked and unsubscribeLocked are the session's own pair: a manifest
// holds the hub for the resume, the replay and the subscription together, so the
// calls inside it must not ask for the lock again.
func (l *rootLive) subscribeLocked(rel string, sink liveSink, lane string) {
	live.subscribeLocked(l.key(rel), sink, lane)
}

func (l *rootLive) unsubscribeLocked(rel string, sink liveSink) {
	live.removeLocked(l.key(rel), sink)
}

func (l *rootLive) broadcast(rel string, payload livePayload, lane string) {
	if l.toService() {
		return
	}
	live.broadcast(l.key(rel), l.projectPayload(payload), lane)
}

func (l *rootLive) notify(rel string, notice liveNotice, lane string) {
	projected := l.projectNotice(notice)
	if l.toService() {
		l.notices(rel, projected)
		return
	}
	live.notify(l.key(rel), projected, lane)
}

// fileChangedMsg is the text a tab that does not handle file-changed notices shows: an older
// ClayJS logs it, and a legacy page with window.toast shows it, so it says to reload.
const fileChangedMsg = "A file this page uses changed, so reload to get the update."

// fileChangedData is the data of a file-changed notice: the URL path the root's origin serves the
// file at, what happened to it (change, add or unlink), and a stamp that changes with the file.
type fileChangedData struct {
	Kind   string `json:"kind"`
	Path   string `json:"path"`
	Change string `json:"change"`
	Stamp  string `json:"stamp"`
}

// urlPathOf is the URL path a served root's origin answers rel at: every served root is the top
// folder of its own origin.
func urlPathOf(rel string) string {
	segments := strings.Split(rel, "/")
	for i, segment := range segments {
		segments[i] = url.PathEscape(segment)
	}
	return "/" + strings.Join(segments, "/")
}

// fileChangedNotice is a file-changed notice as the service receives it: the notice, and the
// documents that must not hear it. The service builds each tab's frame from the data alone, so the
// list never reaches a tab.
type fileChangedNotice struct {
	liveNotice
	Skip []string `json:"skip,omitempty"`
}

// uploadAddressOf is the address serveUploadFile answers a file in the folder's uploads at, and
// false for a file anywhere else.
func uploadAddressOf(rel string) (string, bool) {
	inner, ok := strings.CutPrefix(rel, uploadsFolder+"/")
	if !ok || inner == "" {
		return "", false
	}
	return "/_/uploads" + urlPathOf(inner), true
}

// inOwnUploads reports whether rel sits in the uploads folder of the document at doc: the only
// files AppLens lets an app installed from somewhere else load.
func inOwnUploads(doc, rel string) bool {
	return strings.HasPrefix(rel, uploadsFolder+"/"+assetsFolderName(doc)+"/")
}

// skipsDocument reports whether the document at rel is one of skip. Letter case is ignored, as
// AppLens ignores it where the disk does (sameDocRel), so another spelling of an app's own path
// cannot hear what the app may not.
func skipsDocument(skip []string, rel string) bool {
	for _, doc := range skip {
		if strings.EqualFold(cleanLensRel(doc), cleanLensRel(rel)) {
			return true
		}
	}
	return false
}

// notifyFileChanged tells this root's open documents, on both lanes, that the separate file at rel
// changed, at each address their origin serves it from: its path in the folder, and its /_/uploads/
// address when it sits in the folder's uploads. An app installed from somewhere else may load only
// its own uploads (AppLens), so it hears only about a file there, at that address, and never learns
// the names of the folder's other files. With a service attached the service owns the tabs'
// streams, so each notice goes to it named by the changed file, with the documents it must skip
// (root-live.js notifyFileChanged).
func (l *rootLive) notifyFileChanged(rel, change, stamp string) {
	var apart []string
	if l.keptApart != nil {
		apart = l.keptApart()
	}
	l.sendFileChanged(rel, urlPathOf(rel), change, stamp, apart)
	if address, ok := uploadAddressOf(rel); ok {
		var others []string
		for _, doc := range apart {
			if !inOwnUploads(doc, rel) {
				others = append(others, doc)
			}
		}
		l.sendFileChanged(rel, address, change, stamp, others)
	}
}

func (l *rootLive) sendFileChanged(rel, path, change, stamp string, skip []string) {
	notice := liveNotice{
		MsgType: "info",
		Msg:     fileChangedMsg,
		Data:    fileChangedData{Kind: "file-changed", Path: path, Change: change, Stamp: stamp},
	}
	if l.toService() {
		l.notices(rel, fileChangedNotice{liveNotice: notice, Skip: skip})
		return
	}
	live.notifyFileChanged(l.id, notice, skip)
}

// rootLiveOf is the root live a commit host's live hooks publish through, or nil for a host
// without them (a test's).
func rootLiveOf(host *commitHost) *rootLive {
	if host == nil {
		return nil
	}
	if hooks, ok := host.hooks.(*liveHooks); ok {
		return hooks.root
	}
	return nil
}

// resume is the replay store's answer for one subscription of this root: the
// bucket a channel's frames are retained in is the channel's key.
func (l *rootLive) resume(rel, lane string, since int64) replayAnswer {
	return replay.resume(l.key(rel), lane, since)
}

func (l *rootLive) markBrowserSave(rel string) {
	live.markBrowserSave(l.key(rel))
}

func (l *rootLive) wasBrowserSave(rel string) bool {
	return live.wasBrowserSave(l.key(rel))
}

// liveGuard is the guard's transport: a data-loss event reaches the tabs on the
// live lane, where the chip that resolves it is.
type liveGuard struct {
	root *rootLive
	// v2 is set for a served folder, whose guard runs data guard v2.
	v2 bool
}

func (g *liveGuard) dataGuardV2() bool {
	return g.v2
}

func (g *liveGuard) Notify(name string, message guardNotification) {
	g.root.notify(name, liveNotice{
		MsgType: message.MsgType,
		Msg:     message.Msg,
		Action:  message.Action,
		Data:    message.Data,
	}, "live")
}

// liveHooks is the commit core's live half: a save's browser-save mark, the
// saved-lane broadcasts the save seams publish, and the data API's external
// change notice. G6a's goldens fix which hook calls each commit makes; this is
// where they reach subscribers.
type liveHooks struct {
	*guardHooks
	root  *rootLive
	guard *liveGuard
	// tailwind is this root's Tailwind work: a save's compile and a read's.
	tailwind *tailwindHost
}

func newLiveHooks(root *rootLive) *liveHooks {
	hooks := &liveHooks{root: root, guard: &liveGuard{root: root}}
	hooks.guardHooks = newGuardHooks(hooks.guard)
	return hooks
}

// guardLiveOf is the live transport a root's commit host hands the guard: a
// host that attached the live hooks has one, and a test host that did not
// notifies nobody.
func guardLiveOf(host *commitHost) guardLive {
	if host == nil {
		return nil
	}
	if hooks, ok := host.hooks.(*liveHooks); ok {
		return hooks.guard
	}
	return nil
}

func (h *liveHooks) MarkBrowserSave(name string) {
	h.root.markBrowserSave(name)
}

func (h *liveHooks) Broadcast(name string, message liveMessage, options broadcastOptions) {
	lane := options.Lane
	if lane == "" {
		lane = "live"
	}
	h.root.broadcast(name, livePayload{HTML: message.HTML, Sender: message.Sender}, lane)
}

func (h *liveHooks) Notify(name string, message liveNotification) {
	h.root.notify(name, liveNotice{
		MsgType: message.MsgType,
		Msg:     message.Msg,
		Action:  message.Action,
		Data:    message.Data,
	}, "live")
}
