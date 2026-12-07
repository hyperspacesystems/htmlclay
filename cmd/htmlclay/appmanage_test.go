//go:build darwin

package main

import (
	"context"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/panphora/htmlclay/internal/aiedit"
	"github.com/panphora/htmlclay/internal/appcore"
	"github.com/panphora/htmlclay/internal/htmlfileapps"
)

// TestRevokeAllStopsAndTellsTheWindow: taking every power back stops the calls
// using them, tells the page through app.onRevoke, forgets this load's picks
// and records each row it removed. Bug that fails it: revoke cancelling calls
// without setting revoked, so the page sees stopped.
func TestRevokeAllStopsAndTellsTheWindow(t *testing.T) {
	r := newBridgeRig(t, appBridgeHTML)
	r.startWorker()
	r.freshLoad()
	folder := t.TempDir()
	r.call("1.1", "files", "chooseFolder", map[string]any{"keep": true})
	r.answerPick("1.1", folder)
	r.answer(appcore.RequestAppPower, "allow")
	h := r.handleOf("1.1")
	fakeAsk(t, func(ctx context.Context, q aiedit.AskRequest, o aiedit.AskOptions, onText func(string)) (aiedit.AskResult, error) {
		<-ctx.Done()
		return aiedit.AskResult{}, ctx.Err()
	})
	r.call("1.2", "ai", "ask", map[string]string{"prompt": "think"})
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) && len(r.a.htmlFileApps.runningNow()) == 0 {
		time.Sleep(2 * time.Millisecond)
	}
	r.drop()
	if err := r.a.revokeGrants(r.rec.ID, func(g htmlfileapps.Grant) bool { return g.Answer == htmlfileapps.AnswerAllow }, true); err != nil {
		t.Fatal(err)
	}
	if reply := r.reply("1.2"); reply.Code != "revoked" {
		t.Fatalf("the running ask = %+v, want revoked", reply)
	}
	r.waitPush("revoke")
	if n := len(r.rows()); n != 0 {
		t.Fatalf("%d rows after Revoke All", n)
	}
	r.call("1.3", "files", "readText", map[string]any{"handle": h.ID, "path": "a.txt"})
	if reply := r.reply("1.3"); reply.Code != "revoked" {
		t.Fatalf("the picked handle after Revoke All = %+v, want revoked", reply)
	}
	kinds := map[string]int{}
	for _, act := range htmlfileapps.RecentActivity(r.a.rt.configDir, r.rec.ID, 20) {
		kinds[act.Kind]++
	}
	if kinds["revoke"] == 0 {
		t.Fatalf("activity = %+v, want revoke records", kinds)
	}
}

// TestTurningAskAIOffStopsTheRunningAsk: the Ask AI switch writes the never row,
// stops the ask in flight, and Settings sees the row. available answers not
// ready too. Bug that fails it: available reading only the engines.
func TestTurningAskAIOffStopsTheRunningAsk(t *testing.T) {
	r := newBridgeRig(t, appBridgeHTML)
	r.freshLoad()
	fakeAsk(t, func(ctx context.Context, q aiedit.AskRequest, o aiedit.AskOptions, onText func(string)) (aiedit.AskResult, error) {
		<-ctx.Done()
		return aiedit.AskResult{}, ctx.Err()
	})
	r.call("1.1", "ai", "ask", map[string]string{"prompt": "think"})
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) && len(r.a.htmlFileApps.runningNow()) == 0 {
		time.Sleep(2 * time.Millisecond)
	}
	if err := r.a.setAppAskAI(r.rec.ID, false); err != nil {
		t.Fatal(err)
	}
	if reply := r.reply("1.1"); reply.Code != "revoked" {
		t.Fatalf("the running ask = %+v, want revoked", reply)
	}
	r.call("1.2", "ai", "ask", map[string]string{"prompt": "again"})
	if reply := r.reply("1.2"); reply.Code != "never" {
		t.Fatalf("an ask with the switch off = %+v, want never", reply)
	}
	r.call("1.3", "ai", "available", map[string]string{})
	if f := r.reply("1.3"); !f.OK || !strings.Contains(string(f.Value), `"ready":false`) {
		t.Fatalf("available with the switch off = %+v %s, want ready false", f, f.Value)
	}
	never := false
	for _, app := range r.a.installedAppFacts() {
		if app.ID != r.rec.ID {
			continue
		}
		for _, power := range app.Never {
			if power == "ai" {
				never = true
			}
		}
	}
	if !never {
		t.Fatal("Settings does not list ai as turned off")
	}
	if err := r.a.setAppAskAI(r.rec.ID, true); err != nil {
		t.Fatal(err)
	}
	fakeAsk(t, func(context.Context, aiedit.AskRequest, aiedit.AskOptions, func(string)) (aiedit.AskResult, error) {
		return aiedit.AskResult{Text: "ok", Engine: "claude"}, nil
	})
	r.call("1.4", "ai", "ask", map[string]string{"prompt": "after on"})
	if reply := r.reply("1.4"); reply.Code == "never" {
		t.Fatal("the switch back on still answers never")
	}
}

