package main

import (
	"encoding/json"
	"errors"
	"maps"
	"os"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/panphora/htmlclay/internal/platform"
	"github.com/panphora/htmlclay/internal/served"
	"github.com/panphora/htmlclay/internal/session"
)

// Save permission that outlives a quit. A tab holds its document's save token,
// and before this record a quit or crash ended every token, so a tab left open
// across a restart could no longer save. save-tokens.json mirrors the live
// session tables: an addition reaches disk within keptWriteDelay, a revocation
// at once, so a crash or a forced quit loses at most that half second. After a
// restart a site takes its kept tokens back on the first request or open that
// reaches it, through the checks the update handoff uses (restoreHandoffFiles):
// the slug still mapped, the trust status unchanged, the file still the same
// file. A site nobody returns to is never rebuilt, so no folder is held open
// for it (an open read root pins a folder on Windows).
//
// The update handoff (handoff.go) is unchanged and still restores eagerly on
// an update restart; both records hold the same tokens, so whichever restores
// first wins and the other accumulates onto the same registrations.
//
// A served folder's pages hold save tokens too (served.PageToken), and both
// records carry them per folder beside the sites, under the same age and size
// bounds. They come back when the folder is mounted again under the same id,
// name and path, except a page whose file is gone.

const (
	saveTokensFile   = "save-tokens.json"
	saveTokensSchema = 1
	// keptUnusedDays: a token no request carried for this many days is not
	// carried across a restart. With unsaved-edit reports a tab holding unsaved
	// work reports every minute, so only clean, idle tabs ever reach it.
	keptUnusedDays = 30
	// keptMaxFiles bounds the record, least recently used dropped first: a
	// script that opens hundreds of documents would otherwise make every save
	// rewrite a large file.
	keptMaxFiles   = 1000
	keptWriteDelay = 500 * time.Millisecond
	keptRetryDelay = 2 * time.Second
)

type savedTokens struct {
	Schema  int                `json:"schema"`
	Port    int                `json:"port"`
	Sites   []savedTokenSite   `json:"sites"`
	Folders []savedTokenFolder `json:"folders,omitempty"`
}

// savedTokenFolder is one served folder's page save tokens, under the folder's
// config id, served name and path when they were kept: a folder served under
// another name answers at an address no open tab is on.
type savedTokenFolder struct {
	ID    string           `json:"id"`
	Name  string           `json:"name"`
	Path  string           `json:"path"`
	Pages []savedPageToken `json:"pages"`
}

// savedPageToken is one served page's token: its slash-separated path under the
// folder, its earlier names newest first, and the UTC day a request last
// carried it, as 2006-01-02.
type savedPageToken struct {
	Path  string   `json:"path"`
	Token string   `json:"token"`
	Prev  []string `json:"prev,omitempty"`
	Used  string   `json:"used"`
}

// savedTokenSite is one site's kept save tokens and the read grants its pages
// were given. A grant lives as long as its site keeps a file, and Stop trusting
// or serving the folder ends it here as it does on a live site.
type savedTokenSite struct {
	Key             string            `json:"key"`
	Slug            string            `json:"slug"`
	Anchor          string            `json:"anchor"`
	Trusted         bool              `json:"trusted"`
	Files           []savedTokenEntry `json:"files"`
	GrantedRoots    []string          `json:"grantedRoots,omitempty"`
	GrantIdentities map[string]string `json:"grantIdentities,omitempty"`
}

type savedTokenEntry struct {
	updateHandoffEntry
	// Used is the UTC day a request last carried the token, as 2006-01-02.
	Used string `json:"used"`
}

func (e savedTokenSite) handoff() updateHandoffSite {
	h := updateHandoffSite{Key: e.Key, Slug: e.Slug, Anchor: e.Anchor, Trusted: e.Trusted,
		GrantedRoots: e.GrantedRoots, GrantIdentities: e.GrantIdentities}
	for _, f := range e.Files {
		h.Files = append(h.Files, f.updateHandoffEntry)
	}
	return h
}

func dayString(day int64) string { return time.Unix(day*86400, 0).UTC().Format(time.DateOnly) }

func parseDay(s string) (int64, bool) {
	t, err := time.Parse(time.DateOnly, s)
	if err != nil {
		return 0, false
	}
	return session.UnixDay(t), true
}

