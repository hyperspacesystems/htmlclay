package main

import (
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/panphora/htmlclay/internal/appcore"
	"github.com/panphora/htmlclay/internal/config"
	"github.com/panphora/htmlclay/internal/server"
	"github.com/panphora/htmlclay/internal/session"
	"github.com/panphora/htmlclay/internal/trust"
)

// parked is a LEGACY per-folder port from before hostnames, bound with no capability at
// all: no session manager, no read roots, no versions store, no broker, and no
// file-serving code. It exists so a bookmark made under the old model answers with a
// redirect to the folder's hostname, or a page, instead of ERR_CONNECTION_REFUSED.
//
// It is a separate type from site precisely so that it is structurally
// incapable of serving a file, whatever a later change to the serve path does.
// A site with an empty session manager would still run the whole serve path: it
// would park out-of-scope requests and raise a native permission dialog for a
// bookmark that happened to land on a stale port, naming a folder the user was
// not looking at.
//
// Every path gets the same recovery bytes. The page never echoes the requested
// path and never touches the disk, so it can never be asked which of your files
// exist. An ordinary remembered port may instead answer an eligible document
// navigation with a redirect to the origin current trust gives the anchor: the
// anchor participates in that location lookup, but it never appears in the
// recovery body.
type parked struct {
	anchor string // for the location lookup and the log, never for the recovery body
	port   int
	kind   recoveryKind
	ln     net.Listener
	srv    *http.Server
}

func (p *parked) close() {
	p.srv.Close()
	p.ln.Close()
}

type recoveryKind uint8

const (
	recoveryOrdinary recoveryKind = iota
	recoveryDead
	recoveryRevoked
	// recoveryMoved holds a port Hyperclay Local served a folder on before the folder moved here.
	recoveryMoved
)

func (k recoveryKind) String() string {
	switch k {
	case recoveryDead:
		return "dead"
	case recoveryRevoked:
		return "revoked"
	case recoveryMoved:
		return "moved from Hyperclay Local"
	}
	return "ordinary"
}

// parkPort binds port and answers it with the recovery page, or with a redirect
// to the origin current trust gives the anchor when an eligible navigation
// arrives. A port that is already taken is simply skipped: something else owns
// it now, and the origin will move to a fresh port the next time a file there is
// opened.
func (a *app) parkPort(anchor string, port int) {
	a.parkPortMode(anchor, port, recoveryPage, recoveryOrdinary)
}

// A dead source can relocate only after its own identity pin is valid again.
func (a *app) parkPortWith(anchor string, port int, page []byte) {
	a.parkPortMode(anchor, port, page, recoveryDead)
}

