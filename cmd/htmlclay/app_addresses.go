package main

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"github.com/panphora/htmlclay/internal/appcore"
	"github.com/panphora/htmlclay/internal/browser"
	"github.com/panphora/htmlclay/internal/config"
	"github.com/panphora/htmlclay/internal/confirm"
	"github.com/panphora/htmlclay/internal/htmlfileapps"
	"github.com/panphora/htmlclay/internal/mirror"
	"github.com/panphora/htmlclay/internal/pagename"
	"github.com/panphora/htmlclay/internal/platform"
	"github.com/panphora/htmlclay/internal/recents"
	"github.com/panphora/htmlclay/internal/served"
	"github.com/panphora/htmlclay/internal/server"
	"github.com/panphora/htmlclay/internal/session"
	"github.com/panphora/htmlclay/internal/tier"
)

const appSitePrefix = "app:"

func appSiteKey(appID string) string {
	return appSitePrefix + appID
}

func appIDFromSiteKey(key string) (string, bool) {
	id, ok := strings.CutPrefix(key, appSitePrefix)
	return id, ok && id != ""
}

func (s *site) isAppSite() bool {
	_, ok := appIDFromSiteKey(s.key)
	return ok
}

// madeByHTMLClay reports a file Hyperclay Desktop itself created (or duplicated as a
// blank new document) and that carries no unaccepted download mark. Only those
// loose files gain read reach over their sibling files without an added folder.
func (a *app) madeByHTMLClay(absPath string) bool {
	store := a.tierStore()
	if store == nil {
		return false
	}
	p := closedPath(absPath)
	rec, ok := store.PathTrust(p)
	if !ok || (rec.How != tier.HowCreated && rec.How != tier.HowNewDocument) {
		return false
	}
	seen, _ := store.Seen(p)
	if !rec.Marked && (platform.FileDownloadMark(p) || seen.Downloaded) {
		return false
	}
	return true
}

// looseFolderSite reports whether an uninstalled loose file shares its parent
// folder's numbered site in a browser tab: files Hyperclay Desktop created, files
// opened in developer mode with no download mark, or a tester's own pre-C5
// loose file whose folder already has a remembered numbered slug.
func (a *app) looseFolderSite(absPath string) bool {
	if a.madeByHTMLClay(absPath) {
		return true
	}
	v := a.tierOf(absPath)
	if v.Tier != tier.Mine {
		return false
	}
	if v.Reason == tier.ReasonDeveloper {
		return true
	}
	p := closedPath(absPath)
	var rec tier.MineRecord
	var hasRec bool
	var seen tier.SeenRecord
	if store := a.tierStore(); store != nil {
		rec, hasRec = store.PathTrust(p)
		seen, _ = store.Seen(p)
		if hasRec && rec.How == tier.HowDeveloper {
			return true
		}
	}
	if (!hasRec || !rec.Marked) && !seen.Downloaded && !platform.FileDownloadMark(p) {
		dir := filepath.Dir(p)
		if dir != canonicalPath(a.rt.home) {
			if slug := a.rt.cfg.SiteSlug(dir); slug != "" && !config.IsWordSlug(slug) {
				return true
			}
		}
	}
	return false
}

func (a *app) appAddressTaken(label string) bool {
	if a == nil || a.htmlFileApps == nil || a.htmlFileApps.store == nil || label == "" {
		return false
	}
	for _, r := range a.htmlFileApps.store.List() {
		if strings.EqualFold(r.Address, label) {
			return true
		}
	}
	return false
}

// initHTMLFileAppAddresses links the app store's addresses into config's
// allocator and migrates pre-C5 app records that carry no Address yet: adopting
// an existing single-file SiteSlug when present, or allocating a word label.
func (a *app) initHTMLFileAppAddresses() {
	if a == nil || a.rt == nil || a.rt.cfg == nil {
		return
	}
	a.rt.cfg.SetSlugTaken(a.appAddressTaken)
	d := a.htmlFileApps
	if d == nil || d.store == nil {
		return
	}
	a.mu.Lock()
	cfgChanged := false
	for _, r := range d.store.List() {
		if r.Address != "" {
			continue
		}
		docPath := canonicalPath(r.DocumentPath)
		addr := ""
		if slug := a.rt.cfg.SiteSlug(docPath); slug != "" && !a.isDeclaredTrustedPath(docPath) && !a.appAddressTaken(slug) {
			a.rt.cfg.DropSiteSlug(docPath)
			cfgChanged = true
			addr = slug
		} else {
			addr = a.rt.cfg.AllocateWordSlug(a.appAddressTaken, nil)
			cfgChanged = true
		}
		if _, err := d.store.Update(r.ID, func(x *htmlfileapps.Record) {
			if x.Address == "" {
				x.Address = addr
			}
		}); err != nil {
			a.rt.logger.Printf("HTML file apps: could not persist migrated address for %s: %v", r.Name, err)
		}
	}
	if cfgChanged {
		a.saveConfig("migrating app addresses")
	}
	a.mu.Unlock()
}

type adoptedAppState struct {
	adoptedSlug  string
	restorable   []session.RestorableRegistration
	grantedRoots []string
}