// TestUninstallForgetsGrantsAndActivity: uninstalling drops the app's rows and
// its own folder. Bug that fails it: uninstall leaving grants.json rows.
func TestUninstallForgetsGrantsAndActivity(t *testing.T) {
	r := newBridgeRig(t, appBridgeHTML)
	r.freshLoad()
	root := htmlfileapps.Root{ID: newHandleID(), Kind: "directory", Path: t.TempDir()}
	r.keepRoot(root, r.loadedCode())
	r.a.logApp(r.rec.ID, htmlfileapps.Activity{Kind: "install"})
	if err := r.a.uninstallHTMLFileAppByID(r.rec.ID); err != nil {
		t.Fatal(err)
	}
	if rows := r.a.htmlFileApps.grants.Rows(r.rec.ID); len(rows) != 0 {
		t.Fatalf("uninstall left %+v", rows)
	}
	if _, err := os.Stat(htmlfileapps.AppDir(r.a.rt.configDir, r.rec.ID)); !os.IsNotExist(err) {
		t.Fatalf("uninstall left the app's folder: %v", err)
	}
}

// TestStopInRunningNow: Settings' Stop cancels one run, answers the page
// stopped, and records it.
func TestStopInRunningNow(t *testing.T) {
	r := newBridgeRig(t, appBridgeHTML)
	r.freshLoad()
	fakeAsk(t, func(ctx context.Context, q aiedit.AskRequest, o aiedit.AskOptions, onText func(string)) (aiedit.AskResult, error) {
		<-ctx.Done()
		return aiedit.AskResult{}, ctx.Err()
	})
	r.call("1.1", "ai", "ask", map[string]string{"prompt": "think"})
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) && len(r.a.htmlFileApps.runningNow()) == 0 {
		time.Sleep(2 * time.Millisecond)
	}
	items := r.a.runningNowFacts()
	if len(items) != 1 {
		t.Fatalf("Running now = %+v, want one item", items)
	}
	if !r.a.stopRun(r.rec.ID, items[0].ID) {
		t.Fatal("Stop did not find the run")
	}
	if reply := r.reply("1.1"); reply.Code != "stopped" {
		t.Fatalf("the stopped ask = %+v, want stopped", reply)
	}
	deadline = time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) && len(r.a.runningNowFacts()) > 0 {
		time.Sleep(2 * time.Millisecond)
	}
	if n := len(r.a.runningNowFacts()); n != 0 {
		t.Fatalf("%d Running now items after Stop, want none", n)
	}
	found := false
	for _, act := range htmlfileapps.RecentActivity(r.a.rt.configDir, r.rec.ID, 20) {
		if act.Kind == "stop" {
			found = true
		}
	}
	if !found {
		t.Fatal("Stop left no activity record")
	}
}
