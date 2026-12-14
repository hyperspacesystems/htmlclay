package main

import (
	"context"
	"errors"
	"html"
	"image"
	"net"
	"net/url"
	"os"
	stdpath "path"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/panphora/htmlclay/internal/appcore"
	"github.com/panphora/htmlclay/internal/codeset"
	"github.com/panphora/htmlclay/internal/confirm"
	"github.com/panphora/htmlclay/internal/htmlfileapps"
	"github.com/panphora/htmlclay/internal/htmlutil"
	"github.com/panphora/htmlclay/internal/platform"
	"github.com/panphora/htmlclay/internal/server"
	"github.com/panphora/htmlclay/internal/session"
	"github.com/panphora/htmlclay/internal/svcrun"
	"github.com/panphora/htmlclay/internal/tier"
)

// Answers the install question offers, in button order. installAnswerMine,
// "I made this", is offered only for a file with a download mark.
const (
	installAnswerDeny    = "deny"
	installAnswerInstall = "install"
	installAnswerMine    = "installMine"
)

// Sentences a page shows as written when an app action did not happen.
const (
	textInstallDeclined = "Not installed."
	textInstallQuiet    = "Not installed. Wait 30 seconds before trying to install again."
	textAppGone         = "The app was removed. Install it again from this menu."
	textInstallHidden   = "Install as app is turned off in HTML Clay Settings."
	textInstallChanged  = "This HTML file changed while HTML Clay was asking, so it wasn't installed. Try again."
)

// htmlFileAppsHost is what this host keeps for document apps: the install records and,
// on a Mac, the launcher template and the socket launchers ask on. building is
// held from an install's answer until its record is written, so two clicks that
// share one question make one app. declinedAt holds when the person last said
// Don't install, per document.
type htmlFileAppsHost struct {
	store      *htmlfileapps.Store
	appsFolder string
	template   string
	hostApp    string
	hostID     string
	teamID     string
	socketPath string
	listener   net.Listener
	building   sync.Mutex
	declinedMu sync.Mutex
	declinedAt map[string]time.Time
	// installs holds how each install app.install started ended, per
	// document, so `htmlclay service install` can report the answer.
	installsMu   sync.Mutex
	installs     map[string]installOutcome
	server       *htmlfileapps.Server
	sweepMu      sync.Mutex
	trashMu      sync.Mutex
	appsSwitchMu sync.Mutex
	sweepPending bool
	sweepTimer   *time.Timer
	sweepWG      sync.WaitGroup
	sweptAt      time.Time

	// keptApartLeft lists, by served folder, the paths apps from somewhere else had there before
	// a move or an uninstall while HTML Clay runs (keepApartAfter), behind keptApartMu.
	keptApartMu   sync.Mutex
	keptApartLeft map[string][]string

	// grants are the answers the person gave this app's windows, served names
	// the code each window load runs, and sessions are the open windows.
	grants   *htmlfileapps.Grants
	served   *htmlfileapps.Served
	sessions sync.Map // app id → *appSession
	// localAsked holds the apps asked this run whether they are the person's,
	// after their window was blocked from a service on this computer.
	localAsked sync.Map // app id → true
	askMu      sync.Mutex
	askSems    map[string]chan struct{} // app id → one open question at a time

	answerMu   sync.Mutex
	answerSems map[string]chan struct{} // app id → one hourly answer recorded at a time
	quietMu    sync.Mutex
	quiet      map[string]time.Time // app id + "\x00" + key → Not Now until

	// asks holds Ask AI's running slots and hourly counts, and runs is what
	// Settings and the panel show as Running now.
	asks  askSlots
	runMu sync.Mutex
	runs  map[string]*runningItem
	// closing is set when HTML Clay quits, so a command still open records
	// host-gone rather than quit.
	closing    atomic.Bool
	noticeMu   sync.Mutex
	lastNotice string

	// children are the window processes this HTML Clay started, one per open
	// app, on Windows and Linux. raisedAt limits how often a question opens
	// the browser dashboard where there is no Mac app window.
	childMu  sync.Mutex
	children map[string]*appChild
	raiseMu  sync.Mutex
	raisedAt time.Time

	newAppMu  sync.Mutex
	newApp    *newAppRun
	countMu   sync.Mutex
	counts    map[string]*fileCounts // app id + "\x00" + root → operations since its last record
	clipReads map[string]*clipCounts // app id → clipboard reads since its last record

	// stopDownloads ends the Linux watch of the Downloads folder; nil on a Mac.
	stopDownloads func()

	watchMu     sync.Mutex
	watching    bool
	watches     map[string]*appWatch
	watchWG     sync.WaitGroup
	ownWrites   map[string]ownWriteEcho
	startupDone chan struct{}

	movedTokensMu  sync.Mutex
	movedOutTokens map[string]map[string]bool // app id -> retired pre-move save tokens
	// svcMgr supervises headless service workers, svcBridges holds one power
	// bridge per service, and svcRuns holds their Running now ids.
	svcMu        sync.Mutex
	svcMgr       *svcrun.Manager
	svcBridgesMu sync.Mutex
	svcBridges   map[string]*servicePowerBridge
	svcRunMu     sync.Mutex
	svcRuns      map[string]string

	scriptCheckCtx    context.Context
	scriptCheckCancel context.CancelFunc
	scriptChecks      sync.WaitGroup
	scriptChecked     map[string]time.Time
}

// htmlFileAppOffer is the server hook behind the page menu's app item.
func (a *app) htmlFileAppOffer(absPath string, inApp bool) server.AppOffer {
	d := a.htmlFileApps
	if d == nil || inApp || !a.rt.cfg.HTMLFileAppsEnabled() {
		return server.AppOfferNone
	}
	if r, ok := a.findHTMLFileApp(absPath, false); ok {
		if r.Windowless {
			return server.AppOfferNone
		}
		return server.AppOfferOpen
	}
	if data, err := os.ReadFile(absPath); err == nil {
		if decl, _ := htmlfileapps.ParseDeclaration(data); decl.IsService() {
			return server.AppOfferInstallService
		}
	}
	return server.AppOfferInstall
}

func (a *app) isInstalledAppDocument(absPath string) bool {
	if a.htmlFileApps == nil {
		return false
	}
	_, ok := a.findHTMLFileApp(absPath, false)
	return ok
}

// installHTMLFileApp asks the person in HTML Clay's own window, builds and signs
// the launcher, records it and opens it.
func (a *app) installHTMLFileApp(absPath string) error {
	d := a.htmlFileApps
	if d == nil {
		return server.ActionRefusal{Message: textAppGone}
	}
	if !a.rt.cfg.HTMLFileAppsEnabled() {
		return server.ActionRefusal{Message: textInstallHidden}
	}
	if record, ok := a.findHTMLFileApp(absPath, true); ok {
		if record.Windowless {
			return nil
		}
		return a.openApp(record)
	}
	if d.recentlyDeclined(absPath) {
		return server.ActionRefusal{Message: textInstallQuiet}
	}
	facts, err := a.readInstallFacts(absPath)
	if err != nil {
		return err
	}
	if facts.service {
		if _, ok := htmlfileapps.ExtractServiceScript(facts.data); !ok {
			return server.ActionRefusal{Message: "This HTML file declares a background service but has no <script type=\"text/x-clay-service\"> code."}
		}
	}
	if len(facts.ignored) > 0 {
		a.rt.logger.Printf("HTML file apps: %s lists powers HTML Clay does not know: %s", filepath.Base(absPath), strings.Join(facts.ignored, ", "))
	}
	choice, err := a.askInstall(absPath, &facts)
	if err != nil {
		return err
	}
	owner, mark, data, name := facts.owner, facts.mark, facts.data, facts.name
	d.building.Lock()
	defer d.building.Unlock()
	if record, ok := a.findHTMLFileApp(absPath, true); ok {
		if record.Windowless {
			return nil
		}
		return a.openApp(record)
	}
	if facts.service {
		return a.installHeadlessService(absPath, &facts, choice)
	}
	icns, err := launcherIcon(absPath, name)
	if err != nil {
		return err
	}
	id := htmlfileapps.NewID()
	seal, err := htmlfileapps.BuildLauncher(d.appsFolder, d.template, d.launcherInfo(id, name), icns)
	if err != nil {
		return err
	}
	docPath := canonicalPath(absPath)
	address, adopted := a.prepareAppInstallAddress(docPath)
	record := htmlfileapps.Record{
		ID:           id,
		Name:         name,
		DocumentPath: docPath,
		DocumentID:   htmlutil.ReadHTMLClayID(data),
		LauncherPath: seal.LauncherPath,
		BundleID:     seal.BundleID,
		CDHash:       seal.CDHash,
		Loader:       seal.Loader,
		InstalledAt:  time.Now().UTC(),
		Address:      address,
		Owner:        owner,
		Mark:         mark,
	}
	if choice == installAnswerMine && owner == htmlfileapps.OwnerElsewhere {
		record.Owner, record.Claimed = htmlfileapps.OwnerYours, true
	}
	record.Claimed = record.Claimed || facts.claimed
	record.Code.Accept(facts.code)
	if record.Owner != htmlfileapps.OwnerYours {
		record.Code.Reach = facts.reach
	}
	record.Bookmark, record.FolderBookmark = a.bookmarksFor(record.DocumentPath)
	if err := d.store.Put(record); err != nil {
		a.rollbackAdoptedAppAddress(docPath, address, adopted)
		os.RemoveAll(seal.LauncherPath)
		return err
	}
	a.finishAppInstallAddress(record, adopted)
	d.recordOwnWrite(record.DocumentPath, data)
	d.syncAppWatch(a, record)
	if record.Claimed {
		if err := a.claimDocument(absPath); err != nil {
			a.rt.logger.Printf("Could not record %s as the person's own: %v", absPath, err)
		}
	}
	if facts.code != "" {
		if snap, err := htmlfileapps.TakeSnapshot(data, facts.code, facts.powers); err == nil {
			a.saveSnapshot(id, snap)
		}
	}
	if err := registerLauncher(seal.LauncherPath); err != nil {
		a.rt.logger.Printf("HTML file apps: Spotlight may not list %s yet: %v", seal.LauncherPath, err)
	}
	a.rt.logger.Printf("Installed %s as an app at %s", filepath.Base(absPath), seal.LauncherPath)
	a.logApp(id, htmlfileapps.Activity{Kind: "install"})
	return a.openApp(record)
}