// ownsOrigin is the app's OriginOwner (server.EligibleNavigation): every origin this
// process answers on. That is every hostname on its port, plus each legacy per-folder
// port it still holds.
func (a *app) ownsOrigin(host string) bool {
	name, p, err := net.SplitHostPort(strings.ToLower(host))
	if err != nil {
		return false
	}
	port, _ := strconv.Atoi(p)
	if port == a.rt.port || a.isFormerPort(port) {
		if name == "localhost" || name == "127.0.0.1" || name == "::1" {
			return true
		}
		if label, ok := strings.CutSuffix(name, "."+appcore.ServedParent); ok && config.ValidServedName(label) == nil {
			return true
		}
		label, ok := strings.CutSuffix(name, ".localhost")
		return ok && server.ValidSlug(label)
	}
	// Legacy listeners bind only 127.0.0.1, so localhost:<legacy port> may be another
	// program on ::1.
	if name != "127.0.0.1" {
		return false
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	for _, parked := range a.parked {
		if parked.port == port {
			return true
		}
	}
	return false
}

func (a *app) parkPortMode(anchor string, port int, page []byte, kind recoveryKind) bool {
	return a.parkPortTo(anchor, port, page, kind, func(r *http.Request) (string, bool) {
		if kind == recoveryRevoked {
			return "", false
		}
		return a.recoveryTargetFor(anchor, r, kind == recoveryDead)
	})
}

// parkPortTo binds port and answers every request with page, or with a redirect
// to the address target names. target decides which requests may be sent on.
func (a *app) parkPortTo(anchor string, port int, page []byte, kind recoveryKind, target func(r *http.Request) (string, bool)) bool {
	ln, err := net.Listen("tcp", fmt.Sprintf("127.0.0.1:%d", port))
	if err != nil {
		a.rt.logger.Printf("Legacy port %d for %s is taken; dropping it", port, anchor)
		return false
	}
	ln = a.wrapPeerListener(ln)
	p := &parked{anchor: anchor, port: port, ln: ln, kind: kind}
	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("X-Frame-Options", "DENY")
		w.Header().Set("Content-Security-Policy", "frame-ancestors 'none'")
		if location, ok := target(r); ok {
			// Origin only, never stripped: the hop this redirect causes is cross-site
			// to the destination hostname, and the destination admits it only when the
			// Referer names an origin we own (server.EligibleNavigation).
			w.Header().Set("Referrer-Policy", "strict-origin")
			w.Header().Set("Location", location)
			w.WriteHeader(http.StatusFound)
			return
		}
		w.Header().Set("Referrer-Policy", "no-referrer")
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.WriteHeader(http.StatusNotFound)
		w.Write(page)
	})
	p.srv = &http.Server{
		Handler:           server.HostGate(handler, a.ownsOrigin, server.LoopbackHosts(port)...),
		ReadHeaderTimeout: 10 * time.Second,
		ReadTimeout:       30 * time.Second,
		WriteTimeout:      30 * time.Second,
		IdleTimeout:       60 * time.Second,
	}
	a.mu.Lock()
	if a.stopping {
		a.mu.Unlock()
		p.close()
		return false
	}
	a.parked = append(a.parked, p)
	a.mu.Unlock()
	go func() {
		if err := p.srv.Serve(ln); err != nil && err != http.ErrServerClosed {
			a.rt.logger.Printf("Recovery listener error on %s: %v", anchor, err)
		}
	}()
	a.rt.logger.Printf("Holding legacy port %d for %s (%v); eligible navigations redirect to its current address", port, anchor, kind)
	return true
}

// relocatable answers the document an eligible navigation names, as its path on any
// site and as a file, when an address that no longer serves it may send the navigation
// on: an .htmlclay file under home that is not hidden and not the app's own. It never
// touches the disk, so it cannot be asked which files exist.
func (a *app) relocatable(r *http.Request) (rel, abs string, ok bool) {
	if !server.EligibleNavigation(r, a.ownsOrigin) {
		return "", "", false
	}
	rel = strings.TrimPrefix(r.URL.Path, "/")
	ext := filepath.Ext(rel)
	isClay := strings.EqualFold(ext, ".htmlclay")
	isHTML := strings.EqualFold(ext, ".html")
	if strings.Contains(rel, "\\") || strings.HasPrefix(rel, "_/") || (!isClay && !isHTML) {
		return "", "", false
	}
	for _, part := range strings.Split(rel, "/") {
		if part == ".." || part == "." {
			return "", "", false
		}
	}
	abs, err := server.ValidatePath(rel, a.rt.home)
	if err != nil || session.HasHiddenComponent(a.rt.home, abs) || session.EqualOrUnder(abs, a.rt.configDir) || a.rt.versions.Contains(abs) {
		return "", "", false
	}
	if isHTML {
		if _, installed := a.installedAppAtPath(abs); !installed {
			return "", "", false
		}
	}
	return rel, abs, true
}

// movedSiteTarget answers where a navigation to the dashboard's host goes when it names
// a document of the site that answered there before the dashboard did: the same path at
// the address that site's key has now. The dashboard's own paths are never sent on. Like
// every relocation it registers nothing, and the address it names decides what is served.
func (a *app) movedSiteTarget(r *http.Request) (string, bool) {
	key := a.rt.cfg.MovedFirstSiteKey()
	if key == "" || (a.dashboard != nil && a.dashboard.Owns(r.URL.Path)) {
		return "", false
	}
	rel, abs, ok := a.relocatable(r)
	if !ok || !session.EqualOrUnder(abs, key) {
		return "", false
	}
	if rec, ok := a.installedAppAtPath(abs); ok {
		if target, ok := a.appRedirectURL(rec, abs, r.URL.RawQuery); ok {
			return target, true
		}
	}
	slug := a.rt.cfg.SiteSlug(key)
	if slug == "" {
		return "", false
	}
	target := fileURL(siteHost(slug, a.rt.port), rel)
	if r.URL.RawQuery != "" {
		target += "?" + r.URL.RawQuery
	}
	return target, true
}