// prepareAppInstallAddress adopts an existing single-file site label for
// docPath (keeping any live save token for the open tab) or allocates a new
// word label. A shared folder site's registration is left in place until its
// open tab reloads (page loads there redirect to the app's address), so the
// tab's next save still lands.
func (a *app) prepareAppInstallAddress(docPath string) (string, adoptedAppState) {
	a.mu.Lock()
	a.rt.cfg.SetSlugTaken(a.appAddressTaken)
	var state adoptedAppState
	var closingOwn *site
	for _, s := range a.sites {
		if s.closed.Load() {
			continue
		}
		if s.key == docPath && !s.isAppSite() {
			closingOwn = s
			break
		}
	}

	var addr string
	if slug := a.rt.cfg.SiteSlug(docPath); slug != "" && !a.isDeclaredTrustedPath(docPath) && !a.appAddressTaken(slug) {
		a.rt.cfg.DropSiteSlug(docPath)
		state.adoptedSlug = slug
		addr = slug
	} else if closingOwn != nil && !a.appAddressTaken(closingOwn.slug) {
		addr = closingOwn.slug
		state.adoptedSlug = closingOwn.slug
	} else {
		addr = a.rt.cfg.AllocateWordSlug(a.appAddressTaken, nil)
	}

	if closingOwn != nil {
		snap := closingOwn.sessions.Snapshot()
		state.restorable = snap.Registrations
		state.grantedRoots = snap.GrantedRoots
		closingOwn.close()
		a.removeSiteLocked(closingOwn)
	}
	a.saveConfig("app address " + addr)
	a.mu.Unlock()
	return addr, state
}

// detachNonAppSite removes docPath from any non-app live site (closing a
// one-file loose site or unregistering from a shared folder site) so Locate
// File… never leaves a file registered on two live sites.
func (a *app) detachNonAppSite(docPath string) {
	if docPath == "" {
		return
	}
	a.mu.Lock()
	var closedOwn []*site
	var unregistered []*site
	for _, s := range a.sites {
		if s.closed.Load() || s.isAppSite() {
			continue
		}
		if s.ownSite() && sameResolvedPath(s.key, docPath) {
			s.close()
			a.removeSiteLocked(s)
			closedOwn = append(closedOwn, s)
			continue
		}
		if s.sessions.Unregister(docPath) {
			unregistered = append(unregistered, s)
		}
	}
	a.mu.Unlock()
	for _, s := range unregistered {
		s.srv.Core.Forget(docPath)
	}
	if (len(closedOwn) > 0 || len(unregistered) > 0) && a.rt.ls != nil {
		a.rt.ls.DropSubscribers(docPath)
	}
}

func (a *app) rollbackAdoptedAppAddress(docPath, addr string, state adoptedAppState) {
	if state.adoptedSlug == "" {
		return
	}
	a.mu.Lock()
	a.rt.cfg.RememberSiteSlug(docPath, addr)
	a.saveConfig("rollback app address " + addr)
	a.mu.Unlock()
}

func (a *app) finishAppInstallAddress(rec htmlfileapps.Record, state adoptedAppState) {
	if len(state.restorable) == 0 {
		return
	}
	docPath := canonicalPath(rec.DocumentPath)
	if owner, err := a.ResolveDocument(docPath); err == nil && owner.Kind == OwnerServed {
		return
	}
	s, _, ok := a.routeAppSite(rec, docPath, session.ViaOsOpen)
	if !ok || s == nil {
		return
	}
	for _, r := range state.restorable {
		if session.SamePath(r.Path, docPath) {
			s.sessions.Unregister(docPath)
			_, _ = s.sessions.RestoreRegistration(r.Path, r.Via, r.Token)
		}
	}
	if rec.Owner == htmlfileapps.OwnerYours {
		for _, root := range state.grantedRoots {
			_ = s.sessions.GrantCanonicalRoot(root)
		}
	}
}

func (a *app) retireAppAddress(addr string) {
	if addr == "" || a == nil || a.rt == nil || a.rt.cfg == nil {
		return
	}
	a.mu.Lock()
	a.rt.cfg.RetireSlug(addr)
	a.saveConfig("retiring app address " + addr)
	a.mu.Unlock()
}

func (a *app) closeAppSite(appID string) {
	if appID == "" {
		return
	}
	key := appSiteKey(appID)
	a.mu.Lock()
	var target *site
	for _, s := range a.sites {
		if s.key == key {
			target = s
			break
		}
	}
	if target == nil {
		a.mu.Unlock()
		return
	}
	var dropped []string
	for _, reg := range target.sessions.Registrations() {
		dropped = append(dropped, reg.Path)
	}
	target.close()
	a.removeSiteLocked(target)
	a.mu.Unlock()

	for _, p := range dropped {
		if a.rt.ls != nil {
			a.rt.ls.DropSubscribers(p)
		}
		a.unsaved.forget(p)
	}
}