// installHeadlessService records a windowless service: no launcher, no window,
// just the record that says what the service provides and the code it may run,
// plus, when it asked to keep running, its worker. A service that provides a
// name an installed one already provides replaces it.
func (a *app) installHeadlessService(absPath string, facts *installFacts, choice string) error {
	d := a.htmlFileApps
	old, taken := d.store.ServiceNameTaken(facts.serviceName, "")
	docPath := canonicalPath(absPath)
	address, adopted := a.prepareAppInstallAddress(docPath)
	record := htmlfileapps.Record{
		ID:           htmlfileapps.NewID(),
		Name:         facts.name,
		DocumentPath: docPath,
		DocumentID:   htmlutil.ReadHTMLClayID(facts.data),
		InstalledAt:  time.Now().UTC(),
		Address:      address,
		Owner:        htmlfileapps.OwnerYours,
		Mark:         facts.mark,
		Windowless:   true,
		ServiceName:  facts.serviceName,
		Provides:     facts.provides,
	}
	if choice == installAnswerMine && facts.owner == htmlfileapps.OwnerElsewhere {
		record.Claimed = true
	}
	record.Claimed = record.Claimed || facts.claimed
	record.Code.Accept(facts.code)
	record.Bookmark, record.FolderBookmark = a.bookmarksFor(record.DocumentPath)
	if err := d.store.Put(record); err != nil {
		a.rollbackAdoptedAppAddress(docPath, address, adopted)
		return err
	}
	if taken {
		a.stopServiceWorker(old.ID, "replaced")
		a.forgetHTMLFileApp(old)
	}
	a.finishAppInstallAddress(record, adopted)
	d.recordOwnWrite(record.DocumentPath, facts.data)
	d.syncAppWatch(a, record)
	if record.Claimed {
		if err := a.claimDocument(absPath); err != nil {
			a.rt.logger.Printf("Could not record %s as the person's own: %v", absPath, err)
		}
	}
	if facts.code != "" {
		if snap, err := htmlfileapps.TakeSnapshot(facts.data, facts.code, facts.powers); err == nil {
			a.saveSnapshot(record.ID, snap)
		}
	}
	a.logApp(record.ID, htmlfileapps.Activity{Kind: "install"})
	a.rt.logger.Printf("Installed %s as the service %s", filepath.Base(absPath), facts.serviceName)
	a.changed()
	if facts.provides != nil && facts.provides.KeepRunning {
		a.ensureServiceRunning(record)
	}
	return nil
}

// installFacts is what the install question shows and the record keeps, read
// from the HTML file at one moment.
type installFacts struct {
	data            []byte
	name            string
	origin          string
	owner           htmlfileapps.Owner
	mark            string
	claimed         bool
	code            string
	serviceCodeHash string
	reach           []string
	powers          []string
	ignored         []string
	// The fields below describe a windowless service: what it provides, the
	// labels of its ops, and the service an install would replace.
	service        bool
	serviceName    string
	serviceSummary string
	serviceOps     []string
	provides       *htmlfileapps.ServiceSpec
	replaceService string
}

func (a *app) readInstallFacts(absPath string) (installFacts, error) {
	data, err := os.ReadFile(absPath)
	if err != nil {
		return installFacts{}, err
	}
	owner, mark, claimed, err := a.decideAppOwner(absPath)
	if err != nil {
		return installFacts{}, err
	}
	declaration, _ := htmlfileapps.ParseDeclaration(data)
	f := installFacts{
		data:    data,
		name:    htmlfileapps.SafeName(documentTitle(data), strings.TrimSuffix(filepath.Base(absPath), filepath.Ext(absPath))),
		origin:  ownerOrigin(owner),
		owner:   owner,
		mark:    mark,
		claimed: claimed,
		powers:  declaration.Powers(),
		ignored: declaration.Ignored,
	}
	if set, err := codeset.Of(data); err == nil {
		f.code = set.HashV2
	}
	f.reach = appReach(owner, data)
	f.serviceCodeHash = htmlfileapps.ServiceCodeHash(data)
	if declaration.IsService() {
		f.service = true
		f.serviceName = declaration.Provides.Name
		f.serviceSummary = declaration.Provides.Summary
		f.provides = declaration.Provides
		names := make([]string, 0, len(declaration.Provides.Ops))
		for name := range declaration.Provides.Ops {
			names = append(names, name)
		}
		slices.Sort(names)
		for _, name := range names {
			f.serviceOps = append(f.serviceOps, declaration.Provides.Ops[name].Label)
		}
		if a.htmlFileApps != nil {
			if old, taken := a.htmlFileApps.store.ServiceNameTaken(f.serviceName, ""); taken {
				f.replaceService = old.Name
			}
		}
	}
	return f, nil
}

// sameAs reports whether what the person was asked about still holds: whose
// app it is, its download mark, its code and the powers it declares.
func (f installFacts) sameAs(g installFacts) bool {
	return f.owner == g.owner && f.mark == g.mark && f.code == g.code && slices.Equal(f.powers, g.powers) &&
		f.service == g.service && f.serviceName == g.serviceName && f.serviceCodeHash == g.serviceCodeHash
}

// askInstall asks the install question about facts and returns the person's
// choice once they install. The file is read again after they answer: when it
// changed while the question was open, the question is asked again with what
// it holds now, and facts becomes that; a file that changes during that
// question too is not installed.
func (a *app) askInstall(absPath string, facts *installFacts) (string, error) {
	d := a.htmlFileApps
	presenter := a.registry()
	for asked := 0; ; asked++ {
		answers := []string{installAnswerDeny, installAnswerInstall}
		// A headless service from elsewhere installs only after the person
		// makes the file their own: Deny is the default button, and This File
		// Is Mine asks for the typed phrase.
		claimService := facts.service && facts.owner == htmlfileapps.OwnerElsewhere
		if claimService {
			answers = []string{installAnswerDeny, installAnswerMine}
		} else if facts.owner == htmlfileapps.OwnerElsewhere {
			answers = append(answers, installAnswerMine)
		}
		ask := confirm.Ask{
			Kind:                appcore.RequestInstallApp,
			Document:            absPath,
			Detail:              facts.name,
			Origin:              facts.origin,
			Owner:               string(facts.owner),
			MayAskFor:           facts.powers,
			Addresses:           facts.reach,
			ClipboardBackground: facts.owner == htmlfileapps.OwnerYours && slices.Contains(facts.powers, "clipboard"),
			Answers:             answers,
			Raise:               true,
		}
		if a.aiReadApplies(facts) {
			ask.AIRead = a.aiReadRunningRead()
			ask.Advise = a.aiReadAdvice(absPath, facts.data)
		}
		if facts.service {
			ask.Service, ask.ServiceName, ask.ServiceSummary = true, facts.serviceName, facts.serviceSummary
			ask.ServiceOps, ask.ReplaceService = facts.serviceOps, facts.replaceService
			ask.Typed = claimService
			if claimService {
				if snap, err := htmlfileapps.TakeSnapshot(facts.data, facts.code, facts.powers); err == nil {
					whole := htmlfileapps.Compare(htmlfileapps.Snapshot{}, true, snap, nil)
					ask.CodeChange = &whole
				}
			}
		}
		reply, err := presenter.Ask(context.Background(), ask)
		if err != nil {
			return "", err
		}
		presenter.Close(reply.ID)
		if claimService && (reply.Choice != installAnswerMine || !confirm.PhraseOK(reply.Text)) {
			d.declined(absPath)
			return "", server.ActionRefusal{Message: textInstallDeclined}
		}
		if reply.Choice != installAnswerInstall && reply.Choice != installAnswerMine {
			d.declined(absPath)
			return "", server.ActionRefusal{Message: textInstallDeclined}
		}
		now, err := a.readInstallFacts(absPath)
		if err != nil {
			return "", err
		}
		if now.sameAs(*facts) {
			return reply.Choice, nil
		}
		if asked > 0 {
			return "", server.ActionRefusal{Message: textInstallChanged}
		}
		a.rt.logger.Printf("HTML file apps: %s changed while the install question was open; asking again", filepath.Base(absPath))
		*facts = now
	}
}

