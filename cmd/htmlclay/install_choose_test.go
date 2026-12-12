//go:build darwin || linux

package main

import (
	"context"
	"testing"
	"time"

	"github.com/panphora/htmlclay/internal/appcore"
	"github.com/panphora/htmlclay/internal/shellapi"
)

// Install an app… on the Mac's dashboard asks the Mac app to show its chooser,
// and a page that names the file itself is refused. Bugs that fail it: the
// dashboard's install answered "Do this in HTML Clay" on the Mac, as every
// grant from a page is there, or a page installing a path the person never
// chose.
func TestMacDashboardInstallAsksTheAppToChoose(t *testing.T) {
	r := newBridgeRig(t, appBridgeHTML)
	a := r.a
	a.shell = true
	// The Mac app runs the service with no dialogs of its own, which is what
	// sends Install an app… to its chooser; a Linux rig has native dialogs.
	a.nativeGrants = false
	frames, stop := a.rt.notices.subscribe()
	defer stop()

	if _, refusal := a.do(context.Background(), coreAction(t, "dash-choose", "app.install", map[string]any{}), ChannelDashboard); refusal != nil {
		t.Fatalf("Install an app… from the dashboard refused: %+v", refusal)
	}
	select {
	case frame := <-frames:
		if frame.Type != shellapi.FrameChooseAppToInstall {
			t.Fatalf("frame = %+v, want %q", frame, shellapi.FrameChooseAppToInstall)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("the Mac app was never asked to choose a file")
	}

	_, refusal := a.do(context.Background(), coreAction(t, "dash-path", "app.install", map[string]any{"path": r.doc}), ChannelDashboard)
	if refusal == nil || refusal.Code != appcore.RefuseBadArguments {
		t.Fatalf("a dashboard install naming a path = %+v, want %q", refusal, appcore.RefuseBadArguments)
	}
}

// The Mac's dashboard offers Install an app when the host can install, and still
// offers no other grant. Bug that fails it: the Apps page hiding its Install row
// on the Mac because every grant reads false there.
func TestMacDashboardOffersInstallButNoOtherGrant(t *testing.T) {
	a := &app{shell: true}
	s := appcore.Snapshot{Host: appcore.HostState{Can: map[string]bool{"app.install": true, "folder.serve": true}}}
	view := (&dashboardApp{a: a}).view(s)
	if !view.Host.Can["app.install"] {
		t.Fatal("the Mac dashboard hides Install an app")
	}
	if view.Host.Can["folder.serve"] {
		t.Fatal("the Mac dashboard offers folder.serve, which needs the Mac app's dialog")
	}
	a.shell = false
	if (&dashboardApp{a: a}).view(s).Host.Can["app.install"] {
		t.Fatal("a dashboard with no Mac app and no dialogs of its own offers Install an app")
	}
}