// siteMovedMessage is what a page open on the first site before the update that
// moved it shows when its save is refused at the dashboard's address.
const siteMovedMessage = "Your latest change wasn't saved because this page's address moved when Hyperclay Desktop updated. Copy the text you just changed first, reload to go to the new address, and paste it back to save."

// refuseMovedFirstSiteWrite answers a write from a page that was open on the
// first site before an update moved it off the dashboard's address. The
// dashboard cannot take it and the page's latest change is not saved, so the
// answer says so, with the site's new address; a reload goes there through
// movedSiteTarget. Only a same-origin POST under /_/ that the dashboard does not
// own is answered, so no other page learns where the site went.
func (a *app) refuseMovedFirstSiteWrite(w http.ResponseWriter, r *http.Request) bool {
	key := a.rt.cfg.MovedFirstSiteKey()
	if key == "" || r.Method != http.MethodPost || !strings.HasPrefix(r.URL.Path, "/_/") || r.Header.Get("Sec-Fetch-Site") != "same-origin" {
		return false
	}
	if a.dashboard != nil && a.dashboard.Owns(r.URL.Path) {
		return false
	}
	slug := a.rt.cfg.SiteSlug(key)
	if slug == "" {
		return false
	}
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusConflict)
	json.NewEncoder(w).Encode(map[string]string{"code": "site-moved", "msg": siteMovedMessage, "to": "http://" + siteHost(slug, a.rt.port) + "/"})
	return true
}