// installAppEffect is the app.install action: the question and the install the
// page's Install as App… makes, for the HTML file at path. It returns once the
// question is asked; the answer arrives in the Request window. The person asked,
// so the 30 quiet seconds after they declined the page's question do not
// apply. It refuses what no app could open: with HTML file apps turned off, a
// file outside the home folder, or one inside a folder HTML Clay keeps for
// itself, as every launch would.
func (a *app) installAppEffect(path string) *appcore.Refusal {
	d := a.htmlFileApps
	if d == nil {
		return &appcore.Refusal{Code: appcore.RefuseAppFailed}
	}
	if !a.rt.cfg.HTMLFileAppsEnabled() {
		return &appcore.Refusal{Code: appcore.RefuseAppsOff}
	}
	abs := canonicalPath(path)
	if filepath.IsAbs(path) && !fileExists(abs) {
		return &appcore.Refusal{Code: appcore.RefuseFileMissing, Field: "path"}
	}
	if !filepath.IsAbs(path) || !isHTMLFile(abs) || inTrash(abs) {
		return &appcore.Refusal{Code: appcore.RefuseAppNotHTML, Field: "path"}
	}
	if _, ok := session.ContainWithinHome(a.rt.home, abs); !ok {
		return &appcore.Refusal{Code: appcore.RefuseFileOutsideHome, Field: "path"}
	}
	if a.rt.guard != nil && a.rt.guard(filepath.Dir(abs)) {
		return &appcore.Refusal{Code: appcore.RefuseProtectedFolder, Field: "path"}
	}
	d.declinedMu.Lock()
	delete(d.declinedAt, abs)
	d.declinedMu.Unlock()
	d.startInstall(abs)
	go func() {
		err := a.installHTMLFileApp(abs)
		if err != nil {
			a.rt.logger.Printf("HTML file apps: %s was not installed: %v", filepath.Base(abs), err)
		}
		d.finishInstall(abs, err)
	}()
	return nil
}

// claimInstalledApps records "I made this" on the apps installed for path.
func (a *app) claimInstalledApps(path string) {
	d := a.htmlFileApps
	if d == nil {
		return
	}
	for _, r := range d.store.List() {
		if canonicalPath(r.DocumentPath) != path {
			continue
		}
		if err := d.store.Claim(r.ID); err != nil {
			a.rt.logger.Printf("HTML file apps: could not record that %s is yours: %v", r.Name, err)
		} else if updated, ok := d.store.Get(r.ID); ok {
			a.syncClaimedAppSite(updated)
			a.reopenAppWindow(updated, "it became yours")
		}
	}
}

// openHTMLFileApp opens the app installed for the document.
func (a *app) openHTMLFileApp(absPath string) error {
	d := a.htmlFileApps
	if d == nil {
		return server.ActionRefusal{Message: textAppGone}
	}
	record, ok := a.findHTMLFileApp(absPath, true)
	if !ok {
		return server.ActionRefusal{Message: textAppGone}
	}
	if err := a.openApp(record); errors.Is(err, errAppsOff) {
		return server.ActionRefusal{Message: appcore.RefusalMessage(appRefusal(err))}
	} else if err != nil {
		return err
	}
	return nil
}

// noteBeforeOwnWrite records bytes HTML Clay is about to place on disk before
// the atomic rename lands, so direct file watches never misread an own save or
// full-access app write as an outside edit.
func (a *app) noteBeforeOwnWrite(document string, data []byte) {
	if a.htmlFileApps == nil || document == "" {
		return
	}
	a.htmlFileApps.recordOwnWrite(canonicalPath(document), data)
}

// documentSaved is both servers' save hook.
func (a *app) documentSaved(document string, data []byte) {
	a.agentTurns().NoteTabSave(canonicalPath(document), data)
	a.noteHTMLFileAppSaved(document, data)
	a.noteDocumentSaved(document, data)
}

var appMarkDigest = platform.MarkDigest

// documentOutsideEdited is both servers' outside-edit hook.
func (a *app) documentOutsideEdited(document string, data []byte) {
	a.agentTurns().NotifyFileUpdated(canonicalPath(document), "file-watcher")
	d := a.htmlFileApps
	if d == nil {
		return
	}
	abs := canonicalPath(document)
	d.clearOwnWrite(abs)
	a.recordServerOutsideObservation(abs, data)
	code := ""
	if set, err := codeset.Of(data); err == nil {
		code = set.HashV2
	}
	bookmark, folderBookmark := a.bookmarksFor(abs)
	changed := false
	for _, r := range d.store.List() {
		if canonicalPath(r.DocumentPath) != abs {
			continue
		}
		if r.Mark != "" {
			platform.CarryAppDownloadMark(abs, r.Mark)
		}
		mark, _ := appMarkDigest(abs)
		if err := d.store.OutsideEdit(r.ID, code, mark, appReach(r.Owner, data), a.sharedOn(abs)); err != nil {
			a.rt.logger.Printf("HTML file apps: could not record outside edit on %s: %v", r.Name, err)
		} else {
			changed = true
		}
		if r.Windowless {
			a.reconcileHeadlessService(r, abs, data)
		}
		if len(bookmark) > 0 || len(folderBookmark) > 0 {
			if _, err := d.store.Update(r.ID, func(x *htmlfileapps.Record) {
				if len(bookmark) > 0 {
					x.Bookmark = bookmark
				}
				if len(folderBookmark) > 0 {
					x.FolderBookmark = folderBookmark
				}
			}); err != nil {
				a.rt.logger.Printf("HTML file apps: could not refresh where %s finds its file: %v", r.Name, err)
			}
		}
	}
	if changed {
		a.changed()
	}
}

// noteHTMLFileAppSaved records a page own save on every installed app for
// document and refreshes its file and folder bookmarks.
func (a *app) noteHTMLFileAppSaved(document string, data []byte) {
	d := a.htmlFileApps
	if d == nil {
		return
	}
	abs := canonicalPath(document)
	d.recordOwnWrite(abs, data)
	code := ""
	if set, err := codeset.Of(data); err == nil {
		code = set.HashV2
	}
	bookmark, folderBookmark := a.bookmarksFor(abs)
	changed := false
	for _, r := range d.store.List() {
		if canonicalPath(r.DocumentPath) != abs {
			continue
		}
		if code != "" {
			if asks, err := d.store.OwnSave(r.ID, code, a.sharedOn(abs)); err != nil {
				a.rt.logger.Printf("HTML file apps: could not record own save on %s: %v", r.Name, err)
			} else if asks != htmlfileapps.NeedsAnswer(r) {
				changed = true
			}
		}
		if r.Windowless {
			a.reconcileHeadlessService(r, abs, data)
		}
		if len(bookmark) > 0 || len(folderBookmark) > 0 {
			if _, err := d.store.Update(r.ID, func(x *htmlfileapps.Record) {
				if len(bookmark) > 0 {
					x.Bookmark = bookmark
				}
				if len(folderBookmark) > 0 {
					x.FolderBookmark = folderBookmark
				}
			}); err != nil {
				a.rt.logger.Printf("HTML file apps: could not refresh where %s finds its file: %v", r.Name, err)
			}
		}
	}
	if changed {
		a.changed()
	}
}

// registerLauncher tells the desktop about a new launcher: Launch Services and
// Spotlight on a Mac, the desktop file caches on Linux. Tests replace it, so a
// test launcher never enters the desktop's database.
var registerLauncher = htmlfileapps.Register

var unregisterLauncher = htmlfileapps.Unregister

// appServed records the code an app window is about to load and returns the
// nonce for its X-Clay-Served header and, when the saved declaration lists
// full-access, its script policy. The hash comes from the stored bytes, the
// same bytes the tier store hashes, so the verdict and the grants agree. A
// full-access app's unpinned list comes from the bytes the window gets, so it
// says exactly what the policy enforces (D8).
func (a *app) appServed(absPath string, stored, served []byte, documentURL string) (nonce, policy string) {
	d := a.htmlFileApps
	if d == nil || d.served == nil {
		return "", ""
	}
	path := canonicalPath(absPath)
	rec, ok := d.store.ForDocument(path)
	if !ok {
		return "", ""
	}
	set, ok := a.codeSetOfData(path, stored)
	if !ok {
		return "", ""
	}
	decl, _ := htmlfileapps.ParseDeclaration(stored)
	loaded := htmlfileapps.Loaded{Path: path, Hash: set.HashV2, Unpinned: set.UnpinnedV2, Can: decl.Powers()}
	if slices.Contains(loaded.Can, "full-access") || slices.ContainsFunc(loaded.Can, func(p string) bool { return strings.HasPrefix(p, "service:") }) {
		window, err := codeset.Of(served)
		if err != nil {
			return "", htmlfileapps.ScriptPolicy(documentURL, nil)
		}
		reach := a.appReachPrefix(rec, path, documentURL)
		unpinned, allowedLocal := htmlfileapps.FilterAppScripts(window, documentURL, reach)
		loaded.Unpinned = unpinned
		policy = htmlfileapps.ScriptPolicy(documentURL, slices.Concat(window.Pinned, allowedLocal), reach)
	}
	return d.served.Mint(loaded), policy
}

