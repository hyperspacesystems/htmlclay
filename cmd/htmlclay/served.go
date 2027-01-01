package main

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/panphora/htmlclay/internal/appcore"
	"github.com/panphora/htmlclay/internal/config"
	"github.com/panphora/htmlclay/internal/dashboard"
	"github.com/panphora/htmlclay/internal/folderlock"
	"github.com/panphora/htmlclay/internal/htmlfileapps"
	"github.com/panphora/htmlclay/internal/mirror"
	"github.com/panphora/htmlclay/internal/pathrel"
	"github.com/panphora/htmlclay/internal/platform"
	"github.com/panphora/htmlclay/internal/recents"
	"github.com/panphora/htmlclay/internal/served"
	"github.com/panphora/htmlclay/internal/served/assets"
	"github.com/panphora/htmlclay/internal/server"
	"github.com/panphora/htmlclay/internal/tailwind"
	"github.com/panphora/htmlclay/internal/tier"
	"github.com/panphora/htmlclay/internal/trust"
)

// servedMount is one served folder mounted on the app's port.
type servedMount struct {
	folder  config.ServedFolder
	host    string // <name>.htmlclay.localhost:<port>
	handler http.Handler
	ctx     context.Context
	cancel  context.CancelFunc
	// lock is held for as long as the folder is served: it is what keeps another
	// Hyperclay Desktop process from writing the same files.
	lock *folderlock.Lock
}

func servedHostName(name string, port int) string {
	return name + "." + appcore.ServedParent + ":" + strconv.Itoa(port)
}

// servedAddress is a served folder's address with no trailing slash, the one
// place it is built so the tray, the command line and the site hook agree.
func (a *app) servedAddress(f config.ServedFolder) string {
	return "http://" + servedHostName(f.Name, a.rt.port)
}

// newServedHost builds the host that owns every served folder's handler. The
// profile name is the one new versions are authored under, as --person-name is
// for a site.
func (a *app) newServedHost() *served.Host {
	person := ""
	if p := a.rt.cfg.ProfileState(); p.Enabled {
		person = p.Name
	}
	return served.NewHost(served.Options{
		Assets:          assets.ProductFS(),
		CompileTailwind: a.compileServedTailwind,
		PersonName:      person,
		Service:         a.service.enabled(),
		Dashboard:       a.dashboardOrigin(),
		WorkspaceEntry:  a.workspaceEntry,
		OnPageLoad:      a.noteServedPageLoad,
		OnUnsavedReport: a.noteUnsavedReport,
		OnStructure:     a.noteServedStructure,
		OnCreate:        a.noteServedCreate,
		OnCopy:          a.noteServedCopy,
		Stranger:        a.strangerAtFolder,
		OnStranger:      a.strangerOpened,
		OfflineBoot:     a.offlineBoot,
		OnRetire:        a.noteServedRetire,
		InternalDir:     a.rt.configDir,
		HeldCopy:        a.heldCopyFor,
		OnBeforeWrite:   a.noteBeforeOwnWrite,
		OnExternalWrite: a.documentOutsideEdited,
		OnPageTokens:    a.keptTokensChanged,
		Logf:            a.rt.logger.Printf,
		HTMLFileApp: func(absPath string, inApp bool) string {
			switch a.htmlFileAppOffer(absPath, inApp) {
			case server.AppOfferInstall:
				return "install"
			case server.AppOfferInstallService:
				return "install-service"
			case server.AppOfferOpen:
				return "open"
			}
			return ""
		},
		OpenPath:       a.openForPage,
		PageCall:       a.pageCall,
		PageEvents:     a.pageEvents,
		AgentOffered:   a.agentOffered,
		AgentSend:      a.agentSend,
		ServiceCall:    a.serviceCall,
		ServiceEvents:  a.serviceEvents,
		InstallApp:     a.servedAppAction(a.installHTMLFileApp),
		OpenApp:        a.servedAppAction(a.openHTMLFileApp),
		NewDocument:    a.servedNewDocument,
		AppServed:      a.appServed,
		DocumentPolicy: a.documentPolicy,
		AppScripts:     a.projectAppScripts,
		AppID:          a.installedAppID,
		KeptApart:      a.keptApartApps,
	})
}

