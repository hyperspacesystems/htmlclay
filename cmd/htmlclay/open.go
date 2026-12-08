package main

import (
	"errors"
	"fmt"
	"net"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/panphora/htmlclay/internal/appcore"
	"github.com/panphora/htmlclay/internal/browser"
	"github.com/panphora/htmlclay/internal/recents"
	"github.com/panphora/htmlclay/internal/session"
	"github.com/panphora/htmlclay/internal/shellapi"
)

const defaultShellOpenWait = 2 * time.Second

// openFile is the OS open: it logs, and tells the person with a notification when
// a file outside home is refused.
func (a *app) openFile(filePath string) {
	if abs, err := filepath.Abs(filePath); err == nil && a.openInstalledApp(abs) {
		return
	}
	refusal := a.openPath(filePath)
	if refusal == nil || refusal.Code != appcore.RefuseFileOutsideHome {
		return
	}
	absPath, _ := filepath.Abs(filePath)
	msg := fmt.Sprintf("%s is outside your home folder. HTML Clay only opens files inside %s.",
		filepath.Base(absPath), a.rt.home)
	go func() {
		if nErr := a.notifyUser("HTML Clay can't open this file", msg); nErr != nil {
			a.rt.logger.Printf("Could not show notification: %v", nErr)
		}
	}()
}

// openPath opens one file the way an OS open does and says why not. The Mac app
// shows the refusal itself (file.open), so this sends no notification.
func (a *app) openPath(filePath string) *appcore.Refusal {
	target, servedDoc, refusal := a.documentTarget(filePath)
	if refusal != nil {
		return refusal
	}
	// On a cold start opening a document inside a served folder, wait for the
	// live-room service to attach and reconcile roots before handing the browser
	// the URL so the first save does not race startup with a 503. Loose files
	// skip this wait, and startServed itself stays non-blocking so update health
	// reports immediately while a bundled service unpacks.
	if servedDoc && a.service != nil && a.service.enabled() {
		a.service.waitReady(serviceSpawnTimeout)
	}
	a.launchBrowser(target)
	return nil
}

// validateDocumentPath resolves filePath, confirms it exists, and verifies it
// sits inside the user's home folder, without routing or allocating any site.
func (a *app) validateDocumentPath(filePath string) (string, *appcore.Refusal) {
	absPath, err := filepath.Abs(filePath)
	if err != nil {
		a.rt.logger.Printf("Error resolving path: %v", err)
		return "", &appcore.Refusal{Code: appcore.RefuseFailed}
	}

	if _, err := os.Stat(absPath); os.IsNotExist(err) {
		a.rt.logger.Printf("File not found: %s", absPath)
		return "", &appcore.Refusal{Code: appcore.RefuseFileMissing}
	}

	absPath, err = resolveSymlinks(absPath)
	if err != nil {
		a.rt.logger.Printf("Error resolving symlinks: %v", err)
		return "", &appcore.Refusal{Code: appcore.RefuseFailed}
	}

	// Refuse an out-of-home file before any site exists. Registration would
	// reject it anyway, but by then a port was bound and a server started.
	if _, ok := session.ContainWithinHome(a.rt.home, absPath); !ok {
		a.rt.logger.Printf("Refusing file outside home: %s", absPath)
		return "", &appcore.Refusal{Code: appcore.RefuseFileOutsideHome}
	}
	return absPath, nil
}

// documentURL serves the file at filePath the way an OS open does and returns the
// address it serves at. It is all of opening except showing the page, which the
// browser or a document app's window does.
func (a *app) documentURL(filePath string) (string, *appcore.Refusal) {
	target, _, refusal := a.documentTarget(filePath)
	return target, refusal
}