// appReachPrefix returns the URL path prefix (beginning and ending with "/")
// under which an installed app at absPath may load same-origin sibling scripts,
// or "" when the app reaches only its own HTML file.
func (a *app) appReachPrefix(rec htmlfileapps.Record, absPath, documentURL string) string {
	if rec.Owner != htmlfileapps.OwnerYours {
		return ""
	}
	base, err := url.Parse(documentURL)
	if err != nil || base.Path == "" {
		return ""
	}
	if f, ok := a.rt.cfg.ServedFolderForPath(absPath); ok && f.Serving {
		return "/"
	}
	if anchor, ok := a.trustedAnchor(absPath); ok {
		homeCanon := canonicalPath(a.rt.home)
		anchorCanon := canonicalPath(anchor)
		if anchorCanon == homeCanon {
			return "/"
		}
		if _, ok := session.ContainWithinHome(homeCanon, anchorCanon); ok {
			if rel, err := filepath.Rel(homeCanon, anchorCanon); err == nil && rel != "" && rel != "." && !strings.HasPrefix(rel, "..") {
				return "/" + filepath.ToSlash(rel) + "/"
			}
		}
		return ""
	}
	if !a.madeByHTMLClay(absPath) {
		return ""
	}
	if canonicalPath(filepath.Dir(absPath)) == canonicalPath(a.rt.home) {
		return ""
	}
	dir := stdpath.Dir(base.Path)
	if dir == "." || dir == "/" {
		return "/"
	}
	return strings.TrimSuffix(dir, "/") + "/"
}

// evalSymlinks is resolveSymlinks; a test replaces it to reach the fallback.
var evalSymlinks = resolveSymlinks

// canonicalPath is where p really lives. When EvalSymlinks cannot resolve it
// (a path through a Windows junction), the open file says where it is.
func canonicalPath(p string) string {
	abs, err := filepath.Abs(p)
	if err != nil {
		return p
	}
	if real, err := evalSymlinks(abs); err == nil {
		return real
	}
	if real, err := realPathByHandle(abs); err == nil {
		return real
	}
	return abs
}

func realPathByHandle(p string) (string, error) {
	f, err := os.Open(p)
	if err != nil {
		return "", err
	}
	defer f.Close()
	real, err := platform.RealPath(f)
	if err != nil {
		return "", err
	}
	return filepath.Clean(real), nil
}

func inTrash(p string) bool { return htmlfileapps.InTrash(p) }

// documentIDAt is the documentid of the HTML file at path, or empty.
func documentIDAt(path string) string {
	info, err := os.Stat(path)
	if err != nil || !info.Mode().IsRegular() || info.Size() > codeset.MaxDocument {
		return ""
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return ""
	}
	return htmlutil.ReadHTMLClayID(data)
}

// findHTMLFileApp is the installed app for the HTML file at path: by its path, or,
// when an app's file is gone from where it was, by its bookmark and then by the
// file's documentid. follow records a documentid match as the app's file; only
// a deliberate open passes it, so a menu that only shows Open in app never
// moves an app onto a copy. A file in the Trash, outside the home folder, or
// inside HTML Clay's own data never matches by documentid, and neither does a
// file that is not the app's own (Record.SameFile): a download carrying the
// app's documentid is a new file, offered as a new app, and the app keeps
// waiting for its own file. A launcher renamed or moved in Finder is found
// again by its bundle ID. On Windows and Linux the record is the app and the
// shortcut only opens it, so a renamed or deleted shortcut never loses the app.
func (a *app) findHTMLFileApp(path string, follow bool) (htmlfileapps.Record, bool) {
	d := a.htmlFileApps
	if d == nil {
		return htmlfileapps.Record{}, false
	}
	abs := canonicalPath(path)
	records := d.store.List()
	for _, r := range records {
		if !sameResolvedPath(r.DocumentPath, abs) {
			continue
		}
		if r.Windowless {
			return r, true
		}
		if healed, ok := a.healLauncher(r); ok || appWindowsInProcess {
			return healed, true
		}
	}
	if inTrash(abs) || session.EqualOrUnder(abs, a.rt.configDir) {
		return htmlfileapps.Record{}, false
	}
	if _, ok := session.ContainWithinHome(a.rt.home, abs); !ok {
		return htmlfileapps.Record{}, false
	}
	id := ""
	for _, r := range records {
		if r.DocumentID == "" || fileExists(r.DocumentPath) {
			continue
		}
		if id == "" {
			if id = documentIDAt(abs); id == "" {
				return htmlfileapps.Record{}, false
			}
		}
		if r.DocumentID != id {
			continue
		}
		r, ok := a.healLauncher(r)
		if !ok && !appWindowsInProcess {
			continue
		}
		if moved := a.relocateByBookmark(r); fileExists(moved.DocumentPath) {
			if sameResolvedPath(moved.DocumentPath, abs) {
				return moved, true
			}
			continue
		}
		if pick, err := a.pickFor(abs); err != nil || !r.SameFile(pick) {
			continue
		}
		if follow {
			r = a.followDocument(r, abs)
		}
		return r, true
	}
	return htmlfileapps.Record{}, false
}

// healLauncher finds r's launcher when it is no longer at its recorded path,
// because the person renamed or moved it: in Finder on the Mac, in the Start
// menu's folder on Windows, in the applications folder on Linux. A launcher in
// the Trash is never found.
func (a *app) healLauncher(r htmlfileapps.Record) (htmlfileapps.Record, bool) {
	if htmlfileapps.LauncherOf(r.LauncherPath, r.ID) {
		return r, true
	}
	for _, p := range a.htmlFileApps.launchersOf(r) {
		if !htmlfileapps.LauncherOf(p, r.ID) {
			continue
		}
		updated, err := a.htmlFileApps.store.Update(r.ID, func(x *htmlfileapps.Record) { x.LauncherPath = p })
		if err != nil {
			r.LauncherPath = p
			return r, true
		}
		a.rt.logger.Printf("HTML file apps: %s is now at %s", r.Name, p)
		a.changed()
		return updated, true
	}
	return r, false
}

// followDocument records that r's HTML file now lives at path, with fresh file
// and folder bookmarks and the file's documentid, and notifies any open window.
func (a *app) followDocument(r htmlfileapps.Record, path string) htmlfileapps.Record {
	oldPath := canonicalPath(r.DocumentPath)
	path = canonicalPath(path)
	if oldPath != "" && oldPath != path && a.served != nil {
		oldOwner, oldErr := a.ResolveDocument(oldPath)
		newOwner, newErr := a.ResolveDocument(path)
		if oldErr == nil && oldOwner.Kind == OwnerServed && (newErr != nil || newOwner.Kind != OwnerServed) {
			if tok := a.served.PageToken(oldOwner.FolderID, oldOwner.RelativePath); tok != "" {
				a.noteMovedOutToken(r.ID, tok)
			}
		}
	}
	bookmark, folderBookmark := a.bookmarksFor(path)
	documentID := documentIDAt(path)
	updated, err := a.htmlFileApps.store.Update(r.ID, func(x *htmlfileapps.Record) {
		x.DocumentPath = path
		x.DocumentID = documentID
		if bookmark != nil {
			x.Bookmark = bookmark
		}
		if folderBookmark != nil {
			x.FolderBookmark = folderBookmark
		}
	})
	if err != nil {
		a.rt.logger.Printf("HTML file apps: could not record that %s moved to %s: %v", r.Name, path, err)
		r.DocumentPath = path
		return r
	}
	a.afterDocumentMoved(updated, oldPath, path)
	if data, rErr := os.ReadFile(path); rErr == nil && !a.htmlFileApps.isOwnWrite(path, data) && !a.isServerOwnWrite(path, data) {
		a.documentOutsideEdited(path, data)
	}
	a.rt.logger.Printf("HTML file apps: %s now opens %s", r.Name, path)
	a.changed()
	return updated
}

// relocateByFileBookmark resolves only the file's own bookmark. handled is true
// when the bookmark resolved (either followed to a live path or stopped because
// the file is in the Trash, which must never fall back to a folder scan).
func (a *app) relocateByFileBookmark(r htmlfileapps.Record) (htmlfileapps.Record, bool) {
	if len(r.Bookmark) == 0 {
		return r, false
	}
	path, _, err := resolveBookmark(r.Bookmark)
	if err != nil || !fileExists(path) {
		return r, false
	}
	if inTrash(path) {
		return r, true
	}
	path = canonicalPath(path)
	if r.DocumentID == "" || documentIDAt(path) == r.DocumentID {
		return a.followDocument(r, path), true
	}
	return r, false
}

// relocateByBookmark follows an app's HTML file that was moved or renamed in
// Finder, falling back to the parent folder bookmark when an external tool
// replaced the file's inode before the rename. A file in the Trash is never
// followed and never falls back to a folder scan.
func (a *app) relocateByBookmark(r htmlfileapps.Record) htmlfileapps.Record {
	if moved, handled := a.relocateByFileBookmark(r); handled {
		return moved
	}
	return a.relocateByFolderBookmark(r)
}

// healHTMLFileAppLaunchers updates recorded launcher paths on macOS when a
// bundle moved in Finder, without ever forgetting an app or deleting its
// window data folder at startup.
func (a *app) healHTMLFileAppLaunchers() {
	d := a.htmlFileApps
	if d == nil || d.closing.Load() {
		return
	}
	d.building.Lock()
	defer d.building.Unlock()
	for _, listed := range d.store.List() {
		if d.closing.Load() {
			return
		}
		if r, ok := d.store.Get(listed.ID); ok && r.Windowless {
			continue
		} else if ok {
			_, _ = a.healLauncher(r)
		}
	}
}