// keptApartApps lists the documents in the served folder rootID names that are HTML file apps
// installed from somewhere else, by their path inside the folder, the path AppLens serves them
// at, and every path such an app left there by a move or an uninstall while Hyperclay Desktop runs. Such
// an app may load only its own uploads, so it hears about changes to nothing else.
func (a *app) keptApartApps(rootID string) []string {
	if a.htmlFileApps == nil || a.htmlFileApps.store == nil {
		return nil
	}
	a.htmlFileApps.keptApartMu.Lock()
	rels := append([]string(nil), a.htmlFileApps.keptApartLeft[rootID]...)
	a.htmlFileApps.keptApartMu.Unlock()
	for _, rec := range a.htmlFileApps.store.List() {
		if rec.Owner == htmlfileapps.OwnerYours {
			continue
		}
		owner, err := a.ResolveDocument(canonicalPath(rec.DocumentPath))
		if err == nil && owner.Kind == OwnerServed && owner.FolderID == rootID {
			rels = append(rels, owner.RelativePath)
		}
	}
	return rels
}

// keepApartAfter remembers the served path an app from somewhere else leaves by a move or an
// uninstall. A tab open on it keeps its stream and still runs the app's code, so the path stays
// kept apart until Hyperclay Desktop quits; after a restart the app's lens refuses a stream there.
func (a *app) keepApartAfter(r htmlfileapps.Record, docPath string) {
	d := a.htmlFileApps
	if d == nil || r.Owner == htmlfileapps.OwnerYours || docPath == "" {
		return
	}
	owner, err := a.ResolveDocument(canonicalPath(docPath))
	if err != nil || owner.Kind != OwnerServed {
		return
	}
	d.keptApartMu.Lock()
	defer d.keptApartMu.Unlock()
	if d.keptApartLeft == nil {
		d.keptApartLeft = map[string][]string{}
	}
	d.keptApartLeft[owner.FolderID] = append(d.keptApartLeft[owner.FolderID], owner.RelativePath)
}

// noteServedPageLoad records a served document that answered a top-level page
// load, so a document opened in the browser is on the list after its tab closes.
func (a *app) noteServedPageLoad(rootID, rel string) {
	folder, ok := a.rt.cfg.ServedFolderByID(rootID)
	if !ok {
		return
	}
	a.noteOpen(filepath.Join(folder.Path, filepath.FromSlash(rel)), recents.HowServed, false)
}

// noteServedStructure makes a recent-documents row follow a document or folder
// renamed inside a served folder, so the row still names it where it is.
func (a *app) noteServedStructure(rootID, from, to string, isDir bool) {
	folder, ok := a.rt.cfg.ServedFolderByID(rootID)
	if !ok {
		return
	}
	store := a.recentsStore()
	fromPath := filepath.Join(folder.Path, filepath.FromSlash(from))
	if a.served != nil {
		if core, ok := a.served.Wire(rootID); ok {
			if isDir {
				core.ForgetUnder(fromPath)
			} else {
				core.Forget(fromPath)
			}
		}
	}
	toPath := filepath.Join(folder.Path, filepath.FromSlash(to))
	if store != nil {
		if err := store.Rebind(fromPath, toPath); err != nil {
			a.rt.logger.Printf("Could not follow the rename of %s to %s: %v", fromPath, toPath, err)
		}
	}
	// Moving a download keeps it a download, which the mark on disk carries;
	// the records a tier keeps for the file follow it too.
	if tiers := a.tierStore(); tiers != nil {
		if err := tiers.Rebind(fromPath, toPath); err != nil {
			a.rt.logger.Printf("Could not move the trust records of %s to %s: %v", fromPath, toPath, err)
		}
	}
	// A page's answer about running commands follows Hyperclay Desktop's own rename.
	oldPage := filepath.Join(canonicalPath(filepath.Dir(fromPath)), filepath.Base(fromPath))
	if err := a.pageCommands().rebind(oldPage, canonicalPath(toPath)); err != nil {
		a.rt.logger.Printf("Could not move the command answers of %s to %s: %v", fromPath, toPath, err)
	} else {
		a.changed()
	}
	if err := a.sessionBindings().Rebind(oldPage, canonicalPath(toPath)); err != nil {
		a.rt.logger.Printf("Could not move the session link of %s to %s: %v", fromPath, toPath, err)
	}
	a.noteAppStructureMove(fromPath, toPath, isDir)
}

// noteServedCopy records that a duplicate at to is a copy of from: it carries
// the download mark when the source did, and with it the first sight that keeps
// a stranger a stranger.
func (a *app) noteServedCopy(rootID, from, to string) {
	folder, ok := a.rt.cfg.ServedFolderByID(rootID)
	if !ok {
		return
	}
	tiers := a.tierStore()
	if tiers == nil {
		return
	}
	fromPath := filepath.Join(folder.Path, filepath.FromSlash(from))
	toPath := filepath.Join(folder.Path, filepath.FromSlash(to))
	if err := tiers.NoteCopy(fromPath, toPath); err != nil {
		a.rt.logger.Printf("Could not record the copy of %s at %s: %v", fromPath, toPath, err)
	}
}