func (a *app) appRecordByID(appID string) (htmlfileapps.Record, bool) {
	if a == nil || a.htmlFileApps == nil || a.htmlFileApps.store == nil || appID == "" {
		return htmlfileapps.Record{}, false
	}
	return a.htmlFileApps.store.Get(appID)
}

func (a *app) liveAppRecord(r htmlfileapps.Record) (htmlfileapps.Record, bool) {
	if appWindowsInProcess {
		return r, true
	}
	if healed, ok := a.healLauncher(r); ok {
		return healed, true
	}
	if r.BundleID == "" && htmlfileapps.LauncherPresent(r.LauncherPath) {
		return r, true
	}
	return htmlfileapps.Record{}, false
}

func (a *app) appRecordByAddress(slug string) (htmlfileapps.Record, bool) {
	if a == nil || a.htmlFileApps == nil || a.htmlFileApps.store == nil || slug == "" {
		return htmlfileapps.Record{}, false
	}
	for _, r := range a.htmlFileApps.store.List() {
		if !strings.EqualFold(r.Address, slug) {
			continue
		}
		if live, ok := a.liveAppRecord(r); ok {
			return live, true
		}
	}
	return htmlfileapps.Record{}, false
}

func (a *app) installedAppAtPath(absPath string) (htmlfileapps.Record, bool) {
	if a == nil || a.htmlFileApps == nil || a.htmlFileApps.store == nil || absPath == "" {
		return htmlfileapps.Record{}, false
	}
	abs := canonicalPath(absPath)
	for _, r := range a.htmlFileApps.store.List() {
		if !sameResolvedPath(r.DocumentPath, abs) {
			continue
		}
		if live, ok := a.liveAppRecord(r); ok {
			return live, true
		}
	}
	return htmlfileapps.Record{}, false
}

func (a *app) installedAppID(absPath string) string {
	if rec, ok := a.installedAppAtPath(absPath); ok {
		return rec.ID
	}
	return ""
}

func (a *app) ensureAppAddress(rec htmlfileapps.Record) htmlfileapps.Record {
	if rec.Address != "" {
		return rec
	}
	if a.htmlFileApps != nil && a.htmlFileApps.store != nil && rec.ID != "" {
		if current, ok := a.htmlFileApps.store.Get(rec.ID); ok && current.Address != "" {
			rec.Address = current.Address
			return rec
		}
	}
	a.mu.Lock()
	a.rt.cfg.SetSlugTaken(a.appAddressTaken)
	docPath := canonicalPath(rec.DocumentPath)
	addr := ""
	if slug := a.rt.cfg.SiteSlug(docPath); slug != "" && !a.isDeclaredTrustedPath(docPath) && !a.appAddressTaken(slug) {
		a.rt.cfg.DropSiteSlug(docPath)
		addr = slug
	} else {
		addr = a.rt.cfg.AllocateWordSlug(a.appAddressTaken, nil)
	}
	a.saveConfig("allocating app address " + addr)
	a.mu.Unlock()

	rec.Address = addr
	if a.htmlFileApps != nil && a.htmlFileApps.store != nil && rec.ID != "" {
		if _, ok := a.htmlFileApps.store.Get(rec.ID); ok {
			_, _ = a.htmlFileApps.store.Update(rec.ID, func(x *htmlfileapps.Record) {
				if x.Address == "" {
					x.Address = addr
				}
			})
			if stored, ok := a.htmlFileApps.store.Get(rec.ID); ok && stored.Address != "" {
				rec.Address = stored.Address
			}
		}
	}
	return rec
}

func (a *app) documentURLForApp(rec htmlfileapps.Record) (string, *appcore.Refusal) {
	target, _, refusal := a.documentTargetForApp(rec)
	return target, refusal
}

func (a *app) documentTargetForApp(rec htmlfileapps.Record) (string, bool, *appcore.Refusal) {
	absPath, err := filepath.Abs(rec.DocumentPath)
	if err != nil {
		return "", false, &appcore.Refusal{Code: appcore.RefuseFailed}
	}
	if _, err := os.Stat(absPath); os.IsNotExist(err) {
		return "", false, &appcore.Refusal{Code: appcore.RefuseFileMissing}
	}
	absPath, err = resolveSymlinks(absPath)
	if err != nil {
		return "", false, &appcore.Refusal{Code: appcore.RefuseFailed}
	}
	if _, ok := session.ContainWithinHome(a.rt.home, absPath); !ok {
		return "", false, &appcore.Refusal{Code: appcore.RefuseFileOutsideHome}
	}
	rec = a.ensureAppAddress(rec)
	if owner, err := a.ResolveDocument(absPath); err == nil && owner.Kind == OwnerServed {
		target := fileURL(siteHost(rec.Address, a.rt.port), owner.RelativePath)
		a.noteOpen(absPath, recents.HowServed, true)
		return target, true, nil
	}
	s, rel, ok := a.routeAppSite(rec, absPath, session.ViaOsOpen)
	if !ok {
		return "", false, &appcore.Refusal{Code: appcore.RefuseFailed}
	}
	a.noteOpen(absPath, recents.HowFile, true)
	return s.url(rel), false, nil
}

