package main

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/panphora/htmlclay/internal/appcore"
)

// A person removes their synced folder from the app and wants it back. Before, no
// screen listed the account's folder again, so it could never be set up.
func TestARemovedSyncedFolderCanBeSetUpAgain(t *testing.T) {
	t.Setenv("HTMLCLAY_STUB_BIND_LOG", filepath.Join(t.TempDir(), "bind"))
	a, setDiscovery, _ := connectTestApp(t, true)
	if refusal := connectThroughDo(t, a, "c1", "", connectKeyOne); refusal != nil {
		t.Fatalf("connect refused: %+v", refusal)
	}
	row := savedSync(t, a).Accounts[0]
	dir := filepath.Join(a.rt.home, "Maya")
	page := filepath.Join(dir, "index.html")
	writeTestFile(t, page, "<p>mine</p>")
	do := func(id, action string, args map[string]any) {
		t.Helper()
		if _, refusal := a.do(context.Background(), coreAction(t, id, action, args), ChannelTray); refusal != nil {
			t.Fatalf("%s %s refused: %+v", id, action, refusal)
		}
	}
	setUp := func(id string) {
		t.Helper()
		do(id, "folder.setUpTeam", map[string]any{"id": row.FolderID, "path": dir, "existing": true, "confirmed": true})
		waitForBinds(t, a)
		rows := savedSync(t, a).SyncSessions
		if len(rows) != 1 || !rows[0].Enabled || rows[0].RootID != row.FolderID {
			t.Fatalf("%s: session rows = %+v", id, rows)
		}
	}
	// The account's folder in the list: "" when no row names it.
	listed := func() (path string, found bool) {
		for _, f := range a.facts().Folders {
			if f.ID == row.FolderID && f.Origin.Kind == appcore.OriginAccount {
				return f.Path, true
			}
		}
		return "", false
	}
	offeredAgain := func(when string) {
		t.Helper()
		if path, found := listed(); !found || path != "" {
			t.Fatalf("%s: the account's folder is not offered again: listed %v at %q", when, found, path)
		}
		if s := savedSync(t, a).SyncSessions; len(s) != 1 || s[0].Enabled || s[0].OffAtDisconnect != 0 {
			t.Fatalf("%s: session rows = %+v", when, s)
		}
	}

	setUp("s1")
	do("r1", "folder.stopTrusting", map[string]any{"id": row.FolderID, "confirmed": true})
	offeredAgain("removed while it synced")
	setUp("s2")
	if path, found := listed(); !found || path == "" {
		t.Fatalf("set up again, the folder is listed %v at %q", found, path)
	}

	// Removed, then the person disconnects and connects again: nothing starts by itself.
	do("r2", "folder.stopTrusting", map[string]any{"id": row.FolderID, "confirmed": true})
	if refusal := a.disconnectSync(); refusal != nil {
		t.Fatalf("disconnect refused: %+v", refusal)
	}
	if refusal := connectThroughDo(t, a, "c2", "", connectKeyOne); refusal != nil {
		t.Fatalf("connect again refused: %+v", refusal)
	}
	offeredAgain("removed, disconnected and connected again")
	setUp("s3")

	// Removed while disconnected, too.
	if refusal := a.disconnectSync(); refusal != nil {
		t.Fatalf("disconnect refused: %+v", refusal)
	}
	do("r3", "folder.stopTrusting", map[string]any{"id": row.FolderID, "confirmed": true})
	if refusal := connectThroughDo(t, a, "c3", "", connectKeyOne); refusal != nil {
		t.Fatalf("connect again refused: %+v", refusal)
	}
	offeredAgain("removed while disconnected")
	setUp("s4")

	// Removed while the person's own server is connected, it stays off on the way back.
	setDiscovery(discoverOwn)
	if refusal := connectToServer(t, a, "c4", "acme.com", connectKeyTwo); refusal != nil {
		t.Fatalf("connect to acme.com refused: %+v", refusal)
	}
	do("r4", "folder.stopTrusting", map[string]any{"id": row.FolderID, "confirmed": true})
	setDiscovery(discoverMaya)
	if refusal := connectToServer(t, a, "c5", "hyperclay.com", connectKeyOne); refusal != nil {
		t.Fatalf("connect back refused: %+v", refusal)
	}
	offeredAgain("removed while another server was connected")
	setUp("s5")
	if data, err := os.ReadFile(page); err != nil || string(data) != "<p>mine</p>" {
		t.Fatalf("the person's file changed: %q %v", data, err)
	}
}