// noteServedCreate records a document the workspace created in a served folder
// as the person's own, so it opens without the Unknown warning and can attach
// its sibling files.
func (a *app) noteServedCreate(rootID, rel string) {
	folder, ok := a.rt.cfg.ServedFolderByID(rootID)
	if !ok {
		return
	}
	path := filepath.Join(folder.Path, filepath.FromSlash(rel))
	if err := a.recordMadeDocument(path, tier.HowCreated); err != nil {
		a.rt.logger.Printf("Could not record %s as yours: %v", path, err)
	}
}

// noteServedRetire forgets what the wire held for a document or folder a trash
// step removed, so a new document at the old name starts with nothing.
func (a *app) noteServedRetire(rootID, name string, isDir bool) {
	folder, ok := a.rt.cfg.ServedFolderByID(rootID)
	if !ok || a.served == nil {
		return
	}
	core, ok := a.served.Wire(rootID)
	if !ok {
		return
	}
	p := filepath.Join(folder.Path, filepath.FromSlash(name))
	if isDir {
		core.ForgetUnder(p)
	} else {
		core.Forget(p)
	}
}

// workspaceEntry answers the address that opens a served folder in the
// workspace, or "" while there is no workspace. A stopped live-room service does
// not close it: the app lists a folder itself, so the folder still browses.
func (a *app) workspaceEntry(folderID string) string {
	if a.dashboard == nil {
		return ""
	}
	entry, err := a.dashboard.EntryURL("/roots/" + url.PathEscape(folderID) + "/files")
	if err != nil {
		return ""
	}
	return entry
}

// dashboardOrigin is the workspace's origin on the app's port.
func (a *app) dashboardOrigin() string {
	return fmt.Sprintf("http://%s:%d", appcore.DashboardHost, a.rt.port)
}

// compileServedTailwind is the host's Tailwind seam: the same compiler and
// internal directory a site uses, with a budget of its own.
func (a *app) compileServedTailwind(html string) (string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	css, err := tailwind.CompileDocument(ctx, filepath.Join(a.rt.configDir, "tailwind", "bin"), []byte(html))
	if err != nil {
		return "", err
	}
	return string(css), nil
}

// OwnerKind is which host writes a document.
type OwnerKind int

const (
	OwnerLoose OwnerKind = iota
	OwnerTrusted
	OwnerServed
)

// Owner is the one host that writes a document, and where a person reaches it.
type Owner struct {
	Kind         OwnerKind
	FolderID     string // served folder id, for OwnerServed
	FolderPath   string // the served or trusted folder, empty for a loose file
	RelativePath string // slash-separated path inside FolderPath
	PublicOrigin string // http://<name>.htmlclay.localhost:<port>, for OwnerServed
}

// URL is where a person reaches the document this Owner describes. Only a served
// document has one; a site's address is its own business.
func (o Owner) URL() string {
	if o.Kind != OwnerServed {
		return ""
	}
	return fileURL(strings.TrimPrefix(o.PublicOrigin, "http://"), o.RelativePath)
}

// ResolveDocument answers which host owns absPath. A path inside a folder that is
// being served (Serving true) is OwnerServed, compared with pathrel.SameOrBelow so a
// symlink or another letter case reaches the same answer. Otherwise a path under a
// live trusted folder is OwnerTrusted (a.trustedAnchor), else OwnerLoose.
//
// It never takes a.mu: registration asks this question while holding it (see
// buildSite's served-owner hook), so it reads only the config fact and the
// filesystem. a.trustedAnchor takes no app lock either, for the same reason.
func (a *app) ResolveDocument(absPath string) (Owner, error) {
	abs, err := filepath.Abs(absPath)
	if err != nil {
		return Owner{}, err
	}
	resolved, err := resolveSymlinks(abs)
	if err != nil {
		// The file does not exist yet, which is not a reason to answer wrongly:
		// resolve the symlinks that are already on disk and keep the rest.
		if resolved, err = pathrel.RealPath(abs); err != nil {
			return Owner{}, err
		}
	}

	for _, f := range a.rt.cfg.ServedFolderList() {
		if !f.Serving || !pathrel.SameOrBelow(resolved, f.Path) {
			continue
		}
		rel, _ := relativeWithin(resolved, f.Path)
		return Owner{
			Kind:         OwnerServed,
			FolderID:     f.ID,
			FolderPath:   f.Path,
			RelativePath: filepath.ToSlash(rel),
			PublicOrigin: a.servedAddress(f),
		}, nil
	}

	if folder, ok := a.trustedAnchor(resolved); ok {
		rel, ok := relativeWithin(resolved, folder)
		if !ok {
			return Owner{}, fmt.Errorf("could not name %s under %s", resolved, folder)
		}
		return Owner{Kind: OwnerTrusted, FolderPath: folder, RelativePath: filepath.ToSlash(rel)}, nil
	}

	return Owner{Kind: OwnerLoose}, nil
}

