//go:build darwin || linux

package main

import (
	"context"
	"os"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/panphora/htmlclay/internal/aiedit"
	"github.com/panphora/htmlclay/internal/appcore"
	"github.com/panphora/htmlclay/internal/confirm"
	"github.com/panphora/htmlclay/internal/htmlfileapps"
	"github.com/panphora/htmlclay/internal/tier"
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

// TestAskAgainKeepsEveryPowerForTheCurrentCode: Ask Again on Code Changes on a
// followed app whose file is still the person's own leaves every power allowed
// for the code the file has now, so the next call goes and only the next code
// change asks. Guards: one follow for the whole app. Bug that fails it: a
// setting that touches full access only, leaving the other powers following.
func TestAskAgainKeepsEveryPowerForTheCurrentCode(t *testing.T) {
	r := newBridgeRig(t, appBridgeFullHTML)
	madeHere(t, r.a, r.doc)
	r.startWorker()
	r.freshLoad()
	folder := t.TempDir()
	r.call("1.1", "files", "chooseFolder", map[string]any{"keep": true})
	r.answerPick("1.1", folder)
	r.answer(appcore.RequestAppPower, "allow-follow")
	h := r.handleOf("1.1")
	if facts := r.a.installedAppFacts(); len(facts) != 1 || !facts[0].Follows {
		t.Fatalf("installed facts = %+v, want the app to show as following", facts)
	}

	if err := r.a.unfollowApp(r.rec.ID); err != nil {
		t.Fatal(err)
	}
	if facts := r.a.installedAppFacts(); len(facts) != 1 || facts[0].Follows {
		t.Fatalf("installed facts = %+v, want the follow to be gone", facts)
	}
	rows := r.rows()
	if len(rows) != 1 || rows[0].Power != "files" || rows[0].Scope != h.ID || rows[0].Follow != "" || rows[0].Code != r.loadedCode() {
		t.Fatalf("rows after Ask Again = %+v, want the kept folder plain for the file's code", rows)
	}
	r.call("1.2", "files", "kept", nil)
	if reply := r.reply("1.2"); !reply.OK {
		t.Fatalf("kept after Ask Again = %+v, want the folder with no question", reply)
	}
	if n := len(r.a.registry().Pending()); n != 0 {
		t.Fatalf("%d questions after Ask Again, want none", n)
	}
	ended := false
	for _, act := range htmlfileapps.RecentActivity(r.a.rt.configDir, r.rec.ID, 20) {
		if act.Kind == "unfollow" && act.End == "ask-again" {
			ended = true
		}
	}
	if !ended {
		t.Fatalf("activity = %+v, want the follow ended by Ask Again", htmlfileapps.RecentActivity(r.a.rt.configDir, r.rec.ID, 20))
	}

	r.rewrite(strings.Replace(appBridgeFullHTML, "mount", "mounted", 1))
	r.freshLoad()
	r.call("1.3", "files", "kept", nil)
	q := r.answer(appcore.RequestAppCodeChange, "allow-follow")
	if len(q.Answers) == 0 {
		t.Fatalf("the code-change question = %+v", q)
	}
	r.reply("1.3")
	// Ticking the box on the code-change question starts the follow, but the
	// person answered for this code: no "changed without asking" line.
	if !htmlfileapps.Following(r.rows()) {
		t.Fatalf("rows after allow-follow = %+v, want the app to follow again", r.rows())
	}
	for _, act := range htmlfileapps.RecentActivity(r.a.rt.configDir, r.rec.ID, 20) {
		if act.Kind == "code-change" && act.Follow {
			t.Fatalf("activity %+v says code changed without asking, for code the person just allowed", act)
		}
	}
}

// claimHTML declares notifications and full access, so one file shows what
// This File Is Mine changes for both.
const claimHTML = `<!DOCTYPE html><html><head><title>Journal</title>` +
	`<script type="text/x-clay-app">{"can":["notifications","full-access"]}</script>` +
	`<script>function mount() { return 1; }</script></head><body></body></html>`

// answerTyped chooses an answer with typed words for the first open question of
// a kind.
func (r *bridgeRig) answerTyped(kind, choice, text string) confirm.Ask {
	r.t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		for _, p := range r.a.registry().Pending() {
			if p.Ask.Kind == kind {
				if err := r.a.registry().Answer(p.ID, p.Revision, choice, "", text); err != nil {
					r.t.Fatalf("answer: %v", err)
				}
				return p.Ask
			}
		}
		time.Sleep(2 * time.Millisecond)
	}
	r.t.Fatalf("no %s question was asked", kind)
	return confirm.Ask{}
}