func (a *app) documentTarget(filePath string) (string, bool, *appcore.Refusal) {
	absPath, refusal := a.validateDocumentPath(filePath)
	if refusal != nil {
		return "", false, refusal
	}
	if rec, ok := a.installedAppAtPath(absPath); ok {
		return a.documentTargetForApp(rec)
	}
	// A file inside a served folder is opened where it is served, not by a site of
	// its own: the served host is its only writer.
	if owner, err := a.ResolveDocument(absPath); err == nil && owner.Kind == OwnerServed {
		// A document nobody vouches for is served with its scripts off in a
		// served folder, so the app asks about it the way it asks about any
		// stranger; once allowed, it serves as itself.
		if a.stranger(absPath) {
			a.askDocument(absPath, servedOpenProgram)
		}
		a.rt.logger.Printf("Serving %s at %s", filepath.Base(absPath), owner.URL())
		a.noteOpen(absPath, recents.HowServed, true)
		return owner.URL(), true, nil
	}

	target, ok := a.serveFile(absPath, session.ViaOsOpen)
	if !ok {
		return "", false, &appcore.Refusal{Code: appcore.RefuseFailed}
	}
	a.rt.logger.Printf("Serving %s at %s", filepath.Base(absPath), target)
	return target, false, nil
}

// serveFile registers absPath in its site with the provenance via, records the
// open, and returns the address it serves at.
func (a *app) serveFile(absPath string, via session.Provenance) (string, bool) {
	s, rel, ok := a.route(absPath, via)
	if !ok {
		return "", false
	}
	a.noteOpen(absPath, recents.HowFile, true)
	return s.url(rel), true
}

func ensureExampleFile(path string) error {
	_, err := os.Stat(path)
	if errors.Is(err, os.ErrNotExist) {
		if mkErr := os.MkdirAll(filepath.Dir(path), 0755); mkErr != nil {
			return mkErr
		}
		return os.WriteFile(path, exampleHTML, 0644)
	}
	return err
}

func (a *app) openExample() {
	path, err := a.welcomeExamplePath()
	if err != nil {
		a.rt.logger.Printf("Error creating example file: %v", err)
		return
	}
	a.openFile(path)
}

// openBackups opens the versions folder in the platform file manager. This is the
// discovery mechanism that makes the plain-folder backup design usable: a version
// can be double-clicked straight from Finder.
func (a *app) openBackups() {
	dir, err := a.rt.versions.Dir()
	if err != nil {
		a.rt.logger.Printf("Error resolving backups dir: %v", err)
		return
	}
	if err := browser.OpenURL(dir); err != nil {
		a.rt.logger.Printf("Error opening backups folder: %v", err)
	}
}

func isShellLocalhostURL(rawURL string, port int) bool {
	if port <= 0 {
		return false
	}
	u, err := url.Parse(rawURL)
	if err != nil || u.Scheme != "http" || u.User != nil {
		return false
	}
	host, portText, err := net.SplitHostPort(u.Host)
	if err != nil || portText != strconv.Itoa(port) {
		return false
	}
	host = strings.TrimSuffix(strings.ToLower(host), ".")
	return strings.HasSuffix(host, ".localhost")
}

func (a *app) deliverShellOpenURL(targetURL string) bool {
	if !a.shell || a.rt == nil || !a.rt.shellForwardsOpenURL || !isShellLocalhostURL(targetURL, a.rt.port) {
		return false
	}
	wait := a.rt.shellOpenWait
	if wait <= 0 {
		wait = defaultShellOpenWait
	}
	return a.rt.notices.deliverOrWait(shellapi.Notice{Type: shellapi.FrameOpenURL, Detail: targetURL}, wait)
}

func (a *app) launchBrowser(targetURL string) {
	if a.deliverShellOpenURL(targetURL) {
		if u, err := url.Parse(targetURL); err == nil {
			a.rt.logger.Printf("Sent openURL to Mac shell: %s://%s%s", u.Scheme, u.Host, u.Path)
		}
		return
	}
	a.rt.logger.Printf("Opening in default browser: %s", targetURL)
	open := browser.OpenURL
	if a.rt.launchBrowser != nil {
		open = a.rt.launchBrowser
	}
	if err := open(targetURL); err != nil {
		a.rt.logger.Printf("Error opening browser: %v", err)
	}
}