// relativeWithin names path relative to dir. A plain lexical answer is enough
// whenever the two share a spelling; when they are the same folder spelled
// differently, as on a case-insensitive volume or through a link, the ancestor
// that is the same directory is found by identity instead.
func relativeWithin(path, dir string) (string, bool) {
	if rel, err := filepath.Rel(dir, path); err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return rel, true
	}
	dirInfo, err := os.Stat(dir)
	if err != nil {
		return "", false
	}
	for current := path; ; current = filepath.Dir(current) {
		if info, err := os.Stat(current); err == nil && os.SameFile(info, dirInfo) {
			rel, err := filepath.Rel(current, path)
			if err != nil {
				return "", false
			}
			return rel, true
		}
		if filepath.Dir(current) == current {
			return "", false
		}
	}
}

// startServed mounts every folder the config says is being served. A folder
// that is missing, is not a directory, or no longer matches its identity pin
// keeps its config entry but gets no mount, exactly as startSites treats a dead
// trusted folder.
func (a *app) startServed() {
	a.served = a.newServedHost()
	a.served.SetSyncSink(a.takeSyncReport)
	a.served.SetAgentRemote(served.AgentRemoteSinks{Wanted: a.remoteWanted, Deliver: a.deliverRemoteSend, Passkeys: a.listRemotePasskeys})
	board, err := dashboard.New(dashboard.Options{
		Host: fmt.Sprintf("%s:%d", appcore.DashboardHost, a.rt.port), ProductName: "Hyperclay Desktop", API: a.dashboardAPI(a.served.DashboardAPI()),
		Detour:    fmt.Sprintf("%s:%d", oldDashboardHost, a.rt.port),
		CleanMark: a.rt.cfg.CleanMark(),
	})
	if err != nil {
		a.rt.logger.Printf("The workspace is unavailable: %v", err)
	}
	a.dashboard = board
	// The control listener answers the service, so it is up before the first
	// folder mounts: mounting is what asks the service to start.
	a.service.startControl()
	for _, f := range a.rt.cfg.ServedFolderList() {
		if !f.Serving {
			continue
		}
		if info, err := os.Stat(f.Path); err != nil || !info.IsDir() {
			a.rt.logger.Printf("Served folder %s is missing; its address answers with a recovery page", f.Path)
			continue
		}
		if !trust.IdentityOK(f.Path, f.Identity, a.rt.home) {
			a.rt.logger.Printf("Served folder %s failed its identity check; its address answers with a recovery page", f.Path)
			continue
		}
		if err := a.mountServed(f); err != nil {
			if errors.Is(err, folderlock.ErrHeld) {
				a.rt.logger.Printf("Served folder %s is served by another Hyperclay Desktop process; it is not served here", f.Path)
				continue
			}
			a.rt.logger.Printf("Could not serve folder %s: %v", f.Path, err)
			continue
		}
		a.rt.logger.Printf("Serving folder %s at %s", f.Path, a.servedAddress(f))
	}
	for _, tf := range a.rt.cfg.TrustedFolderList() {
		if info, err := os.Stat(tf.Path); err != nil || !info.IsDir() || !trust.IdentityOK(tf.Path, tf.Identity, a.rt.home) {
			continue
		}
		a.serveTrustedFolder(tf.Path)
	}
	a.served.Start()
	a.service.want()
}