// TestClaimFileMakesAnInstalledAppMine: an app installed from a downloaded HTML
// file offers This File Is Mine, and after the typed answer the next full-access
// question is the one-click question with the checkbox, notifications are
// silent, every grant row stays as it was, and the activity records the claim.
// Guards D37. Bug that fails it: the claim records the file but drops the app's
// grants, or leaves Settings showing the app as claimable.
func TestClaimFileMakesAnInstalledAppMine(t *testing.T) {
	r := newBridgeRigPrepared(t, claimHTML, func(a *app, doc string) { downloadedHere(t, a, doc) })
	r.startWorker()
	r.freshLoad()
	if facts := r.a.installedAppFacts(); len(facts) != 1 || !facts[0].Claimable {
		t.Fatalf("installed facts = %+v, want the app to offer This File Is Mine", facts)
	}

	r.call("1.1", "notifications", "show", map[string]string{"title": "Done"})
	r.answer(appcore.RequestAppPower, "allow")
	r.reply("1.1")
	before := r.rows()
	if len(before) != 1 {
		t.Fatalf("rows before the claim = %+v, want the notification grant", before)
	}

	if err := r.a.claimApp(r.rec.ID); err != nil {
		t.Fatalf("claimApp: %v", err)
	}
	q := r.answerTyped(appcore.RequestClaimDocument, "allow", confirm.TypedPhrase)
	if !q.Typed {
		t.Fatalf("the This File Is Mine question = %+v, want a typed one", q)
	}
	waitFor(t, "the claim to be recorded", func() bool {
		verdict, _ := r.a.readTier(r.doc)
		return verdict.Tier == tier.Mine
	})
	if facts := r.a.installedAppFacts(); len(facts) != 1 || facts[0].Claimable {
		t.Fatalf("installed facts = %+v, want the claim offer gone", facts)
	}
	if facts := r.a.installedAppFacts(); len(facts) != 1 || facts[0].Origin != htmlfileapps.OriginMine {
		t.Fatalf("installed facts = %+v, want the origin to say Mine", facts)
	}
	if after := r.rows(); !reflect.DeepEqual(after, before) {
		t.Fatalf("rows after the claim = %+v, want them unchanged from %+v", after, before)
	}

	r.drop()
	r.call("1.2", "notifications", "show", map[string]string{"title": "Done"})
	if reply := r.reply("1.2"); !reply.OK || !reply.Native {
		t.Fatalf("show on the claimed file = %+v, want native yes", reply)
	}
	r.noQuestion(appcore.RequestAppPower, 200*time.Millisecond)

	r.call("1.3", "full-access", "run", map[string]any{"command": "/bin/echo", "args": []string{"hi"}})
	ask := r.answer(appcore.RequestAppFullAccess, "allow")
	if ask.Typed || !slices.Contains(ask.Answers, "allow-follow") {
		t.Fatalf("the full-access question = %+v, want one click with the checkbox", ask)
	}
	r.reply("1.3")

	claimed := false
	for _, act := range htmlfileapps.RecentActivity(r.a.rt.configDir, r.rec.ID, 20) {
		if act.Kind == "claim" {
			claimed = true
		}
	}
	if !claimed {
		t.Fatalf("activity = %+v, want the claim recorded", htmlfileapps.RecentActivity(r.a.rt.configDir, r.rec.ID, 20))
	}
}