// Relocation registers nothing; the destination performs authorization and file lookup.
// The caller's gate or the router has already validated Host, and a retired address has
// no live site, so the same-port refusals that used to live here have nothing to refuse.
func (a *app) recoveryTargetFor(anchor string, r *http.Request, requireSource bool) (string, bool) {
	rel, abs, ok := a.relocatable(r)
	if !ok || !session.EqualOrUnder(abs, anchor) {
		return "", false
	}
	if rec, ok := a.installedAppAtPath(abs); ok {
		if target, ok := a.appRedirectURL(rec, abs, r.URL.RawQuery); ok {
			return target, true
		}
	}
	// A document that is served now is reached at its served address, however old
	// the address this navigation named.
	if owner, err := a.ResolveDocument(abs); err == nil && owner.Kind == OwnerServed {
		target := owner.URL()
		if r.URL.RawQuery != "" {
			target += "?" + r.URL.RawQuery
		}
		return target, true
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.stopping {
		return "", false
	}
	sourceFound := false
	for _, tf := range a.rt.cfg.TrustedFolderList() {
		if session.EqualOrUnder(anchor, tf.Path) && session.EqualOrUnder(tf.Path, anchor) {
			sourceFound = true
			if !trust.IdentityOK(tf.Path, tf.Identity, a.rt.home) {
				return "", false
			}
		}
	}
	if requireSource && !sourceFound {
		return "", false
	}
	targetAnchor, trusted := a.trustedAnchor(abs)
	if !trusted || !session.EqualOrUnder(abs, targetAnchor) {
		return "", false
	}
	s := a.siteAtLocked(targetAnchor)
	if s == nil || !s.trusted {
		return "", false
	}
	target := s.url(rel)
	if r.URL.RawQuery != "" {
		target += "?" + r.URL.RawQuery
	}
	return target, true
}

// unpark releases the legacy listener holding anchor's port. It releases a listener
// only, and untrustFolder is its only caller: the folder has just lost its trust, so the
// listener is turned into a revoked one holding the same port. A revoked listener is
// never released.
func (a *app) unpark(anchor string) int {
	a.mu.Lock()
	var found *parked
	kept := a.parked[:0]
	for _, p := range a.parked {
		if p.anchor == anchor && p.kind != recoveryRevoked && found == nil {
			found = p
			continue
		}
		kept = append(kept, p)
	}
	a.parked = kept
	a.mu.Unlock()
	if found != nil {
		found.close()
		a.rt.logger.Printf("Released remembered port %d for %s", found.port, anchor)
		return found.port
	}
	return 0
}

// startLegacyRedirects binds every per-folder port the config still remembers from
// before hostnames, so an old bookmark answers with a redirect to the folder's new
// address. A port that is taken is dropped from the config: the bookmark it protected
// already answers with a stranger, and re-checking it every launch buys nothing. The
// app's own port can never be held this way, since adoptPort bound it first.
func (a *app) startLegacyRedirects() {
	changed := false
	for anchor, port := range a.rt.cfg.SitePortList() {
		if port == a.rt.port {
			a.rt.cfg.ForgetSitePort(anchor)
			changed = true
			continue
		}
		page, kind := recoveryPage, recoveryOrdinary
		if a.retiredIsDead(anchor) {
			page, kind = deadFolderPage, recoveryDead
		}
		if !a.parkPortMode(anchor, port, page, kind) {
			a.rt.cfg.ForgetSitePort(anchor)
			changed = true
		}
	}
	if changed {
		a.mu.Lock()
		a.saveConfig("dropping taken legacy ports")
		a.mu.Unlock()
	}
}

var recoveryPage = []byte(`<!doctype html>
<html lang="en">
<head>
<meta charset="utf-8">
<meta name="viewport" content="width=device-width,initial-scale=1">
<title>Hyperclay Desktop</title>
<style>
  :root { color-scheme: light dark; }
  body { margin:0; min-height:100vh; display:flex; align-items:center; justify-content:center;
         font:15px/1.55 -apple-system,system-ui,Segoe UI,sans-serif; background:#f6f6f7; color:#1c1c1e; }
  @media (prefers-color-scheme: dark) { body { background:#141416; color:#f2f2f7; } }
  main { max-width:29rem; padding:2rem; }
  h1 { font-size:1.15rem; margin:0 0 .75rem; }
  p { margin:0 0 .75rem; }
  ul { margin:0; padding-left:1.15rem; }
  li { margin-bottom:.4rem; }
</style>
</head>
<body>
<main>
  <h1>Nothing is open at this address</h1>
  <p>Hyperclay Desktop is running and holding this address for you, but no file is being served here right now.</p>
  <ul>
    <li>Open the file from Finder or your file manager to find its current address.</li>
    <li>For bookmarks that reopen without setup, trust the file's project folder in the Hyperclay Desktop menu. If its address is remembered and a trusted folder still covers it, Hyperclay Desktop can take you to its current address.</li>
  </ul>
</main>
</body>
</html>
`)

var deadFolderPage = []byte(`<!doctype html>
<html lang="en">
<head>
<meta charset="utf-8">
<meta name="viewport" content="width=device-width,initial-scale=1">
<title>Hyperclay Desktop</title>
<style>
  :root { color-scheme: light dark; }
  body { margin:0; min-height:100vh; display:flex; align-items:center; justify-content:center;
         font:15px/1.55 -apple-system,system-ui,Segoe UI,sans-serif; background:#f6f6f7; color:#1c1c1e; }
  @media (prefers-color-scheme: dark) { body { background:#141416; color:#f2f2f7; } }
  main { max-width:29rem; padding:2rem; }
  h1 { font-size:1.15rem; margin:0 0 .75rem; }
  p { margin:0 0 .75rem; }
  ul { margin:0; padding-left:1.15rem; }
  li { margin-bottom:.4rem; }
</style>
</head>
<body>
<main>
  <h1>This trusted folder needs approving again</h1>
  <p>Hyperclay Desktop can no longer confirm that the folder at this location is the one you trusted.
     It may have been moved, deleted, or replaced. Nothing is served at this address until you approve it again.</p>
  <ul>
    <li>If the folder is still there and you trust it, open Hyperclay Desktop Settings, go to
        <strong>Folders</strong>, choose <strong>Trust a folder…</strong>, and select the same folder.</li>
    <li>Then reload this page. Hyperclay Desktop will use the folder's current address.</li>
  </ul>
</main>
</body>
</html>
`)