// freshFiles keeps the entries used within keptUnusedDays of today.
func freshFiles(files []savedTokenEntry, today int64) []savedTokenEntry {
	var kept []savedTokenEntry
	for _, f := range files {
		if day, ok := parseDay(f.Used); ok && today-day <= keptUnusedDays {
			kept = append(kept, f)
		}
	}
	return kept
}

// freshPages keeps the pages used within keptUnusedDays of today.
func freshPages(pages []savedPageToken, today int64) []savedPageToken {
	var kept []savedPageToken
	for _, p := range pages {
		if day, ok := parseDay(p.Used); ok && today-day <= keptUnusedDays {
			kept = append(kept, p)
		}
	}
	return kept
}

// servedFolderTokens is every mounted served folder's page tokens used within
// keptUnusedDays of today, for both records.
func (a *app) servedFolderTokens(today int64) []savedTokenFolder {
	if a.served == nil {
		return nil
	}
	a.servedMu.RLock()
	folders := make([]savedTokenFolder, 0, len(a.servedByName))
	for _, m := range a.servedByName {
		folders = append(folders, savedTokenFolder{ID: m.folder.ID, Name: m.folder.Name, Path: m.folder.Path})
	}
	a.servedMu.RUnlock()
	sort.Slice(folders, func(i, j int) bool { return folders[i].ID < folders[j].ID })
	var kept []savedTokenFolder
	for _, f := range folders {
		for _, p := range a.served.PageTokens(f.ID) {
			if today-p.Used <= keptUnusedDays {
				f.Pages = append(f.Pages, savedPageToken{Path: p.Rel, Token: p.Token, Prev: p.Prev, Used: dayString(p.Used)})
			}
		}
		if len(f.Pages) > 0 {
			kept = append(kept, f)
		}
	}
	return kept
}

// restoreFolderPages gives a mounted served folder back the page tokens an
// update handoff or the kept record carried, and answers how many came back.
// The folder must be served under the same id, name and path as when they were
// kept. from names the record in the log, as restoreHandoffSite's does.
func (a *app) restoreFolderPages(e savedTokenFolder, from string) int {
	if a.served == nil {
		return 0
	}
	a.servedMu.RLock()
	m := a.servedByName[e.Name]
	a.servedMu.RUnlock()
	if m == nil || m.folder.ID != e.ID || !session.SamePath(m.folder.Path, e.Path) {
		a.rt.logger.Printf("%s: %s is not served as %s now; skipping it", from, e.Path, e.Name)
		return 0
	}
	pages := make([]served.PageToken, 0, len(e.Pages))
	for _, p := range e.Pages {
		if day, ok := parseDay(p.Used); ok {
			pages = append(pages, served.PageToken{Rel: p.Path, Token: p.Token, Prev: p.Prev, Used: day})
		}
	}
	n := a.served.RestorePageTokens(e.ID, pages)
	a.rt.logger.Printf("%s: %d of %d page(s) restored for served folder %s", from, n, len(e.Pages), e.Path)
	return n
}

// keptFolderStillServed reports whether config still serves a dormant folder
// entry's folder under the same id, name and path.
func (a *app) keptFolderStillServed(e savedTokenFolder) bool {
	f, ok := a.rt.cfg.ServedFolderByID(e.ID)
	return ok && f.Serving && f.Name == e.Name && session.SamePath(f.Path, e.Path)
}

// restoreKeptFolder gives the served folder id back the page tokens kept at the
// last quit, once: startKeptTokens runs it for every folder startServed
// mounted, and mountServedHeld for a folder served later.
func (a *app) restoreKeptFolder(id string) {
	t := a.tokens.Load()
	if t == nil {
		return
	}
	t.mu.Lock()
	e, ok := t.keptFolders[id]
	delete(t.keptFolders, id)
	t.mu.Unlock()
	if !ok {
		return
	}
	a.restoreFolderPages(e, "Kept save permission")
	// Pages refused here leave the record now.
	a.keptTokensChanged(true)
}

// tokenStore owns save-tokens.json: the dormant entries a restart has not
// restored yet, and the one goroutine that writes the file.
type tokenStore struct {
	a    *app
	path string

	soon    chan struct{} // an addition: write after keptWriteDelay
	now     chan struct{} // a revocation: write at once
	stop    chan struct{}
	done    chan struct{}
	stopped sync.Once

	mu sync.Mutex
	// kept holds the entries loaded at startup that no request has restored
	// yet, by site key. Restoring takes an entry out; writing prunes the ones
	// config no longer maps.
	kept map[string]savedTokenSite
	// keptFolders holds the served folders' entries no mount has restored yet,
	// by folder id; writing prunes the ones config no longer serves.
	keptFolders map[string]savedTokenFolder
	// restoreMu makes two requests that reach one dormant ad-hoc address at
	// once build its site once.
	restoreMu sync.Mutex
}

