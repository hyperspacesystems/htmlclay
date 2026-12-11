//go:build darwin || linux

package main

import (
	"context"
	"testing"

	"github.com/panphora/htmlclay/internal/htmlfileapps"
	"github.com/panphora/htmlclay/internal/recents"
)

// A Recent row for an installed app's file says which app it is, and opening
// the row opens the app the way a double-click does. Bug that fails it:
// document.open serving the file in the browser, which every Recent list (the
// Mac menu and panel, the tray, the dashboard) used to do.
func TestRecentRowOfAnInstalledAppOpensTheApp(t *testing.T) {
	r := newBridgeRig(t, appBridgeHTML)
	a := r.a
	store, err := recents.Open(t.TempDir())
	if err != nil {
		t.Fatalf("open the recent documents record: %v", err)
	}
	a.core.mu.Lock()
	a.core.recents = store
	a.core.mu.Unlock()
	a.noteOpen(r.doc, recents.HowFile, true)

	opened := make(chan string, 1)
	prevOpen := openAppWith
	openAppWith = func(_ *app, rec htmlfileapps.Record) error { opened <- rec.ID; return nil }
	t.Cleanup(func() { openAppWith = prevOpen })
	var browsed []string
	a.rt.launchBrowser = func(u string) error { browsed = append(browsed, u); return nil }

	row := recentRow(t, a, r.doc)
	if row.AppID != r.rec.ID {
		t.Fatalf("the Recent row's app = %q, want %q", row.AppID, r.rec.ID)
	}
	if _, refusal := a.do(context.Background(), coreAction(t, "open-app-row", "document.open", map[string]string{"id": row.ID}), ChannelTray); refusal != nil {
		t.Fatalf("document.open refused: %+v", refusal)
	}
	select {
	case id := <-opened:
		if id != r.rec.ID {
			t.Fatalf("document.open opened app %q, want %q", id, r.rec.ID)
		}
	default:
		t.Fatal("document.open did not open the installed app")
	}
	if len(browsed) != 0 {
		t.Fatalf("document.open also sent the file to the browser: %v", browsed)
	}
}
