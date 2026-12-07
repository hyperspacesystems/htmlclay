//go:build darwin

package main

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"

	"github.com/panphora/htmlclay/internal/docapps"
	"github.com/panphora/htmlclay/internal/macfs"
)

// appsForBundleID and trashPath are Launch Services and the Trash. Tests replace them.
var (
	appsForBundleID = macfs.AppsForBundleID
	trashPath       = macfs.Trash
	bookmarkFor     = macfs.Bookmark
	resolveBookmark = macfs.ResolveBookmark
)

// docAppTemplateEnv names a launcher template outside the app bundle, for a host
// run by hand or by a test.
const docAppTemplateEnv = "HTMLCLAY_DOCAPP_TEMPLATE"

// startDocApps opens the install records and the launcher socket. Only a host
// the Mac app runs can install: the install question shows in its window, and the
// launcher template ships inside its bundle. Without both, the menu offers nothing.
func (a *app) startDocApps() {
	if !a.shell {
		return
	}
	bundle, _ := bundledMacHost()
	template := os.Getenv(docAppTemplateEnv)
	if template == "" && bundle != "" {
		template = filepath.Join(bundle, "Contents", "Helpers", docapps.ExecutableName)
	}
	if info, err := os.Stat(template); template == "" || err != nil || !info.Mode().IsRegular() {
		a.rt.logger.Printf("HTML file apps: no launcher template (%s)", template)
		return
	}
	store, err := docapps.OpenStore(a.rt.configDir)
	if err != nil {
		a.rt.logger.Printf("HTML file apps: %v", err)
		return
	}
	sock := docapps.SocketPath(a.rt.configDir)
	ln, err := docapps.Listen(sock)
	if err != nil {
		a.rt.logger.Printf("HTML file apps: cannot listen on %s: %v", sock, err)
		return
	}
	a.docApps = &docAppsHost{store: store, appsFolder: docapps.MacAppsFolder(a.rt.home), template: template, hostApp: bundle, hostID: bundleIdentifier(bundle), socketPath: sock, listener: ln}
}

// serveDocApps answers launchers once the sites are up, so a launcher that was
// waiting on the socket is served by a host that can open its document.
func (a *app) serveDocApps() {
	d := a.docApps
	if d == nil || d.listener == nil {
		return
	}
	srv := &docapps.Server{
		Store:     d.store,
		Verify:    docapps.VerifyPeer,
		Resolve:   a.resolveLaunch,
		Logger:    a.rt.logger,
		Locate:    a.locateDocApp,
		Uninstall: func(r docapps.Record) error { return a.uninstallDocApp(r, true) },
	}
	d.server = srv
	go srv.Serve(d.listener)
	go a.sweepDocApps()
}

// openLauncher opens an installed app through Launch Services, which starts it or
// brings its running window forward. Tests replace it.
var openLauncher = func(path string) error {
	out, err := exec.Command("/usr/bin/open", path).CombinedOutput()
	if err != nil {
		return fmt.Errorf("open %s: %v: %s", path, err, out)
	}
	return nil
}

// registerLauncher tells Launch Services and Spotlight about a new launcher.
// Tests replace it, so a test launcher never enters the Launch Services database.
var registerLauncher = docapps.Register

var bundleIDKey = regexp.MustCompile(`<key>CFBundleIdentifier</key>\s*<string>([^<]+)</string>`)

// bundleIdentifier reads the app bundle's CFBundleIdentifier, or empty.
func bundleIdentifier(bundle string) string {
	if bundle == "" {
		return ""
	}
	data, err := os.ReadFile(filepath.Join(bundle, "Contents", "Info.plist"))
	if err != nil {
		return ""
	}
	if m := bundleIDKey.FindSubmatch(data); m != nil {
		return string(m[1])
	}
	return ""
}