// startKeptTokens loads the record at path and starts the writer that keeps it
// current. main calls it after the update handoff is restored and before held
// requests are released, so the first request to any site finds its kept
// tokens.
func (a *app) startKeptTokens(path string) {
	t := &tokenStore{
		a:           a,
		path:        path,
		soon:        make(chan struct{}, 1),
		now:         make(chan struct{}, 1),
		stop:        make(chan struct{}),
		done:        make(chan struct{}),
		kept:        map[string]savedTokenSite{},
		keptFolders: map[string]savedTokenFolder{},
	}
	t.load()
	a.tokens.Store(t)
	a.servedMu.RLock()
	mounted := make([]string, 0, len(a.servedByName))
	for _, m := range a.servedByName {
		mounted = append(mounted, m.folder.ID)
	}
	a.servedMu.RUnlock()
	for _, id := range mounted {
		a.restoreKeptFolder(id)
	}
	go t.run()
	// One write at once: it drops what load refused and records what the update
	// handoff restored.
	t.now <- struct{}{}
}

// keptTokensChanged is every site session manager's change hook. The manager
// calls it with its own lock held, so it only signals the writer: it never
// blocks and takes no lock.
func (a *app) keptTokensChanged(removed bool) {
	t := a.tokens.Load()
	if t == nil {
		return
	}
	ch := t.soon
	if removed {
		ch = t.now
	}
	select {
	case ch <- struct{}{}:
	default:
	}
}

func (t *tokenStore) load() {
	a := t.a
	data, err := os.ReadFile(t.path)
	if errors.Is(err, os.ErrNotExist) {
		return
	}
	if err != nil {
		a.rt.logger.Printf("Kept save permission: cannot read %s: %v", t.path, err)
		return
	}
	var rec savedTokens
	if err := json.Unmarshal(data, &rec); err != nil {
		a.rt.logger.Printf("Kept save permission: %s is not readable (%v); starting without it", t.path, err)
		return
	}
	if rec.Schema != saveTokensSchema {
		a.rt.logger.Printf("Kept save permission: schema %d is not supported; starting without it", rec.Schema)
		return
	}
	// Every origin is slug.localhost:port, so on another port no open tab can
	// reach any of these addresses.
	if rec.Port != a.rt.port {
		a.rt.logger.Printf("Kept save permission is for port %d and this process serves %d; dropping it", rec.Port, a.rt.port)
		return
	}
	// A site the update handoff already restored holds the same tokens, and the
	// handoff, written at the update, is the newer of the two.
	restored := map[string]bool{}
	a.mu.Lock()
	for _, s := range a.sites {
		if len(s.sessions.Snapshot().Registrations) > 0 {
			restored[s.key] = true
		}
	}
	a.mu.Unlock()
	today := session.UnixDay(time.Now())
	files := 0
	for _, e := range rec.Sites {
		if restored[e.Key] {
			continue
		}
		if e.Files = freshFiles(e.Files, today); len(e.Files) == 0 {
			continue
		}
		t.kept[e.Key] = e
		files += len(e.Files)
	}
	for _, f := range rec.Folders {
		// Requests are still held, so a folder that holds tokens already got
		// them from the update handoff, the newer record.
		if a.served != nil && len(a.served.PageTokens(f.ID)) > 0 {
			continue
		}
		if f.Pages = freshPages(f.Pages, today); len(f.Pages) == 0 {
			continue
		}
		t.keptFolders[f.ID] = f
		files += len(f.Pages)
	}
	if files > 0 {
		a.rt.logger.Printf("Kept save permission: %d file(s) in %d site(s) and %d served folder(s), restored on each site's first request and each folder's mount", files, len(t.kept), len(t.keptFolders))
	}
}

func (t *tokenStore) run() {
	defer close(t.done)
	var due <-chan time.Time
	for {
		select {
		case <-t.stop:
			return
		case <-t.soon:
			if due == nil {
				due = time.After(keptWriteDelay)
			}
			continue
		case <-t.now:
		case <-due:
		}
		due = nil
		if err := t.write(); err != nil {
			// On Windows a rename over a file an indexer or antivirus holds open
			// fails for a moment; the next attempt usually lands.
			t.a.rt.logger.Printf("Kept save permission: could not write %s, trying again: %v", t.path, err)
			due = time.After(keptRetryDelay)
		}
	}
}

