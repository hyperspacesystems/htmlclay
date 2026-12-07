package main

import (
	"context"
	"encoding/json"
	"runtime"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/panphora/htmlclay/internal/appcore"
	"github.com/panphora/htmlclay/internal/confirm"
	"github.com/panphora/htmlclay/internal/htmlfileapps"
)

// Developer sentences for the smaller powers (Carbon's copy, milestone 5).
const (
	msgShortcutReserved = "HTML Clay refused this shortcut because it has no ⌘, ⌃ or ⌥ key, uses ⌘ with only one key like ⌘C, or uses a shortcut macOS keeps for itself (⌘Tab, ⌘Space, ⌘⌥Esc, ⌘⇧Q, ⌃⌘Q), so choose another combination."
	msgMenuTooBig       = "This menu has more than 24 items, a label longer than 60 characters, or a reserved shortcut (⌘Q, ⌘W, ⌘H, ⌘M), so shorten the menu or remove that shortcut."

	msgShortcutReservedOther = "HTML Clay refused this shortcut because a desktop shortcut needs Ctrl with Alt or Shift, or Alt with Shift, and Ctrl+Alt with F1 to F12 belongs to the system, so choose another combination."
	msgMenuTooBigOther       = "This menu has more than 24 items, a label longer than 60 characters, or a reserved shortcut (Ctrl+Q, Ctrl+W, Ctrl+H, Ctrl+M), so shorten the menu or remove that shortcut."
)

func shortcutReservedMessage(goos string) string {
	if goos == "darwin" {
		return msgShortcutReserved
	}
	return msgShortcutReservedOther
}

func menuTooBigMessage(goos string) string {
	if goos == "darwin" {
		return msgMenuTooBig
	}
	return msgMenuTooBigOther
}

const (
	maxMenuItems    = 24
	maxMenuLabel    = 60
	maxMenuSections = 4
)

type menuItemArgs struct {
	ID          string `json:"id"`
	Label       string `json:"label"`
	Accelerator string `json:"accelerator"`
}

type menuSectionArgs struct {
	Label string         `json:"label"`
	Items []menuItemArgs `json:"items"`
}

// smallArgs is every argument the smaller powers take.
type smallArgs struct {
	Title       *string        `json:"title"`
	Body        *string        `json:"body"`
	Tag         *string        `json:"tag"`
	Text        *string        `json:"text"`
	Accelerator string         `json:"accelerator"`
	ID          string         `json:"id"`
	Tooltip     *string        `json:"tooltip"`
	Menu        []menuItemArgs `json:"menu"`
	KeepRunning *bool          `json:"keepRunning"`
	On          bool           `json:"on"`
}

// smallCall is what one call of a smaller power is judged under: the grant
// key and scope (key "" for a call that only takes something away, which never
// asks), what the question names, and, for menu-bar.set, whether the page
// passed keepRunning and what it said.
type smallCall struct {
	key, scope, target string
	keepRunning        *bool
}

// keepRunningScope is the grant scope of a menu bar item that keeps its app
// running after the window closes, which asks its own question: a plain
// menu bar row never covers it.
const keepRunningScope = "keep-running"

func runesAtMost(s *string, n int) bool { return s == nil || utf8.RuneCountInString(*s) <= n }

// menuItemsOK checks one menu's items: an id and a label, both short, and
// accelerators a page menu may use.
func menuItemsOK(items []menuItemArgs) bool {
	for _, it := range items {
		if it.ID == "" || len(it.ID) > 64 || strings.TrimSpace(it.Label) == "" || utf8.RuneCountInString(it.Label) > maxMenuLabel {
			return false
		}
		if it.Accelerator != "" {
			a, ok := htmlfileapps.ParseAccelerator(it.Accelerator)
			if !ok || !a.MenuAllowedOn(runtime.GOOS) {
				return false
			}
		}
	}
	return true
}

// setMenuOK checks app.setMenu's sections: at most four menus and 24 items in
// all; null removes the page's menus.
func setMenuOK(raw json.RawMessage) bool {
	var args struct {
		Sections []menuSectionArgs `json:"sections"`
	}
	if len(raw) > 0 && json.Unmarshal(raw, &args) != nil {
		return false
	}
	if len(args.Sections) > maxMenuSections {
		return false
	}
	total := 0
	for _, s := range args.Sections {
		if utf8.RuneCountInString(s.Label) > maxMenuLabel || !menuItemsOK(s.Items) {
			return false
		}
		total += len(s.Items)
	}
	return total <= maxMenuItems
}