// sweepHTMLFileApps forgets apps whose launcher the person threw away: it is in the
// Trash or gone, and Launch Services knows no other copy. Dragging an app to
// the Trash counts as uninstalling it, but what the app stored waits until the
// Trash is emptied (trashed.json). An apps folder that is itself gone
// (moved, or on a disk not mounted) forgets nothing.
func (a *app) sweepHTMLFileApps() {
	d := a.htmlFileApps
	if d == nil || d.closing.Load() {
		return
	}
	d.building.Lock()
	defer d.building.Unlock()
	for _, listed := range d.store.List() {
		if d.closing.Load() {
			return
		}
		r, ok := d.store.Get(listed.ID)
		if !ok || r.Windowless {
			continue
		}
		if _, ok := a.healLauncher(r); ok {
			continue
		}
		if _, err := os.Stat(filepath.Dir(r.LauncherPath)); err != nil {
			continue
		}
		if trashed := d.trashedLauncher(a.rt.home, r); trashed != "" {
			a.forgetApp(r, trashed)
			continue
		}
		a.forgetHTMLFileApp(r)
	}
	a.emptyTrashedApps(time.Now())
}

// forgetHTMLFileApp drops an app's record, its Launch Services entry and the data
// macOS keeps under its bundle ID. The launcher is already in the Trash or gone.
// The HTML file and its versions are never touched.
func (a *app) forgetHTMLFileApp(r htmlfileapps.Record) { a.forgetApp(r, "") }

// forgetApp drops an app's record, its Launch Services entry and the data macOS
// keeps under its bundle ID. The launcher is already in the Trash or gone. The
// HTML file and its versions are never touched. trashed, when set, is the
// launcher's place in the Trash: the window's data and the app's folder then
// wait in trashed.json until the Trash no longer holds it.
func (a *app) forgetApp(r htmlfileapps.Record, trashed string) {
	a.keepApartAfter(r, r.DocumentPath)
	// Uninstalling a service forgets the pages and apps it let call it.
	if r.Windowless {
		if err := a.serviceGrants().DeleteForService(r.ID); err != nil {
			a.rt.logger.Printf("Service calls: could not forget %s\u0027s callers: %v", r.Name, err)
		}
	} else if _, err := a.serviceGrants().DeleteForCaller("app:"+r.ID, false); err != nil {
		a.rt.logger.Printf("Service calls: could not forget %s\u0027s callers: %v", r.Name, err)
	}
	a.htmlFileApps.stopAppWatch(r.ID)
	a.closeAppSite(r.ID)
	if err := a.htmlFileApps.store.Remove(r.ID); err != nil {
		a.rt.logger.Printf("HTML file apps: could not forget %s: %v", r.Name, err)
		return
	}
	a.retireAppAddress(r.Address)
	if a.htmlFileApps.grants != nil {
		a.htmlFileApps.grants.Delete(func(g htmlfileapps.Grant) bool { return g.AppID == r.ID })
	}
	appDir := htmlfileapps.AppDir(a.rt.configDir, r.ID)
	paths := htmlfileapps.AppDataPaths(a.rt.home, r.BundleID)
	held := trashed != "" && a.holdTrashedData(trashedApp{ID: r.ID, Launcher: trashed, Since: time.Now(), Paths: append(append([]string{}, paths...), appDir)}) == nil
	if p := r.LauncherPath; p != "" && (!htmlfileapps.LauncherPresent(p) || htmlfileapps.InstallIDOf(p) == r.ID) {
		_ = unregisterLauncher(p)
	}
	if !held {
		os.RemoveAll(appDir)
		if runtime.GOOS == "windows" {
			go removeAppDataWithRetry(paths, a.htmlFileAppChildDone(r.ID))
		} else {
			for _, p := range paths {
				_ = os.RemoveAll(p)
			}
		}
	}
	a.rt.logger.Printf("Uninstalled %s", r.Name)
	a.changed()
}

// htmlFileAppChildDone is the channel that closes when the app's window process
// has ended, or nil when no window of it runs.
func (a *app) htmlFileAppChildDone(id string) <-chan struct{} {
	d := a.htmlFileApps
	if d == nil {
		return nil
	}
	d.childMu.Lock()
	defer d.childMu.Unlock()
	if c := d.children[id]; c != nil {
		return c.done
	}
	return nil
}

// removeAppDataWithRetry deletes an uninstalled app's data folders once its
// window process has ended. Windows keeps a WebView2 profile's files open for a
// moment after the process exits, so the first delete can fail and a later one
// works; the first attempt runs before any waiting, so a folder nothing holds
// open goes at once.
func removeAppDataWithRetry(paths []string, done <-chan struct{}) {
	remove := func(left []string) []string {
		var failed []string
		for _, p := range left {
			if os.RemoveAll(p) != nil {
				failed = append(failed, p)
			}
		}
		return failed
	}
	left := remove(paths)
	if len(left) == 0 {
		return
	}
	if done != nil {
		select {
		case <-done:
		case <-time.After(appEndWait):
		}
	}
	for i := 0; i < 20; i++ {
		if left = remove(left); len(left) == 0 {
			return
		}
		time.Sleep(250 * time.Millisecond)
	}
}

// openInstalledApp opens the app installed for the HTML file at path, the way a
// double-click in Finder should. It reports false when there is none or it
// would not open, so the file opens in the browser as before.
func (a *app) openInstalledApp(path string) bool {
	r, ok := a.windowedAppFor(path)
	if !ok {
		return false
	}
	if err := a.openApp(r); err != nil {
		a.rt.logger.Printf("HTML file apps: could not open %s: %v", r.LauncherPath, err)
		return false
	}
	return true
}

// windowedAppFor is the installed app that opens the HTML file at path in a
// window of its own, while HTML file apps are on.
func (a *app) windowedAppFor(path string) (htmlfileapps.Record, bool) {
	if a.htmlFileApps == nil || !a.rt.cfg.HTMLFileAppsEnabled() {
		return htmlfileapps.Record{}, false
	}
	r, ok := a.findHTMLFileApp(path, true)
	if !ok || r.Windowless {
		return htmlfileapps.Record{}, false
	}
	return r, true
}

// How long HTML Clay waits on an open app window: to save before HTML Clay
// quits, and to close before a rename or uninstall.
const (
	appFlushWait = 5 * time.Second
	appQuitWait  = 60 * time.Second
)

// workerTrash is where an app worker sends a file removed from a kept folder,
// and workerBookmark / workerResolveBookmark make and follow Mac bookmarks
// inside the worker. They stay nil where a platform has none.
var (
	workerTrash           func(string) error
	workerBookmark        func(string) ([]byte, error)
	workerResolveBookmark func([]byte) (string, bool, error)
)

var (
	errNoSuchApp    = errors.New("no such app")
	errAppNameEmpty = errors.New("empty app name")
	errAppNameTaken = errors.New("app name taken")
	errAppStillOpen = errors.New("app still open")
	errNotHTMLFile  = errors.New("not an HTML file")
	errNotClaimable = errors.New("not a file the person can claim")
	errAppsOff      = errors.New("HTML file apps are turned off")
)

// ownerOrigin is how Settings names whose app it is while the file cannot be
// read: an app of yours is Mine, one from elsewhere is Unknown.
func ownerOrigin(o htmlfileapps.Owner) string {
	if o == htmlfileapps.OwnerYours {
		return htmlfileapps.OriginMine
	}
	return htmlfileapps.OriginUnknown
}

// originOf is where an HTML file came from, as its tier says.
func originOf(v tier.Verdict) string {
	switch v.Tier {
	case tier.Mine:
		return htmlfileapps.OriginMine
	case tier.Ecosystem:
		return htmlfileapps.OriginEcosystem
	case tier.Team:
		return htmlfileapps.OriginTeam
	}
	return htmlfileapps.OriginUnknown
}

// isHTMLFile reports whether path is a file HTML Clay opens as an HTML file.
func isHTMLFile(path string) bool {
	switch strings.ToLower(filepath.Ext(path)) {
	case ".htmlclay", ".html":
		return fileExists(path)
	}
	return false
}

func (d *htmlFileAppsHost) launcherInfo(id, name string) htmlfileapps.LauncherInfo {
	return htmlfileapps.LauncherInfo{
		ID:           id,
		Name:         name,
		HostBundleID: d.hostID,
		HostAppPath:  d.hostApp,
		SocketPath:   d.socketPath,
		OwnerUID:     strconv.Itoa(os.Getuid()),
		TeamID:       d.teamID,
	}
}

// launcherIcon is the icon a launcher for the HTML file at docPath gets: the
// file's own icon when it names one, otherwise a monogram of the app's name.
func launcherIcon(docPath, name string) ([]byte, error) {
	var icon *image.NRGBA
	if data, err := os.ReadFile(docPath); err == nil {
		icon = htmlfileapps.DocumentIcon(docPath, data)
	}
	if icon == nil {
		var err error
		if icon, err = htmlfileapps.Monogram(name); err != nil {
			return nil, err
		}
	}
	return htmlfileapps.ICNS(icon)
}

