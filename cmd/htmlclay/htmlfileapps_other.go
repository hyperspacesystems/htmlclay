//go:build !darwin

package main

import (
	"errors"
	"path/filepath"

	"github.com/panphora/htmlclay/internal/htmlfileapps"
	"github.com/panphora/htmlclay/internal/platform"
)

// startHTMLFileApps opens the install records where this computer can show an
// app window. No listener: every window here is a process this HTML Clay
// starts, and it talks over its own pipes.
func (a *app) startHTMLFileApps() {
	if !htmlfileapps.Available() || !appWindowsCanOpen() {
		return
	}
	stopDownloads, err := platform.WatchDownloads(filepath.Join(htmlfileapps.Dir(a.rt.configDir), "downloads-seen.json"), platform.DownloadsDir(a.rt.home))
	if err != nil {
		a.rt.logger.Printf("HTML file apps: not noting downloads: %v", err)
	}
	store, err := htmlfileapps.OpenStoreSeen(a.rt.configDir, a.firstSight)
	if err != nil {
		stopDownloads()
		a.rt.logger.Printf("HTML file apps: %v", err)
		return
	}
	grants, err := htmlfileapps.OpenGrants(a.rt.configDir)
	if err != nil {
		stopDownloads()
		a.rt.logger.Printf("HTML file apps: %v", err)
		return
	}
	a.htmlFileApps = &htmlFileAppsHost{store: store, grants: grants, appsFolder: htmlfileapps.AppsFolder(a.rt.home), served: htmlfileapps.NewServed(), children: map[string]*appChild{},
		stopDownloads: stopDownloads}
}

// serveHTMLFileApps serves app windows once the sites are up, and opens again
// the windows a restart closed.
func (a *app) serveHTMLFileApps() {
	d := a.htmlFileApps
	if d == nil {
		return
	}
	d.server = a.appWindowServer()
	go a.sweepHTMLFileApps()
	go a.reopenAppWindows()
}

var errHTMLFileAppsMacOnly = errors.New("this computer cannot show app windows")

func openLauncher(string) error { return errHTMLFileAppsMacOnly }

var (
	appsForBundleID = func(string) []string { return nil }
	// trashPath is the FreeDesktop Trash on Linux (htmlfileapps_linux.go sets
	// it) and the Recycle Bin on Windows (Lane 8a).
	trashPath       = func(string) error { return errHTMLFileAppsMacOnly }
	bookmarkFor     = func(string) ([]byte, error) { return nil, errHTMLFileAppsMacOnly }
	resolveBookmark = func([]byte) (string, bool, error) { return "", false, errHTMLFileAppsMacOnly }
)

// workerPath is empty here: the app's worker runs inside its window process.
var workerPath = func() (string, error) { return "", errHTMLFileAppsMacOnly }

// workerBinary is the worker path a launch names, or empty.
func workerBinary() string { return "" }