func (t *tokenStore) write() error {
	t.a.mu.Lock()
	sites := append([]*site(nil), t.a.sites...)
	t.a.mu.Unlock()
	return t.writeSites(sites)
}

// halt stops the writer and waits for a write in progress. Safe to call twice
// and on a nil store.
func (t *tokenStore) halt() {
	if t == nil {
		return
	}
	t.stopped.Do(func() { close(t.stop) })
	<-t.done
}

// finish stops the writer and writes the record one last time from the sites
// shutdown captured, before shutdown revokes them, so the closing RevokeAll
// cannot erase what the next launch should bring back.
func (t *tokenStore) finish(sites []*site) {
	if t == nil {
		return
	}
	t.halt()
	if err := t.writeSites(sites); err != nil {
		t.a.rt.logger.Printf("Kept save permission: could not write %s at quit: %v", t.path, err)
	}
}

// writeSites writes every live registration and grant of sites, and every
// dormant entry config still maps, within the age and size bounds.
func (t *tokenStore) writeSites(sites []*site) error {
	a := t.a
	today := session.UnixDay(time.Now())

	// The site fields are written under a.mu (adoptLocked), so read them there.
	entries := make([]savedTokenSite, len(sites))
	a.mu.Lock()
	for i, s := range sites {
		entries[i] = savedTokenSite{Key: s.key, Slug: s.slug, Anchor: s.anchor, Trusted: s.trusted}
	}
	a.mu.Unlock()

	rec := savedTokens{Schema: saveTokensSchema, Port: a.rt.port, Sites: []savedTokenSite{}}
	live := map[string]bool{}
	for i, s := range sites {
		// A closed site's manager is revoked and returns nothing.
		snap := s.sessions.Snapshot()
		entry := entries[i]
		for _, r := range snap.Registrations {
			if today-r.Used > keptUnusedDays {
				continue
			}
			entry.Files = append(entry.Files, savedTokenEntry{
				updateHandoffEntry: updateHandoffEntry{Path: r.Path, Via: r.Via, Token: r.Token, Identity: platform.DirIdentity(r.Path)},
				Used:               dayString(r.Used),
			})
		}
		if len(entry.Files) == 0 {
			continue
		}
		if len(snap.GrantedRoots) > 0 {
			entry.GrantedRoots = snap.GrantedRoots
			entry.GrantIdentities = map[string]string{}
			for _, root := range snap.GrantedRoots {
				entry.GrantIdentities[root] = platform.DirIdentity(root)
			}
		}
		live[entry.Key] = true
		rec.Sites = append(rec.Sites, entry)
	}

	// The mapping check reads the disk, so it runs on a copy with t.mu released:
	// Stop trusting takes t.mu while holding a.mu (forgetKeptGrants), and must
	// never wait on a slow folder. An entry it changes meanwhile signals another
	// write, so this one may carry the old copy.
	t.mu.Lock()
	dormant := make(map[string]savedTokenSite, len(t.kept))
	maps.Copy(dormant, t.kept)
	t.mu.Unlock()
	var gone []string
	for key, e := range dormant {
		// Dormant entries keep the identity they were written with: reading it
		// again from disk would bless a file replaced while the app was down.
		e.Files = freshFiles(e.Files, today)
		if live[key] || len(e.Files) == 0 || !a.keptSiteStillMapped(e) {
			gone = append(gone, key)
			continue
		}
		rec.Sites = append(rec.Sites, e)
	}
	t.mu.Lock()
	for _, key := range gone {
		delete(t.kept, key)
	}
	for key, e := range t.kept {
		e.Files = freshFiles(e.Files, today)
		t.kept[key] = e
	}
	dormantFolders := maps.Clone(t.keptFolders)
	t.mu.Unlock()

	rec.Folders = a.servedFolderTokens(today)
	var goneFolders []string
	for id, e := range dormantFolders {
		e.Pages = freshPages(e.Pages, today)
		if len(e.Pages) == 0 || !a.keptFolderStillServed(e) {
			goneFolders = append(goneFolders, id)
			continue
		}
		rec.Folders = append(rec.Folders, e)
	}
	t.mu.Lock()
	for _, id := range goneFolders {
		delete(t.keptFolders, id)
	}
	t.mu.Unlock()

	rec.Sites, rec.Folders = capKeptFiles(rec.Sites, rec.Folders, keptMaxFiles)
	data, err := json.Marshal(rec)
	if err != nil {
		return err
	}
	return writePrivateFile(t.path, data)
}