// locateHTMLFileApp points an app whose HTML file went missing at the file the
// person picked in its Locate File… panel, then answers the launcher as a
// launch would. Nothing is recorded until HTML Clay can open the file, so a
// refused pick leaves Locate File… on offer.
func (a *app) locateHTMLFileApp(r htmlfileapps.Record, picked string) htmlfileapps.Launch {
	path := canonicalPath(picked)
	if !isHTMLFile(picked) || inTrash(path) {
		return htmlfileapps.Launch{Type: "refuse", Code: htmlfileapps.RefuseNotHTML, Path: picked, Title: r.Name}
	}
	validPath, refusal := a.validateDocumentPath(picked)
	if refusal != nil {
		code := htmlfileapps.RefuseFailed
		if refusal.Code == appcore.RefuseFileMissing {
			code = htmlfileapps.RefuseMissing
		}
		return htmlfileapps.Launch{Type: "refuse", Code: code, Path: picked, Title: r.Name}
	}
	if _, err := a.locateFile(r, validPath); err != nil {
		return htmlfileapps.Refuse(htmlfileapps.RefuseFailed)
	}
	updated, ok := a.htmlFileApps.store.Get(r.ID)
	if !ok {
		return htmlfileapps.Refuse(htmlfileapps.RefuseFailed)
	}
	return a.resolveLaunch(updated)
}

// locateFile points r at the file the person picked. The app's own file at a
// new place keeps its grants. A different file loses full access and its kept
// folders first, then is decided again as install decides, so the app asks
// again before it reaches anything.
func (a *app) locateFile(r htmlfileapps.Record, path string) (htmlfileapps.LocateResult, error) {
	d := a.htmlFileApps
	pick, err := a.pickFor(path)
	if err != nil {
		return htmlfileapps.LocateResult{}, err
	}
	if r.Windowless {
		a.stopServiceWorker(r.ID, "code_changed")
		if pick.Owner != htmlfileapps.OwnerYours {
			return htmlfileapps.LocateResult{}, errNotClaimable
		}
		data, err := os.ReadFile(path)
		if err != nil {
			return htmlfileapps.LocateResult{}, errNotHTMLFile
		}
		decl, ok := htmlfileapps.ParseDeclaration(data)
		if !ok || !decl.IsService() {
			return htmlfileapps.LocateResult{}, errNotHTMLFile
		}
		if _, ok := htmlfileapps.ExtractServiceScript(data); !ok {
			return htmlfileapps.LocateResult{}, errNotHTMLFile
		}
		if _, taken := d.store.ServiceNameTaken(decl.Provides.Name, r.ID); taken {
			return htmlfileapps.LocateResult{}, errAppNameTaken
		}
	}
	res, err := d.store.Locate(r.ID, pick, func() ([]string, error) {
		dropped, err := d.grants.DropForNewFile(r.ID)
		gone, svcErr := a.serviceGrants().DeleteForCaller("app:"+r.ID, true)
		if svcErr != nil {
			a.rt.logger.Printf("Service calls: could not forget %s\u0027s callers: %v", r.Name, svcErr)
		}
		for _, row := range gone {
			dropped = append(dropped, "service:"+row.ServiceName)
		}
		for _, power := range dropped {
			a.logApp(r.ID, htmlfileapps.Activity{Kind: "revoke", Power: power})
		}
		if v, ok := d.sessions.Load(r.ID); ok && len(dropped) > 0 {
			v.(*appSession).revoke(dropped, false, nil)
		}
		return dropped, err
	})
	if err != nil {
		a.rt.logger.Printf("HTML file apps: could not point %s at %s: %v", r.Name, path, err)
		return res, err
	}
	if !res.Same && pick.Code != "" {
		if info, err := os.Stat(path); err == nil && info.Mode().IsRegular() && info.Size() <= codeset.MaxDocument {
			if data, err := os.ReadFile(path); err == nil {
				decl, _ := htmlfileapps.ParseDeclaration(data)
				if snap, err := htmlfileapps.TakeSnapshot(data, pick.Code, decl.Powers()); err == nil {
					a.saveSnapshot(r.ID, snap)
				}
			}
		}
	}
	canonPath := canonicalPath(path)
	a.detachNonAppSite(canonPath)
	if !res.Same || res.Owner != htmlfileapps.OwnerYours {
		// Drop any stale trusted, opened, or granted roots on app:<id> so a
		// different or non-yours file never inherits the old folder's reach.
		a.closeAppSite(r.ID)
	}
	a.rt.logger.Printf("HTML file apps: %s now opens %s", r.Name, path)
	if r.Windowless {
		if data, err := os.ReadFile(path); err == nil {
			if decl, ok := htmlfileapps.ParseDeclaration(data); ok && decl.IsService() {
				if _, err := d.store.Update(r.ID, func(x *htmlfileapps.Record) {
					x.ServiceName = decl.Provides.Name
					x.Provides = decl.Provides
				}); err != nil {
					a.rt.logger.Printf("HTML file apps: could not record what %s provides now: %v", r.Name, err)
				}
			}
		}
	}
	if updated, ok := d.store.Get(r.ID); ok {
		a.afterDocumentMoved(updated, canonicalPath(r.DocumentPath), canonPath)
	}
	a.changed()
	return res, nil
}

// pickFor is the HTML file at path as an app's own file is matched against it:
// its documentid, whose it is, its download mark, its code and a fresh
// bookmark.
func (a *app) pickFor(path string) (htmlfileapps.Pick, error) {
	var data []byte
	if info, err := os.Stat(path); err == nil && info.Mode().IsRegular() && info.Size() <= codeset.MaxDocument {
		data, _ = os.ReadFile(path)
	}
	owner, mark, claimed, err := a.decideAppOwner(path)
	if err != nil {
		return htmlfileapps.Pick{}, err
	}
	pick := htmlfileapps.Pick{Path: path, DocumentID: htmlutil.ReadHTMLClayID(data), Owner: owner, Mark: mark, Claimed: claimed, Reach: appReach(owner, data)}
	if set, err := codeset.Of(data); err == nil && data != nil {
		pick.Code = set.HashV2
	}
	pick.Bookmark, pick.FolderBookmark = a.bookmarksFor(path)
	return pick, nil
}

// decideAppOwner decides whose app a file makes, for install and Locate File.
// A file HTML Clay made is yours. A file from somewhere else that the person
// already said they made (This File Is Mine in a tab, which for a download is
// the only answer that records it, or `htmlclay trust`) is yours too, as that
// question promises, and claimed, so its first full access still asks for the
// typed phrase.
func (a *app) decideAppOwner(path string) (owner htmlfileapps.Owner, mark string, claimed bool, err error) {
	if a.madeByHTMLClay(path) {
		return htmlfileapps.OwnerYours, "", false, nil
	}
	first, _ := a.firstSight(path)
	owner, mark, err = htmlfileapps.DecideOwner(path, first)
	if err != nil || owner != htmlfileapps.OwnerElsewhere {
		return owner, mark, false, err
	}
	if store := a.tierStore(); store != nil {
		if rec, ok := store.PathTrust(closedPath(path)); ok && (rec.How == tier.HowAnswer || rec.How == tier.HowCommand) {
			return htmlfileapps.OwnerYours, mark, true, nil
		}
	}
	return owner, mark, false, nil
}

// firstSight is the tier store's first sight of path, which says whether the
// file carried a download mark when HTML Clay first saw it.
func (a *app) firstSight(path string) (tier.SeenRecord, bool) {
	store := a.tierStore()
	if store == nil {
		return tier.SeenRecord{}, false
	}
	return store.Seen(path)
}

// locateHTMLFileAppAt is Settings' Locate File… for an app whose file is missing.
func (a *app) locateHTMLFileAppAt(id, picked string) error {
	d := a.htmlFileApps
	if d == nil {
		return errNoSuchApp
	}
	r, ok := d.store.Get(id)
	if !ok {
		return errNoSuchApp
	}
	path := canonicalPath(picked)
	if !isHTMLFile(picked) || inTrash(path) {
		return errNotHTMLFile
	}
	validPath, refusal := a.validateDocumentPath(picked)
	if refusal != nil {
		return refusalError{refusal}
	}
	_, err := a.locateFile(r, validPath)
	return err
}

// refusalError carries a refusal HTML Clay already words for the person.
type refusalError struct{ refusal *appcore.Refusal }

func (e refusalError) Error() string { return e.refusal.Code }

// uninstallHTMLFileApp closes the app, moves it to the Trash and forgets it with
// its saved window, zoom and web storage. The HTML file and its versions stay.
// fromLauncher is the app's own File menu, which has already saved and closes
// itself once HTML Clay answers.
func (a *app) uninstallHTMLFileApp(r htmlfileapps.Record, fromLauncher bool) error {
	d := a.htmlFileApps
	if d == nil {
		return errNoSuchApp
	}
	if r.Windowless {
		a.stopServiceWorker(r.ID, "uninstalled")
		a.forgetHTMLFileApp(r)
		return nil
	}
	if !fromLauncher && d.server != nil && !d.server.Quit(r.ID, appQuitWait) {
		return errAppStillOpen
	}
	if healed, ok := a.healLauncher(r); ok {
		_ = unregisterLauncher(healed.LauncherPath)
		if err := trashPath(healed.LauncherPath); err != nil {
			return err
		}
		r = healed
	}
	a.forgetHTMLFileApp(r)
	return nil
}

// uninstallHTMLFileAppByID is Settings' Uninstall….
func (a *app) uninstallHTMLFileAppByID(id string) error {
	d := a.htmlFileApps
	if d == nil {
		return errNoSuchApp
	}
	r, ok := d.store.Get(id)
	if !ok {
		return errNoSuchApp
	}
	return a.uninstallHTMLFileApp(r, false)
}