func (a *app) appURLWithoutOpen(rec htmlfileapps.Record) (string, bool) {
	absPath := canonicalPath(rec.DocumentPath)
	if _, ok := session.ContainWithinHome(a.rt.home, absPath); !ok {
		return "", false
	}
	rec = a.ensureAppAddress(rec)
	if owner, err := a.ResolveDocument(absPath); err == nil && owner.Kind == OwnerServed {
		return fileURL(siteHost(rec.Address, a.rt.port), owner.RelativePath), true
	}
	s, rel, ok := a.routeAppSite(rec, absPath, session.ViaTrusted)
	if !ok {
		return "", false
	}
	return s.url(rel), true
}

func (a *app) syncAppSiteTrustedRoot(s *site, appID string) {
	if s == nil || s.closed.Load() {
		return
	}
	rec, ok := a.appRecordByID(appID)
	if !ok || rec.Owner != htmlfileapps.OwnerYours {
		return
	}
	if trustedDir, ok := a.trustedAnchor(canonicalPath(rec.DocumentPath)); ok {
		if err := s.sessions.InstallTrustedRoot(trustedDir); err != nil && !errors.Is(err, session.ErrRevoked) {
			a.rt.logger.Printf("Could not install trusted root %s for app %s: %v", trustedDir, rec.Name, err)
		}
	}
}

func (a *app) syncClaimedAppSite(rec htmlfileapps.Record) {
	key := appSiteKey(rec.ID)
	a.mu.Lock()
	var target *site
	for _, s := range a.sites {
		if s.key == key && !s.closed.Load() {
			target = s
			break
		}
	}
	a.mu.Unlock()
	if target != nil {
		a.syncAppSiteTrustedRoot(target, rec.ID)
		if rec.Owner == htmlfileapps.OwnerYours {
			docPath := canonicalPath(rec.DocumentPath)
			if a.madeByHTMLClay(docPath) {
				_, _ = target.sessions.Register(docPath, session.ViaOsOpen)
			}
		}
	}
}

func (a *app) adoptAppSitesLocked(canonical string) {
	for _, s := range a.sites {
		if s.closed.Load() {
			continue
		}
		appID, ok := appIDFromSiteKey(s.key)
		if !ok {
			continue
		}
		rec, exists := a.appRecordByID(appID)
		if !exists || rec.Owner != htmlfileapps.OwnerYours {
			continue
		}
		if trustedDir, covered := a.trustedAnchor(canonicalPath(rec.DocumentPath)); covered && session.SamePath(trustedDir, canonical) {
			_ = s.sessions.InstallTrustedRoot(canonical)
		}
	}
}

func (a *app) buildAppSite(rec htmlfileapps.Record, absPath string) *site {
	rec = a.ensureAppAddress(rec)
	anchor := filepath.Dir(absPath)
	key := appSiteKey(rec.ID)
	slug := rec.Address

	sessions := session.NewManagerWithHome(a.rt.home)
	sessions.SetGuard(a.rt.guard)
	sessions.SetOnChange(a.keptTokensChanged)
	sessions.SetFileOnly()
	sessions.SetStranger(func(p string) bool {
		cur, ok := a.appRecordByID(rec.ID)
		if !ok {
			cur = rec
		}
		if cur.Owner != htmlfileapps.OwnerYours {
			return true
		}
		return !a.madeByHTMLClay(p)
	})
	sessions.SetServedOwner(func(p string) bool {
		o, err := a.ResolveDocument(p)
		return err == nil && o.Kind == OwnerServed
	})

	s := &site{
		anchor:   anchor,
		key:      key,
		slug:     slug,
		host:     siteHost(slug, a.rt.port),
		sessions: sessions,
	}
	s.ctx, s.cancel = context.WithCancel(context.Background())
	s.arm = func() {
		if s.closed.Load() {
			return
		}
		a.restoreKept(s)
		a.syncAppSiteTrustedRoot(s, rec.ID)
	}

	srv := server.NewHosted(s.host, a.ownsOrigin, sessions, a.rt.logger, a.rt.versions, a.rt.ls)
	if a.rt.recalc != nil {
		srv.SetRecalcRunner(a.rt.recalc)
	}
	srv.SetInternalDir(a.rt.configDir)
	srv.AddPrivateDir(a.rt.mirrorDir)
	srv.SetSiteLabel(rec.Name)
	srv.SetHooks(server.Hooks{
		Confirm: func(_ context.Context, ask confirm.Ask) (confirm.Reply, error) {
			return confirm.Reply{ID: ask.ID, Choice: confirm.ChoiceDeny}, nil
		},
		MainFolder:           a.isMainFolder,
		TrustedCovers:        a.trustedCovers,
		TrustedLive:          a.trustedLive,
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
		StrangerRead:         func(string, string) (bool, <-chan struct{}) { return true, nil },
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
	})
	s.srv = srv
	return s
}

