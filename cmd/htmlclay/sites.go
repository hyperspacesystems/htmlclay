package main

import (
	"context"
	"errors"
	"net/url"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"

	"github.com/panphora/htmlclay/internal/browser"
	"github.com/panphora/htmlclay/internal/config"
	"github.com/panphora/htmlclay/internal/pathrel"
	"github.com/panphora/htmlclay/internal/platform"
	"github.com/panphora/htmlclay/internal/recents"
	"github.com/panphora/htmlclay/internal/server"
	"github.com/panphora/htmlclay/internal/session"
	"github.com/panphora/htmlclay/internal/tier"
	"github.com/panphora/htmlclay/internal/trust"
)

// Invariants. All four are enforced in this file and nowhere else.
//
//  1. A file is registered in exactly one site. route() is the only funnel, so a
//     file gets exactly one token whichever door it arrived through.
//  2. A site's anchor is either a LIVE trusted folder or an ordinary directory,
//     never both.
//  3. A site holds at most one trusted read root, and it is the site's own
//     anchor. No other trusted folder needs a root installed there: an enclosing
//     folder has a site of its own, and a folder inside that keeps its own address
//     (trustedAnchor) has one too. This is what replaces the three copies of the
//     EqualOrUnder seeding condition that used to push roots between sites, and
//     the bug family they carried: a folder declared below an already-open site
//     granted nothing, and one folder could go live on two ports.
//  4. A live trusted folder has at most one site, so one folder is one origin at
//     one hostname on the app's port.

// site is one origin: one anchor folder, one hostname on the app's port, one session
// manager, one hosted server. A trusted folder always has exactly one site. A file
// outside every trusted folder gets an ad-hoc site scoped to its own folder.
//
// Sites are held in a slice, not a map keyed by anchor: an anchor is not unique (files
// loose in the home directory never install a read root, so every one of them anchors at
// home). The slug is unique, and bySlug is what the router looks sites up by.
type site struct {
	anchor string
	// key is what the slug is remembered under: the anchor, or the file itself for a file
	// loose in home, where the anchor is shared.
	key       string
	slug      string
	freshSlug bool // the slug was allocated by this build and not yet published
	host      string
	trusted   bool
	sessions  *session.Manager
	srv       *server.Server
	// arm opens the site's read root the first time a request is routed to it, rather than
	// when the site is built. os.OpenRoot pins a directory against rename and delete on
	// Windows (see close), so with Start on Login and every trusted folder built at launch,
	// eager arming would pin every project folder from boot to quit. Keyed on the site,
	// never on a requested path, so it can never become an oracle for whether some
	// particular file exists.
	arm     func()
	armOnce sync.Once
	// closed is set by close before anything is torn down. The router never arms or
	// dispatches a closed site, and the session manager refuses every capability after
	// RevokeAll, so a request that looked the site up a moment before close cannot bring
	// it back. ctx is cancelled by close so in-flight streams end.
	closed atomic.Bool
	ctx    context.Context
	cancel context.CancelFunc
}

func (s *site) url(rel string) string { return fileURL(s.host, rel) }

// close releases everything the site holds, including the read-root capability
// handles. closed first, so the router stops dispatching; then the context, so open
// streams return; then the server (broker, wire, AI edits); then RevokeAll, which
// closes the handles and marks the manager so nothing can be granted again. Revoking
// matters even on discard paths that registered nothing, because Windows refuses to
// remove a directory while a handle to it is open.
func (s *site) close() {
	s.closed.Store(true)
	s.cancel()
	s.srv.Close()
	s.sessions.RevokeAll()
}

// anchorFor returns the folder that owns absPath's origin: the trusted folder
// trustedAnchor names, else the file's own folder.
func (a *app) anchorFor(absPath string) (anchor string, trusted bool) {
	if folder, ok := a.trustedAnchor(absPath); ok {
		return folder, true
	}
	return filepath.Dir(absPath), false
}

