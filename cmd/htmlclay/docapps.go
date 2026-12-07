package main

import (
	"context"
	"html"
	"net"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/panphora/htmlclay/internal/appcore"
	"github.com/panphora/htmlclay/internal/confirm"
	"github.com/panphora/htmlclay/internal/docapps"
	"github.com/panphora/htmlclay/internal/htmlutil"
	"github.com/panphora/htmlclay/internal/server"
)

// Answers the install question offers, in button order.
const (
	installAnswerDeny    = "deny"
	installAnswerInstall = "install"
)

// Sentences a page shows as written when an app action did not happen.
// COPY: placeholders until Carbon writes them.
const (
	textInstallDeclined = "Not installed."
	textAppGone         = "The app was removed. Install it again from this menu."
	textInstallHidden   = "Install as app is turned off in HTML Clay Settings."
)

// docAppsHost is what this host keeps for document apps: the install records and,
// on a Mac, the launcher template and the socket launchers ask on. building is
// held from an install's answer until its record is written, so two clicks that
// share one question make one app. declinedAt holds when the person last said
// Don't install, per document.
type docAppsHost struct {
	store      *docapps.Store
	appsFolder string
	template   string
	hostApp    string
	hostID     string
	socketPath string
	listener   net.Listener
	building   sync.Mutex
	quiet      sync.Mutex
	declinedAt map[string]time.Time
}

// documentAppOffer is the server hook behind the page menu's app item.
func (a *app) documentAppOffer(absPath string, inApp bool) server.AppOffer {
	d := a.docApps
	if d == nil || inApp || !a.rt.cfg.DocumentAppsEnabled() {
		return server.AppOfferNone
	}
	if _, ok := d.store.ForDocument(absPath); ok {
		return server.AppOfferOpen
	}
	return server.AppOfferInstall
}

// installDocumentApp asks the person in HTML Clay's own window, builds and signs
// the launcher, records it and opens it.
func (a *app) installDocumentApp(absPath string) error {
	d := a.docApps
	if d == nil {
		return server.ActionRefusal{Message: textAppGone}
	}
	if !a.rt.cfg.DocumentAppsEnabled() {
		return server.ActionRefusal{Message: textInstallHidden}
	}
	if record, ok := d.store.ForDocument(absPath); ok {
		return openLauncher(record.LauncherPath)
	}
	if d.recentlyDeclined(absPath) {
		return server.ActionRefusal{Message: textInstallDeclined}
	}
	data, err := os.ReadFile(absPath)
	if err != nil {
		return err
	}
	name := docapps.SafeName(documentTitle(data), strings.TrimSuffix(filepath.Base(absPath), filepath.Ext(absPath)))
	presenter := a.registry()
	reply, err := presenter.Ask(context.Background(), confirm.Ask{
		Kind:     appcore.RequestInstallApp,
		Document: absPath,
		Detail:   name,
		Answers:  []string{installAnswerDeny, installAnswerInstall},
		Raise:    true,
	})
	if err != nil {
		return err
	}
	presenter.Close(reply.ID)
	if reply.Choice != installAnswerInstall {
		d.declined(absPath)
		return server.ActionRefusal{Message: textInstallDeclined}
	}
	d.building.Lock()
	defer d.building.Unlock()
	if record, ok := d.store.ForDocument(absPath); ok {
		return openLauncher(record.LauncherPath)
	}
	icon, err := docapps.Monogram(name)
	if err != nil {
		return err
	}
	icns, err := docapps.ICNS(icon)
	if err != nil {
		return err
	}
	id := docapps.NewID()
	seal, err := docapps.BuildLauncher(d.appsFolder, d.template, docapps.LauncherInfo{
		ID:           id,
		Name:         name,
		HostBundleID: d.hostID,
		HostAppPath:  d.hostApp,
		SocketPath:   d.socketPath,
		OwnerUID:     strconv.Itoa(os.Getuid()),
	}, icns)
	if err != nil {
		return err
	}
	record := docapps.Record{
		ID:           id,
		Name:         name,
		DocumentPath: absPath,
		DocumentID:   htmlutil.ReadHTMLClayID(data),
		LauncherPath: seal.LauncherPath,
		BundleID:     seal.BundleID,
		CDHash:       seal.CDHash,
		InstalledAt:  time.Now().UTC(),
	}
	if err := d.store.Put(record); err != nil {
		os.RemoveAll(seal.LauncherPath)
		return err
	}
	if err := registerLauncher(seal.LauncherPath); err != nil {
		a.rt.logger.Printf("Document apps: Spotlight may not list %s yet: %v", seal.LauncherPath, err)
	}
	a.rt.logger.Printf("Installed %s as an app at %s", filepath.Base(absPath), seal.LauncherPath)
	return openLauncher(seal.LauncherPath)
}

// openDocumentApp opens the app installed for the document.
func (a *app) openDocumentApp(absPath string) error {
	d := a.docApps
	if d == nil {
		return server.ActionRefusal{Message: textAppGone}
	}
	record, ok := d.store.ForDocument(absPath)
	if !ok {
		return server.ActionRefusal{Message: textAppGone}
	}
	return openLauncher(record.LauncherPath)
}

// resolveLaunch answers a verified launcher with where its document serves now.
// The launcher keeps no address, so a port change or a newly trusted folder
// never breaks an installed app.
func (a *app) resolveLaunch(record docapps.Record) docapps.Launch {
	if _, err := os.Stat(record.DocumentPath); err != nil {
		return docapps.Launch{Type: "refuse", Code: docapps.RefuseMissing, Path: record.DocumentPath, Title: record.Name}
	}
	target, refusal := a.documentURL(record.DocumentPath)
	if refusal != nil {
		code := docapps.RefuseFailed
		if refusal.Code == appcore.RefuseFileMissing {
			code = docapps.RefuseMissing
		}
		return docapps.Launch{Type: "refuse", Code: code, Path: record.DocumentPath, Title: record.Name}
	}
	u, err := url.Parse(target)
	if err != nil {
		return docapps.Refuse(docapps.RefuseFailed)
	}
	return docapps.Launch{
		Type:   "launch",
		URL:    target,
		Origin: u.Scheme + "://" + u.Host,
		Path:   record.DocumentPath,
		Title:  record.Name,
	}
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

func (d *docAppsHost) recentlyDeclined(absPath string) bool {
	d.quiet.Lock()
	defer d.quiet.Unlock()
	at, ok := d.declinedAt[absPath]
	return ok && time.Since(at) < installQuietFor
}

func (d *docAppsHost) declined(absPath string) {
	d.quiet.Lock()
	defer d.quiet.Unlock()
	if d.declinedAt == nil {
		d.declinedAt = map[string]time.Time{}
	}
	d.declinedAt[absPath] = time.Now()
}