// capKeptFiles keeps the max most recently used files across every site and
// served folder and drops a site or folder left with none.
func capKeptFiles(sites []savedTokenSite, folders []savedTokenFolder, max int) ([]savedTokenSite, []savedTokenFolder) {
	type ref struct {
		folder     bool
		owner, row int
		used       string
	}
	var all []ref
	for i, s := range sites {
		for j, f := range s.Files {
			all = append(all, ref{false, i, j, f.Used})
		}
	}
	for i, d := range folders {
		for j, p := range d.Pages {
			all = append(all, ref{true, i, j, p.Used})
		}
	}
	if len(all) <= max {
		return sites, folders
	}
	// The dates are 2006-01-02, so they sort as strings.
	sort.SliceStable(all, func(x, y int) bool { return all[x].used > all[y].used })
	keep := map[ref]bool{}
	for _, r := range all[:max] {
		keep[r] = true
	}
	var outSites []savedTokenSite
	for i, s := range sites {
		var files []savedTokenEntry
		for j, f := range s.Files {
			if keep[ref{false, i, j, f.Used}] {
				files = append(files, f)
			}
		}
		if len(files) > 0 {
			s.Files = files
			outSites = append(outSites, s)
		}
	}
	var outFolders []savedTokenFolder
	for i, d := range folders {
		var pages []savedPageToken
		for j, p := range d.Pages {
			if keep[ref{true, i, j, p.Used}] {
				pages = append(pages, p)
			}
		}
		if len(pages) > 0 {
			d.Pages = pages
			outFolders = append(outFolders, d)
		}
	}
	return outSites, outFolders
}

// keptSiteStillMapped reports whether config still maps a dormant entry's
// folder the way it did when the token was kept: the same slug for the same
// key, trusted or not as before, and not served. Anything else ended that
// permission while the site was dormant, the same as it would have live.
func (a *app) keptSiteStillMapped(e savedTokenSite) bool {
	if appID, ok := appIDFromSiteKey(e.Key); ok {
		rec, exists := a.appRecordByID(appID)
		if !exists || !strings.EqualFold(rec.Address, e.Slug) {
			return false
		}
		if owner, err := a.ResolveDocument(rec.DocumentPath); err == nil && owner.Kind == OwnerServed {
			return false
		}
		return true
	}
	if e.Key != e.Anchor {
		if rec, ok := a.installedAppAtPath(e.Key); ok && strings.EqualFold(rec.Address, e.Slug) {
			if owner, err := a.ResolveDocument(rec.DocumentPath); err == nil && owner.Kind == OwnerServed {
				return false
			}
			return true
		}
	}
	if a.rt.cfg.SiteSlug(e.Key) != e.Slug {
		return false
	}
	if f, ok := a.rt.cfg.ServedFolderForPath(e.Anchor); ok && f.Serving {
		return false
	}
	// An ad-hoc folder trusted since keeps its address (adoptLocked), so its
	// entry still belongs to it; a folder around it trusted since does not.
	anchor, inTrusted := a.trustedAnchor(e.Anchor)
	if e.Trusted {
		return inTrusted && anchor == e.Anchor
	}
	return !inTrusted || anchor == e.Anchor
}

// forgetKeptGrants takes folder's read grant out of every dormant entry, as
// closeSitesLocked takes it from every live site, so a grant Stop trusting
// ended cannot come back when its site's first request restores the entry.
// Caller holds a.mu; t.mu is only ever taken after it.
func (t *tokenStore) forgetKeptGrants(folder string) {
	if t == nil {
		return
	}
	same := func(_, root string) bool { return session.SamePath(root, folder) }
	t.forgetKeptGrantsWhere(same)
}

// forgetKeptGrant takes the one dormant grant whose read access id is id out
// of the record (readAccess.remove), and reports whether there was one.
func (t *tokenStore) forgetKeptGrant(id string) bool {
	if t == nil {
		return false
	}
	return t.forgetKeptGrantsWhere(func(key, root string) bool { return readAccessID(key, root) == id })
}