// renameHTMLFileApp gives an app a new name: a new launcher under that name with the
// same install id and bundle ID, so the app keeps its web storage, window and
// record. An open app closes first (saving, or asking the person) and opens
// again after.
func (a *app) renameHTMLFileApp(id, newName string) error {
	d := a.htmlFileApps
	if d == nil {
		return errNoSuchApp
	}
	r, ok := d.store.Get(id)
	if !ok {
		return errNoSuchApp
	}
	if healed, ok := a.healLauncher(r); ok {
		r = healed
	}
	if !htmlfileapps.NameOK(newName) {
		return errAppNameEmpty
	}
	name := htmlfileapps.SafeName(newName, r.Name)
	if name == r.Name {
		return nil
	}
	if d.store.NameTaken(name, id) {
		return errAppNameTaken
	}
	if r.Windowless {
		d.building.Lock()
		defer d.building.Unlock()
		if _, err := d.store.Update(id, func(x *htmlfileapps.Record) { x.Name = name }); err != nil {
			return err
		}
		a.changed()
		return nil
	}
	d.building.Lock()
	defer d.building.Unlock()
	running := d.server != nil && d.server.Running(id)
	if running && !d.server.Quit(id, appQuitWait) {
		return errAppStillOpen
	}
	icns, err := launcherIcon(r.DocumentPath, name)
	if err != nil {
		return err
	}
	seal, err := htmlfileapps.BuildLauncher(d.appsFolder, d.template, d.launcherInfo(id, name), icns)
	if err != nil {
		return err
	}
	old := r.LauncherPath
	updated, err := d.store.Update(id, func(x *htmlfileapps.Record) {
		x.Name = name
		x.LauncherPath = seal.LauncherPath
		x.CDHash = seal.CDHash
		x.Loader = seal.Loader
	})
	if err != nil {
		os.RemoveAll(seal.LauncherPath)
		return err
	}
	if err := registerLauncher(updated.LauncherPath); err != nil {
		a.rt.logger.Printf("HTML file apps: Spotlight may not list %s yet: %v", updated.LauncherPath, err)
	}
	if htmlfileapps.LauncherOf(old, id) && old != updated.LauncherPath {
		_ = unregisterLauncher(old)
		if err := trashPath(old); err != nil {
			a.rt.logger.Printf("HTML file apps: could not move the old %s to the Trash: %v", old, err)
		}
	}
	updated = a.placeLauncher(updated)
	a.changed()
	if running && a.rt.cfg.HTMLFileAppsEnabled() {
		return a.openApp(updated)
	}
	return nil
}

// placeLauncher moves a launcher that a rename built as "Name 2.app" or
// "Name 2.lnk", because the old launcher still held the name (a rename that
// changes only letter case), to "Name.app" or "Name.lnk" once the old one is in
// the Trash.
func (a *app) placeLauncher(r htmlfileapps.Record) htmlfileapps.Record {
	var want string
	switch strings.ToLower(filepath.Ext(r.LauncherPath)) {
	case ".app":
		want = filepath.Join(filepath.Dir(r.LauncherPath), r.Name+".app")
	case ".lnk":
		want = filepath.Join(filepath.Dir(r.LauncherPath), htmlfileapps.WindowsShortcutName(r.Name)+".lnk")
	default:
		return r
	}
	if r.LauncherPath == want {
		return r
	}
	if _, err := os.Lstat(want); !errors.Is(err, os.ErrNotExist) {
		return r
	}
	if err := os.Rename(r.LauncherPath, want); err != nil {
		return r
	}
	placed, err := a.htmlFileApps.store.Update(r.ID, func(x *htmlfileapps.Record) { x.LauncherPath = want })
	if err != nil {
		_ = os.Rename(want, r.LauncherPath)
		return r
	}
	_ = unregisterLauncher(r.LauncherPath)
	if err := registerLauncher(want); err != nil {
		a.rt.logger.Printf("HTML file apps: Spotlight may not list %s yet: %v", want, err)
	}
	return placed
}

// flushHTMLFileApps asks every open app window to save before HTML Clay quits, so an
// edit typed a moment ago reaches its file instead of being named unsaved. A
// window that saved has its own report cleared, because its page may not have
// sent its new state yet; a browser tab of the same file keeps its report. It
// answers the files of windows that could not save.
func (a *app) flushHTMLFileApps() []string {
	d := a.htmlFileApps
	if d == nil || d.server == nil {
		return nil
	}
	results := d.server.FlushAll(appFlushWait)
	var failed []string
	for _, r := range d.store.List() {
		saved, ran := results[r.ID]
		switch {
		case !ran:
		case saved:
			a.unsaved.forgetAppWindows(r.DocumentPath)
		default:
			failed = append(failed, r.DocumentPath)
		}
	}
	return failed
}

// closeHTMLFileApps stops answering launchers as HTML Clay shuts down, so an app
// opened now waits for the next HTML Clay instead of being refused.
func (a *app) closeHTMLFileApps() {
	d := a.htmlFileApps
	if d == nil {
		return
	}
	d.sweepMu.Lock()
	d.closing.Store(true)
	if d.sweepTimer != nil {
		d.sweepTimer.Stop()
		d.sweepTimer = nil
	}
	d.sweepPending = false
	d.sweepMu.Unlock()
	d.sweepWG.Wait()
	if d.startupDone != nil {
		<-d.startupDone
	}
	d.watchMu.Lock()
	cancelScripts := d.scriptCheckCancel
	d.watchMu.Unlock()
	if cancelScripts != nil {
		cancelScripts()
	}
	d.scriptChecks.Wait()
	d.stopAllAppWatches()
	if d.listener != nil {
		_ = d.listener.Close()
	}
	if d.stopDownloads != nil {
		d.stopDownloads()
	}
	a.closePageServices()
	a.closeServiceManager()
	a.endAppWindows()
}

// saveAppWindowsBeforeRestart has every app window save while saves are still
// admitted, so its last edit lands before an update or a port change closes
// writes. It asks each connected window to save, which is the only save a Mac
// app window makes (it is its own launcher and stays open), then ends the
// window processes of Windows and Linux, which save once more as they close.
// The next HTML Clay opens those again, and so does cancelRestart when the
// restart does not happen.
func (a *app) saveAppWindowsBeforeRestart() {
	if a.htmlFileApps == nil {
		return
	}
	for _, p := range a.flushHTMLFileApps() {
		a.rt.logger.Printf("HTML file apps: %s did not save before the restart", p)
	}
	a.endAppWindows()
}

// cancelRestart undoes what a restart that did not happen closed: it reopens
// writes, clears the restart mark, and opens again the app windows
// saveAppWindowsBeforeRestart ended.
func (a *app) cancelRestart() {
	a.reopenWrites()
	a.updating.Store(false)
	if a.htmlFileApps != nil {
		a.reopenAppWindows()
	}
}

// installedAppFacts lists the installed apps for Settings and the panel. On the
// Mac, an app whose launcher is gone starts a sweep, at most every ten seconds,
// which finds it again by its bundle ID or forgets it. On Windows and Linux a
// renamed shortcut is found again by its install id, and a deleted one never
// forgets the app or its data: the app stays in Settings, where the person
// removes it.
func (a *app) installedAppFacts() []appcore.InstalledApp {
	d := a.htmlFileApps
	if d == nil {
		return nil
	}
	var out []appcore.InstalledApp
	stale := false
	for _, r := range d.store.List() {
		if !r.Windowless && !appWindowsInProcess && !htmlfileapps.LauncherOf(r.LauncherPath, r.ID) {
			stale = true
			continue
		}
		missing := !fileExists(r.DocumentPath)
		codeState := "accepted"
		if htmlfileapps.NeedsAnswer(r) && htmlfileapps.Checked(a.ownerNow(r), a.sharedOn(r.DocumentPath)) {
			codeState = "pending"
		}
		app := appcore.InstalledApp{
			Shared:         a.appShared(r.DocumentPath),
			ID:             r.ID,
			Name:           r.Name,
			Path:           r.DocumentPath,
			Missing:        missing,
			Origin:         ownerOrigin(r.Owner),
			Owner:          string(r.Owner),
			CodeState:      codeState,
			Claimable:      r.Owner == htmlfileapps.OwnerElsewhere && !missing,
			Launcher:       r.LauncherPath,
			Kept:           []appcore.KeptRoot{},
			Never:          []string{},
			Activity:       []appcore.AppActivity{},
			ClipboardReads: htmlfileapps.ClipboardReads(a.rt.configDir, r.ID) + d.pendingClipboardReads(r.ID),
			Windowless:     r.Windowless,
			ServiceName:    r.ServiceName,
		}
		if r.Windowless {
			if r.Provides != nil {
				app.ServiceSummary = r.Provides.Summary
				app.ServiceKeepRunning = r.Provides.KeepRunning
				if len(r.Provides.Ops) > 0 {
					names := make([]string, 0, len(r.Provides.Ops))
					for name := range r.Provides.Ops {
						names = append(names, name)
					}
					slices.Sort(names)
					for _, name := range names {
						app.ServiceOps = append(app.ServiceOps, r.Provides.Ops[name].Label)
					}
				}
			}
			app.ServiceStatus, app.ServiceError = a.serviceRunnerState(r.ID)
		}
		if owner, err := a.ResolveDocument(r.DocumentPath); err == nil && owner.Kind == OwnerServed {
			app.Folder, app.Rel = owner.FolderID, owner.RelativePath
		}
		app.Kept, app.Never = d.keptAndNever(r.ID)
		for _, g := range d.grants.Rows(r.ID) {
			// One row per power; only shortcuts name their combinations.
			allowed := appcore.AllowedPower{Power: g.Power}
			if g.Power == "shortcuts" {
				allowed.Scope = g.Scope
			}
			listed := g.Power == "ai" || slices.Contains(htmlfileapps.SmallPowerKeys, g.Power)
			if g.Answer == htmlfileapps.AnswerAllow && listed && !slices.Contains(app.Allowed, allowed) {
				app.Allowed = append(app.Allowed, allowed)
			}
			if g.Power != "full-access" || g.Answer != htmlfileapps.AnswerAllow {
				continue
			}
			app.FullAccess = "allowed"
			app.FullAccessTyped = app.FullAccessTyped || g.Typed
		}
		for _, act := range htmlfileapps.RecentActivity(a.rt.configDir, r.ID, 20) {
			app.Activity = append(app.Activity, appcore.AppActivity{At: act.At.UTC().Format(time.RFC3339), Kind: act.Kind, Power: act.Power,
				Root: act.Root, Reads: act.Reads, Writes: act.Writes, Trashed: act.Trashed, Files: act.Files, Engine: act.Engine, End: act.End,
				Typed: act.Typed, Follow: act.Follow, Run: act.Run, Phase: act.Phase, Argv: act.Argv, Exit: act.Exit, Ms: act.Ms})
		}
		out = append(out, app)
	}
	if _, err := os.Stat(a.trashedAppsPath()); err == nil {
		d.sweepSoon(a)
	}
	if stale {
		d.sweepSoon(a)
	}
	return out
}

