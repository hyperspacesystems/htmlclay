//go:build !darwin

package main

import (
	"errors"
	"path/filepath"
	"runtime"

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
	store, grants, err := htmlfileapps.Open(a.rt.configDir, a.firstSight)
	if err != nil {
		stopDownloads()
		a.rt.logger.Printf("HTML file apps: %v", err)
		return
	}
	a.htmlFileApps = &htmlFileAppsHost{store: store, grants: grants, appsFolder: htmlfileapps.AppsFolder(a.rt.home), served: htmlfileapps.NewServed(), children: map[string]*appChild{},
		stopDownloads: stopDownloads}
	a.initHTMLFileAppAddresses()
}

// serveHTMLFileApps serves app windows once the sites are up, and opens again
// the windows a restart closed.
func (a *app) serveHTMLFileApps() {
	d := a.htmlFileApps
	if d == nil {
		return
	}
	d.server = a.appWindowServer()
	a.initHTMLFileAppAddresses()
	a.backfillAppReach()
	a.startAppFileWatches()
	if runtime.GOOS == "windows" {
		a.sweepWindowsWebViewProfiles()
	}
	d.startupDone = make(chan struct{})
	go func() {
		defer close(d.startupDone)
		a.repairHTMLFileAppLaunchers()
		a.reopenAppWindows()
	}()
}

// repairLauncher points one app's launcher at the program running now. Tests
// replace it.
var repairLauncher = htmlfileapps.RepairLauncher

// repairHTMLFileAppLaunchers points each installed app's launcher at the
// program running now, so an app still opens after HTML Clay moved or a new
// AppImage replaced the old one. It rewrites only a launcher that still names
// its own install, and never touches the app's data.
func (a *app) repairHTMLFileAppLaunchers() {
	d := a.htmlFileApps
	if d == nil {
		return
	}
	d.building.Lock()
	defer d.building.Unlock()
	for _, r := range d.store.List() {
		if !htmlfileapps.LauncherOf(r.LauncherPath, r.ID) {
			continue
		}
		changed, err := repairLauncher(r.LauncherPath, d.launcherInfo(r.ID, r.Name))
		if err != nil {
			a.rt.logger.Printf("HTML file apps: could not point %s at this HTML Clay: %v", r.Name, err)
		} else if changed {
			a.rt.logger.Printf("HTML file apps: %s now opens with this HTML Clay", r.Name)
		}
	}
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
