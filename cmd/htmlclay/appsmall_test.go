//go:build darwin || linux

package main

import (
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/panphora/htmlclay/internal/appcore"
	"github.com/panphora/htmlclay/internal/htmlfileapps"
)

const smallPowersHTML = `<!DOCTYPE html><html><head><title>Focus Timer</title>` +
	`<script type="text/x-clay-app">{"can":["notifications","clipboard","shortcuts","menu-bar","always-on-top","files"]}</script>` +
	`<script>function tick() { return 1; }</script></head><body></body></html>`

// noQuestion fails when a question of a kind is open or opens within d.
func (r *bridgeRig) noQuestion(kind string, d time.Duration) {
	r.t.Helper()
	deadline := time.Now().Add(d)
	for time.Now().Before(deadline) {
		for _, p := range r.a.registry().Pending() {
			if p.Ask.Kind == kind {
				r.t.Fatalf("a %s question was asked: %+v", kind, p.Ask)
			}
		}
		time.Sleep(2 * time.Millisecond)
	}
}

// TestAShortcutAsksOncePerCombination: one key combination is one grant
// however the page spells it, another combination asks again, and Never on one
// stops the shortcuts already allowed. Bug that fails it: a scope taken from
// the page's own spelling, no scope, or Never leaving live shortcuts working.
func TestAShortcutAsksOncePerCombination(t *testing.T) {
	r := newBridgeRig(t, smallPowersHTML)
	r.freshLoad()
	r.call("1.1", "shortcuts", "register", map[string]string{"accelerator": "Cmd+Shift+J"})
	q := r.answer(appcore.RequestAppPower, "allow")
	if q.Power != "shortcuts" || q.Target != "⇧⌘J" {
		t.Fatalf("question = %+v, want shortcuts for ⇧⌘J", q)
	}
	if reply := r.reply("1.1"); !reply.OK || !reply.Native {
		t.Fatalf("register = %+v, want native yes", reply)
	}
	rows := r.rows()
	if len(rows) != 1 || rows[0].Power != "shortcuts" || rows[0].Scope != "⇧⌘J" || rows[0].Code != r.loadedCode() {
		t.Fatalf("rows = %+v, want one allow row for ⇧⌘J", rows)
	}
	r.drop()
	r.call("1.2", "shortcuts", "register", map[string]string{"accelerator": "shift+cmd+j"})
	r.noQuestion(appcore.RequestAppPower, 200*time.Millisecond)
	if reply := r.reply("1.2"); !reply.OK || !reply.Native {
		t.Fatalf("the second spelling = %+v, want native yes", reply)
	}
	r.call("1.3", "shortcuts", "register", map[string]string{"accelerator": "Cmd+Shift+K"})
	r.answer(appcore.RequestAppPower, "allow")
	if reply := r.reply("1.3"); !reply.OK || !reply.Native {
		t.Fatalf("a new combination = %+v, want native yes", reply)
	}
	r.call("1.4", "shortcuts", "register", map[string]string{"accelerator": "Ctrl+Alt+Space"})
	r.answer(appcore.RequestAppPower, "never")
	if reply := r.reply("1.4"); reply.OK {
		t.Fatalf("a combination answered Never = %+v, want a refusal", reply)
	}
	r.waitPush("revoke")
}

// TestNotificationsAreSilentOnMyFileAndAskOnOthers: a notification is silent on
// the person's own file and one question elsewhere. Bug that fails it: rule 5
// not reached because the call is judged under the wrong key.
func TestNotificationsAreSilentOnMyFileAndAskOnOthers(t *testing.T) {
	plain := newBridgeRig(t, smallPowersHTML)
	if err := plain.a.tierStore().Deny(plain.doc); err != nil {
		t.Fatal(err)
	}
	plain.freshLoad()
	plain.call("1.1", "notifications", "show", map[string]string{"title": "Done"})
	plain.answer(appcore.RequestAppPower, "allow")
	if reply := plain.reply("1.1"); !reply.OK || !reply.Native {
		t.Fatalf("show on another's file = %+v, want native yes", reply)
	}

	mine := newBridgeRig(t, smallPowersHTML)
	madeHere(t, mine.a, mine.doc)
	mine.freshLoad()
	mine.call("1.1", "notifications", "show", map[string]string{"title": "Done"})
	mine.noQuestion(appcore.RequestAppPower, 200*time.Millisecond)
	if reply := mine.reply("1.1"); !reply.OK || !reply.Native {
		t.Fatalf("show on my file = %+v, want native yes", reply)
	}
}