// keptAndNever lists an app's kept folders and files, one per root id, and the
// powers the person turned off.
func (d *htmlFileAppsHost) keptAndNever(appID string) ([]appcore.KeptRoot, []string) {
	kept := []appcore.KeptRoot{}
	never := []string{}
	seen := map[string]bool{}
	for _, r := range d.grants.Rows(appID) {
		if r.Answer == htmlfileapps.AnswerNever {
			name := r.Power
			if r.Power == "ai" && r.Scope == htmlfileapps.ScopeAIHourly {
				name = htmlfileapps.KeyAIHourly
			}
			if !slices.Contains(never, name) {
				never = append(never, name)
			}
			continue
		}
		if r.Answer != htmlfileapps.AnswerAllow || r.Root == nil || r.Power != "files" || seen[r.Scope] {
			continue
		}
		seen[r.Scope] = true
		kept = append(kept, appcore.KeptRoot{Root: r.Scope, Name: filepath.Base(r.Root.Path), Path: r.Root.Path, Kind: r.Root.Kind})
	}
	slices.SortStableFunc(never, func(a, b string) int { return strings.Compare(a, b) })
	return kept, never
}

// sweepSoon runs one sweep now, or once the last one is ten seconds old. A call
// while one is waiting adds nothing, so a launcher renamed during a sweep is
// still found.
func (d *htmlFileAppsHost) sweepSoon(a *app) {
	d.sweepMu.Lock()
	defer d.sweepMu.Unlock()
	if d.sweepPending || d.closing.Load() {
		return
	}
	d.sweepPending = true
	wait := max(time.Until(d.sweptAt.Add(10*time.Second)), 0)
	d.sweepTimer = time.AfterFunc(wait, func() {
		d.sweepMu.Lock()
		if !d.sweepPending || d.closing.Load() {
			d.sweepPending = false
			d.sweepTimer = nil
			d.sweepMu.Unlock()
			return
		}
		d.sweepPending = false
		d.sweepTimer = nil
		d.sweepWG.Add(1)
		d.sweepMu.Unlock()
		defer d.sweepWG.Done()
		a.sweepHTMLFileApps()
		d.sweepMu.Lock()
		d.sweptAt = time.Now()
		d.sweepMu.Unlock()
	})
}

// appRefusal is the refusal Settings shows for an app action that did not happen.
func appRefusal(err error) *appcore.Refusal {
	var refused refusalError
	switch {
	case err == nil:
		return nil
	case errors.As(err, &refused):
		return refused.refusal
	case errors.Is(err, errAppNameEmpty):
		return &appcore.Refusal{Code: appcore.RefuseAppNameEmpty}
	case errors.Is(err, errAppNameTaken):
		return &appcore.Refusal{Code: appcore.RefuseAppNameTaken}
	case errors.Is(err, errAppStillOpen):
		return &appcore.Refusal{Code: appcore.RefuseAppStillOpen}
	case errors.Is(err, errNotHTMLFile):
		return &appcore.Refusal{Code: appcore.RefuseAppNotHTML}
	case errors.Is(err, errAppsOff):
		return &appcore.Refusal{Code: appcore.RefuseAppsOff}
	}
	return &appcore.Refusal{Code: appcore.RefuseAppFailed}
}

// servedAppAction adapts an app action to the served host's hook, which takes a
// refusal sentence rather than an error type.
func (a *app) servedAppAction(do func(string) error) func(string) (string, error) {
	return func(absPath string) (string, error) {
		err := do(absPath)
		var refusal server.ActionRefusal
		if errors.As(err, &refusal) {
			return refusal.Message, nil
		}
		return "", err
	}
}

// resolveLaunch answers a verified launcher with where its document serves now.
// The launcher keeps no address, so a port change or a newly trusted folder
// never breaks an installed app.
func (a *app) resolveLaunch(record htmlfileapps.Record) htmlfileapps.Launch {
	if !a.rt.cfg.HTMLFileAppsEnabled() {
		return htmlfileapps.Launch{Type: "refuse", Code: htmlfileapps.RefuseAppsOff, Title: record.Name}
	}
	if a.htmlFileApps != nil {
		if healed, ok := a.healLauncher(record); ok {
			record = healed
		}
	}
	if inTrash(record.DocumentPath) || !fileExists(record.DocumentPath) {
		record = a.relocateByBookmark(record)
	}
	if inTrash(record.DocumentPath) {
		return htmlfileapps.Launch{Type: "refuse", Code: htmlfileapps.RefuseMissing, Path: record.DocumentPath, Title: record.Name}
	}
	if _, err := os.Stat(record.DocumentPath); err != nil {
		return htmlfileapps.Launch{Type: "refuse", Code: htmlfileapps.RefuseMissing, Path: record.DocumentPath, Title: record.Name}
	}
	record = a.ensureAppAddress(record)
	target, servedDoc, refusal := a.documentTargetForApp(record)
	if refusal != nil {
		code := htmlfileapps.RefuseFailed
		if refusal.Code == appcore.RefuseFileMissing {
			code = htmlfileapps.RefuseMissing
		}
		return htmlfileapps.Launch{Type: "refuse", Code: code, Path: record.DocumentPath, Title: record.Name}
	}
	if servedDoc && a.service != nil && a.service.enabled() {
		a.service.waitReady(serviceSpawnTimeout)
	}
	u, err := url.Parse(target)
	if err != nil {
		return htmlfileapps.Refuse(htmlfileapps.RefuseFailed)
	}
	data, _ := os.ReadFile(record.DocumentPath)
	var window *htmlfileapps.WindowSpec
	if declaration, ok := htmlfileapps.ParseDeclaration(data); ok && declaration.Window.Set() {
		window = &declaration.Window
	}
	return htmlfileapps.Launch{
		Type:      "launch",
		URL:       target,
		Origin:    u.Scheme + "://" + u.Host,
		Path:      record.DocumentPath,
		Title:     record.Name,
		Window:    window,
		Worker:    workerBinary(),
		Owner:     string(a.ownerNow(record)),
		Address:   record.Address,
		Reach:     record.Code.Reach,
		WindowKey: a.windowKey(record.ID),
	}
}

// windowKey is the clay-window cookie value for an app's window, or empty when
// the secret cannot be read or made.
func (a *app) windowKey(appID string) string {
	secret, err := htmlfileapps.WindowSecret(a.rt.configDir)
	if err != nil {
		a.rt.logger.Printf("HTML file apps: no window secret: %v", err)
		return ""
	}
	return htmlfileapps.WindowKey(secret, appID)
}

var titleTag = regexp.MustCompile(`(?is)<title[^>]*>(.*?)</title>`)

// documentTitle is the document's <title>, decoded and trimmed, or empty.
func documentTitle(data []byte) string {
	head := data
	if len(head) > 512<<10 {
		head = head[:512<<10]
	}
	m := titleTag.FindSubmatch(head)
	if m == nil {
		return ""
	}
	return strings.TrimSpace(html.UnescapeString(string(m[1])))
}

// installQuietFor is how long a document's install posts are refused after the
// person said Don't install, so a page cannot raise the question again and again.
const installQuietFor = 30 * time.Second

func (d *htmlFileAppsHost) recentlyDeclined(absPath string) bool {
	d.declinedMu.Lock()
	defer d.declinedMu.Unlock()
	at, ok := d.declinedAt[absPath]
	return ok && time.Since(at) < installQuietFor
}

func (d *htmlFileAppsHost) declined(absPath string) {
	d.declinedMu.Lock()
	defer d.declinedMu.Unlock()
	if d.declinedAt == nil {
		d.declinedAt = map[string]time.Time{}
	}
	d.declinedAt[absPath] = time.Now()
}