func (a *app) routeAppSite(rec htmlfileapps.Record, absPath string, via session.Provenance) (*site, string, bool) {
	rec = a.ensureAppAddress(rec)
	key := appSiteKey(rec.ID)

	a.mu.Lock()
	var existing *site
	for _, s := range a.sites {
		if s.key == key && !s.closed.Load() {
			existing = s
			break
		}
	}
	a.mu.Unlock()

	if existing != nil && !existing.closed.Load() {
		existing.armOnce.Do(existing.arm)
	} else if slug := rec.Address; slug != "" {
		a.restoreKeptSlug(slug)
	}

	a.mu.Lock()
	if a.stopping {
		a.mu.Unlock()
		return nil, "", false
	}
	if owner, err := a.ResolveDocument(absPath); err == nil && owner.Kind == OwnerServed {
		a.mu.Unlock()
		return nil, "", false
	}
	for _, s := range a.sites {
		if s.key == key && !s.closed.Load() {
			for _, reg := range s.sessions.Registrations() {
				if !session.SamePath(reg.Path, absPath) {
					s.sessions.Unregister(reg.Path)
				}
			}
			s.anchor = filepath.Dir(absPath)
			rel, ok := a.registerLocked(s, absPath, via)
			a.mu.Unlock()
			a.syncAppSiteTrustedRoot(s, rec.ID)
			return s, rel, ok
		}
	}
	// Detach any one-file loose site holding absPath; leave a shared folder
	// site's registration in place so a tab open before install can still save
	// until it reloads onto the app's address.
	if other, _, ok := a.lookupLocked(absPath); ok && other != nil && !other.isAppSite() && other.ownSite() {
		other.sessions.Unregister(absPath)
	}
	a.mu.Unlock()

	pending := a.buildAppSite(rec, absPath)
	pending.armOnce.Do(pending.arm)

	a.mu.Lock()
	if a.stopping {
		a.mu.Unlock()
		pending.close()
		return nil, "", false
	}
	for _, s := range a.sites {
		if s.key == key && !s.closed.Load() {
			rel, ok := a.registerLocked(s, absPath, via)
			a.mu.Unlock()
			pending.close()
			a.syncAppSiteTrustedRoot(s, rec.ID)
			return s, rel, ok
		}
	}
	if other, _, ok := a.lookupLocked(absPath); ok && other != nil && !other.isAppSite() && other.ownSite() {
		other.sessions.Unregister(absPath)
	}
	rel, ok := a.registerLocked(pending, absPath, via)
	if !ok {
		a.mu.Unlock()
		pending.close()
		return nil, "", false
	}
	a.publishLocked(pending)
	a.mu.Unlock()
	return pending, rel, true
}

func (a *app) restoreAppHandoffSite(appID string, entry updateHandoffSite, from string) (*site, int) {
	rec, ok := a.appRecordByID(appID)
	if !ok || rec.Address == "" || !strings.EqualFold(rec.Address, entry.Slug) {
		a.rt.logger.Printf("%s: app %s no longer owns %s; skipping it", from, appID, entry.Slug)
		return nil, 0
	}
	docPath := canonicalPath(rec.DocumentPath)
	if owner, err := a.ResolveDocument(docPath); err == nil && owner.Kind == OwnerServed {
		return nil, 0
	}
	a.hostMu.RLock()
	_, taken := a.bySlug[entry.Slug]
	a.hostMu.RUnlock()
	if taken {
		return nil, 0
	}

	s := a.buildAppSite(rec, docPath)
	a.syncAppSiteTrustedRoot(s, rec.ID)
	if rec.Owner != htmlfileapps.OwnerYours {
		entry.GrantedRoots = nil
	}
	n := a.restoreHandoffFiles(s, entry, from)

	a.mu.Lock()
	_, taken = a.bySlug[entry.Slug]
	if n == 0 || a.stopping || taken {
		a.mu.Unlock()
		s.close()
		return nil, 0
	}
	a.publishLocked(s)
	a.mu.Unlock()
	return s, n
}

func writeMovedOrDeletedConflict(w http.ResponseWriter) {
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(http.StatusConflict)
	_ = json.NewEncoder(w).Encode(map[string]string{
		"msg":     "This file has been moved or deleted. Please refresh the page.",
		"msgType": "error",
		"code":    "moved-or-deleted",
	})
}

func sameOriginAppPost(r *http.Request, host string) bool {
	if r.Header.Get("Sec-Fetch-Site") != "same-origin" {
		return false
	}
	if o := r.Header.Get("Origin"); o != "" && !strings.EqualFold(o, "http://"+host) {
		return false
	}
	return true
}

func (a *app) noteMovedOutToken(appID, token string) {
	if a.htmlFileApps == nil || appID == "" || token == "" {
		return
	}
	a.htmlFileApps.movedTokensMu.Lock()
	if a.htmlFileApps.movedOutTokens == nil {
		a.htmlFileApps.movedOutTokens = make(map[string]map[string]bool)
	}
	set := a.htmlFileApps.movedOutTokens[appID]
	if set == nil {
		set = make(map[string]bool)
		a.htmlFileApps.movedOutTokens[appID] = set
	}
	set[token] = true
	a.htmlFileApps.movedTokensMu.Unlock()
}

