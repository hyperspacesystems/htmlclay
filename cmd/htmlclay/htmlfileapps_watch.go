package main

import (
	"crypto/sha256"
	"errors"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/panphora/htmlclay/internal/filewatch"
	"github.com/panphora/htmlclay/internal/htmlfileapps"
	"github.com/panphora/htmlclay/internal/session"
	"github.com/panphora/htmlclay/internal/versions"
)

type appWatch struct {
	id string
	w  *filewatch.Watcher
}

type ownWriteEcho struct {
	sum [32]byte
	at  time.Time
}

const ownWriteEchoTTL = 3 * time.Second

func (a *app) bookmarksFor(path string) ([]byte, []byte) {
	fileBM, _ := bookmarkFor(path)
	folderBM, _ := bookmarkFor(filepath.Dir(path))
	return fileBM, folderBM
}

func (d *htmlFileAppsHost) recordOwnWrite(absPath string, data []byte) {
	if d == nil || absPath == "" {
		return
	}
	sum := sha256.Sum256(data)
	d.watchMu.Lock()
	if d.ownWrites == nil {
		d.ownWrites = map[string]ownWriteEcho{}
	}
	d.ownWrites[absPath] = ownWriteEcho{sum: sum, at: time.Now()}
	d.watchMu.Unlock()
}

func (d *htmlFileAppsHost) clearOwnWrite(absPath string) {
	if d == nil {
		return
	}
	d.watchMu.Lock()
	delete(d.ownWrites, absPath)
	d.watchMu.Unlock()
}

func (d *htmlFileAppsHost) clearOwnWriteIf(absPath string, data []byte) {
	if d == nil {
		return
	}
	sum := sha256.Sum256(data)
	d.watchMu.Lock()
	if prev, ok := d.ownWrites[absPath]; ok && prev.sum == sum {
		delete(d.ownWrites, absPath)
	}
	d.watchMu.Unlock()
}

func (d *htmlFileAppsHost) isOwnWrite(absPath string, data []byte) bool {
	if d == nil {
		return false
	}
	sum := sha256.Sum256(data)
	now := time.Now()
	d.watchMu.Lock()
	defer d.watchMu.Unlock()
	prev, ok := d.ownWrites[absPath]
	if !ok {
		return false
	}
	if now.Sub(prev.at) > ownWriteEchoTTL {
		delete(d.ownWrites, absPath)
		return false
	}
	return prev.sum == sum
}

func (a *app) isServerOwnWrite(absPath string, data []byte) bool {
	if a.served != nil && a.served.WroteLast(absPath, data) {
		return true
	}
	a.mu.Lock()
	s, _, ok := a.lookupLocked(absPath)
	a.mu.Unlock()
	if !ok || s == nil {
		return false
	}
	f, ok := s.sessions.LookupByPath(absPath)
	if !ok || f == nil {
		return false
	}
	f.Lock()
	defer f.Unlock()
	return f.WrittenByThisHost() && !f.ExternalWriteSinceOwnWrite() && f.LastServerWrite() == versions.Hash(data)
}

func (a *app) recordServerOutsideObservation(absPath string, data []byte) {
	a.mu.Lock()
	s, _, ok := a.lookupLocked(absPath)
	a.mu.Unlock()
	if !ok || s == nil {
		return
	}
	f, ok := s.sessions.LookupByPath(absPath)
	if !ok || f == nil {
		return
	}
	f.Lock()
	f.NoteExternalWrite(versions.Hash(data))
	f.Unlock()
}

// startAppFileWatches starts direct file watches for every installed app and
// enables automatic watch creation for later installs.
func (a *app) startAppFileWatches() {
	d := a.htmlFileApps
	if d == nil || d.closing.Load() {
		return
	}
	d.watchMu.Lock()
	d.watching = true
	if d.watches == nil {
		d.watches = map[string]*appWatch{}
	}
	d.watchMu.Unlock()

	for _, r := range d.store.List() {
		d.syncAppWatch(a, r)
		if r.IsService() && r.Owner == htmlfileapps.OwnerYours && r.Provides != nil && r.Provides.KeepRunning && !htmlfileapps.NeedsAnswer(r) {
			go a.ensureServiceRunning(r)
		}
	}
}