// trustedAnchor returns the live trusted folder that owns absPath's origin: the
// DEEPEST one that keeps its own address, is served, or belongs to a team, else
// the BROADEST of the rest.
//
// Deepest with an address, because a folder already answering at an address keeps
// it when a folder around it is trusted (see trustFolder): what the browser stored
// for its documents lives at that address, and moving the documents would leave it
// behind. Otherwise broadest, not most specific, so one project is one origin
// however deeply its files nest and however many folders inside it were declared
// separately. Untrusting the broad one makes the next call return the nested one,
// which is the nested folder's fallback with no bookkeeping anywhere.
//
// It reads the DECLARED list, never a site's installed roots. A site bound at
// startup has armed nothing yet, so its roots would answer no and route would
// build a second origin for a folder that already has one. Reading the config
// fact instead is what makes a folder declared below an already-open site take
// effect immediately.
//
// Ties (two declared folders with the same path length) break lexically so the
// choice is deterministic regardless of config order.
func (a *app) trustedAnchor(absPath string) (string, bool) {
	broadest, deepest := "", ""
	for _, tf := range a.rt.cfg.TrustedFolderList() {
		if !session.EqualOrUnder(absPath, tf.Path) {
			continue
		}
		if !trust.IdentityOK(tf.Path, tf.Identity, a.rt.home) {
			continue
		}
		switch {
		case broadest == "",
			len(tf.Path) < len(broadest),
			len(tf.Path) == len(broadest) && tf.Path < broadest:
			broadest = tf.Path
		}
		owns := tf.OwnAddress
		if served, ok := a.rt.cfg.ServedFolderForPath(tf.Path); ok && served.Serving {
			owns = true
		}
		if !owns && (deepest == "" || len(tf.Path) >= len(deepest)) {
			// Only a folder that could still win is worth the record read.
			owns = a.teamFolderScope(tf.Path)
		}
		if !owns {
			continue
		}
		switch {
		case deepest == "",
			len(tf.Path) > len(deepest),
			len(tf.Path) == len(deepest) && tf.Path < deepest:
			deepest = tf.Path
		}
	}
	if deepest != "" {
		return deepest, true
	}
	return broadest, broadest != ""
}

// teamFolderScope reports whether path belongs to a team folder. A team's
// documents answer at the address the team was granted, so a folder newly trusted
// around one never takes it over.
func (a *app) teamFolderScope(path string) bool {
	return a.scopeOf(path).Kind == config.ScopeTeam
}

// trustedCovers is the server's auto-registration gate: does absPath sit inside
// a declared trusted folder?
//
// Deliberately lexical, with no filesystem access at all. shouldAutoRegister
// decides scope before it decides anything about what is on disk
// (internal/server/trustrequest.go), and a stat here would turn that ordering into an
// existence oracle. It is only a gate on whether to TRY: the authorization is
// the trusted root install, and routeTrusted below refuses anything that does
// not anchor at a live trusted folder, so a folder whose identity pin no longer
// matches registers nothing.
//
// Anything asking whether a folder still GRANTS wants trustedLive instead.
func (a *app) trustedCovers(absPath string) bool {
	for _, tf := range a.rt.cfg.TrustedFolderList() {
		if session.EqualOrUnder(absPath, tf.Path) {
			return true
		}
	}
	return false
}

// trustedLive reports whether absPath sits inside a trusted folder whose
// identity pin still matches, which is the question "does this folder currently
// grant anything?". It stats, so it is only for callers holding a path they
// already know exists.
func (a *app) trustedLive(absPath string) bool {
	_, trusted := a.anchorFor(absPath)
	return trusted
}