// parseSmall checks one call's arguments and names the grant it needs. A
// non-empty code refuses the call with message (or the code's own sentence).
func parseSmall(f htmlfileapps.Frame) (call smallCall, code, message string) {
	var a smallArgs
	if len(f.Args) > 0 && string(f.Args) != "null" && json.Unmarshal(f.Args, &a) != nil {
		return smallCall{}, "invalid", ""
	}
	switch f.Power + "." + f.Method {
	case "notifications.show":
		if a.Title == nil || strings.TrimSpace(*a.Title) == "" || !runesAtMost(a.Title, 200) || !runesAtMost(a.Body, 2000) || !runesAtMost(a.Tag, 100) {
			return smallCall{}, "invalid", ""
		}
		return smallCall{key: "notifications"}, "", ""
	case "clipboard.writeText":
		if a.Text == nil {
			return smallCall{}, "invalid", ""
		}
		return smallCall{key: "clipboard"}, "", ""
	case "clipboard.readText":
		return smallCall{key: htmlfileapps.GrantKey("clipboard", "readText")}, "", ""
	case "shortcuts.register":
		acc, ok := htmlfileapps.ParseAccelerator(a.Accelerator)
		if !ok || !acc.GlobalAllowedOn(runtime.GOOS) {
			return smallCall{}, "invalid", shortcutReservedMessage(runtime.GOOS)
		}
		return smallCall{key: "shortcuts", scope: acc.String(), target: acc.String()}, "", ""
	case "shortcuts.unregister":
		if a.ID == "" || len(a.ID) > 64 {
			return smallCall{}, "invalid", ""
		}
		return smallCall{}, "", ""
	case "shortcuts.unregisterAll", "menu-bar.remove":
		return smallCall{}, "", ""
	case "menu-bar.set":
		if !runesAtMost(a.Title, 30) || !runesAtMost(a.Tooltip, 120) || len(a.Menu) > maxMenuItems || !menuItemsOK(a.Menu) {
			return smallCall{}, "invalid", menuTooBigMessage(runtime.GOOS)
		}
		return smallCall{key: "menu-bar", keepRunning: a.KeepRunning}, "", ""
	case "always-on-top.set":
		if !a.On {
			return smallCall{}, "", ""
		}
		return smallCall{key: "always-on-top"}, "", ""
	}
	return smallCall{}, "invalid", ""
}

// smallPowerCall answers a call of a smaller power. The host decides, asking
// the person when Decide says so; the launcher then acts on the call it
// recorded, so the reply only says native.
func (s *appSession) smallPowerCall(ctx context.Context, c *appCall, f htmlfileapps.Frame) {
	if f.Method == "use" {
		s.use(c, f.Power)
		return
	}
	call, code, message := parseSmall(f)
	if code != "" {
		if message == "" {
			message = appErrorMessage(code)
		}
		s.failWith(c.id, code, message)
		return
	}
	// A menu-bar.set that leaves keepRunning out keeps what the item had, as
	// the launcher keeps an omitted title or menu.
	keep := false
	if f.Power == "menu-bar" && f.Method == "set" {
		s.mu.Lock()
		keep = s.menuBar != ""
		s.mu.Unlock()
		if call.keepRunning != nil {
			keep = *call.keepRunning
		}
		if keep {
			call.scope = keepRunningScope
		}
	}
	if call.key != "" {
		out := s.check(ctx, call.key, call.scope)
		if out.step == htmlfileapps.StepAskPower && call.key == "menu-bar" && call.scope == "" {
			// An app allowed to keep running may show a plain item too.
			if kept := s.check(ctx, call.key, keepRunningScope); kept.step == htmlfileapps.StepGo {
				out = kept
			}
		}
		if out.step == htmlfileapps.StepAskPower {
			out = s.askSmallPower(ctx, out, call)
		}
		if out.step != htmlfileapps.StepGo {
			s.refuse(ctx, c, out)
			return
		}
	}
	// A reload, a revoke or the window closing while the question was open
	// ends the call: the launcher must not act on it.
	if ctx.Err() != nil {
		s.stopped(c)
		return
	}
	if f.Power == "menu-bar" {
		if f.Method == "set" && keep {
			s.startMenuBarRun()
		} else {
			s.endMenuBarRun()
		}
	}
	s.send(htmlfileapps.Frame{Type: "reply", ID: c.id, OK: true, Native: true})
}