// serveTrustedFolder serves a trusted folder at its own address, because a folder in
// Hyperclay Desktop is trusted and served together (David, 2026-11-30). It runs after
// every trust and, at launch, for each trusted folder trusted before this. A
// folder the serve rules refuse (the home folder or one outside it, a protected
// folder, one around another trusted folder, one Hyperclay Local still holds
// or another Hyperclay Desktop serves) stays trusted only, and the log says why. A folder
// inside a trusted folder is served only when a person asks for it, because its
// documents answer at the outer folder's address until then.
func (a *app) serveTrustedFolder(path string) {
	if a.served == nil {
		return
	}
	if entry, ok := a.rt.cfg.ServedFolderForPath(path); ok && entry.Serving {
		return
	}
	for _, tf := range a.rt.cfg.TrustedFolderList() {
		if tf.Path != path && pathrel.SameOrBelow(path, tf.Path) {
			a.rt.logger.Printf("Trusted folder %s stays at the address of %s until it is served", path, tf.Path)
			return
		}
	}
	entry, refusal, err := a.serveFolderNamed(path, "")
	switch {
	case err != nil:
		a.rt.logger.Printf("Could not serve trusted folder %s: %v", path, err)
	case refusal != nil:
		a.rt.logger.Printf("Trusted folder %s stays unserved: %s", path, refusal.Code)
	default:
		a.rt.logger.Printf("Serving trusted folder %s at %s", path, a.servedAddress(entry))
	}
}

// mountServed takes the folder's lock, then adds its handler to the host and
// records the mount the router looks up. The config entry must already exist.
func (a *app) mountServed(f config.ServedFolder) error {
	lock, err := a.servedFolderLock(f.Path)
	if err != nil {
		return err
	}
	if err := a.mountServedHeld(f, lock); err != nil {
		lock.Release()
		return err
	}
	return nil
}

// servedFolderLock is the one place a served folder's lock is taken. An error
// leaves nothing locked, and ErrHeld means another process is serving the folder.
func (a *app) servedFolderLock(folder string) (*folderlock.Lock, error) {
	return folderlock.Acquire(a.rt.folderLockDir, folder)
}

// mountServedHeld adds one folder's handler to the host and records the mount,
// with the lock the caller already holds. On error the caller still owns the lock.
func (a *app) mountServedHeld(f config.ServedFolder, lock *folderlock.Lock) error {
	host := servedHostName(f.Name, a.rt.port)
	handler, err := a.served.AddRoot(served.RootSpec{
		ID:         f.ID,
		Path:       f.Path,
		PublicHost: host,
		WirePolicy: servedWirePolicy{a},
		WireError:  server.WriteError,
		WireLogger: a.rt.logger,
	})
	if err != nil {
		return err
	}
	ctx, cancel := context.WithCancel(context.Background())
	mount := &servedMount{
		folder:  f,
		host:    host,
		handler: handler,
		ctx:     ctx,
		cancel:  cancel,
		lock:    lock,
	}
	a.servedMu.Lock()
	if a.servedByName == nil {
		a.servedByName = make(map[string]*servedMount)
	}
	a.servedByName[f.Name] = mount
	a.servedMu.Unlock()
	a.service.addRoot(mount)
	a.service.want()
	a.restoreKeptFolder(f.ID)
	return nil
}

// servedPath is the folder serving works with: absolute, with symlinks resolved,
// and the name it is served under, which is DefaultServedName of its base name when
// none was asked for.
func (a *app) servedPath(path, name string) (string, string, error) {
	abs, err := filepath.Abs(path)
	if err != nil {
		return "", "", err
	}
	if name == "" {
		name = appcore.DefaultServedName(filepath.Base(abs), a.rt.cfg.ServedNameAvailable)
	}
	resolved, err := resolveSymlinks(abs)
	if err != nil {
		resolved = abs
	}
	return resolved, name, nil
}

// serveFacts gathers what the serve rules read for resolved under name, and answers
// the first rule it breaks. It writes nothing and takes no lock, so serveFolder
// serves from it and checkServe previews from it.
func (a *app) serveFacts(resolved, name string) (appcore.ServeFacts, *appcore.Refusal) {
	localRoots := []string{}
	for _, root := range wireLocalRoots(wireLocalRootsPath()) {
		localRoots = append(localRoots, root.Path)
	}

	facts := appcore.GatherServeFacts(appcore.ServeInputs{
		Path:          resolved,
		Name:          name,
		Home:          a.rt.home,
		Protected:     []string{a.rt.configDir},
		Served:        a.rt.cfg.ServedFolderList(),
		Trusted:       a.rt.cfg.TrustedFolderList(),
		LocalServed:   localRoots,
		NameAvailable: a.rt.cfg.ServedNameAvailable,
		OwnSyncRoots:  a.ownSyncRoots(),
	})
	return facts, appcore.CheckServe(facts)
}