// buildSite assembles a site without publishing it, so a caller can still abandon it
// cleanly if registration fails.
// The slug is allocated here, in memory; the caller saves the config when it publishes.
func (a *app) buildSite(anchor, key string, trusted bool) *site {
	a.mu.Lock()
	fresh := a.rt.cfg.SiteSlug(key) == ""
	var slug string
	if key != anchor {
		slug = a.wordSlugForLocked(key)
	} else {
		slug = a.slugForLocked(key)
	}
	a.mu.Unlock()
	sessions := session.NewManagerWithHome(a.rt.home)
	sessions.SetGuard(a.rt.guard)
	sessions.SetOnChange(a.keptTokensChanged)
	if key != anchor {
		sessions.SetFileOnly()
		// A loose file on its own site reaches only itself unless Hyperclay Desktop
		// created the file, or the person answered the warning about it
		// (hooks.AnsweredFolder below).
		sessions.SetStranger(func(p string) bool { return !a.madeByHTMLClay(p) })
	}
	// Registration runs under a.mu, so this hook must never take it:
	// ResolveDocument reads only the config fact (see there).
	sessions.SetServedOwner(func(p string) bool {
		o, err := a.ResolveDocument(p)
		return err == nil && o.Kind == OwnerServed
	})

	s := &site{
		anchor:    anchor,
		key:       key,
		slug:      slug,
		freshSlug: fresh,
		host:      siteHost(slug, a.rt.port),
		trusted:   trusted,
		sessions:  sessions,
	}
	s.ctx, s.cancel = context.WithCancel(context.Background())
	s.arm = func() {
		// The parameter, deliberately, not s.trusted: this runs on a request goroutine
		// holding no lock, and s.trusted is written under a.mu by adoptLocked. Nothing is
		// lost by reading the value frozen at build time, because adoption installs the
		// root itself. A closed site never arms, and a revoked manager refuses anyway.
		if s.closed.Load() {
			return
		}
		// Every site, trusted or not, first takes back the tokens kept at the last
		// quit, before anything registers in it (savetokens.go).
		a.restoreKept(s)
		if !trusted {
			return
		}
		if iErr := sessions.InstallTrustedRoot(anchor); iErr != nil && !errors.Is(iErr, session.ErrRevoked) {
			a.rt.logger.Printf("Could not install trusted root %s: %v", anchor, iErr)
		}
	}

	srv := server.NewHosted(s.host, a.ownsOrigin, sessions, a.rt.logger, a.rt.versions, a.rt.ls)
	if a.rt.recalc != nil {
		srv.SetRecalcRunner(a.rt.recalc)
	}
	srv.SetInternalDir(a.rt.configDir)
	srv.AddPrivateDir(a.rt.mirrorDir)
	srv.SetSiteLabel(filepath.Base(anchor))
	hooks := server.Hooks{
		Confirm:              a.readConfirmer().Ask,
		MainFolder:           a.isMainFolder,
		TrustedCovers:        a.trustedCovers,
		TrustedLive:          a.trustedLive,
		Route:                a.routeTrusted,
		MayTrustFolder:       a.mayTrustFromPrompt,
		TrustFolder:          a.trustFromPrompt,
		TrustRequest:         a.trustFromPage,
		AIEditFor:            a.aiEditFor,
		AIToolReady:          a.aiToolReady,
		AgentSessionBound:    a.agentSessionBound,
		AskAIEdit:            a.askAIEdit,
		AIEditFiles:          a.aiEditFiles,
		NoteAIEditResult:     a.noteAIEditResult,
		RetiredHelperAsked:   a.noteRetiredProgramUsed,
		BeforeWrite:          a.noteBeforeOwnWrite,
		Saved:                a.documentSaved,
		ExternalWrite:        a.documentOutsideEdited,
		Stranger:             a.stranger,
		StrangerRead:         a.strangerRead,
		AIEditEngines:        a.rt.cfg.AIEditEngines,
		AIEditModels:         a.rt.cfg.AIEditModels,
		AIEditEfforts:        a.rt.cfg.AIEditEfforts,
		Profile:              a.rt.cfg.SharedPerson,
		Reveal:               browser.Reveal,
		OpenPath:             a.openForPage,
		OpenFolder:           browser.OpenURL,
		ExportDocument:       a.exportForPage,
		NewDocument:          a.newDocumentForPage,
		HTMLFileApp:          a.htmlFileAppOffer,
		AppInstalled:         a.isInstalledAppDocument,
		RelayBlockedDocument: a.relayBlockedDocument,
		InstallApp:           a.installHTMLFileApp,
		OpenApp:              a.openHTMLFileApp,
		AppServed:            a.appServed,
		DocumentPolicy:       a.documentPolicy,
		AppScripts:           a.projectAppScripts,
		AppID:                a.installedAppID,
		UnsavedReport:        a.noteUnsavedReport,
		OfflineBoot:          a.offlineBoot,
		AgentOffered:         a.agentOffered,
		AgentSend:            a.agentSend,
		AgentSessionsOffered: a.AgentSessionsOffered,
		ListAgentSessions:    a.ListAgentSessions,
		RunAgentSessionTurn:  a.RunAgentSessionTurn,
		UndoAgentSessionTurn: a.UndoAgentSessionTurn,
	}
	if key != anchor {
		// A site of its own holds one document, whose page the warning can be about.
		hooks.AnsweredFolder = func() string {
			if files := sessions.Registrations(); len(files) == 1 {
				return a.answeredFolder(files[0].Path)
			}
			return ""
		}
	}
	// Page commands and background services reach every page: a page that
	// shares a trusted folder's address is the person's own or one they vouched
	// for, because a stranger's page runs on an origin of its own (ownOrigin).
	// Such a page's commands answer is kept for the whole folder (sharedAnchor).
	hooks.PageCall, hooks.PageEvents = a.pageCall, a.pageEvents
	hooks.ServiceCall, hooks.ServiceEvents = a.serviceCall, a.serviceEvents
	srv.SetHooks(hooks)
	s.srv = srv
	return s
}

