package appwindow

import (
	"encoding/json"
	"runtime"
	"slices"
	"strconv"
	"strings"

	"github.com/panphora/htmlclay/internal/htmlfileapps"
)

// powerCalls are the smaller powers' methods the window acts on after Hyperclay
// Desktop replied native for the call.
var powerCalls = map[string]bool{
	"notifications.show": true, "clipboard.writeText": true, "clipboard.readText": true,
	"shortcuts.register": true, "shortcuts.unregister": true, "shortcuts.unregisterAll": true,
	"menu-bar.set": true, "menu-bar.remove": true, "always-on-top.set": true, "app.setMenu": true,
}

type entryArgs struct {
	ID          string `json:"id"`
	Label       string `json:"label"`
	Accelerator string `json:"accelerator"`
	Enabled     *bool  `json:"enabled"`
	Checked     *bool  `json:"checked"`
}

type sectionArgs struct {
	Label string      `json:"label"`
	Items []entryArgs `json:"items"`
}

// powers holds what the smaller powers changed in this window, so a new load
// or a revoke can take each back.
type powers struct {
	w               *window
	b               *bridge
	shortcuts       map[string]bool
	nextShortcut    int
	status          *StatusItem
	statusTitle     string
	statusTooltip   string
	statusEntries   []MenuItem
	keepRunning     bool
	hiddenInMenuBar bool
	pageMenus       []Menu
	onTop           bool
}

func newPowers(w *window, b *bridge) *powers {
	return &powers{w: w, b: b, shortcuts: map[string]bool{}}
}

func str(p *string) string {
	if p == nil {
		return ""
	}
	return *p
}

// act runs one approved call and gives done the page's answer.
func (p *powers) act(power, method string, raw json.RawMessage, done func(string)) {
	var a struct {
		Title       *string       `json:"title"`
		Body        *string       `json:"body"`
		Tag         *string       `json:"tag"`
		Text        *string       `json:"text"`
		Accelerator string        `json:"accelerator"`
		ID          string        `json:"id"`
		Tooltip     *string       `json:"tooltip"`
		Menu        *[]entryArgs  `json:"menu"`
		KeepRunning *bool         `json:"keepRunning"`
		On          bool          `json:"on"`
		Sections    []sectionArgs `json:"sections"`
	}
	json.Unmarshal(raw, &a)
	switch power + "." + method {
	case "notifications.show":
		n := Notification{Title: prefix(str(a.Title), 200), Body: prefix(str(a.Body), 2000), Tag: prefix(str(a.Tag), 100)}
		if code, msg := p.w.d.Notify(n); code != "" {
			done(answer{Code: code, Message: msg}.text())
			return
		}
		done(okText)
	case "clipboard.writeText":
		p.w.d.WriteClipboard(str(a.Text))
		done(okText)
	case "clipboard.readText":
		p.w.d.ReadClipboard(func(text string) {
			v, _ := json.Marshal(text)
			done(answer{OK: true, Value: v}.text())
		})
	case "shortcuts.register":
		acc, ok := htmlfileapps.ParseAccelerator(a.Accelerator)
		if !ok || !acc.GlobalAllowedOn(runtime.GOOS) {
			done(denied("invalid"))
			return
		}
		p.nextShortcut++
		id := "s" + strconv.Itoa(p.nextShortcut)
		if code, msg := p.w.d.RegisterShortcut(id, acc); code != "" {
			done(answer{Code: code, Message: msg}.text())
			return
		}
		p.shortcuts[id] = true
		v, _ := json.Marshal(map[string]string{"id": id})
		done(answer{OK: true, Value: v}.text())
	case "shortcuts.unregister":
		p.unregister(a.ID)
		done(okText)
	case "shortcuts.unregisterAll":
		p.unregisterAll()
		done(okText)
	case "menu-bar.set":
		p.setStatus(a.Title, a.Tooltip, a.Menu, a.KeepRunning)
		done(okText)
	case "menu-bar.remove":
		// A hidden window comes back, so the app never runs with no way to reach it.
		hidden := p.hiddenInMenuBar
		p.removeStatus()
		if hidden {
			p.w.showWindow("")
		}
		done(okText)
	case "always-on-top.set":
		p.onTop = a.On
		p.w.d.SetAlwaysOnTop(a.On)
		done(okText)
	case "app.setMenu":
		p.setPageMenus(a.Sections)
		p.w.applyMenus()
		done(okText)
	default:
		done(denied("invalid"))
	}
}