func (a *app) isMovedOutToken(appID, token string) bool {
	if a.htmlFileApps == nil || appID == "" || token == "" {
		return false
	}
	a.htmlFileApps.movedTokensMu.Lock()
	ok := a.htmlFileApps.movedOutTokens[appID][token]
	a.htmlFileApps.movedTokensMu.Unlock()
	return ok
}

// serveAppSlug routes requests arriving at an installed app's word address:
// through AppLens when the app's file sits in a served folder, or through the
// app's own one-file site otherwise. Returns false when no installed app owns slug.
func (a *app) serveAppSlug(w http.ResponseWriter, r *http.Request, slug string) bool {
	rec, ok := a.appRecordByAddress(slug)
	if !ok {
		return false
	}
	if a.serveBlockedReport(w, r, rec) || a.serveAppPlaceholder(w, r, rec) {
		return true
	}
	w = a.limitAppResponses(w, r, rec)
	docPath := canonicalPath(rec.DocumentPath)
	if owner, err := a.ResolveDocument(docPath); err == nil && owner.Kind == OwnerServed {
		// An open window that loaded the app before it moved into a served
		// folder posts to /_/save/<old-token>; answer moved-or-deleted only
		// when same-origin fetch headers match and the token was retired by
		// that move, so current served tokens flow through AppLens and forged
		// or headerless writes still get 403.
		if r.Method == http.MethodPost {
			if tok, ok := strings.CutPrefix(r.URL.Path, "/_/save/"); ok && sameOriginAppPost(r, r.Host) {
				retired := a.isMovedOutToken(rec.ID, tok)
				if !retired {
					a.hostMu.RLock()
					oldSite := a.bySlug[slug]
					a.hostMu.RUnlock()
					if oldSite != nil {
						_, retired = oldSite.sessions.Lookup(tok)
					}
				}
				if retired {
					writeMovedOrDeletedConflict(w)
					return true
				}
			}
		}
		f, ok := a.rt.cfg.ServedFolderByID(owner.FolderID)
		if !ok {
			a.serveRetired(w, r, slug)
			return true
		}
		a.servedMu.RLock()
		mount := a.servedByName[f.Name]
		a.servedMu.RUnlock()
		if mount == nil {
			a.serveRetired(w, r, slug)
			return true
		}
		ctx, cancel := context.WithCancel(r.Context())
		defer cancel()
		stop := context.AfterFunc(mount.ctx, cancel)
		defer stop()
		r = r.WithContext(ctx)
		if a.rt.mirror != nil && mirror.Owns(r.URL.Path) {
			a.rt.mirror.Serve(w, r, slug+".localhost")
			return true
		}
		aliasHost := siteHost(rec.Address, a.rt.port)
		lens := served.AppLens(mount.handler, served.AppLensOptions{
			FolderHost:    mount.host,
			AliasHost:     aliasHost,
			AppRel:        owner.RelativePath,
			SiblingAssets: rec.Owner == htmlfileapps.OwnerYours,
			RedirectFor: func(rel string) string {
				abs := filepath.Join(mount.folder.Path, filepath.FromSlash(rel))
				if other, exists := a.installedAppAtPath(abs); exists {
					if target, ok := a.appRedirectURL(other, other.DocumentPath, r.URL.RawQuery); ok {
						return target
					}
				}
				return ""
			},
		})
		r.Host = aliasHost
		lens.ServeHTTP(w, r)
		return true
	}

	// An open window that loaded the app inside a served folder and kept saving
	// to bare /_/save or to its retired served token after the file moved out
	// gets moved-or-deleted cleanly (only with same-origin fetch headers).
	if r.Method == http.MethodPost && sameOriginAppPost(r, r.Host) {
		if r.URL.Path == "/_/save" || r.URL.Path == "/save" {
			writeMovedOrDeletedConflict(w)
			return true
		}
		if tok, ok := strings.CutPrefix(r.URL.Path, "/_/save/"); ok && a.isMovedOutToken(rec.ID, tok) {
			writeMovedOrDeletedConflict(w)
			return true
		}
	}

	a.hostMu.RLock()
	s := a.bySlug[slug]
	a.hostMu.RUnlock()
	if s == nil {
		s = a.restoreKeptSlug(slug)
	}
	if s == nil && fileExists(docPath) && !inTrash(docPath) {
		s, _, _ = a.routeAppSite(rec, docPath, session.ViaOsOpen)
	}
	if s == nil {
		a.serveRetired(w, r, slug)
		return true
	}
	if sitePageLoad(r) && fileExists(docPath) && !inTrash(docPath) {
		if rel := extractSiteHTMLRel(r.URL.Path); rel != "" {
			if abs, err := server.ValidatePath(rel, s.sessions.HomeDir()); err == nil && sameResolvedPath(abs, docPath) {
				if !s.sessions.Via(docPath).Has(session.ViaOsOpen) {
					_, _ = s.sessions.Register(docPath, session.ViaOsOpen)
				}
			}
		}
	}
	a.dispatch(w, r, s, slug)
	return true
}

func eligibleAppSelfRedirect(r *http.Request) bool {
	if !sitePageLoad(r) {
		return false
	}
	switch r.Header.Get("Sec-Fetch-Site") {
	case "", "none", "same-origin":
		return true
	default:
		return false
	}
}