// serveFactsFor is serveFacts for a folder that is already served as entry, at path (its
// own, or the one Find it would move it to): the entry is left out of the folders path may
// not overlap, and its name stays its own.
func (a *app) serveFactsFor(path string, entry config.ServedFolder) (appcore.ServeFacts, *appcore.Refusal) {
	served := []config.ServedFolder{}
	for _, f := range a.rt.cfg.ServedFolderList() {
		if f.ID != entry.ID {
			served = append(served, f)
		}
	}
	trusted := []config.TrustedFolder{}
	for _, f := range a.rt.cfg.TrustedFolderList() {
		if f.ID != entry.ID {
			trusted = append(trusted, f)
		}
	}
	localRoots := []string{}
	for _, root := range wireLocalRoots(wireLocalRootsPath()) {
		localRoots = append(localRoots, root.Path)
	}

	facts := appcore.GatherServeFacts(appcore.ServeInputs{
		Path:      path,
		Name:      entry.Name,
		Home:      a.rt.home,
		Protected: []string{a.rt.configDir},
		Served:    served,
		Trusted:   trusted,
		// A folder this app syncs carries this app's own marker.
		OwnSyncRoots: a.ownSyncRoots(),
		NameAvailable: func(name string) error {
			if name == entry.Name {
				return nil
			}
			return a.rt.cfg.ServedNameAvailable(name)
		},
		LocalServed: localRoots,
	})
	return facts, appcore.CheckServe(facts)
}

// checkServe answers what serving path under name would do, without serving it: the
// entry it would create, and the first rule that refuses it. Nothing is written and
// no lock is taken, so a sheet can show the address before the person confirms.
func (a *app) checkServe(path, name string) (config.ServedFolder, *appcore.Refusal) {
	resolved, name, err := a.servedPath(path, name)
	if err != nil {
		return config.ServedFolder{}, &appcore.Refusal{Code: appcore.RefuseNotAFolder}
	}
	if served, ok := a.rt.cfg.ServedFolderForPath(resolved); ok && served.Serving {
		return served, nil
	}
	entry := config.ServedFolder{Path: resolved, Name: name}
	_, refusal := a.serveFacts(resolved, name)
	return entry, refusal
}

// serveFolder makes path a served folder under name, unless a rule in
// appcore.CheckServe refuses it. Serving is what gives every file inside it its one
// writer, so the older sites that could write those files are closed first (see
// closeSitesForServed).
func (a *app) serveFolder(path, name string) (config.ServedFolder, *appcore.Refusal, error) {
	resolved, name, err := a.servedPath(path, name)
	if err != nil {
		return config.ServedFolder{}, nil, err
	}

	// A folder that was stopped keeps its entry, and so its name, in the config:
	// serving it again resumes that entry instead of adding a second one.
	// A folder already served answers its entry as it is, so adding a folder
	// that trusting already served is not refused as overlapping itself.
	if entry, ok := a.rt.cfg.ServedFolderForPath(resolved); ok {
		if entry.Serving {
			return entry, nil, nil
		}
		return a.resumeServedFolder(entry)
	}

	facts, refusal := a.serveFacts(resolved, name)
	if refusal == nil {
		refusal = a.unsavedInside(facts.Path)
	}
	if refusal != nil {
		return config.ServedFolder{}, refusal, nil
	}

	// The lock comes before anything written: a folder another Hyperclay Desktop process
	// serves is refused while this profile's config is still untouched.
	lock, err := a.servedFolderLock(facts.Path)
	if err != nil {
		if errors.Is(err, folderlock.ErrHeld) {
			return config.ServedFolder{}, &appcore.Refusal{Code: appcore.RefuseServedElsewhere, OtherPath: facts.Path}, nil
		}
		return config.ServedFolder{}, nil, err
	}

	a.closeSitesForServed(facts.Path)

	entry, err := a.rt.cfg.AddServedFolder(facts.Path, platform.DirIdentity(facts.Path), name)
	if err != nil {
		lock.Release()
		return config.ServedFolder{}, nil, err
	}
	a.saveConfig("serve " + name)
	a.leaveToServed(facts.Path)

	if err := a.mountServedHeld(entry, lock); err != nil {
		lock.Release()
		a.rt.cfg.SetServing(entry.ID, false)
		a.saveConfig("failed serve " + name)
		return config.ServedFolder{}, nil, err
	}
	return entry, nil, nil
}