// originKey names what a file's slug is remembered under. A file loose in home anchors at
// home like every other such file, and a file with its own origin shares it with nothing,
// so for both the file's own path is the key.
func (a *app) originKey(absPath, anchor string, own bool) string {
	if own || anchor == a.rt.home {
		return absPath
	}
	return anchor
}

// ownOrigin reports a file that must not share an origin with any other, so its
// page can never read a neighbour's storage or registration. Outside a trusted
// folder: a document nobody vouches for, and a file that already has its own
// origin, so trusting it later never moves what its page stored. Inside a
// trusted folder: a stranger's document, so one dropped into a project never
// joins the project's origin. Every other document there shares the folder's
// origin, which its pages need to reach each other.
func (a *app) ownOrigin(absPath string) bool {
	if _, trusted := a.trustedAnchor(absPath); trusted {
		return a.stranger(absPath)
	}
	return a.rt.cfg.SiteSlug(absPath) != "" || !a.looseFolderSite(absPath)
}

// onSharedTrustedAddress reports a page that shares a trusted folder's address
// with its neighbours. Everything served there is the person's own or vouched
// for, since a stranger's page gets an origin of its own (ownOrigin).
func (a *app) onSharedTrustedAddress(absPath string) bool {
	anchor, ok := a.trustedAnchor(absPath)
	return ok && canonicalPath(anchor) != canonicalPath(a.rt.home) && !a.ownOrigin(absPath)
}

// stranger reports a document Hyperclay Desktop knows came from someone else, a
// download or one whose signature does not count, that nobody has vouched for
// since. Its page runs only on an origin of its own, and another site serves
// it sandboxed (Hooks.Stranger).
func (a *app) stranger(absPath string) bool {
	return a.fromStranger(absPath, a.tierOf(absPath))
}

// servedStranger is stranger at the address the pages of a served folder
// share. A page the person allowed runs there: the question says that it can
// then read and change every file in the folder it names, so the answer holds
// for that folder and those below it.
func (a *app) servedStranger(absPath string) bool {
	v := a.tierOf(absPath)
	return a.fromStranger(absPath, v) && !a.allowedInServedFolder(absPath, v)
}

// strangerAtFolder is servedStranger for the file a request to a served folder
// reached. No answer names this folder for a file that a link leads to.
func (a *app) strangerAtFolder(absPath string, linked bool) bool {
	if linked {
		return a.stranger(absPath)
	}
	return a.servedStranger(absPath)
}

