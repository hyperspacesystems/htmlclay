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
	r := newElsewhereRig(t, smallPowersHTML)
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

// TestNotificationsAreSilentAndShortcutsAskOnAnAppFromElsewhere: notifications
// are silent everywhere in v2, while shortcuts ask once on an app from
// elsewhere and are silent on yours. Bug that fails it: Decide confusing owner rows 7 and 9.
func TestNotificationsAreSilentAndShortcutsAskOnAnAppFromElsewhere(t *testing.T) {
	plain := newElsewhereRig(t, smallPowersHTML)
	plain.freshLoad()
	plain.call("1.1", "notifications", "show", map[string]string{"title": "Done"})
	plain.noQuestion(appcore.RequestAppPower, 150*time.Millisecond)
	if reply := plain.reply("1.1"); !reply.OK || !reply.Native {
		t.Fatalf("show on another's file = %+v, want native yes", reply)
	}

	mine := newBridgeRig(t, smallPowersHTML)
	mine.freshLoad()
	mine.call("1.1", "shortcuts", "register", map[string]string{"accelerator": "Cmd+Shift+J"})
	mine.noQuestion(appcore.RequestAppPower, 150*time.Millisecond)
	if reply := mine.reply("1.1"); !reply.OK || !reply.Native {
		t.Fatalf("shortcut on my file = %+v, want native yes", reply)
	}
}

// TestTwoQuickCallsAskOnce: two calls of one power at once raise one question,
// and its answer covers both. Bug that fails it: a second identical question
// right after the first, whose Allow could undo the first's Never.
func TestTwoQuickCallsAskOnce(t *testing.T) {
	r := newElsewhereRig(t, smallPowersHTML)
	r.freshLoad()
	r.call("1.1", "shortcuts", "register", map[string]string{"accelerator": "Cmd+Shift+J"})
	r.call("1.2", "shortcuts", "register", map[string]string{"accelerator": "shift+cmd+j"})
	r.answer(appcore.RequestAppPower, "allow")
	r.noQuestion(appcore.RequestAppPower, 200*time.Millisecond)
	for _, id := range []string{"1.1", "1.2"} {
		if reply := r.reply(id); !reply.OK || !reply.Native {
			t.Fatalf("%s = %+v, want native yes", id, reply)
		}
	}
}