// resumeServedFolder serves a folder again that an earlier stopServing left in
// the config with Serving false. It keeps the entry's name, which a requested name
// never replaces, and it asks the same rules as a first serve: the entry is left
// out of the served folders the rules see, so it does not overlap itself, while a
// folder that has since come to hold a trusted folder or been bound to Hyperclay
// Local sync is still refused. An entry whose folder was replaced is refused
// naming the old entry, and nothing new is recorded.
func (a *app) resumeServedFolder(entry config.ServedFolder) (config.ServedFolder, *appcore.Refusal, error) {
	if !trust.IdentityOK(entry.Path, entry.Identity, a.rt.home) {
		return config.ServedFolder{}, &appcore.Refusal{Code: appcore.RefuseOverlapsServed, OtherPath: entry.Path, OtherName: entry.Name}, nil
	}

	facts, refusal := a.serveFactsFor(entry.Path, entry)
	if refusal == nil {
		refusal = a.unsavedInside(facts.Path)
	}
	if refusal != nil {
		return config.ServedFolder{}, refusal, nil
	}

	lock, err := a.servedFolderLock(facts.Path)
	if err != nil {
		if errors.Is(err, folderlock.ErrHeld) {
			return config.ServedFolder{}, &appcore.Refusal{Code: appcore.RefuseServedElsewhere, OtherPath: facts.Path}, nil
		}
		return config.ServedFolder{}, nil, err
	}

	a.closeSitesForServed(facts.Path)

	if !a.rt.cfg.SetServing(entry.ID, true) {
		lock.Release()
		return config.ServedFolder{}, nil, fmt.Errorf("no served folder with id %q", entry.ID)
	}
	entry.Serving = true
	a.saveConfig("serve " + entry.Name)
	a.leaveToServed(facts.Path)

	if err := a.mountServedHeld(entry, lock); err != nil {
		lock.Release()
		a.rt.cfg.SetServing(entry.ID, false)
		a.saveConfig("failed serve " + entry.Name)
		return config.ServedFolder{}, nil, err
	}
	return entry, nil, nil
}

// serveFolderNamed serves path under name, or under DefaultServedName of its
// base name when name is empty. It answers the entry served (whose name may differ
// from the one asked for, on a resume) or a refusal.
func (a *app) serveFolderNamed(path, name string) (config.ServedFolder, *appcore.Refusal, error) {
	abs, err := filepath.Abs(path)
	if err != nil {
		return config.ServedFolder{}, nil, err
	}
	if name == "" {
		name = appcore.DefaultServedName(filepath.Base(abs), a.rt.cfg.ServedNameAvailable)
	}
	return a.serveFolder(abs, name)
}

// errNoServedFolder is the answer to a stop for a name no served folder has.
var errNoServedFolder = errors.New("no served folder has that name")

// closeSitesForServed closes every site that could still write a file inside p,
// before p becomes a served folder and its own host takes over those files.
//
// Two kinds qualify: a site whose folder (its key, or its anchor) is p or lies
// inside it, and a loose-file site whose every registration is inside p. Each is
// marked closed under a.mu first, so the router stops sending it new requests, and
// only then are the writes already in progress given a moment to finish: a save
// half-written while its origin is torn down is the very race this is here to
// prevent. The served host's own writes are atomic, so a save that outlives the
// wait leaves a whole file either way.
//
// The site of a trusted folder around p stays: leaveToServed takes p's files from it.
func (a *app) closeSitesForServed(p string) {
	a.mu.Lock()
	var older []*site
	for _, s := range a.sites {
		if s.closed.Load() {
			continue
		}
		if pathrel.SameOrBelow(s.key, p) || pathrel.SameOrBelow(s.anchor, p) {
			older = append(older, s)
			continue
		}
		regs := s.sessions.Registrations()
		if len(regs) == 0 {
			continue
		}
		if s.trusted {
			continue
		}
		inside := true
		for _, reg := range regs {
			if !pathrel.SameOrBelow(reg.Path, p) {
				inside = false
				break
			}
		}
		if inside {
			older = append(older, s)
		}
	}
	for _, s := range older {
		s.closed.Store(true)
	}
	a.mu.Unlock()

	if len(older) == 0 {
		return
	}

	if !a.waitWritesIdle(5 * time.Second) {
		a.rt.logger.Printf("Serving %s while a write to its files was still in progress", p)
	}

	a.mu.Lock()
	dropped := a.closeSitesLocked(older, p, false)
	a.mu.Unlock()
	for _, d := range dropped {
		a.rt.ls.DropSubscribers(d)
	}
	a.rt.logger.Printf("Closed %d older site(s) for %s: its files are served at its own address now", len(older), p)
}

