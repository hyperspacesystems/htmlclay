//go:build !darwin

package main

import (
	"errors"
	"path/filepath"
	"runtime"
	"time"

	"github.com/panphora/htmlclay/internal/htmlfileapps"
	"github.com/panphora/htmlclay/internal/platform"
)

// startHTMLFileApps opens the install records where this computer can show an
// app window. No listener: every window here is a process this Hyperclay Desktop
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
		a.emptyTrashedApps(time.Now())
		// A run that restarts for its new name leaves the list to that start.
		if !a.waitsForNewName() {
			a.reopenAppWindows()
		}
		a.moveAppsFolder()
	}()
}

// launcherRunning is false here: a shortcut or a desktop file never runs, so it
// can move while its app is open. Tests shared with the Mac replace it.
var launcherRunning = func(string) bool { return false }

// repairLauncher points one app's launcher at the program running now. Tests
// replace it.
var repairLauncher = htmlfileapps.RepairLauncher

// repairHTMLFileAppLaunchers points each installed app's launcher at the
// program running now, so an app still opens after Hyperclay Desktop moved or a new
// AppImage replaced the old one. A launcher the person renamed is found by its
// install id first. It rewrites only a launcher that names its own install,
// and never touches the app's data.
func (a *app) repairHTMLFileAppLaunchers() {
	d := a.htmlFileApps
	if d == nil {
		return
	}
	d.building.Lock()
	defer d.building.Unlock()
	for _, listed := range d.store.List() {
		r, ok := a.healLauncher(listed)
		if !ok {
			continue
		}
		changed, err := repairLauncher(r.LauncherPath, d.launcherInfo(r.ID, r.Name))
		if err != nil {
			a.rt.logger.Printf("HTML file apps: could not point %s at this Hyperclay Desktop: %v", r.Name, err)
		} else if changed {
			a.rt.logger.Printf("HTML file apps: %s now opens with this Hyperclay Desktop", r.Name)
			if err := registerLauncher(r.LauncherPath); err != nil {
				a.rt.logger.Printf("HTML file apps: the desktop may show the old %s for a while: %v", r.Name, err)
			}
		}
	}
}

// launchersOf lists the launchers in the apps folder that name r's install,
// whatever the person renamed them to.
func (d *htmlFileAppsHost) launchersOf(r htmlfileapps.Record) []string {
	return htmlfileapps.LaunchersIn(d.appsFolder, r.ID)
}

// trashedLauncher is empty here: Windows and Linux never forget an app when
// its shortcut goes away. A renamed shortcut is found again by its install id
// (launchersOf), and a deleted one leaves the app in Settings, where the person
// removes it.
func (d *htmlFileAppsHost) trashedLauncher(home string, r htmlfileapps.Record) string {
	return ""
}

var errHTMLFileAppsMacOnly = errors.New("this computer cannot show app windows")

func openLauncher(string) error { return errHTMLFileAppsMacOnly }

var (
	// appsForBundleID is Launch Services, which only the Mac has: Windows and
	// Linux find a renamed launcher by its install id (launchersOf). Tests
	// shared with the Mac replace it.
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