// TestTwoQuickCallsAskOnce: two calls of one power at once raise one question,
// and its answer covers both. Bug that fails it: a second identical question
// right after the first, whose Allow could undo the first's Never.
func TestTwoQuickCallsAskOnce(t *testing.T) {
	r := newBridgeRig(t, smallPowersHTML)
	if err := r.a.tierStore().Deny(r.doc); err != nil {
		t.Fatal(err)
	}
	r.freshLoad()
	r.call("1.1", "notifications", "show", map[string]string{"title": "A"})
	r.call("1.2", "notifications", "show", map[string]string{"title": "B"})
	r.answer(appcore.RequestAppPower, "allow")
	r.noQuestion(appcore.RequestAppPower, 200*time.Millisecond)
	for _, id := range []string{"1.1", "1.2"} {
		if reply := r.reply(id); !reply.OK || !reply.Native {
			t.Fatalf("%s = %+v, want native yes", id, reply)
		}
	}
}

// TestClipboardReadAsksEvenOnMyFile: a write is silent on the person's own
// file, a read asks under its own key. Bug that fails it: reading judged under
// the write key, so a silent write covers reading.
func TestClipboardReadAsksEvenOnMyFile(t *testing.T) {
	r := newBridgeRig(t, smallPowersHTML)
	madeHere(t, r.a, r.doc)
	r.freshLoad()
	r.call("1.1", "clipboard", "writeText", map[string]string{"text": "x"})
	r.noQuestion(appcore.RequestAppPower, 200*time.Millisecond)
	if reply := r.reply("1.1"); !reply.OK || !reply.Native {
		t.Fatalf("writeText = %+v, want native yes", reply)
	}
	r.call("1.2", "clipboard", "readText", map[string]any{})
	if q := r.answer(appcore.RequestAppPower, "never"); q.Power != htmlfileapps.KeyClipboardRead {
		t.Fatalf("question = %+v, want the clipboard-read power", q)
	}
	if reply := r.reply("1.2"); reply.Code != "never" {
		t.Fatalf("readText = %+v, want never", reply)
	}
	r.drop()
	r.call("1.3", "clipboard", "readText", map[string]any{})
	r.noQuestion(appcore.RequestAppPower, 200*time.Millisecond)
	if reply := r.reply("1.3"); reply.Code != "never" {
		t.Fatalf("a second readText = %+v, want never", reply)
	}
	r.call("1.4", "clipboard", "writeText", map[string]string{"text": "y"})
	if reply := r.reply("1.4"); !reply.OK || !reply.Native {
		t.Fatalf("writeText after a refused read = %+v, want native yes", reply)
	}
}

// TestACodeChangeDropsWhatActsOutsideTheWindow: when the app's code changes
// under an open window, the window drops its shortcuts, menu bar item and
// floating level before the question, and Not Now does not bring them back.
// Bug that fails it: a changed page keeps a global shortcut it was never
// allowed.
func TestACodeChangeDropsWhatActsOutsideTheWindow(t *testing.T) {
	r := newBridgeRig(t, smallPowersHTML)
	r.freshLoad()
	r.call("1.1", "shortcuts", "register", map[string]string{"accelerator": "Cmd+Shift+J"})
	r.answer(appcore.RequestAppPower, "allow")
	r.reply("1.1")
	r.rewrite(strings.Replace(smallPowersHTML, "return 1;", "return 2;", 1))
	r.call("1.2", "shortcuts", "register", map[string]string{"accelerator": "Cmd+Shift+J"})
	r.answer(appcore.RequestAppCodeChange, "deny")
	if reply := r.reply("1.2"); reply.OK {
		t.Fatalf("register after Not Now = %+v, want a refusal", reply)
	}
	var dropped []string
	for _, f := range r.sent() {
		if f.Type == "push" && f.Name == "revoke" {
			dropped = append(dropped, f.Powers...)
		}
	}
	for _, power := range []string{"shortcuts", "menu-bar", "always-on-top"} {
		if !slices.Contains(dropped, power) {
			t.Fatalf("dropped %v on the code change, want %s among them", dropped, power)
		}
	}
}

// TestAReservedShortcutIsRefusedWithoutAsking: a combination macOS keeps is
// refused with its sentence, never put to the person. Bug that fails it: asking
// the person about a combination macOS will not give.
func TestAReservedShortcutIsRefusedWithoutAsking(t *testing.T) {
	r := newBridgeRig(t, smallPowersHTML)
	r.freshLoad()
	r.call("1.1", "shortcuts", "register", map[string]string{"accelerator": "Cmd+C"})
	reply := r.reply("1.1")
	if reply.Code != "invalid" || reply.Message != shortcutReservedMessage(runtime.GOOS) {
		t.Fatalf("register Cmd+C = %+v, want invalid with the reserved sentence", reply)
	}
	if n := len(r.a.registry().Pending()); n != 0 {
		t.Fatalf("%d questions for a reserved shortcut", n)
	}
}