func (t *tokenStore) forgetKeptGrantsWhere(drop func(key, root string) bool) bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	forgot := false
	for key, e := range t.kept {
		if !slices.ContainsFunc(e.GrantedRoots, func(root string) bool { return drop(key, root) }) {
			continue
		}
		// New slices and maps, never edits in place: a write in progress may be
		// encoding the old ones.
		var roots []string
		ids := map[string]string{}
		for _, root := range e.GrantedRoots {
			if !drop(key, root) {
				roots = append(roots, root)
				ids[root] = e.GrantIdentities[root]
			}
		}
		e.GrantedRoots, e.GrantIdentities = roots, ids
		t.kept[key] = e
		forgot = true
	}
	if forgot {
		t.a.keptTokensChanged(true)
	}
	return forgot
}

// keptSlugFor names the dormant ad-hoc address whose folder holds absPath, the
// most specific one, or "" when there is none.
func (t *tokenStore) keptSlugFor(absPath string) string {
	if t == nil {
		return ""
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	anchor, slug := "", ""
	for _, e := range t.kept {
		if e.Trusted {
			continue
		}
		if _, isApp := appIDFromSiteKey(e.Key); isApp {
			continue
		}
		if e.Key != e.Anchor {
			if session.SamePath(e.Key, absPath) {
				return e.Slug
			}
			continue
		}
		if session.EqualOrUnder(absPath, e.Anchor) && len(e.Anchor) > len(anchor) {
			anchor, slug = e.Anchor, e.Slug
		}
	}
	return slug
}

// takeKept removes and returns the dormant entry for key, if there is one.
func (t *tokenStore) takeKept(key string) (savedTokenSite, bool) {
	t.mu.Lock()
	defer t.mu.Unlock()
	e, ok := t.kept[key]
	if ok {
		delete(t.kept, key)
	}
	return e, ok
}

// restoreKept gives a site back the kept tokens its tabs held before the last
// quit. The site's arm runs it once, on the first request or open that reaches
// the site, never under a.mu: restoring re-attaches helpers.
func (a *app) restoreKept(s *site) {
	t := a.tokens.Load()
	if t == nil {
		return
	}
	e, ok := t.takeKept(s.key)
	if !ok {
		return
	}
	a.mu.Lock()
	slug, trusted := s.slug, s.trusted
	a.mu.Unlock()
	if e.Slug != slug || (e.Trusted && !trusted) {
		a.rt.logger.Printf("Kept save permission for %s no longer matches its site; dropping it", e.Anchor)
		a.keptTokensChanged(true)
		return
	}
	h := e.handoff()
	h.Trusted = trusted
	n := a.restoreHandoffFiles(s, h, "Kept save permission")
	restoreUsedDays(s, e)
	a.rt.logger.Printf("Kept save permission: %d of %d file(s) restored for %s", n, len(e.Files), e.Anchor)
	// Files refused here leave the record now.
	a.keptTokensChanged(true)
}

// restoreKeptSlug rebuilds a dormant ad-hoc site when a request reaches its
// address and no site answers there yet, and returns it, or nil when there is
// nothing to restore. A trusted folder's site is built at startup, so only
// ad-hoc addresses reach here.
func (a *app) restoreKeptSlug(slug string) *site {
	t := a.tokens.Load()
	if t == nil {
		return nil
	}
	t.restoreMu.Lock()
	defer t.restoreMu.Unlock()
	a.hostMu.RLock()
	s := a.bySlug[slug]
	a.hostMu.RUnlock()
	if s != nil {
		// Another request rebuilt it while this one waited.
		return s
	}
	t.mu.Lock()
	var e savedTokenSite
	found := false
	for key, k := range t.kept {
		if k.Slug == slug && !k.Trusted {
			e, found = k, true
			delete(t.kept, key)
			break
		}
	}
	t.mu.Unlock()
	if !found {
		return nil
	}
	s, _ = a.restoreHandoffSite(e.handoff(), "Kept save permission")
	a.keptTokensChanged(true)
	if s == nil {
		return nil
	}
	restoreUsedDays(s, e)
	return s
}

// restoreUsedDays puts back each restored file's last-used day, so a restore
// does not count as a use and an idle tab still expires on time.
func restoreUsedDays(s *site, e savedTokenSite) {
	for _, f := range e.Files {
		day, ok := parseDay(f.Used)
		if !ok {
			continue
		}
		if live, found := s.sessions.LookupByPath(f.Path); found && live.Token == f.Token {
			live.SetUsedDay(day)
		}
	}
}