func (d *htmlFileAppsHost) syncAppWatch(a *app, r htmlfileapps.Record) {
	if d == nil || r.ID == "" || r.DocumentPath == "" {
		return
	}
	target := canonicalPath(r.DocumentPath)
	d.watchMu.Lock()
	if !d.watching || d.closing.Load() {
		d.watchMu.Unlock()
		return
	}
	if existing := d.watches[r.ID]; existing != nil {
		w := existing.w
		d.watchMu.Unlock()
		w.SetPath(target)
		return
	}
	w, err := filewatch.Watch(target)
	if err != nil {
		d.watchMu.Unlock()
		a.rt.logger.Printf("HTML file apps: could not watch %s: %v", target, err)
		return
	}
	if d.watches == nil {
		d.watches = map[string]*appWatch{}
	}
	d.watches[r.ID] = &appWatch{id: r.ID, w: w}
	d.watchWG.Add(1)
	d.watchMu.Unlock()

	go func() {
		defer d.watchWG.Done()
		a.runAppWatch(r.ID, w)
	}()
}

func (d *htmlFileAppsHost) stopAppWatch(id string) {
	if d == nil {
		return
	}
	d.watchMu.Lock()
	aw := d.watches[id]
	delete(d.watches, id)
	d.watchMu.Unlock()
	if aw != nil {
		_ = aw.w.Close()
	}
}

func (d *htmlFileAppsHost) stopAllAppWatches() {
	if d == nil {
		return
	}
	d.watchMu.Lock()
	d.watching = false
	list := make([]*appWatch, 0, len(d.watches))
	for id, aw := range d.watches {
		list = append(list, aw)
		delete(d.watches, id)
	}
	d.watchMu.Unlock()
	for _, aw := range list {
		_ = aw.w.Close()
	}
	d.watchWG.Wait()
}

func (a *app) runAppWatch(appID string, w *filewatch.Watcher) {
	d := a.htmlFileApps
	for ev := range w.Events() {
		if d == nil || d.closing.Load() {
			return
		}
		r, ok := d.store.Get(appID)
		if !ok {
			return
		}
		switch ev.Kind {
		case filewatch.Changed:
			abs := canonicalPath(ev.Path)
			if canonicalPath(r.DocumentPath) != abs {
				continue
			}
			a.handleWatchedFileChanged(r, abs)
		case filewatch.Moved:
			newPath := canonicalPath(ev.Path)
			if !isHTMLFile(newPath) || inTrash(newPath) || session.EqualOrUnder(newPath, a.rt.configDir) {
				oldPath := canonicalPath(r.DocumentPath)
				w.SetPath(oldPath)
				a.handleWatchedFileChanged(r, oldPath)
				a.changed()
				continue
			}
			if _, ok := session.ContainWithinHome(a.rt.home, newPath); !ok {
				oldPath := canonicalPath(r.DocumentPath)
				w.SetPath(oldPath)
				a.handleWatchedFileChanged(r, oldPath)
				a.changed()
				continue
			}
			a.followDocument(r, newPath)
		case filewatch.Missing:
			// While HTML Clay runs, renames are already followed through Moved;
			// never run the folder scan on Missing so deleting/trashing a file
			// cannot move the app onto a sibling duplicate or template file.
			moved, _ := a.relocateByFileBookmark(r)
			if moved.DocumentPath == r.DocumentPath {
				a.changed()
			}
		}
	}
}

func (a *app) handleWatchedFileChanged(r htmlfileapps.Record, abs string) {
	d := a.htmlFileApps
	data, err := os.ReadFile(abs)
	if err != nil {
		return
	}
	if d.isOwnWrite(abs, data) || a.isServerOwnWrite(abs, data) {
		a.refreshAppBookmarks(r.ID, abs)
		return
	}
	a.documentOutsideEdited(abs, data)
	if a.rt.ls != nil {
		a.rt.ls.Poke(abs)
	}
	if a.served != nil {
		a.served.PublishExternalChange(abs, data)
	}
}