func (a *app) allowedInServedFolder(absPath string, v tier.Verdict) bool {
	if !v.Allowed || v.Folder == "" || !answerRuns(absPath, v) {
		return false
	}
	owner, err := a.ResolveDocument(absPath)
	return err == nil && owner.Kind == OwnerServed && pathrel.SameOrBelow(owner.FolderPath, v.Folder)
}

// answerRuns reports a page whose code set covers all the code a browser runs
// in it, so an allow ends when that code changes. A browser reads the other
// page types as XML or unpacks them first, and finds scripts the code set
// does not have.
func answerRuns(path string, v tier.Verdict) bool {
	return isHTMLFileName(path) && v.Code != ""
}

func (a *app) fromStranger(absPath string, v tier.Verdict) bool {
	if v.Tier != tier.Unknown {
		return false
	}
	switch v.Reason {
	case tier.ReasonDownloaded, tier.ReasonBrokenSignature:
		return true
	case tier.ReasonUnreadable:
		// A downloaded page Hyperclay Desktop cannot read (too big, or text it cannot
		// decode) still runs in a browser, and nothing vouches for it.
		return !a.madeByHTMLClay(absPath) && platform.Downloaded(absPath)
	}
	return false
}

// ownSite reports a site keyed by one file rather than by its folder.
func (s *site) ownSite() bool { return s.key != s.anchor }

// discardPendingLocked closes a site that was built and never published, and drops its
// slug if this build allocated it, so a refused open records nothing. Caller holds a.mu.
func (a *app) discardPendingLocked(s *site) {
	if s.freshSlug {
		a.rt.cfg.DropSiteSlug(s.key)
	}
}

// lookupLocked finds the site where absPath is already registered, preferring
// an app site while a pre-install shared-folder tab stays alive until reload.
// Caller holds a.mu.
func (a *app) lookupLocked(absPath string) (*site, string, bool) {
	var fallback *site
	var fallbackRel string
	for _, s := range a.sites {
		if f, ok := s.sessions.LookupByPath(absPath); ok {
			if s.isAppSite() {
				return s, f.Rel(), true
			}
			if fallback == nil {
				fallback, fallbackRel = s, f.Rel()
			}
		}
	}
	if fallback != nil {
		return fallback, fallbackRel, true
	}
	return nil, "", false
}

// siteAtLocked returns the live site anchored exactly at folder, or nil. This is
// invariant 4's lookup: one folder, one site. Caller holds a.mu.
func (a *app) siteAtLocked(folder string) *site {
	for _, s := range a.sites {
		if s.anchor == folder && !s.ownSite() {
			return s
		}
	}
	return nil
}

// siteForLocked returns the live site that must host a new registration of
// absPath, or nil when route must build one. Caller holds a.mu.
//
// Two rules, with genuinely different inputs. Conflating them is what produced
// the inert-folder bug: rule 1 reads the declared config fact and never looks at
// any site's installed roots, because a site bound at startup has armed none yet.
func (a *app) siteForLocked(absPath string, own bool) *site {
	if own {
		for _, s := range a.sites {
			if s.key == absPath {
				return s
			}
		}
		return nil
	}
	if folder, ok := a.trustedAnchor(absPath); ok {
		return a.siteAtLocked(folder)
	}
	return a.openedSiteForLocked(absPath)
}

// openedSiteForLocked is the ad-hoc rule: the most specific site whose
// EXPLICITLY OPENED folder already contains absPath, ties broken by port so
// selection is deterministic regardless of slice order. Caller holds a.mu.
//
// A read grant (and a trusted-folder root) widens READS but must never host a
// new registration: registering a file there would mint its save token on an
// origin another page already controls, turning read-only access into write
// access to a file opened later. So a file covered only by a grant returns nil
// here, and route anchors it on its own fresh origin rooted at its own folder.
func (a *app) openedSiteForLocked(absPath string) *site {
	var best *site
	var bestLen int
	for _, s := range a.sites {
		if s.ownSite() {
			continue
		}
		root, _, opened, ok := s.sessions.AssetRootOpened(absPath)
		if !ok || !opened {
			continue
		}
		switch {
		case best == nil,
			len(root) > bestLen,
			len(root) == bestLen && s.slug < best.slug:
			best, bestLen = s, len(root)
		}
	}
	return best
}

