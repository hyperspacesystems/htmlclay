//go:build darwin || linux

package main

import (
	"testing"
	"time"

	"github.com/panphora/htmlclay/internal/htmlfileapps"
)

// The danger switch makes an app from somewhere else count as yours wherever
// Hyperclay Desktop decides what it may do, while its record still says where it came
// from: its pages lose the network limit, the offline warmer fetches for it,
// its launch says yours (so its window keeps WebRTC), Decide sees the switch,
// and an open window starts again to take all of that. Turning the switch off
// puts every one back. Bugs that fail it: one check left on rec.Owner, so one
// surface keeps the limit while the others drop it; the switch written into
// the record, so turning it off leaves the app yours; or an open window that
// keeps running under its old launch.
func TestTheDangerSwitchMakesAppsFromElsewhereCountAsYours(t *testing.T) {
	r := newElsewhereRig(t, appBridgeHTML)
	a := r.a
	if r.rec.Owner != htmlfileapps.OwnerElsewhere {
		t.Fatalf("the rig installed an app owned by %q, want elsewhere", r.rec.Owner)
	}
	appURL, refusal := a.documentURL(r.rec.DocumentPath)
	if refusal != nil {
		t.Fatalf("documentURL: %+v", refusal)
	}
	opened := make(chan string, 4)
	prevOpen, prevAlive := openAppWith, launcherAlive
	openAppWith = func(_ *app, rec htmlfileapps.Record) error { opened <- rec.ID; return nil }
	launcherAlive = func(int) bool { return false }
	t.Cleanup(func() { openAppWith, launcherAlive = prevOpen, prevAlive })

	acts := func(on bool) {
		t.Helper()
		if limited := a.documentPolicy(r.rec.DocumentPath, appURL) != ""; limited == on {
			t.Fatalf("with the switch %v the page's network limit is %v", on, limited)
		}
		if skips := a.warmSkips(r.rec.DocumentPath); skips == on {
			t.Fatalf("with the switch %v the offline warmer skips the app: %v", on, skips)
		}
		want := htmlfileapps.OwnerElsewhere
		if on {
			want = htmlfileapps.OwnerYours
		}
		if launch := a.resolveLaunch(r.rec); launch.Type != "launch" || launch.Owner != string(want) {
			t.Fatalf("with the switch %v the launch is %+v, want owner %s", on, launch, want)
		}
		if in, _ := r.sess.input(r.rec, "clipboard", ""); in.Danger != on {
			t.Fatalf("with the switch %v Decide's input says danger %v", on, in.Danger)
		}
		if rec, _ := a.htmlFileApps.store.Get(r.rec.ID); rec.Owner != htmlfileapps.OwnerElsewhere {
			t.Fatalf("the switch changed the app's record to owner %q", rec.Owner)
		}
	}
	acts(false)
	if refusal := a.setDangerApps(true); refusal != nil {
		t.Fatalf("turning the switch on: %+v", refusal)
	}
	acts(true)
	waitFor(t, "Quit to reach the open window", func() bool {
		for _, f := range r.sent() {
			if f.Type == "push" && f.Name == "quit" {
				return true
			}
		}
		return false
	})
	r.sess.Close()
	select {
	case id := <-opened:
		if id != r.rec.ID {
			t.Fatalf("opened %s again, want %s", id, r.rec.ID)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the app's window did not open again after the switch turned on")
	}
	if refusal := a.setDangerApps(false); refusal != nil {
		t.Fatalf("turning the switch off: %+v", refusal)
	}
	acts(false)
}