// askSmallPower asks the power question and writes the answer: Allow keeps a
// row for the loaded code and this scope, Never a row for the whole power
// whatever the code, and Not Now nothing.
func (s *appSession) askSmallPower(ctx context.Context, out gateOut, call smallCall) gateOut {
	unlock := s.lockSmallAsk(call.key, call.scope)
	defer unlock()
	// Two quick calls ask once: the one that waited sees the first answer.
	if out = s.check(ctx, call.key, call.scope); out.step != htmlfileapps.StepAskPower {
		return out
	}
	q := confirm.Ask{
		Kind:   appcore.RequestAppPower,
		Scope:  call.key,
		Power:  call.key,
		Target: call.target,
		Loads:  scriptHosts(out.in.Loaded.Unpinned),
	}
	if call.scope == keepRunningScope {
		q.Action = "keep-running"
	}
	if out.decision.Checkbox {
		q.Answers = []string{"deny", "never", "allow", "allow-follow"}
	}
	choice, _ := s.ask(ctx, out.rec, q)
	d := s.a.htmlFileApps
	at := time.Now().UTC()
	verdict, data := s.a.readTier(out.rec.DocumentPath)
	switch choice {
	case "allow", "allow-follow":
		if verdict.Code != out.in.Loaded.Hash {
			return gateOut{step: htmlfileapps.StepRefuse, code: "code_changed", reload: true}
		}
		d.grants.Delete(func(g htmlfileapps.Grant) bool {
			return g.AppID == out.rec.ID && g.Power == call.key && g.Scope == call.scope && g.Answer == htmlfileapps.AnswerAllow
		})
		followed, err := d.putAllow(htmlfileapps.Grant{AppID: out.rec.ID, Power: call.key, Scope: call.scope, Answer: htmlfileapps.AnswerAllow,
			Code: verdict.Code, Tier: verdict.Tier.String(), At: at}, verdict, choice == "allow-follow" && out.decision.Checkbox)
		if err != nil {
			return gateOut{step: htmlfileapps.StepRefuse, code: "io_error"}
		}
		decl, _ := htmlfileapps.ParseDeclaration(data)
		if snap, err := htmlfileapps.TakeSnapshot(data, verdict.Code, decl.Powers()); err == nil {
			s.a.saveSnapshot(out.rec.ID, snap)
		}
		s.a.logApp(out.rec.ID, htmlfileapps.Activity{Kind: "grant", Power: call.key, Code: verdict.Code, Tier: verdict.Tier.String(), Follow: followed})
		return gateOut{step: htmlfileapps.StepGo, rec: out.rec, in: out.in}
	case "never":
		d.grants.Put(htmlfileapps.Grant{AppID: out.rec.ID, Power: call.key, Answer: htmlfileapps.AnswerNever, Tier: verdict.Tier.String(), At: at})
		s.a.logApp(out.rec.ID, htmlfileapps.Activity{Kind: "never", Power: call.key, Tier: verdict.Tier.String()})
		// Never covers the whole power, so what this load already holds
		// (shortcuts allowed earlier, a menu bar item) stops now.
		s.revoke([]string{call.key}, false, nil)
		return gateOut{step: htmlfileapps.StepRefuse, code: "never"}
	}
	return gateOut{step: htmlfileapps.StepRefuse, code: "dismissed"}
}

// lockSmallAsk waits for any question this load has open for the same key
// and scope, then holds the turn until the returned func runs.
func (s *appSession) lockSmallAsk(key, scope string) func() {
	s.mu.Lock()
	if s.smallAsks == nil {
		s.smallAsks = map[string]*sync.Mutex{}
	}
	m := s.smallAsks[key+"\x00"+scope]
	if m == nil {
		m = &sync.Mutex{}
		s.smallAsks[key+"\x00"+scope] = m
	}
	s.mu.Unlock()
	m.Lock()
	return m.Unlock
}

// startMenuBarRun lists this load's menu bar item in Running now once it asks
// to keep the app running. Its Stop quits the app, which saves first.
func (s *appSession) startMenuBarRun() {
	rec, ok := s.record()
	if !ok {
		return
	}
	s.mu.Lock()
	if s.menuBar != "" || s.closed {
		s.mu.Unlock()
		return
	}
	s.menuBar = s.a.htmlFileApps.addRun(&runningItem{AppID: rec.ID, AppName: rec.Name, Kind: "menu-bar", session: s,
		stop: func() { s.send(htmlfileapps.Frame{Type: "push", Name: "quit"}) }})
	s.mu.Unlock()
	s.a.changed()
}

// endMenuBarRun takes this load's menu bar item out of Running now.
func (s *appSession) endMenuBarRun() {
	s.mu.Lock()
	id := s.menuBar
	s.menuBar = ""
	s.mu.Unlock()
	if id != "" {
		s.a.htmlFileApps.endRun(id)
		s.a.changed()
	}
}
