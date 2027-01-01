package main

import (
	"github.com/panphora/htmlclay/internal/appcore"
	"github.com/panphora/htmlclay/internal/htmlfileapps"
)

// dangerOn reports the danger switch: every installed app from somewhere else
// counts as yours when Hyperclay Desktop decides what it may do. It is read each time a
// decision is made and never written into an app's record, so turning it off
// puts every app back where it was.
func (a *app) dangerOn() bool { return a.rt.cfg.DangerAppsOn() }

// ownerNow is the owner Hyperclay Desktop acts on for rec: yours while the danger
// switch is on, else the record's own. Where a file came from (the files it
// may reach, install, claim and code bookkeeping, the tab placeholder,
// services) still reads rec.Owner.
func (a *app) ownerNow(rec htmlfileapps.Record) htmlfileapps.Owner {
	if a.dangerOn() {
		return htmlfileapps.OwnerYours
	}
	return rec.Owner
}

// setDangerApps is apps.setDanger. An open window of an app that is not yours
// starts again, because a window takes its owner, network limit and WebRTC
// setting when it starts.
func (a *app) setDangerApps(on bool) *appcore.Refusal {
	if a.rt.cfg.DangerAppsOn() == on {
		return nil
	}
	a.rt.cfg.SetDangerApps(on)
	a.saveConfig("the danger switch")
	if d := a.htmlFileApps; d != nil {
		for _, rec := range d.store.List() {
			if rec.Owner != htmlfileapps.OwnerYours {
				a.reopenAppWindow(rec, "the danger switch changed")
			}
		}
	}
	return nil
}
