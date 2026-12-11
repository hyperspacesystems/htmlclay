//go:build darwin || linux

package main

import (
	"context"
	"encoding/json"
	"errors"
	"testing"
	"time"

	"github.com/panphora/htmlclay/internal/appcore"
	"github.com/panphora/htmlclay/internal/htmlfileapps"
	"github.com/panphora/htmlclay/internal/svcrun"
)

// Turning "Allow HTML file apps" off stops installed apps, as its Settings
// banner says: Open is refused with apps-off, a launcher's hello is refused
// with appsOff, and a power call from a window that stayed open is refused,
// while the window's own facts still answer so it can save and close. Turning
// apps on again lets the app open. Bugs that fail it: a switch read only by
// Install (2.2.1, where an app opened from Start and read the clipboard with
// the switch off), or a check in only one of the launch paths.
func TestAppsSwitchOffStopsInstalledApps(t *testing.T) {
	r := newBridgeRig(t, appBridgeHTML)
	a := r.a
	setApps := func(on bool) {
		t.Helper()
		value, _ := json.Marshal(on)
		if refusal := a.setPreference(appcore.Effect{Key: "htmlFileApps", Value: value}); refusal != nil {
			t.Fatalf("setting apps to %v: %+v", on, refusal)
		}
	}
	setApps(false)
	if err := a.openApp(r.rec); !errors.Is(err, errAppsOff) {
		t.Fatalf("Open with apps off = %v, want errAppsOff", err)
	}
	if refusal := appRefusal(errAppsOff); refusal.Code != appcore.RefuseAppsOff {
		t.Fatalf("Settings refusal = %+v, want %s", refusal, appcore.RefuseAppsOff)
	}
	if _, refusal := a.do(context.Background(), coreAction(t, "open-off", "app.open", map[string]any{"id": r.rec.ID}), ChannelShell); refusal == nil || refusal.Code != appcore.RefuseAppsOff {
		t.Fatalf("app.open with apps off = %+v, want %s", refusal, appcore.RefuseAppsOff)
	}
	if launch := a.resolveLaunch(r.rec); launch.Type != "refuse" || launch.Code != htmlfileapps.RefuseAppsOff {
		t.Fatalf("launcher answer with apps off = %+v, want a refusal with %s", launch, htmlfileapps.RefuseAppsOff)
	}
	r.sess.page("1", "")
	r.sess.Frame(htmlfileapps.Frame{Type: "call", ID: "1.1", Power: "files", Method: "use"})
	if reply := r.replyWithin("1.1", 5*time.Second); reply.OK || reply.Code != "unavailable" {
		t.Fatalf("a files call with apps off = %+v, want unavailable", reply)
	}
	r.sess.Frame(htmlfileapps.Frame{Type: "call", ID: "1.2", Power: "app", Method: "use"})
	if reply := r.replyWithin("1.2", 5*time.Second); !reply.OK {
		t.Fatalf("the window's own facts with apps off = %+v, want an answer", reply)
	}
	setApps(true)
	if err := a.openApp(r.rec); err != nil {
		t.Fatalf("Open after turning apps on = %v", err)
	}
	if launch := a.resolveLaunch(r.rec); launch.Type != "launch" {
		t.Fatalf("launcher answer after turning apps on = %+v", launch)
	}
}

// TestPauseLeavesServicesRunningWhileAppsAreOn: a pause that runs after the
// switch was turned back on closes nothing, so a background service keeps
// running. Bug that fails it: a pause that closes the service manager without
// asking whether apps are on again.
func TestPauseLeavesServicesRunningWhileAppsAreOn(t *testing.T) {
	useRealServiceRunner(t)
	a, _, _ := htmlFileAppsTestApp(t)
	const keepRunning = `{"window":"none","can":["files"],"provides":{"name":"local-search","keepRunning":true,"ops":{"find":{"label":"Find","args":{"q":{"type":"string"}}}}}}`
	rec := installBridgeService(t, a, "bridge-search", keepRunning, bridgeServiceCode)
	a.ensureServiceRunning(rec)
	waitFor(t, "the service to run", func() bool {
		status, _ := a.serviceRunnerState(rec.ID)
		return status == string(svcrun.StatusRunning)
	})
	a.pauseHTMLFileApps()
	if status, _ := a.serviceRunnerState(rec.ID); status != string(svcrun.StatusRunning) {
		t.Fatalf("pause with apps on left the service %q, want running", status)
	}
}