// TestAMenuBarItemKeptRunningIsInRunningNowAndStopQuitsIt: a kept menu bar item
// is a Running now row whose Stop quits the app, and it leaves when the page
// drops it, the load ends, or the power is revoked. Bug that fails it: a
// Running now item with no call that Stop cannot end.
func TestAMenuBarItemKeptRunningIsInRunningNowAndStopQuitsIt(t *testing.T) {
	r := newBridgeRig(t, smallPowersHTML)
	r.freshLoad()
	r.call("1.1", "menu-bar", "set", map[string]any{"title": "25:00", "keepRunning": true})
	r.answer(appcore.RequestAppPower, "allow")
	if reply := r.reply("1.1"); !reply.OK || !reply.Native {
		t.Fatalf("menu-bar.set = %+v, want native yes", reply)
	}
	items := r.a.htmlFileApps.runningNow()
	if len(items) != 1 || items[0].Kind != "menu-bar" {
		t.Fatalf("running now = %+v, want one menu-bar item", items)
	}
	if !r.a.stopRun(r.rec.ID, items[0].ID) {
		t.Fatal("stopRun refused the menu bar item")
	}
	r.waitPush("quit")
	r.call("1.2", "menu-bar", "set", map[string]any{"title": "x", "keepRunning": false})
	if reply := r.reply("1.2"); !reply.OK {
		t.Fatalf("menu-bar.set with keepRunning false = %+v, want yes", reply)
	}
	if items := r.a.htmlFileApps.runningNow(); len(items) != 0 {
		t.Fatalf("running now = %+v after the item left, want none", items)
	}

	r.call("1.3", "menu-bar", "set", map[string]any{"title": "25:00", "keepRunning": true})
	r.reply("1.3")
	if items := r.a.htmlFileApps.runningNow(); len(items) != 1 {
		t.Fatalf("running now = %+v after keeping running again, want one", items)
	}
	r.sess.revoke([]string{"menu-bar"}, false, nil)
	if items := r.a.htmlFileApps.runningNow(); len(items) != 0 {
		t.Fatalf("running now = %+v after a revoke, want none", items)
	}
}

// TestKeepRunningAsksItsOwnQuestion: allowing a plain menu bar item does not
// let the app keep running after its window closes, and a set that leaves
// keepRunning out keeps it. Bug that fails it: keep running riding on the
// plain item's row, or a title update every second dropping keep running.
func TestKeepRunningAsksItsOwnQuestion(t *testing.T) {
	r := newBridgeRig(t, smallPowersHTML)
	r.freshLoad()
	r.call("1.1", "menu-bar", "set", map[string]any{"title": "25:00"})
	if q := r.answer(appcore.RequestAppPower, "allow"); q.Action != "" {
		t.Fatalf("plain item question = %+v, want no keep-running action", q)
	}
	r.reply("1.1")
	r.call("1.2", "menu-bar", "set", map[string]any{"title": "25:00", "keepRunning": true})
	if q := r.answer(appcore.RequestAppPower, "allow"); q.Action != "keep-running" {
		t.Fatalf("keep running question = %+v, want the keep-running action", q)
	}
	if reply := r.reply("1.2"); !reply.OK || !reply.Native {
		t.Fatalf("keep running = %+v, want native yes", reply)
	}
	r.call("1.3", "menu-bar", "set", map[string]any{"title": "24:59"})
	r.noQuestion(appcore.RequestAppPower, 200*time.Millisecond)
	if reply := r.reply("1.3"); !reply.OK || !reply.Native {
		t.Fatalf("a title update = %+v, want native yes", reply)
	}
	if items := r.a.htmlFileApps.runningNow(); len(items) != 1 || items[0].Kind != "menu-bar" {
		t.Fatalf("running now = %+v after a title update, want the kept item", items)
	}
}