func (a *app) registerLocked(s *site, absPath string, via session.Provenance) (string, bool) {
	f, err := s.sessions.Register(absPath, via)
	if err != nil {
		a.rt.logger.Printf("Error registering file: %v", err)
		return "", false
	}
	return f.RelPath, true
}

// route resolves absPath to the site that should serve it, registering the file
// with the given provenance and creating a site if needed. It returns the site
// and the file's path relative to home. Every registration in the process goes
// through here (the OS open, the banner's trust request, trusted-folder
// auto-registration), so a file is only ever registered in one site and gets
// exactly one token, whichever door it arrived through.
func (a *app) route(absPath string, via session.Provenance) (*site, string, bool) {
	if rec, ok := a.installedAppAtPath(absPath); ok {
		return a.routeAppSite(rec, canonicalPath(rec.DocumentPath), via)
	}
	// A site that exists but has not served a request since a restart still holds
	// its kept tokens dormant. Arm it first, outside a.mu, so a file opened again
	// keeps the token its old tab holds instead of minting a second one.
	own := a.ownOrigin(absPath)
	a.mu.Lock()
	existing := a.siteForLocked(absPath, own)
	a.mu.Unlock()
	if existing != nil && !existing.closed.Load() {
		existing.armOnce.Do(existing.arm)
	}
	// A dormant ad-hoc site whose folder holds this file comes back the same way,
	// through the router's own restore and its lock, so the file keeps the address
	// and token its old tab holds, and a tab reconnecting at this moment finds the
	// site instead of a second one built beside it.
	if existing == nil {
		if slug := a.tokens.Load().keptSlugFor(absPath); slug != "" {
			a.restoreKeptSlug(slug)
		}
	}

	a.mu.Lock()
	if a.stopping {
		a.mu.Unlock()
		return nil, "", false
	}
	// A served file has exactly one writer, and it is not a site: a second site
	// would race the served host over the same bytes.
	if owner, err := a.ResolveDocument(absPath); err == nil && owner.Kind == OwnerServed {
		a.rt.logger.Printf("Refusing a second site for %s: it is served at %s", absPath, owner.URL())
		a.mu.Unlock()
		return nil, "", false
	}
	if s, rel, ok := a.lookupLocked(absPath); ok {
		// A second door onto a file this site already holds: a trusted-folder
		// file the user has now opened themselves, say. Re-register so the new
		// provenance accumulates onto the existing entry, which is what lets a
		// file survive revoking one of the ways it was reached. Register
		// returns the same token and the same path for a path it already
		// holds, so this only ever adds a flag.
		_, _ = a.registerLocked(s, absPath, via)
		a.mu.Unlock()
		a.rt.logger.Printf("File already open, re-launching window: %s", absPath)
		return s, rel, true
	}
	if s := a.siteForLocked(absPath, own); s != nil {
		rel, ok := a.registerLocked(s, absPath, via)
		a.mu.Unlock()
		return s, rel, ok
	}
	a.mu.Unlock()

	anchor, trusted := a.anchorFor(absPath)
	if own {
		anchor, trusted = filepath.Dir(absPath), false
	}
	key := a.originKey(absPath, anchor, own)
	pending := a.buildSite(anchor, key, trusted)
	// The same for a site rebuilt here: its kept tokens come back before the
	// registration below.
	pending.armOnce.Do(pending.arm)

	a.mu.Lock()
	// Another open may have produced a usable site while we were building.
	if a.stopping {
		a.discardPendingLocked(pending)
		a.mu.Unlock()
		pending.close()
		return nil, "", false
	}
	if s, rel, ok := a.lookupLocked(absPath); ok {
		// Same accumulation as the early return above: a concurrent open
		// registered this file while we were building, and this call's
		// provenance still has to land on it.
		_, _ = a.registerLocked(s, absPath, via)
		a.discardPendingLocked(pending)
		a.mu.Unlock()
		pending.close()
		return s, rel, true
	}
	if s := a.siteForLocked(absPath, own); s != nil {
		rel, ok := a.registerLocked(s, absPath, via)
		a.discardPendingLocked(pending)
		a.mu.Unlock()
		pending.close()
		return s, rel, ok
	}
	// Publish only once registration has succeeded, so a refused open never leaves a
	// site that nothing tracks. The slug is saved in the same critical section that
	// publishes the site, under the lock shutdown takes to set stopping, so a config
	// write can never land after shutdown has returned.
	rel, ok := a.registerLocked(pending, absPath, via)
	if !ok {
		a.discardPendingLocked(pending)
		a.mu.Unlock()
		pending.close()
		return nil, "", false
	}
	a.publishLocked(pending)
	a.saveConfig("publishing " + pending.slug)
	a.mu.Unlock()

	a.rt.logger.Printf("Site started for %s at http://%s", anchor, pending.host)
	return pending, rel, true
}