// TestClipboardReadAsksOnAnAppFromElsewhere: on an app from elsewhere, writing
// the clipboard is silent while reading asks under clipboard-read, and Never
// blocks reading while leaving writing working. Bug that fails it: reading judged
// under the write key, so a silent write covers reading.
func TestClipboardReadAsksOnAnAppFromElsewhere(t *testing.T) {
	r := newElsewhereRig(t, smallPowersHTML)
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

// TestACodeChangeDropsWhatActsOutsideTheWindow: when Pending code changes under
// an open window, the window drops its shortcuts, menu bar item and floating
// level before the code-change question, and Not Now does not bring them back.
// Bug that fails it: codeChange skipping dropOutsideWindow on g.Stale.
func TestACodeChangeDropsWhatActsOutsideTheWindow(t *testing.T) {
	r := newElsewhereRig(t, smallPowersHTML)
	r.startWorker()
	root := htmlfileapps.Root{ID: newHandleID(), Kind: "directory", Path: t.TempDir()}
	r.keepRoot(root, r.loadedCode())
	r.freshLoad()
	r.call("1.1", "shortcuts", "register", map[string]string{"accelerator": "Cmd+Shift+J"})
	r.answer(appcore.RequestAppPower, "allow")
	r.reply("1.1")
	r.ownSave(strings.Replace(smallPowersHTML, "return 1;", "return 2;", 1))
	r.call("1.2", "files", "readText", map[string]any{"handle": root.ID, "path": "x.txt"})
	r.answer(appcore.RequestAppCodeChange, "deny")
	if reply := r.reply("1.2"); reply.OK {
		t.Fatalf("readText after Not Now = %+v, want a refusal", reply)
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

// TestKeepRunningPutsAMenuBarItemInRunningNow: a plain menu bar item is not in
// Running now, keepRunning puts it there with no question, and a title update
// that omits keepRunning keeps it running. Bug that fails it: a title update every second
// dropping keepRunning.
func TestKeepRunningPutsAMenuBarItemInRunningNow(t *testing.T) {
	r := newElsewhereRig(t, smallPowersHTML)
	r.freshLoad()
	r.call("1.1", "menu-bar", "set", map[string]any{"title": "25:00"})
	r.noQuestion(appcore.RequestAppPower, 100*time.Millisecond)
	if reply := r.reply("1.1"); !reply.OK || !reply.Native {
		t.Fatalf("plain menu-bar = %+v, want native yes", reply)
	}
	if items := r.a.htmlFileApps.runningNow(); len(items) != 0 {
		t.Fatalf("running now for plain item = %+v, want none", items)
	}
	r.call("1.2", "menu-bar", "set", map[string]any{"title": "25:00", "keepRunning": true})
	if reply := r.reply("1.2"); !reply.OK || !reply.Native {
		t.Fatalf("keep running = %+v, want native yes", reply)
	}
	r.call("1.3", "menu-bar", "set", map[string]any{"title": "24:59"})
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

// TestNewCodeDeclaresPowersOnlyOnceAccepted: an app from elsewhere whose saved
// code adds a power keeps the declaration of the code it loaded until the
// person accepts the new code, while your app's new code declares its powers at
// once. Bugs that fail it: the window taking the file's declaration whatever
// its code (code nobody accepted grants itself the clipboard), or taking it
// only when the window reloads (your app's next save stays refused).
func TestNewCodeDeclaresPowersOnlyOnceAccepted(t *testing.T) {
	withClipboard := strings.Replace(appBridgeHTML2, `{"can":["files"]}`, `{"can":["files","clipboard"]}`, 1)
	elsewhere := newElsewhereRig(t, appBridgeHTML)
	elsewhere.freshLoad()
	elsewhere.ownSave(withClipboard)
	elsewhere.call("1.1", "clipboard", "writeText", map[string]any{"text": "hi"})
	if reply := elsewhere.reply("1.1"); reply.Code != "not_declared" {
		t.Fatalf("clipboard declared only by code that waits = %+v, want not_declared", reply)
	}

	yours := newBridgeRig(t, appBridgeHTML)
	yours.freshLoad()
	yours.rewrite(withClipboard)
	yours.call("1.1", "clipboard", "writeText", map[string]any{"text": "hi"})
	if reply := yours.reply("1.1"); !reply.OK || !reply.Native {
		t.Fatalf("clipboard declared by your app's new code = %+v, want native yes", reply)
	}
}

// TestClipboardReadCounted: a background clipboard read on your app runs with
// no question, increments InstalledApp.ClipboardReads in memory, writes at most
// one activity record a minute, and flushes to activity.jsonl on session close
// so the count survives reopening. Bugs that fail it: Decide asking on
// OwnerYours, smallPowerCall not calling countClipboardRead, a record every few
// seconds (an app reading every second pushes its install, grant and command
// records out of the log), or flushFileCounts dropping pending clipboard reads.
func TestClipboardReadCounted(t *testing.T) {
	r := newBridgeRig(t, smallPowersHTML)
	r.freshLoad()
	now := time.Now()
	clipboardNow = func() time.Time { return now }
	t.Cleanup(func() { clipboardNow = time.Now })
	records := func() int {
		n := 0
		for _, act := range htmlfileapps.RecentActivity(r.a.rt.configDir, r.rec.ID, 50) {
			if act.Kind == "clipboard-read" {
				n++
			}
		}
		return n
	}
	for _, id := range []string{"1.1", "1.2", "1.3"} {
		r.call(id, "clipboard", "readText", map[string]any{})
		r.noQuestion(appcore.RequestAppPower, 50*time.Millisecond)
		if reply := r.reply(id); !reply.OK || !reply.Native {
			t.Fatalf("%s readText on your app = %+v, want native yes with no question", id, reply)
		}
		now = now.Add(20 * time.Second)
	}
	facts := r.a.installedAppFacts()
	if len(facts) != 1 || facts[0].ClipboardReads != 3 {
		t.Fatalf("InstalledApp.ClipboardReads before close = %+v, want 3", facts)
	}
	if n := records(); n != 1 {
		t.Fatalf("%d clipboard-read records for three reads within a minute, want 1", n)
	}
	// Closing the session flushes any batched reads into activity.jsonl.
	r.sess.Close()
	if got := htmlfileapps.ClipboardReads(r.a.rt.configDir, r.rec.ID); got != 3 {
		t.Fatalf("persisted ClipboardReads after close = %d, want 3", got)
	}
	if n := records(); n != 2 {
		t.Fatalf("%d clipboard-read records after close, want the first and one for the rest", n)
	}
	facts = r.a.installedAppFacts()
	if len(facts) != 1 || facts[0].ClipboardReads != 3 {
		t.Fatalf("InstalledApp.ClipboardReads after flush = %+v, want 3", facts)
	}
}