// unsavedInside refuses a change of address for p while an open page of it holds edits
// that it could not save at its old address afterwards.
func (a *app) unsavedInside(p string) *appcore.Refusal {
	if names := a.unsavedTabsUnder(p); len(names) > 0 {
		return &appcore.Refusal{Code: appcore.RefuseUnsavedEdits, Documents: names}
	}
	return nil
}

// leaveToServed takes every file inside p from the sites that stay open, such as the
// one of a trusted folder around p. Their addresses redirect those pages to the served
// address and no longer save them. It runs once the config says p is served, because
// from then on no site registers a file inside it again.
func (a *app) leaveToServed(p string) {
	left := make(map[string]*site)
	a.mu.Lock()
	for _, s := range a.sites {
		for _, reg := range s.sessions.Registrations() {
			if pathrel.SameOrBelow(reg.Path, p) && s.sessions.Unregister(reg.Path) {
				left[reg.Path] = s
			}
		}
	}
	a.mu.Unlock()
	if len(left) == 0 {
		return
	}
	if !a.waitWritesIdle(5 * time.Second) {
		a.rt.logger.Printf("Serving %s while a write to its files was still in progress", p)
	}
	for path, s := range left {
		s.srv.Core.Forget(path)
		a.rt.ls.DropSubscribers(path)
	}
	a.rt.logger.Printf("%d open files of %s answer at its served address now", len(left), p)
}

// stopServing stops serving a folder but keeps it trusted and keeps its config
// entry with Serving false, so its name stays taken.
func (a *app) stopServing(id string) error {
	f, ok := a.rt.cfg.ServedFolderByID(id)
	if !ok {
		return fmt.Errorf("no served folder with id %q", id)
	}
	// An open tab holding edits it saves on Ctrl+S could not save them once the
	// folder's address is gone.
	if names := a.unsavedTabsUnder(f.Path); len(names) > 0 {
		return errUnsavedEdits{Names: names}
	}
	// Ask the service to let go of the folder and save what it holds before
	// anything changes. A folder it kept has unsaved edits, and stopping now
	// would lose them; a service that does not answer cannot keep a folder
	// served, so that failure is only logged.
	kept, err := a.service.removeRoot(id)
	if err != nil {
		a.rt.logger.Printf("The live-room service did not answer while stopping %s: %v", f.Name, err)
	}
	if len(kept) > 0 {
		names := make([]string, 0, len(kept))
		for _, doc := range kept {
			names = append(names, doc.Name)
		}
		return errUnsavedEdits{Names: names}
	}
	a.rt.cfg.SetServing(id, false)
	a.saveConfig("stop serving " + f.Name)

	a.teardownServedMount(id, f.Name)
	a.service.want()
	return nil
}

// teardownServedMount removes the in-memory served route, closes its handler
// root, cancels its context, and releases its folder lock.
func (a *app) teardownServedMount(id, name string) {
	a.servedMu.Lock()
	mount := a.servedByName[name]
	delete(a.servedByName, name)
	a.servedMu.Unlock()

	if mount != nil {
		if a.served != nil {
			a.served.RemoveRoot(id)
		}
		mount.cancel()
		if mount.lock != nil {
			mount.lock.Release()
		}
		// Its pages' kept tokens end with the mount.
		a.keptTokensChanged(true)
	}
}

// serveServed answers a request naming <name>.htmlclay.localhost. A name that is
// not a valid served name is refused like any other bad label; a valid name with
// no mount gets the recovery page, the same answer a retired slug gets when it
// has no target.
func (a *app) serveServed(w http.ResponseWriter, r *http.Request, name string) {
	if config.ValidServedName(name) != nil {
		http.Error(w, "Forbidden", http.StatusForbidden)
		return
	}
	a.servedMu.RLock()
	mount := a.servedByName[name]
	a.servedMu.RUnlock()
	if mount == nil {
		recoveryHeaders(w)
		w.Header().Set("Referrer-Policy", "no-referrer")
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.WriteHeader(http.StatusNotFound)
		w.Write(recoveryPage)
		return
	}

	ctx, cancel := context.WithCancel(r.Context())
	defer cancel()
	stop := context.AfterFunc(mount.ctx, cancel)
	defer stop()
	r = r.WithContext(ctx)
	if a.rt.mirror != nil && mirror.Owns(r.URL.Path) {
		a.rt.mirror.Serve(w, r, name+"."+appcore.ServedParent)
		return
	}
	if target, ok := a.servedInstalledAppRedirect(r, mount.folder.Path); ok {
		w.Header().Set("Cache-Control", "no-store")
		http.Redirect(w, r, target, http.StatusFound)
		return
	}
	mount.handler.ServeHTTP(w, r)
}
