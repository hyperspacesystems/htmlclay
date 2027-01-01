//go:build darwin || linux

package main

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"testing"

	"github.com/panphora/htmlclay/internal/appcore"
	"github.com/panphora/htmlclay/internal/htmlfileapps"
	"github.com/panphora/htmlclay/internal/session"
	"github.com/panphora/htmlclay/internal/tier"
)

// app.install from the Mac app asks the install question the page's Install as
// App… asks and writes the same record; "I made this" on a marked file installs
// it as yours and claimed, and a launch keeps it so; a missing file, one that is not an HTML file, one
// outside the home folder, one in a folder Hyperclay Desktop keeps for itself, and any
// file while HTML file apps are turned off are refused before any question; and
// the person's own request asks again right after they declined the page's
// question. Bugs that fail it: the action installing without the question,
// installMine not setting Claimed, the action taking any path, which builds a
// launcher that can never open, or the page's 30 quiet seconds swallowing the
// person's request. A tab sees a file installed with "I made this" as the
// person's own, for that path only; bug: installMine leaving the tab warning
// about a download.
func TestAppInstallAction(t *testing.T) {
	a, doc, opened := htmlFileAppsTestApp(t)
	act := func(path string) *appcore.Refusal {
		args, _ := json.Marshal(map[string]string{"path": path})
		_, refusal := a.do(context.Background(), appcore.Action{Type: "app.install", Args: args}, ChannelShell)
		return refusal
	}
	notes := filepath.Join(filepath.Dir(doc), "notes.txt")
	if err := os.WriteFile(notes, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	if refusal := act(notes); refusal == nil || refusal.Code != appcore.RefuseAppNotHTML {
		t.Fatalf("app.install of a text file = %+v, want it refused", refusal)
	}
	if refusal := act(filepath.Join(filepath.Dir(doc), "gone.html")); refusal == nil || refusal.Code != appcore.RefuseFileMissing {
		t.Fatalf("app.install of a missing file = %+v, want it refused as missing", refusal)
	}
	outside := filepath.Join(t.TempDir(), "usb.htmlclay")
	if err := os.WriteFile(outside, []byte("<title>USB</title>"), 0o644); err != nil {
		t.Fatal(err)
	}
	if refusal := act(outside); refusal == nil || refusal.Code != appcore.RefuseFileOutsideHome {
		t.Fatalf("app.install of a file outside home = %+v, want it refused", refusal)
	}
	kept := filepath.Join(a.rt.home, "kept")
	a.rt.guard = func(dir string) bool { return session.EqualOrUnder(dir, kept) }
	backup := filepath.Join(kept, "versions", "backup.htmlclay")
	if err := os.MkdirAll(filepath.Dir(backup), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(backup, []byte("<title>Backup</title>"), 0o644); err != nil {
		t.Fatal(err)
	}
	if refusal := act(backup); refusal == nil || refusal.Code != appcore.RefuseProtectedFolder {
		t.Fatalf("app.install of a file in a folder Hyperclay Desktop keeps = %+v, want it refused", refusal)
	}
	a.rt.cfg.SetHTMLFileAppsEnabled(false)
	if refusal := act(doc); refusal == nil || refusal.Code != appcore.RefuseAppsOff {
		t.Fatalf("app.install with HTML file apps turned off = %+v, want the apps-off refusal", refusal)
	}
	a.rt.cfg.SetHTMLFileAppsEnabled(true)
	if pending := a.registry().Pending(); len(pending) != 0 {
		t.Fatalf("a refused path asked %+v", pending)
	}

	shared := filepath.Join(filepath.Dir(doc), "shared.htmlclay")
	again := filepath.Join(filepath.Dir(doc), "shared-again.htmlclay")
	for _, p := range []string{shared, again} {
		if err := os.WriteFile(p, []byte(`<!DOCTYPE html><title>Shared</title><script>document.title = "x"</script>`), 0o644); err != nil {
			t.Fatal(err)
		}
		markDownloaded(t, p)
	}
	if refusal := act(shared); refusal != nil {
		t.Fatalf("app.install = %+v", refusal)
	}
	if offered := answerInstallOffers(t, a, installAnswerMine); !slices.Contains(offered, installAnswerMine) {
		t.Fatalf("a marked file was offered %v", offered)
	}
	rec := installedFor(t, a, shared)
	if rec.Owner != htmlfileapps.OwnerYours || !rec.Claimed || rec.Mark == "" {
		t.Fatalf("I made this installed %+v, want yours and claimed", rec)
	}
	if launch := a.resolveLaunch(rec); launch.Owner != string(htmlfileapps.OwnerYours) {
		t.Fatalf("a launch after I made this = %+v, want yours", launch)
	}
	if after, _ := a.htmlFileApps.store.Get(rec.ID); after.Owner != htmlfileapps.OwnerYours || !after.Claimed {
		t.Fatalf("a launch after I made this left the app %+v, want it yours and claimed", after)
	}
	waitFor(t, "a tab to see the claimed file as the person's own", func() bool {
		v, _ := a.readTier(shared)
		return v.Tier == tier.Mine
	})
	if v, _ := a.readTier(again); v.Tier == tier.Mine {
		t.Fatalf("another download of the same code = %+v, want it still a stranger's", v)
	}

	if refusal := act(doc); refusal != nil {
		t.Fatalf("app.install = %+v", refusal)
	}
	answerInstallOffers(t, a, installAnswerDeny)
	waitFor(t, "the decline", func() bool { return a.htmlFileApps.recentlyDeclined(canonicalPath(doc)) })
	if refusal := act(doc); refusal != nil {
		t.Fatalf("app.install after a decline = %+v", refusal)
	}
	if offered := answerInstallOffers(t, a, installAnswerInstall); !reflect.DeepEqual(offered, []string{installAnswerDeny, installAnswerInstall}) {
		t.Fatalf("a file made here was offered %v", offered)
	}
	if rec := installedFor(t, a, doc); rec.Owner != htmlfileapps.OwnerYours || rec.Claimed || !reflect.DeepEqual(rec.Code.Accepted, []string{hashV2(t, doc)}) {
		t.Fatalf("app.install wrote %+v", rec)
	}
	waitOpened(t, opened, 4)
}
