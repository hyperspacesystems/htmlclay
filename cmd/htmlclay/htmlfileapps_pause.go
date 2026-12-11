package main

import (
	"sync"

	"github.com/panphora/htmlclay/internal/htmlfileapps"
)

// pauseHTMLFileApps is turning HTML file apps off in Settings: every open app
// window closes the way its Quit menu does (it saves, or asks the person), and
// every background service stops. From then on openApp, resolveLaunch,
// dispatch and the service calls refuse, so nothing starts again until the
// switch is back on. Page commands are not apps and keep running (item 88).
// A switch turned back on while this runs wins: the pause stops before closing
// services, and a window that stayed open loses its running commands and its
// outside-window powers.
func (a *app) pauseHTMLFileApps() {
	d := a.htmlFileApps
	if d == nil || d.closing.Load() {
		return
	}
	d.appsSwitchMu.Lock()
	defer d.appsSwitchMu.Unlock()
	if a.rt.cfg.HTMLFileAppsEnabled() {
		return
	}
	a.closeServiceManager()
	if d.server != nil {
		var wg sync.WaitGroup
		for _, r := range d.store.List() {
			if r.Windowless || !d.server.Running(r.ID) {
				continue
			}
			wg.Add(1)
			go func() {
				defer wg.Done()
				if a.rt.cfg.HTMLFileAppsEnabled() {
					return
				}
				if !d.server.Quit(r.ID, appQuitWait) {
					if a.rt.cfg.HTMLFileAppsEnabled() {
						return
					}
					a.rt.logger.Printf("HTML file apps: %s stayed open after apps were turned off", r.Name)
					a.stopStayedOpenApp(r.ID)
				}
			}()
		}
		wg.Wait()
	}
	a.changed()
}

// stopStayedOpenApp stops what an app window that stayed open after apps were
// turned off may still run: its commands and its powers outside its window, as
// revoking its full access does.
func (a *app) stopStayedOpenApp(id string) {
	d := a.htmlFileApps
	if d == nil {
		return
	}
	if v, ok := d.sessions.Load(id); ok {
		if s, ok := v.(*appSession); ok {
			s.stopCommands("apps-off")
			s.dropOutsideWindow()
		}
	}
}

// resumeHTMLFileApps is turning HTML file apps back on: the background
// services that keep running start again. App windows open again only when the
// person opens them.
func (a *app) resumeHTMLFileApps() {
	d := a.htmlFileApps
	if d == nil || d.closing.Load() {
		return
	}
	d.appsSwitchMu.Lock()
	defer d.appsSwitchMu.Unlock()
	for _, r := range d.store.List() {
		if keepsRunning(r) {
			go a.ensureServiceRunning(r)
		}
	}
}

// keepsRunning reports whether r is a background service of yours that asked
// to keep running and has no code change waiting for an answer.
func keepsRunning(r htmlfileapps.Record) bool {
	return r.IsService() && r.Owner == htmlfileapps.OwnerYours && r.Provides != nil && r.Provides.KeepRunning && !htmlfileapps.NeedsAnswer(r)
}
