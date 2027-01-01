package main

import (
	"time"

	"github.com/panphora/htmlclay/internal/htmlfileapps"
	"github.com/panphora/htmlclay/internal/update"
)

// updateStays reports whether this Hyperclay Desktop is past an update's verdict and
// kept. Every Mac bundle it builds holds a loader, which the older Hyperclay Desktop a
// rollback puts back cannot open, so nothing is rebuilt before the verdict or
// after a rollback; a later start does it.
func (a *app) updateStays() bool {
	st, _ := update.ReadState(update.UpdatesDir(a.rt.configDir))
	return st == nil || (st.Phase != update.PhaseRolledBack && st.Phase != update.PhaseApplying)
}

// waitForUpdateVerdict waits while an update is still being judged, or until
// this Hyperclay Desktop closes.
func (a *app) waitForUpdateVerdict() {
	for update.Unjudged(update.UpdatesDir(a.rt.configDir)) && !a.htmlFileApps.closing.Load() {
		time.Sleep(250 * time.Millisecond)
	}
}

// moveAppsFolder carries the installed apps from the folder that had the app's
// old name to the one with its new name, and records where each launcher is
// now. It waits for an update's verdict and moves nothing after a rollback, so
// the version that comes back finds its apps where it left them. An app that is
// open keeps the old folder for now; a later start moves it. A build that is not
// the account's own app leaves the folder alone, because the installed app's
// records name it.
func (a *app) moveAppsFolder() {
	d := a.htmlFileApps
	if d == nil || !a.ownsConfig() {
		return
	}
	old := htmlfileapps.OldAppsFolder(d.appsFolder)
	if old == "" {
		return
	}
	a.waitForUpdateVerdict()
	if d.closing.Load() || !a.updateStays() {
		return
	}
	d.building.Lock()
	defer d.building.Unlock()
	if launcherRunning(old) {
		return
	}
	if err := htmlfileapps.MoveAppsFolder(old, d.appsFolder); err != nil {
		a.rt.logger.Printf("HTML file apps: could not move everything from %s to %s: %v", old, d.appsFolder, err)
	}
	// Every record follows before the slower registering starts, so a start that
	// stops partway leaves no app that looks thrown away.
	moved := map[string]string{}
	for _, r := range d.store.List() {
		if htmlfileapps.LauncherAfterMove(r.LauncherPath, r.ID, d.appsFolder) == "" {
			continue
		}
		if now, ok := a.healLauncher(r); ok {
			moved[r.LauncherPath] = now.LauncherPath
		}
	}
	for was, now := range moved {
		_ = unregisterLauncher(was)
		if err := registerLauncher(now); err != nil {
			a.rt.logger.Printf("HTML file apps: Spotlight may not list %s yet: %v", now, err)
		}
	}
}