func sitePageLoad(r *http.Request) bool {
	if r.Method != http.MethodGet || r.Header.Get("Clay-Source") == "1" {
		return false
	}
	if r.URL.Query().Has("data") {
		return false
	}
	dest := r.Header.Get("Sec-Fetch-Dest")
	return dest == "" || dest == "document"
}

// siteHTMLRel finds the document in a path the way a served folder's router
// does (htmlRoutePattern in internal/served), so a check made here is about the
// file that router serves: "notes.html.v2.html" names the whole name.
var siteHTMLRel = regexp.MustCompile(pagename.Route)

func extractSiteHTMLRel(urlPath string) string {
	trimmed := strings.TrimPrefix(urlPath, "/")
	if trimmed == "" || strings.HasPrefix(trimmed, "_/") {
		return ""
	}
	if m := siteHTMLRel.FindStringSubmatch(trimmed); m != nil {
		return m[1]
	}
	return ""
}

var siteMarkupExts = []string{".htm", ".shtml", ".xhtml", ".xht", ".xml", ".xsl", ".xslt", ".mathml", ".mml", ".rss", ".atom", ".rdf"}

func hasActiveSiteMarkupExt(urlPath string) bool {
	ext := strings.ToLower(filepath.Ext(urlPath))
	if ext == ".gz" || ext == ".br" {
		ext = strings.ToLower(filepath.Ext(strings.TrimSuffix(urlPath, ext)))
	}
	return slices.Contains(siteMarkupExts, ext)
}

// interceptSiteRequest enforces neighbour isolation on single-file and app sites,
// and redirects page loads of installed apps arriving at older folder addresses.
func (a *app) interceptSiteRequest(w http.ResponseWriter, r *http.Request, s *site) bool {
	if s.isAppSite() {
		appID, _ := appIDFromSiteKey(s.key)
		rec, hasRec := a.appRecordByID(appID)
		ownAbs := ""
		if hasRec {
			ownAbs = canonicalPath(rec.DocumentPath)
		} else if regs := s.sessions.Registrations(); len(regs) > 0 {
			ownAbs = canonicalPath(regs[0].Path)
		}
		if r.URL.Path == "/" {
			if hasRec && eligibleAppSelfRedirect(r) && ownAbs != "" && fileExists(ownAbs) {
				if target, ok := a.appRedirectURL(rec, ownAbs, r.URL.RawQuery); ok {
					w.Header().Set("Cache-Control", "no-store")
					http.Redirect(w, r, target, http.StatusFound)
					return true
				}
			}
			http.Error(w, "Forbidden", http.StatusForbidden)
			return true
		}
		if apiRel, ok := strings.CutPrefix(r.URL.Path, "/_/api/"); ok {
			abs, err := server.ValidatePath(apiRel, s.sessions.HomeDir())
			if err != nil || !sameResolvedPath(abs, ownAbs) {
				http.Error(w, "Forbidden", http.StatusForbidden)
				return true
			}
			return false
		}
		if r.URL.Query().Has("data") {
			rel := extractSiteHTMLRel(r.URL.Path)
			abs, err := server.ValidatePath(rel, s.sessions.HomeDir())
			if rel == "" || err != nil || !sameResolvedPath(abs, ownAbs) {
				http.Error(w, "Forbidden", http.StatusForbidden)
				return true
			}
			return false
		}
		if rel := extractSiteHTMLRel(r.URL.Path); rel != "" {
			abs, err := server.ValidatePath(rel, s.sessions.HomeDir())
			if err == nil && sameResolvedPath(abs, ownAbs) {
				if hasRec && canonicalPath(abs) != ownAbs && sitePageLoad(r) {
					if target, ok := a.appRedirectURL(rec, ownAbs, r.URL.RawQuery); ok {
						w.Header().Set("Cache-Control", "no-store")
						http.Redirect(w, r, target, http.StatusFound)
						return true
					}
				}
				return false
			}
			if err == nil && fileExists(abs) && sitePageLoad(r) {
				if target, ok := a.neighbourRedirectTarget(s, abs, rel, r.URL.RawQuery); ok {
					w.Header().Set("Cache-Control", "no-store")
					http.Redirect(w, r, target, http.StatusFound)
					return true
				}
			}
			if hasRec && eligibleAppSelfRedirect(r) && ownAbs != "" && fileExists(ownAbs) && (err != nil || !fileExists(abs)) {
				if target, ok := a.appRedirectURL(rec, ownAbs, r.URL.RawQuery); ok {
					w.Header().Set("Cache-Control", "no-store")
					http.Redirect(w, r, target, http.StatusFound)
					return true
				}
			}
			http.Error(w, "Forbidden", http.StatusForbidden)
			return true
		}
		if !strings.HasPrefix(r.URL.Path, "/_/") && hasActiveSiteMarkupExt(r.URL.Path) {
			http.Error(w, "Forbidden", http.StatusForbidden)
			return true
		}
		return false
	}

	rel := extractSiteHTMLRel(r.URL.Path)
	if rel == "" || !sitePageLoad(r) {
		return false
	}
	abs, err := server.ValidatePath(rel, s.sessions.HomeDir())
	if err != nil {
		return false
	}
	if rec, ok := a.installedAppAtPath(abs); ok {
		s.sessions.Unregister(canonicalPath(rec.DocumentPath))
		if canonAbs := canonicalPath(abs); canonAbs != canonicalPath(rec.DocumentPath) {
			s.sessions.Unregister(canonAbs)
		}
		if target, ok := a.appRedirectURL(rec, rec.DocumentPath, r.URL.RawQuery); ok {
			w.Header().Set("Cache-Control", "no-store")
			http.Redirect(w, r, target, http.StatusFound)
			return true
		}
	}
	if s.ownSite() && !sameResolvedPath(abs, s.key) {
		if target, ok := a.neighbourRedirectTarget(s, abs, rel, r.URL.RawQuery); ok {
			w.Header().Set("Cache-Control", "no-store")
			http.Redirect(w, r, target, http.StatusFound)
			return true
		}
	}
	return false
}

