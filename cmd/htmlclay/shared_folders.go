package main

import (
	"path/filepath"

	"github.com/panphora/htmlclay/internal/appcore"
	"github.com/panphora/htmlclay/internal/platform"
	"github.com/panphora/htmlclay/internal/syncdetect"
)

// teamService is what a Hyperclay team folder's shared switch names.
const teamService = "Hyperclay"

// sharedOn reports whether the shared folder switch is on for the folder
// holding path: your apps there then ask before running code they did not get
// from you (design 2.10).
func (a *app) sharedOn(path string) bool {
	return a.rt.cfg.SharedOn(path, platform.DirIdentity)
}

// sharedService names what shares dir: a sync service or a git remote, by the
// rule in internal/syncdetect, or a Hyperclay team. "" when nothing does.
func (a *app) sharedService(dir string) string {
	if dir == "" {
		return ""
	}
	if _, team := a.teamFolderFor(dir); team {
		return teamService
	}
	service, _ := syncdetect.Detect(dir, a.rt.home)
	return service
}

// sharedFacts fills a folder's shared switch: only a folder on this computer
// that something shares has one.
func (a *app) sharedFacts(ff *appcore.FolderFact) {
	if ff.Path == "" || !ff.OnThisComputer || ff.Missing || ff.IdentityChanged {
		return
	}
	if ff.Team {
		ff.SharedService = teamService
	} else {
		ff.SharedService, _ = syncdetect.Detect(ff.Path, a.rt.home)
	}
	// A switch left on stays on screen after detection stops naming the
	// service (a renamed sync folder, a removed git remote), so the person
	// can still turn it off.
	if f, ok := a.rt.cfg.SharedFolderFor(ff.Path, platform.DirIdentity); ok && f.On && ff.SharedService == "" {
		ff.SharedService = f.Service
	}
	if ff.SharedService != "" {
		ff.SharedOn = a.rt.cfg.SharedFolderOn(ff.Path, platform.DirIdentity)
	}
}

// setFolderShared turns a folder's shared switch on or off.
func (a *app) setFolderShared(e appcore.Effect) *appcore.Refusal {
	if err := a.rt.cfg.SetShared(e.Path, e.Name, e.On, platform.DirIdentity); err != nil {
		a.rt.logger.Printf("Could not change the shared switch for %s: %v", e.Path, err)
		return &appcore.Refusal{Code: appcore.RefuseFailed}
	}
	a.saveConfig("the shared folder switch")
	return nil
}

// turnOnShared turns the shared switch on for a folder just added from the
// Add Folder sheet, when something shares it.
func (a *app) turnOnShared(path string) {
	canonical, err := a.rt.policy.Canonical(path)
	if err != nil {
		canonical = path
	}
	service := a.sharedService(canonical)
	if service == "" {
		return
	}
	if err := a.rt.cfg.SetShared(canonical, service, true, platform.DirIdentity); err != nil {
		a.rt.logger.Printf("Could not turn on the shared switch for %s: %v", canonical, err)
		return
	}
	a.saveConfig("the shared folder switch")
}

// appShared is an installed app's shared switch, for the folder its file is
// in: shown when something shares that folder, or when a switch that covers
// the file is on (detection may have stopped naming the service, or the
// folder's own row was removed), so the person can always turn it off.
func (a *app) appShared(doc string) *appcore.FolderShared {
	dir := filepath.Dir(doc)
	service, _ := syncdetect.Detect(dir, a.rt.home)
	rec, found := a.rt.cfg.NearestShared(dir, platform.DirIdentity)
	if service == "" && found && rec.On {
		service = rec.Service
	}
	if service == "" {
		return nil
	}
	return &appcore.FolderShared{Service: service, On: found && rec.On}
}