// routeTrusted is the server's auto-registration seam (Hooks.Route). It routes
// the file and attaches its helper dispatcher through serveURL, which is the
// only reason a trusted-folder document can use a helper it already has
// permission for. Original contract below: route
// absPath and report where it serves, so the serving site can redirect when the
// registration landed on another origin.
//
// It refuses anything that does not anchor at a LIVE trusted folder. That is
// where the identity pin is enforced: trustedCovers is a cheap lexical gate that
// must not touch the filesystem, so this is the one place a folder replaced or
// swapped for a symlink since declaration stops granting. Refusing here costs
// nothing visible: the file falls back to serving read-only with the banner.
func (a *app) routeTrusted(absPath string) (string, bool) {
	target, ok := a.serveTrusted(absPath)
	if ok {
		a.noteOpen(absPath, recents.HowTrusted, false)
	}
	return target, ok
}

// serveTrusted is routeTrusted without the Recent row, for a program that reaches
// a document the person did not open.
func (a *app) serveTrusted(absPath string) (string, bool) {
	if _, trusted := a.anchorFor(absPath); !trusted {
		return "", false
	}
	return a.serveURL(absPath)
}

// startSites builds every live trusted folder's site before argv is processed, so a URL
// bookmarked before the last quit answers on the first launch after it. What a hostname
// answers with is the whole of the feature:
//
//	live trusted folder      its own site: the file, editable, no dialog
//	nested under a broader   a redirect to the broader folder's hostname for an
//	trusted folder           eligible navigation, the recovery page otherwise
//	remembered ad-hoc key    a redirect to the hostname current trust gives the
//	                         requested file, the recovery page otherwise; nothing armed
//	dead trusted folder      the dead-folder recovery page, never a site
//	retired slug             the recovery page, always
//
// Only the first row needs a site. The router (serveRetired) answers the rest from the
// config, so nothing is bound for them. Legacy per-folder ports are bound afterwards by
// startLegacyRedirects.
func (a *app) startSites() {
	for _, tf := range a.rt.cfg.TrustedFolderList() {
		if f, ok := a.rt.cfg.ServedFolderForPath(tf.Path); ok && f.Serving {
			a.rt.logger.Printf("Trusted folder %s is served at %s; it has no separate site", tf.Path, a.servedAddress(f))
			continue
		}
		if info, err := os.Stat(tf.Path); err != nil || !info.IsDir() {
			a.rt.logger.Printf("Trusted folder %s is missing; its address answers with a recovery page", tf.Path)
			continue
		}
		if !trust.IdentityOK(tf.Path, tf.Identity, a.rt.home) {
			a.rt.logger.Printf("Trusted folder %s failed its identity check; its address answers with a recovery page", tf.Path)
			continue
		}
		if anchor, ok := a.trustedAnchor(tf.Path); ok && anchor != tf.Path {
			a.rt.logger.Printf("Trusted folder %s is covered by %s; its remembered origin uses navigation recovery", tf.Path, anchor)
			continue
		}
		s := a.buildSite(tf.Path, tf.Path, true)
		a.mu.Lock()
		a.publishLocked(s)
		a.saveConfig("startup for " + s.slug)
		a.mu.Unlock()
		a.rt.logger.Printf("Trusted folder %s at http://%s", tf.Path, s.host)
	}
	a.startLegacyRedirects()
	a.holdLocalPorts()
}