func sameResolvedPath(aPath, bPath string) bool {
	if aPath == "" || bPath == "" {
		return false
	}
	x, y := canonicalPath(aPath), canonicalPath(bPath)
	if x == y {
		return true
	}
	if !strings.EqualFold(x, y) {
		return false
	}
	if fi1, err1 := os.Stat(x); err1 == nil {
		if fi2, err2 := os.Stat(y); err2 == nil {
			return os.SameFile(fi1, fi2)
		}
	}
	return session.SamePath(x, y)
}

func (a *app) appRedirectURL(rec htmlfileapps.Record, absPath, rawQuery string) (string, bool) {
	rec = a.ensureAppAddress(rec)
	if rec.Address == "" {
		return "", false
	}
	var target string
	if owner, err := a.ResolveDocument(absPath); err == nil && owner.Kind == OwnerServed {
		target = fileURL(siteHost(rec.Address, a.rt.port), owner.RelativePath)
	} else {
		home := canonicalPath(a.rt.home)
		canon, ok := session.ContainWithinHome(home, canonicalPath(absPath))
		if !ok {
			return "", false
		}
		rel, err := filepath.Rel(home, canon)
		if err != nil {
			return "", false
		}
		target = fileURL(siteHost(rec.Address, a.rt.port), rel)
	}
	if rawQuery != "" {
		target += "?" + rawQuery
	}
	return target, true
}

func (a *app) neighbourRedirectTarget(s *site, absPath, rel, rawQuery string) (string, bool) {
	if rec, ok := a.installedAppAtPath(absPath); ok {
		return a.appRedirectURL(rec, absPath, rawQuery)
	}
	if owner, err := a.ResolveDocument(absPath); err == nil && owner.Kind == OwnerServed {
		target := owner.URL()
		if rawQuery != "" {
			target += "?" + rawQuery
		}
		return target, true
	}
	if anchor, trusted := a.trustedAnchor(absPath); trusted && !a.stranger(absPath) {
		a.mu.Lock()
		folderSite := a.siteAtLocked(anchor)
		var slug string
		if folderSite != nil {
			slug = folderSite.slug
		} else {
			slug = a.slugForLocked(anchor)
			a.saveConfig("trusted neighbour " + slug)
		}
		a.mu.Unlock()
		if folderSite == nil {
			a.bringLive(anchor)
		}
		target := fileURL(siteHost(slug, a.rt.port), rel)
		if rawQuery != "" {
			target += "?" + rawQuery
		}
		return target, true
	}
	if _, _, inScope := s.sessions.AssetRoot(absPath); !inScope || !fileExists(absPath) {
		return "", false
	}
	resolved := canonicalPath(absPath)
	a.mu.Lock()
	var slug string
	if !a.ownOrigin(resolved) && filepath.Dir(resolved) != canonicalPath(a.rt.home) {
		slug = a.slugForLocked(filepath.Dir(resolved))
	} else {
		slug = a.wordSlugForLocked(resolved)
	}
	a.saveConfig("neighbour redirect " + slug)
	a.mu.Unlock()
	target := fileURL(siteHost(slug, a.rt.port), rel)
	if rawQuery != "" {
		target += "?" + rawQuery
	}
	return target, true
}

func (a *app) servedInstalledAppRedirect(r *http.Request, folderPath string) (string, bool) {
	if !sitePageLoad(r) || strings.HasPrefix(r.URL.Path, "/_/") {
		return "", false
	}
	rel := extractSiteHTMLRel(r.URL.Path)
	if rel == "" {
		return "", false
	}
	cleaned := strings.TrimPrefix(path.Clean("/"+strings.ReplaceAll(rel, `\`, "/")), "/")
	if cleaned == "" || cleaned == "." || strings.HasPrefix(cleaned, "..") {
		return "", false
	}
	abs := filepath.Join(folderPath, filepath.FromSlash(cleaned))
	rec, ok := a.installedAppAtPath(abs)
	if !ok {
		return "", false
	}
	return a.appRedirectURL(rec, rec.DocumentPath, r.URL.RawQuery)
}
