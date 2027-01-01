package main

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/panphora/htmlclay/internal/appcore"
	"github.com/panphora/htmlclay/internal/served"
)

// TestM4RemovalHeld is 08-sync.md step 8.34: a removal of many attachments the
// engine holds is a Needs you item for its folder, and the person's choice,
// restore or delete, goes to the service as chosen.
func TestM4RemovalHeld(t *testing.T) {
	scratch := t.TempDir()
	removalLog := filepath.Join(scratch, "removal")
	answer := filepath.Join(scratch, "answer")
	t.Setenv("HTMLCLAY_STUB_BIND_LOG", filepath.Join(scratch, "bind"))
	t.Setenv("HTMLCLAY_STUB_REMOVAL_LOG", removalLog)
	t.Setenv("HTMLCLAY_STUB_REMOVAL", answer)
	a, setDiscovery, _ := connectTestApp(t, true)
	setDiscovery(`{"ok":true,"actor":{"id":12,"username":"maya","fullName":"Maya Lin"},"accounts":[` +
		`{"id":12,"kind":"personal","username":"maya","displayName":"maya","role":"owner","sync":{"enabled":true,"reason":null}}]}`)
	if refusal := connectThroughDo(t, a, "c1", "", connectKeyOne); refusal != nil {
		t.Fatalf("connect refused: %+v", refusal)
	}
	row := savedSync(t, a).Accounts[0]
	if refusal := setUpThroughDo(t, a, "s1", row.FolderID, filepath.Join(a.rt.home, "maya")); refusal != nil {
		t.Fatalf("set up refused: %+v", refusal)
	}
	waitForBinds(t, a)
	session := savedSync(t, a).SyncSessions[0]

	seq := int64(0)
	report := func(held ...served.SyncRemovalHeld) {
		seq++
		a.takeSyncReport(served.SyncReport{Seq: seq, Sessions: []served.SyncSessionReport{{
			SessionID: session.ID, RootID: row.FolderID, Status: "idle", Running: true,
			Paused: json.RawMessage("null"), RemovalsHeld: held,
		}}})
	}
	items := func() []appcore.WaitingItem {
		var held []appcore.WaitingItem
		for _, item := range a.snapshot().Waiting {
			if item.Kind == appcore.WaitingRemovalHeld {
				held = append(held, item)
			}
		}
		return held
	}
	answerWith := func(body string) {
		t.Helper()
		if err := os.WriteFile(answer, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	sent := func() []map[string]string {
		t.Helper()
		data, err := os.ReadFile(removalLog)
		if os.IsNotExist(err) {
			return nil
		}
		if err != nil {
			t.Fatal(err)
		}
		var lines []map[string]string
		for _, line := range strings.Split(strings.TrimSpace(string(data)), "\n") {
			var body map[string]string
			if err := json.Unmarshal([]byte(line), &body); err != nil {
				t.Fatalf("removal line %q: %v", line, err)
			}
			lines = append(lines, body)
		}
		return lines
	}
	n := 0
	const key = "0a1b2c3d4e5f"
	chooseFor := func(folder, key, choice string) *appcore.Refusal {
		t.Helper()
		n++
		_, refusal := a.do(context.Background(), coreAction(t, fmt.Sprintf("rm%d", n), "folder.resolveRemoval", map[string]string{"id": folder, "key": key, "choice": choice}), ChannelTray)
		return refusal
	}
	choose := func(folder, choice string) *appcore.Refusal {
		t.Helper()
		return chooseFor(folder, removalID(folder, key), choice)
	}
	code := func(r *appcore.Refusal) string {
		if r == nil {
			return "ok"
		}
		return r.Code
	}
	held := served.SyncRemovalHeld{Key: key, Reason: served.RemovalAttachments, Files: 24}

	t.Run("a held removal is one counted item in the folder's pane", func(t *testing.T) {
		if len(items()) != 0 {
			t.Fatalf("items before any hold: %+v", items())
		}
		report(held)
		got := items()
		if len(got) != 1 || got[0].SubjectID == nil || *got[0].SubjectID != row.FolderID || !strings.Contains(got[0].Title, "24") || got[0].Pane != appcore.PaneFolders {
			t.Fatalf("items = %+v", got)
		}
		if a.snapshot().Counts.ByPane[appcore.PaneFolders] < 1 {
			t.Fatalf("counts = %+v", a.snapshot().Counts)
		}
	})

	t.Run("restore goes to the service as restore, for that session", func(t *testing.T) {
		answerWith(`{"ok":true}`)
		if r := choose(row.FolderID, "restore"); r != nil {
			t.Fatalf("restore refused: %+v", r)
		}
		got := sent()
		if len(got) != 1 || got[0]["sessionId"] != session.ID || got[0]["key"] != key || got[0]["choice"] != "restore" {
			t.Fatalf("sent %+v", got)
		}
		if r := choose(row.FolderID, "delete"); r != nil {
			t.Fatalf("delete refused: %+v", r)
		}
		if got := sent(); len(got) != 2 || got[1]["choice"] != "delete" {
			t.Fatalf("sent %+v", got)
		}
	})

	t.Run("an unknown choice or another folder sends nothing", func(t *testing.T) {
		before := len(sent())
		if r := choose(row.FolderID, "keep"); code(r) != appcore.RefuseBadArguments || r.Field != "choice" {
			t.Fatalf("keep = %+v", r)
		}
		if r := choose("0000000000000000", "restore"); code(r) != appcore.RefuseRemovalGone {
			t.Fatalf("another folder = %+v", r)
		}
		if len(sent()) != before {
			t.Fatal("a refused choice reached the service")
		}
	})

	t.Run("the service's answers become refusals", func(t *testing.T) {
		answerWith(`{"ok":false,"error":"no-removal"}`)
		if r := choose(row.FolderID, "restore"); code(r) != appcore.RefuseRemovalGone {
			t.Fatalf("no-removal = %+v", r)
		}
		answerWith(`{"ok":false,"error":"not-connected"}`)
		if r := choose(row.FolderID, "restore"); code(r) != appcore.RefuseFailed {
			t.Fatalf("not-connected = %+v", r)
		}
	})

	// Two disks are mounted in the folder: one came back without 3 files, the other is away. Catches: an answer reaches the
	// other removal, so files are deleted online that nobody was asked about; or an empty disk's files can be deleted online
	// while another client's disk is in its place.
	t.Run("an answer reaches only the removal it names, and a disk that is away is a line on the folder", func(t *testing.T) {
		answerWith(`{"ok":true}`)
		back := served.SyncRemovalHeld{Key: "b1b2b3b4b5b6", Reason: served.RemovalDisk, Folder: "clients/acme", Files: 3}
		away := served.SyncRemovalHeld{Key: "c1c2c3c4c5c6", Reason: served.RemovalAway, Folder: "clients/bolt", Files: 7}
		report(back, away)
		got := items()
		if len(got) != 1 || got[0].ID != "w-"+removalID(row.FolderID, back.Key) || !strings.Contains(got[0].Title, "clients/acme") {
			t.Fatalf("items = %+v", got)
		}
		disks := func() []appcore.DiskAway {
			for _, folder := range a.snapshot().Folders {
				if folder.ID == row.FolderID {
					return folder.Sync.DisksAway
				}
			}
			return nil
		}
		if d := disks(); len(d) != 1 || d[0].Folder != "clients/bolt" || d[0].Files != 7 || d[0].Replaced {
			t.Fatalf("disks away = %+v", d)
		}
		before := len(sent())
		if r := choose(row.FolderID, "delete"); code(r) != appcore.RefuseRemovalGone {
			t.Fatalf("the question before this one = %+v", r)
		}
		if r := chooseFor(row.FolderID, "", "delete"); code(r) != appcore.RefuseBadArguments || r.Field != "key" {
			t.Fatalf("no key = %+v", r)
		}
		if r := chooseFor(row.FolderID, disks()[0].ID, "restore"); code(r) != appcore.RefuseRemovalGone {
			t.Fatalf("restore from a disk that is away = %+v", r)
		}
		away.Replaced = true
		report(back, away)
		if r := chooseFor(row.FolderID, disks()[0].ID, "delete"); code(r) != appcore.RefuseRemovalGone {
			t.Fatalf("delete while another disk is there = %+v", r)
		}
		if len(sent()) != before {
			t.Fatal("a refused choice reached the service")
		}
		if r := chooseFor(row.FolderID, got[0].ID, "delete"); r != nil {
			t.Fatalf("the item as the dashboard names it = %+v", r)
		}
		if got := sent(); len(got) != before+1 || got[before]["key"] != back.Key {
			t.Fatalf("sent %+v", got)
		}
		before++
		away.Replaced = false
		report(back, away)
		if r := chooseFor(row.FolderID, disks()[0].ID, "delete"); r != nil {
			t.Fatalf("delete refused: %+v", r)
		}
		if got := sent(); len(got) != before+1 || got[before]["key"] != away.Key || got[before]["choice"] != "delete" {
			t.Fatalf("sent %+v", got)
		}
	})

	t.Run("a report with no hold clears the item, and a choice then changes nothing", func(t *testing.T) {
		report()
		if len(items()) != 0 {
			t.Fatalf("items after the hold ended: %+v", items())
		}
		before := len(sent())
		if r := choose(row.FolderID, "restore"); code(r) != appcore.RefuseRemovalGone {
			t.Fatalf("after the hold = %+v", r)
		}
		if len(sent()) != before {
			t.Fatal("a choice with no hold reached the service")
		}
	})
}