// TestSetMenuKeepsItsLimits: page menus keep their item limit and reserved
// shortcuts. Bug that fails it: page menus taking ⌘Q, or no item limit.
func TestSetMenuKeepsItsLimits(t *testing.T) {
	r := newBridgeRig(t, smallPowersHTML)
	r.freshLoad()
	items := make([]map[string]string, 25)
	for i := range items {
		items[i] = map[string]string{"id": "item" + string(rune('a'+i)), "label": "Item"}
	}
	r.call("1.1", "app", "setMenu", map[string]any{"sections": []any{map[string]any{"label": "Timer", "items": items}}})
	if reply := r.reply("1.1"); reply.Code != "invalid" || reply.Message != menuTooBigMessage(runtime.GOOS) {
		t.Fatalf("a 25 item menu = %+v, want invalid with the menu sentence", reply)
	}
	r.call("1.2", "app", "setMenu", map[string]any{"sections": []any{map[string]any{
		"label": "Timer", "items": []any{map[string]string{"id": "quit", "label": "Quit", "accelerator": "Cmd+Q"}}}}})
	if reply := r.reply("1.2"); reply.Code != "invalid" {
		t.Fatalf("a menu with ⌘Q = %+v, want invalid", reply)
	}
	r.call("1.3", "app", "setMenu", map[string]any{"sections": []any{map[string]any{
		"label": "Timer", "items": []any{map[string]string{"id": "start", "label": "Start", "accelerator": "Cmd+Shift+S"}}}}})
	if reply := r.reply("1.3"); !reply.OK || !reply.Native {
		t.Fatalf("a valid menu = %+v, want native yes", reply)
	}
	r.call("1.4", "app", "setMenu", map[string]any{"sections": nil})
	if reply := r.reply("1.4"); !reply.OK || !reply.Native {
		t.Fatalf("null sections = %+v, want native yes", reply)
	}
}

// TestTickingTheBoxOnASmallPowerFollowsEveryPower: the box on a menu bar
// question makes the whole app follow its file, so every power the app holds
// stops asking after a code change, joined later grants follow too, and the
// code-change line is logged once. Guards: one follow for the whole app. Bug
// that fails it: putAllow not calling FollowAll, or a new grant not joining.
func TestTickingTheBoxOnASmallPowerFollowsEveryPower(t *testing.T) {
	r := newBridgeRig(t, smallPowersHTML)
	madeHere(t, r.a, r.doc)
	r.freshLoad()
	r.call("1.1", "shortcuts", "register", map[string]string{"accelerator": "Cmd+Shift+J"})
	r.answer(appcore.RequestAppPower, "allow")
	r.reply("1.1")

	r.call("1.2", "menu-bar", "set", map[string]any{"title": "25:00"})
	q := r.answer(appcore.RequestAppPower, "allow-follow")
	if !slices.Contains(q.Answers, "allow-follow") {
		t.Fatalf("the menu bar question offers %v, want the follow box", q.Answers)
	}
	if reply := r.reply("1.2"); !reply.OK || !reply.Native {
		t.Fatalf("menu-bar.set with the box = %+v, want native yes", reply)
	}
	rows := r.rows()
	if len(rows) != 2 {
		t.Fatalf("rows = %+v, want the shortcut and the menu bar item", rows)
	}
	for _, row := range rows {
		if row.Answer != htmlfileapps.AnswerAllow || row.Follow != htmlfileapps.FollowMine {
			t.Fatalf("row %+v does not follow, want every power to follow", row)
		}
	}

	hash := r.rewrite(strings.Replace(smallPowersHTML, "tick", "tock", 1))
	r.freshLoad()
	r.drop()
	r.call("1.3", "menu-bar", "set", map[string]any{"title": "24:59"})
	r.noQuestion(appcore.RequestAppPower, 200*time.Millisecond)
	if reply := r.reply("1.3"); !reply.OK || !reply.Native {
		t.Fatalf("the menu bar item after a code change = %+v, want native yes with no question", reply)
	}
	r.call("1.4", "shortcuts", "register", map[string]string{"accelerator": "Cmd+Shift+J"})
	r.noQuestion(appcore.RequestAppPower, 200*time.Millisecond)
	if reply := r.reply("1.4"); !reply.OK || !reply.Native {
		t.Fatalf("the shortcut after a code change = %+v, want native yes with no question", reply)
	}
	followed := 0
	for _, act := range htmlfileapps.RecentActivity(r.a.rt.configDir, r.rec.ID, 20) {
		if act.Kind == "code-change" && act.Follow && act.Code == hash {
			followed++
		}
	}
	if followed != 1 {
		t.Fatalf("%d followed code-change lines, want one for %s", followed, hash)
	}

	r.call("1.5", "always-on-top", "set", map[string]any{"on": true})
	q = r.answer(appcore.RequestAppPower, "allow")
	if slices.Contains(q.Answers, "allow-follow") {
		t.Fatalf("the always-on-top question offers %v, want no box while the app follows", q.Answers)
	}
	r.reply("1.5")
	joined := false
	for _, row := range r.rows() {
		if row.Power == "always-on-top" {
			joined = row.Follow == htmlfileapps.FollowMine
		}
	}
	if !joined {
		t.Fatalf("rows = %+v, want the new power to join the follow", r.rows())
	}
}