func (a *app) refreshAppBookmarks(appID, absPath string) {
	d := a.htmlFileApps
	if d == nil {
		return
	}
	bookmark, folderBookmark := a.bookmarksFor(absPath)
	if len(bookmark) == 0 && len(folderBookmark) == 0 {
		return
	}
	_, _ = d.store.Update(appID, func(x *htmlfileapps.Record) {
		if len(bookmark) > 0 {
			x.Bookmark = bookmark
		}
		if len(folderBookmark) > 0 {
			x.FolderBookmark = folderBookmark
		}
	})
}

// relocateByFolderBookmark scans the app's bookmarked parent folder when its
// file bookmark stopped resolving (after an external rename-save replaced the
// inode and the file was then renamed), succeeding iff one HTML file matches
// the record's documentid (never matching only by accepted code).
func (a *app) relocateByFolderBookmark(r htmlfileapps.Record) htmlfileapps.Record {
	if len(r.FolderBookmark) == 0 || r.DocumentID == "" {
		return r
	}
	dir, _, err := resolveBookmark(r.FolderBookmark)
	if err != nil || dir == "" || inTrash(dir) {
		return r
	}
	dir = canonicalPath(dir)
	if session.EqualOrUnder(dir, a.rt.configDir) {
		return r
	}
	home := canonicalPath(a.rt.home)
	if dir != home {
		if _, ok := session.ContainWithinHome(home, dir); !ok {
			return r
		}
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return r
	}
	taken := map[string]bool{}
	if a.htmlFileApps != nil {
		for _, other := range a.htmlFileApps.store.List() {
			if other.ID != r.ID {
				taken[canonicalPath(other.DocumentPath)] = true
			}
		}
	}
	var matches []string
	for _, entry := range entries {
		if entry.IsDir() {
			continue
		}
		cand := canonicalPath(filepath.Join(dir, entry.Name()))
		if !isHTMLFile(cand) || inTrash(cand) || taken[cand] {
			continue
		}
		if session.HasHiddenComponent(home, cand) {
			continue
		}
		pick, err := a.pickFor(cand)
		if err != nil || pick.DocumentID == "" || pick.DocumentID != r.DocumentID || !r.SameFile(pick) {
			continue
		}
		matches = append(matches, cand)
		if len(matches) > 1 {
			return r
		}
	}
	if len(matches) == 1 {
		return a.followDocument(r, matches[0])
	}
	return r
}

// afterDocumentMoved rebinds live registrations, site slugs, session loaded
// paths, and watchers when an app's file moves from oldPath to newPath, and
// sends a moved frame to its open window.
func (a *app) afterDocumentMoved(r htmlfileapps.Record, oldPath, newPath string) {
	d := a.htmlFileApps
	if d == nil {
		return
	}
	if oldPath != newPath {
		a.keepApartAfter(r, oldPath)
	}
	if oldPath != "" && oldPath != newPath {
		if tiers := a.tierStore(); tiers != nil {
			_ = tiers.Rebind(oldPath, newPath)
		}
	}
	var reboundURL string
	if oldPath != "" && oldPath != newPath {
		reboundURL = a.rebindMovedSiteDocument(oldPath, newPath)
		if a.served != nil {
			oldOwner, oldErr := a.ResolveDocument(oldPath)
			newOwner, newErr := a.ResolveDocument(newPath)
			if oldErr == nil && oldOwner.Kind == OwnerServed {
				if newErr == nil && newOwner.Kind == OwnerServed {
					if oldOwner.FolderID == newOwner.FolderID {
						a.served.MovePageToken(oldOwner.FolderID, oldOwner.RelativePath, newOwner.RelativePath)
					} else {
						a.served.TransferPageToken(oldOwner.FolderID, oldOwner.RelativePath, newOwner.FolderID, newOwner.RelativePath)
					}
				} else if tok := a.served.TakePageToken(oldOwner.FolderID, oldOwner.RelativePath); tok != "" {
					a.noteMovedOutToken(r.ID, tok)
				}
			}
		}
	}
	if v, ok := d.sessions.Load(r.ID); ok {
		sess := v.(*appSession)
		sess.mu.Lock()
		if sess.loaded.Path != "" {
			sess.loaded.Path = newPath
		}
		sess.mu.Unlock()
	}
	d.syncAppWatch(a, r)
	if oldPath != "" && oldPath != newPath && d.server != nil && d.server.Running(r.ID) {
		target := reboundURL
		if target == "" {
			// An installed app keeps its own permanent word address across
			// served folders, so moving between any two served folders stays on
			// the same origin and updates the window's URL path via Moved.
			oldOwner, oldErr := a.ResolveDocument(oldPath)
			newOwner, newErr := a.ResolveDocument(newPath)
			if oldErr == nil && newErr == nil && oldOwner.Kind == OwnerServed && newOwner.Kind == OwnerServed {
				target, _ = a.documentURL(newPath)
			}
		}
		if target != "" {
			if u, err := url.Parse(target); err == nil && u.Path != "" {
				d.server.Moved(r.ID, u.Path, newPath)
			}
		}
	}
}