func (p *powers) unregister(id string) {
	if p.shortcuts[id] {
		delete(p.shortcuts, id)
		p.w.d.UnregisterShortcut(id)
	}
}

func (p *powers) unregisterAll() {
	for id := range p.shortcuts {
		p.w.d.UnregisterShortcut(id)
	}
	p.shortcuts = map[string]bool{}
}

// entryItem is one page menu row; prefixID tells the window's menu handler
// whose row it is ("page:" or "status:").
func entryItem(e entryArgs, prefixID string) MenuItem {
	item := MenuItem{ID: prefixID + prefix(e.ID, 64), Label: prefix(e.Label, 60), Disabled: e.Enabled != nil && !*e.Enabled}
	if e.Checked != nil {
		on := *e.Checked
		item.Checked = &on
	}
	if acc, ok := htmlfileapps.ParseAccelerator(e.Accelerator); ok && acc.MenuAllowedOn(runtime.GOOS) {
		item.Accelerator = e.Accelerator
	}
	return item
}

// setStatus shows or updates the page's item. A field the page leaves out
// keeps its value, so a timer can update only the title every second.
func (p *powers) setStatus(title, tooltip *string, menu *[]entryArgs, keep *bool) {
	if title != nil {
		p.statusTitle = prefix(*title, 30)
	}
	if tooltip != nil {
		p.statusTooltip = prefix(*tooltip, 120)
	}
	if menu != nil {
		entries := *menu
		if len(entries) > 24 {
			entries = entries[:24]
		}
		p.statusEntries = nil
		for _, e := range entries {
			p.statusEntries = append(p.statusEntries, entryItem(e, "status:"))
		}
	}
	items := append([]MenuItem(nil), p.statusEntries...)
	if len(items) > 0 {
		items = append(items, MenuItem{Separator: true})
	}
	items = append(items, MenuItem{ID: "status-open", Label: statusOpen(p.w.name)}, MenuItem{ID: "status-quit", Label: statusQuit(p.w.name)})
	p.status = &StatusItem{Title: p.statusTitle, Tooltip: p.statusTooltip, Items: items}
	p.w.d.SetStatusItem(p.status)
	if keep != nil {
		p.keepRunning = *keep
	}
}

func (p *powers) removeStatus() {
	if p.status != nil {
		p.w.d.SetStatusItem(nil)
	}
	p.status, p.statusTitle, p.statusTooltip, p.statusEntries = nil, "", "", nil
	p.keepRunning = false
}

// setPageMenus replaces the page's menus, which sit after View.
func (p *powers) setPageMenus(sections []sectionArgs) {
	p.pageMenus = nil
	if len(sections) > 4 {
		sections = sections[:4]
	}
	for _, s := range sections {
		label := strings.TrimSpace(prefix(s.Label, 60))
		if label == "" {
			label = words.actionsMenu
		}
		m := Menu{Label: label}
		items := s.Items
		if len(items) > 24 {
			items = items[:24]
		}
		for _, e := range items {
			m.Items = append(m.Items, entryItem(e, "page:"))
		}
		p.pageMenus = append(p.pageMenus, m)
	}
}

// dropAll: a new load starts with none of the old load's powers in effect. A
// window hidden in the menu bar comes back.
func (p *powers) dropAll() {
	p.unregisterAll()
	p.removeStatus()
	if p.onTop {
		p.onTop = false
		p.w.d.SetAlwaysOnTop(false)
	}
	if len(p.pageMenus) > 0 {
		p.pageMenus = nil
		p.w.applyMenus()
	}
	if p.hiddenInMenuBar {
		p.w.showWindow("")
	}
}

// drop: the person revoked these powers in Settings. A hidden menu bar app
// quits, as Stop in Running now does.
func (p *powers) drop(revoked []string) {
	if slices.Contains(revoked, "shortcuts") {
		p.unregisterAll()
	}
	if slices.Contains(revoked, "always-on-top") && p.onTop {
		p.onTop = false
		p.w.d.SetAlwaysOnTop(false)
	}
	if slices.Contains(revoked, "menu-bar") {
		hidden := p.hiddenInMenuBar
		p.removeStatus()
		if hidden {
			p.w.quit()
		}
	}
}