// shutdown stops the server, every site and every legacy listener, and releases every
// capability handle.
func (a *app) shutdown() {
	a.shutdownOnce.Do(a.shutdownNow)
}

func (a *app) shutdownNow() {
	a.rt.logger.Printf("Shutting down...")
	a.stopShellGiveUp()
	if a.trayPanel != nil {
		a.trayPanel.Close()
	}
	if a.stopRecovered != nil {
		close(a.stopRecovered)
		a.stopRecovered = nil
	}
	if a.stopFileTypes != nil {
		close(a.stopFileTypes)
		a.stopFileTypes = nil
	}
	if a.stopWarming != nil {
		a.stopWarming()
		a.stopWarming = nil
	}

	a.mu.Lock()
	a.stopping = true
	sites := append([]*site(nil), a.sites...)
	parkedPorts := append([]*parked(nil), a.parked...)
	a.parked = nil
	a.mu.Unlock()
	a.stopCore()
	a.closeHTMLFileApps()
	a.closePageCommands()
	a.closePageServices()

	a.stopRequests()
	a.closeAITools()

	for _, p := range parkedPorts {
		p.close()
	}

	if a.rt.recalc != nil {
		a.rt.recalc.Close()
	}

	// Ask every open sheet to save what it holds, while the server still takes saves.
	a.rt.ls.FlushOpenSheets(server.FlushWait)
	a.rt.ls.SaveFileData()

	// Close the shared live-sync streams once, before the HTTP drain, so graceful
	// shutdown does not wait on open SSE connections.
	a.rt.ls.Shutdown()

	// Release each site's parked permission requests, wire streams and AI edits before
	// draining, or the drain waits on them until its budget and then force-closes.
	for _, s := range sites {
		s.closed.Store(true)
		s.cancel()
		s.srv.Shutdown(context.Background())
	}
	// Save what the live-room service still holds and stop it before the served
	// mounts are cancelled: it writes through their handlers.
	a.service.close()
	// Tell the Mac app bye only now: what the service held is saved, or logged as lost.
	a.endShellStreams()
	a.endSubscriptions()
	a.servedMu.RLock()
	mounts := make([]*servedMount, 0, len(a.servedByName))
	for _, m := range a.servedByName {
		mounts = append(mounts, m)
	}
	a.servedMu.RUnlock()
	for _, m := range mounts {
		m.cancel()
	}
	if a.rt.httpServer != nil {
		ctx, cancel := context.WithTimeout(context.Background(), server.ShutdownBudget)
		if err := a.rt.httpServer.Shutdown(ctx); err != nil {
			a.rt.logger.Printf("Graceful shutdown timed out (%v), forcing close", err)
			a.rt.httpServer.Close()
		}
		cancel()
	}
	// After the drain, so a hand-over that finished during it is kept.
	if a.rt.mirror != nil {
		a.rt.mirror.Store.Flush()
	}
	if a.served != nil {
		a.served.Close()
	}
	for _, m := range mounts {
		if m.lock != nil {
			m.lock.Release()
		}
	}
	// Write the kept save permission a last time before RevokeAll empties every
	// session, so the next launch gives open tabs their permission back.
	a.tokens.Load().finish(sites)
	// RevokeAll closes the read-root capability handles, so it runs only once no request
	// can still be reading through one.
	for _, s := range sites {
		s.sessions.RevokeAll()
	}
	a.rt.bound.close()
	a.closeShell()
}

func fileURL(host, relPath string) string {
	// relPath is a decoded filesystem-relative path, so assigning it to Path
	// escapes a literal percent exactly once. ToSlash is still needed on Windows,
	// where filepath.Rel hands back backslashes: Path would encode those as %5C
	// and every relative asset in the page would resolve against the server root.
	return (&url.URL{
		Scheme: "http",
		Host:   host,
		Path:   "/" + filepath.ToSlash(relPath),
	}).String()
}