func (a *app) rebindMovedSiteDocument(oldPath, newPath string) string {
	a.mu.Lock()
	s, _, found := a.lookupLocked(oldPath)
	if !found {
		if slug := a.rt.cfg.SiteSlug(oldPath); slug != "" && !a.isDeclaredTrustedPath(oldPath) {
			a.rt.cfg.DropSiteSlug(oldPath)
			a.rt.cfg.RememberSiteSlug(newPath, slug)
			a.saveConfig("following moved app " + slug)
		}
		a.mu.Unlock()
		return ""
	}
	a.mu.Unlock()

	if a.rt.ls != nil {
		a.rt.ls.DropSubscribers(oldPath)
	}
	f, err := s.sessions.MoveRegistration(oldPath, newPath)
	if err != nil {
		var oldToken string
		if oldF, ok := s.sessions.LookupByPath(oldPath); ok && oldF != nil {
			oldToken = oldF.Token
			oldF.MarkMoved()
		}
		if appID, isApp := appIDFromSiteKey(s.key); isApp && errors.Is(err, session.ErrServedPath) {
			a.noteMovedOutToken(appID, oldToken)
			a.closeAppSite(appID)
		}
		return ""
	}

	a.mu.Lock()
	var syncAppID string
	var oldTrusted string
	if id, isApp := appIDFromSiteKey(s.key); isApp {
		oldTrusted, _ = a.trustedAnchor(oldPath)
		s.anchor = filepath.Dir(newPath)
		syncAppID = id
	} else if s.key == oldPath {
		s.key = newPath
		if !s.trusted {
			s.anchor = filepath.Dir(newPath)
		}
		if a.rt.cfg.SiteSlug(oldPath) == s.slug {
			a.rt.cfg.DropSiteSlug(oldPath)
			a.rt.cfg.RememberSiteSlug(newPath, s.slug)
			a.saveConfig("following moved app " + s.slug)
		}
	}
	urlStr := s.url(f.Rel())
	a.mu.Unlock()
	if syncAppID != "" {
		if oldTrusted != "" {
			s.sessions.RevokeTrustedRoot(oldTrusted)
		}
		a.syncAppSiteTrustedRoot(s, syncAppID)
	}
	return urlStr
}

func (a *app) isDeclaredTrustedPath(path string) bool {
	for _, tf := range a.rt.cfg.TrustedFolderList() {
		if session.SamePath(tf.Path, path) {
			return true
		}
	}
	return false
}

// noteAppStructureMove updates installed apps whose file or parent folder moved
// inside a served folder via dashboard/workspace actions, rebinding their
// watchers and notifying any open window.
func (a *app) noteAppStructureMove(fromPath, toPath string, isDir bool) {
	d := a.htmlFileApps
	if d == nil {
		return
	}
	fromAbs := canonicalPath(fromPath)
	toAbs := canonicalPath(toPath)
	for _, r := range d.store.List() {
		docAbs := canonicalPath(r.DocumentPath)
		var next string
		if isDir {
			if rel, err := filepath.Rel(fromAbs, docAbs); err == nil && rel != "." && !strings.HasPrefix(rel, "..") {
				next = canonicalPath(filepath.Join(toAbs, rel))
			}
		} else if docAbs == fromAbs {
			next = toAbs
		}
		if next == "" || next == docAbs || inTrash(next) || !isHTMLFile(next) {
			continue
		}
		a.followDocument(r, next)
	}
}
