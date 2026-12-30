package main

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/panphora/htmlclay/internal/appcore"
	"github.com/panphora/htmlclay/internal/codeset"
	"github.com/panphora/htmlclay/internal/confirm"
	"github.com/panphora/htmlclay/internal/htmlfileapps"
)

// runningItem is one thing an app runs now: an Ask AI call, or one of its
// commands.
type runningItem struct {
	ID         string
	AppID      string
	AppName    string
	Kind       string // "ai" | "command" | "menu-bar"
	Engine     string
	Label      string
	Started    time.Time
	StopNotice bool
	call       *appCall
	session    *appSession
	// stop is what Stop does for an item that is no call: a menu bar item
	// kept running quits its app.
	stop func()
}

// logApp appends one record to the app's activity log.
func (a *app) logApp(appID string, act htmlfileapps.Activity) {
	if a.htmlFileApps == nil {
		return
	}
	if err := htmlfileapps.Log(a.rt.configDir, appID, act); err != nil {
		a.rt.logger.Printf("Could not write %s's activity log: %v", appID, err)
		return
	}
	a.changed()
}

// saveSnapshot keeps the code an approval covered, so the next code-change
// question can show what changed. A failure is logged and never fails the answer.
func (a *app) saveSnapshot(appID string, snap htmlfileapps.Snapshot) {
	if a.htmlFileApps == nil {
		return
	}
	var codes []string
	if rec, ok := a.htmlFileApps.store.Get(appID); ok {
		codes = append(codes, rec.Code.Accepted...)
		if rec.Code.Pending != "" && !slices.Contains(codes, rec.Code.Pending) {
			codes = append(codes, rec.Code.Pending)
		}
	}
	if err := htmlfileapps.SaveSnapshot(a.rt.configDir, appID, snap, codes); err != nil {
		a.rt.logger.Printf("Could not save %s's code snapshot: %v", appID, err)
	}
}

// clipCounts is one app's clipboard reads since its last activity record.
type clipCounts struct {
	reads   int
	written time.Time
}

// clipboardLogEvery is how often an app's clipboard reads may become one
// activity record, so an app that reads every second keeps its install, grant
// and command records in the log.
const clipboardLogEvery = time.Minute

// clipboardNow is the clock clipboard read records are written by.
var clipboardNow = time.Now

// countClipboardRead counts one background or allowed clipboard read in memory,
// writing one `clipboard-read` activity record at most every clipboardLogEvery;
// flushFileCounts writes any remainder when the session closes.
func (a *app) countClipboardRead(appID string) {
	d := a.htmlFileApps
	if d == nil {
		return
	}
	d.countMu.Lock()
	if d.clipReads == nil {
		d.clipReads = map[string]*clipCounts{}
	}
	c := d.clipReads[appID]
	if c == nil {
		c = &clipCounts{}
		d.clipReads[appID] = c
	}
	c.reads++
	var toLog int
	if now := clipboardNow(); now.Sub(c.written) >= clipboardLogEvery {
		c.written = now
		toLog = c.reads
		c.reads = 0
	}
	d.countMu.Unlock()
	if toLog > 0 {
		a.logApp(appID, htmlfileapps.Activity{Kind: "clipboard-read", Reads: toLog})
	} else {
		a.changed()
	}
}

// pendingClipboardReads returns the unflushed clipboard read count in memory.
func (d *htmlFileAppsHost) pendingClipboardReads(appID string) int {
	if d == nil {
		return 0
	}
	d.countMu.Lock()
	defer d.countMu.Unlock()
	if c := d.clipReads[appID]; c != nil {
		return c.reads
	}
	return 0
}

// fileCounts is one root's operations since its last activity record.
type fileCounts struct {
	reads   int
	writes  int
	trashed int
	written time.Time
}

// countFiles adds one operation to a kept root's counters and writes one
// `files` record per root at most every five seconds; Close writes the rest.
func (a *app) countFiles(appID, root, call string) {
	d := a.htmlFileApps
	if d == nil {
		return
	}
	d.countMu.Lock()
	defer d.countMu.Unlock()
	if d.counts == nil {
		d.counts = map[string]*fileCounts{}
	}
	c := d.counts[appID+"\x00"+root]
	if c == nil {
		c = &fileCounts{}
		d.counts[appID+"\x00"+root] = c
	}
	switch call {
	case "read", "list", "stat":
		c.reads++
	case "write", "mkdir":
		c.writes++
	case "remove":
		c.trashed++
	}
	if time.Since(c.written) < 5*time.Second {
		return
	}
	c.written = time.Now()
	a.logApp(appID, htmlfileapps.Activity{Kind: "files", Root: root, Reads: c.reads, Writes: c.writes, Trashed: c.trashed})
	c.reads, c.writes, c.trashed = 0, 0, 0
}

// flushFileCounts writes every counter an app still holds, for the records a
// load that just ended did not reach five seconds for.
func (a *app) flushFileCounts(appID string) {
	d := a.htmlFileApps
	if d == nil {
		return
	}
	d.countMu.Lock()
	var ready []htmlfileapps.Activity
	for key, c := range d.counts {
		if len(key) < len(appID) || key[:len(appID)] != appID || key[len(appID)] != 0 {
			continue
		}
		if c.reads+c.writes+c.trashed == 0 {
			delete(d.counts, key)
			continue
		}
		ready = append(ready, htmlfileapps.Activity{Kind: "files", Root: key[len(appID)+1:], Reads: c.reads, Writes: c.writes, Trashed: c.trashed})
		delete(d.counts, key)
	}
	if clip := d.clipReads[appID]; clip != nil {
		if clip.reads > 0 {
			ready = append(ready, htmlfileapps.Activity{Kind: "clipboard-read", Reads: clip.reads})
		}
		delete(d.clipReads, appID)
	}
	d.countMu.Unlock()
	for _, act := range ready {
		a.logApp(appID, act)
	}
}

// addRun records one thing an app runs, for Running now.
func (d *htmlFileAppsHost) addRun(item *runningItem) string {
	item.ID = newHandleID()[:16]
	if item.Started.IsZero() {
		item.Started = time.Now()
	}
	if item.call != nil {
		item.call.run = item.ID
	}
	d.runMu.Lock()
	if d.runs == nil {
		d.runs = map[string]*runningItem{}
	}
	d.runs[item.ID] = item
	d.runMu.Unlock()
	return item.ID
}

// startRun records one call an app started, for Running now.
func (d *htmlFileAppsHost) startRun(rec htmlfileapps.Record, c *appCall, kind, engine, label string) string {
	return d.startRunWithNotice(rec, c, kind, engine, label, false)
}

func (d *htmlFileAppsHost) startRunWithNotice(rec htmlfileapps.Record, c *appCall, kind, engine, label string, stopNotice bool) string {
	item := &runningItem{AppID: rec.ID, AppName: rec.Name, Kind: kind, Engine: engine, Label: label, StopNotice: stopNotice, call: c}
	if v, ok := d.sessions.Load(rec.ID); ok {
		item.session = v.(*appSession)
	}
	return d.addRun(item)
}

// endRun drops a finished run from Running now.
func (d *htmlFileAppsHost) endRun(id string) {
	d.runMu.Lock()
	delete(d.runs, id)
	d.runMu.Unlock()
}

// runningNow lists what every app runs now, oldest first.
func (d *htmlFileAppsHost) runningNow() []runningItem {
	if d == nil {
		return nil
	}
	d.runMu.Lock()
	defer d.runMu.Unlock()
	var out []runningItem
	for _, item := range d.runs {
		out = append(out, *item)
	}
	slices.SortStableFunc(out, func(a, b runningItem) int { return a.Started.Compare(b.Started) })
	return out
}

// notice is the one line the menu bar panel shows about the apps, or "".
func (d *htmlFileAppsHost) notice() string {
	if d == nil {
		return ""
	}
	d.noticeMu.Lock()
	defer d.noticeMu.Unlock()
	return d.lastNotice
}

// setNotice sets or clears the panel's app notice and refreshes the shell.
func (a *app) setNotice(code string) {
	if a.htmlFileApps == nil || a.htmlFileApps.notice() == code {
		return
	}
	a.htmlFileApps.noticeMu.Lock()
	a.htmlFileApps.lastNotice = code
	a.htmlFileApps.noticeMu.Unlock()
	a.changed()
}

// stopRun cancels one running call. Its reply is stopped.
func (a *app) stopRun(appID, run string) bool {
	d := a.htmlFileApps
	if d == nil {
		return false
	}
	d.runMu.Lock()
	item := d.runs[run]
	d.runMu.Unlock()
	if item == nil || item.AppID != appID {
		return false
	}
	if item.stop != nil {
		item.stop()
		a.logApp(appID, htmlfileapps.Activity{Kind: "stop", Run: run, Power: item.Kind})
		return true
	}
	if item.session == nil {
		return false
	}
	item.session.mu.Lock()
	c := item.session.callsByRun(run)
	item.session.mu.Unlock()
	if c == nil {
		return false
	}
	c.cancel()
	power := "ai"
	if item.Kind == "command" {
		power = "full-access"
	}
	a.logApp(appID, htmlfileapps.Activity{Kind: "stop", Run: run, Power: power})
	return true
}

// callsByRun finds the call a run id belongs to. The caller holds mu.
func (s *appSession) callsByRun(run string) *appCall {
	for _, c := range s.calls {
		if c.run == run {
			return c
		}
	}
	return nil
}

// revokeGrants deletes the rows match accepts for appID, records each, tells
// the open window which powers it lost, and stops the calls using them.
// forgetPicks also drops the folders and files picked in this load (Revoke All).
func (a *app) revokeGrants(appID string, match func(htmlfileapps.Grant) bool, forgetPicks bool, keys ...string) error {
	d := a.htmlFileApps
	if d == nil {
		return errNoSuchApp
	}
	gone, err := d.grants.Delete(func(g htmlfileapps.Grant) bool { return g.AppID == appID && match(g) })
	if err != nil {
		return err
	}
	var powers []string
	var scopes []string
	for _, g := range gone {
		oneCommand := g.Power == htmlfileapps.PowerCommand
		if g.Answer == htmlfileapps.AnswerAllow && !oneCommand && !slices.Contains(powers, g.Power) {
			powers = append(powers, g.Power)
		}
		if oneCommand || g.Power == "files" && g.Scope != "" {
			scopes = append(scopes, g.Scope)
		}
		root := ""
		if g.Root != nil {
			root = g.Root.Path
		}
		a.logApp(appID, htmlfileapps.Activity{Kind: "revoke", Power: g.Power, Code: g.Code, Root: root, Argv: cutArgv(g.Command)})
	}
	if forgetPicks {
		// Revoke All takes back the powers that need no row too: Ask AI and the
		// folders picked in this load.
		for _, power := range []string{"files", "ai"} {
			if !slices.Contains(powers, power) {
				powers = append(powers, power)
			}
		}
		goneSvc, err := a.serviceGrants().DeleteForCaller("app:"+appID, true)
		if err != nil {
			a.rt.logger.Printf("Service calls: could not revoke %s\u0027s service grants: %v", appID, err)
		} else {
			for _, row := range goneSvc {
				power := "service:" + row.ServiceName
				if !slices.Contains(powers, power) {
					powers = append(powers, power)
				}
				a.logApp(appID, htmlfileapps.Activity{Kind: "revoke", Power: power, End: row.CallerOrigin})
			}
		}
	}
	for _, key := range keys {
		slug := strings.TrimPrefix(key, "service:")
		if slug == key {
			continue
		}
		svcRec, ok := d.store.ByServiceName(slug)
		if !ok {
			continue
		}
		for _, row := range a.serviceGrants().ListForService(svcRec.ID) {
			if row.CallerOrigin != "app:"+appID {
				continue
			}
			if _, _, err := a.serviceGrants().Delete(row.ID); err != nil {
				a.rt.logger.Printf("Service calls: could not revoke %s\u0027s service grant: %v", appID, err)
				continue
			}
			power := "service:" + row.ServiceName
			if !slices.Contains(powers, power) {
				powers = append(powers, power)
			}
			a.logApp(appID, htmlfileapps.Activity{Kind: "revoke", Power: power, End: row.CallerOrigin})
		}
	}
	if v, ok := d.sessions.Load(appID); ok {
		v.(*appSession).revoke(powers, forgetPicks, scopes)
	}
	return nil
}

// revoke stops this window's calls of powers, answering them revoked, and
// tells the page through app.onRevoke. scopes are what else went away: handle
// ids of removed kept roots, forgotten even if this load picked them, and
// one-command answers, whose runs stop. The page is not told about those,
// because it keeps full-access and asks again.
func (s *appSession) revoke(powers []string, forgetPicks bool, scopes []string) {
	if len(powers) == 0 && len(scopes) == 0 {
		return
	}
	commands := slices.Contains(powers, htmlfileapps.PowerCommand)
	powers = slices.DeleteFunc(slices.Clone(powers), func(p string) bool { return p == htmlfileapps.PowerCommand })
	rows := s.a.htmlFileApps.grants.Rows(s.id)
	s.mu.Lock()
	var stop []*appCall
	kept := false
	for _, c := range s.calls {
		readsRevoked := slices.Contains(powers, "files") && len(c.reads) > 0 &&
			(forgetPicks || slices.ContainsFunc(c.reads, func(id string) bool { return slices.Contains(scopes, id) }))
		if c.in.Command != nil {
			// Another answer may still allow this run, and then it goes on.
			if commands || slices.Contains(powers, "full-access") || slices.Contains(scopes, c.command) {
				c.in.Rows = rows
				v := htmlfileapps.Decide(c.in)
				if v.Kind != htmlfileapps.Granted {
					c.revoked = true
					stop = append(stop, c)
					continue
				}
				c.command = v.Command
			}
			kept = true
			continue
		}
		if slices.Contains(powers, c.power) || c.fullAccess && slices.Contains(powers, "full-access") || readsRevoked {
			c.revoked = true
			stop = append(stop, c)
		}
	}
	if forgetPicks {
		s.picks = map[string]htmlfileapps.Root{}
	}
	for _, id := range scopes {
		delete(s.picks, id)
	}
	s.mu.Unlock()
	if slices.Contains(powers, "full-access") && !kept {
		s.stopCommands("revoked")
	}
	if slices.Contains(powers, "menu-bar") {
		s.endMenuBarRun()
	}
	for _, c := range stop {
		c.cancel()
	}
	if len(powers) > 0 {
		s.send(htmlfileapps.Frame{Type: "push", Name: "revoke", Powers: powers})
	}
}

// dropOutsideWindow has the launcher drop the global shortcuts, the menu bar
// item and the floating level, and tells the page as a revoke. Their calls
// finish at once, so unlike revoke it cancels none, not even the call whose
// code-change question is asking.
func (s *appSession) dropOutsideWindow() {
	powers := []string{"shortcuts", "menu-bar", "always-on-top"}
	s.endMenuBarRun()
	s.send(htmlfileapps.Frame{Type: "push", Name: "revoke", Powers: powers})
}

// setAppAskAI turns Ask AI off for an app, so its next ask answers never, and
// stops the one running; on deletes that row. Neither touches the hourly
// question's Never, which only Allow Asking on that question removes.
func (a *app) setAppAskAI(appID string, on bool) error {
	d := a.htmlFileApps
	if d == nil {
		return errNoSuchApp
	}
	if on {
		_, err := d.grants.Delete(func(g htmlfileapps.Grant) bool {
			return g.AppID == appID && g.Power == "ai" && g.Scope == "" && g.Answer == htmlfileapps.AnswerNever
		})
		if err == nil {
			a.changed()
		}
		return err
	}
	at := time.Now().UTC()
	if err := d.grants.Put(htmlfileapps.Grant{AppID: appID, Power: "ai", Answer: htmlfileapps.AnswerNever, At: at}); err != nil {
		return err
	}
	a.logApp(appID, htmlfileapps.Activity{Kind: "never", Power: "ai"})
	if v, ok := d.sessions.Load(appID); ok {
		v.(*appSession).revoke([]string{"ai"}, false, nil)
	}
	return nil
}

// allowAppAsking deletes the never row for one power, so the app asks again.
func (a *app) allowAppAsking(appID, power string) error {
	d := a.htmlFileApps
	if d == nil {
		return errNoSuchApp
	}
	norm := power
	scope := ""
	switch power {
	case htmlfileapps.KeyAIHourly:
		norm, scope = "ai", htmlfileapps.ScopeAIHourly
	case "files-keep":
		norm = "files"
	}
	if _, err := d.grants.Delete(func(g htmlfileapps.Grant) bool {
		if g.AppID != appID || g.Answer != htmlfileapps.AnswerNever {
			return false
		}
		if scope != "" || norm == "ai" {
			return g.Power == norm && g.Scope == scope
		}
		return g.Power == norm || g.Power == htmlfileapps.GrantKey(norm, "")
	}); err != nil {
		return err
	}
	a.changed()
	return nil
}

// htmlFileAppPath is the HTML file an app opens, or empty.
func htmlFileAppPath(d *htmlFileAppsHost, appID string) string {
	r, ok := d.store.Get(appID)
	if !ok {
		return ""
	}
	return r.DocumentPath
}

// runningNowFacts is what Settings and the panel show as Running now.
func (a *app) runningNowFacts() []appcore.RunningItem {
	out := []appcore.RunningItem{}
	a.syncServiceRuns()
	items := append(a.htmlFileApps.runningNow(), a.pageCommands().runningNow()...)
	items = append(items, a.runningAgentTurns()...)
	slices.SortStableFunc(items, func(a, b runningItem) int { return a.Started.Compare(b.Started) })
	for _, item := range items {
		out = append(out, appcore.RunningItem{ID: item.ID, AppID: item.AppID, AppName: item.AppName,
			Kind: item.Kind, Engine: item.Engine, Label: item.Label, Started: item.Started.UTC().Format(time.RFC3339),
			StopNotice: item.StopNotice})
	}
	return out
}

// unfollowApp is kept on the wire as a no-op because the follow checkbox was
// retired when ownership moved onto the app record.
func (a *app) unfollowApp(appID string) error {
	d := a.htmlFileApps
	if d == nil {
		return errNoSuchApp
	}
	if _, ok := d.store.Get(appID); !ok {
		return errNoSuchApp
	}
	return nil
}

// claimApp opens "I made this"'s typed question for an installed app from
// elsewhere and returns at once; the answer arrives in the Request window.
func (a *app) claimApp(appID string) error {
	d := a.htmlFileApps
	if d == nil {
		return errNoSuchApp
	}
	rec, ok := d.store.Get(appID)
	if !ok {
		return errNoSuchApp
	}
	if rec.Owner != htmlfileapps.OwnerElsewhere || !fileExists(rec.DocumentPath) {
		return errNotClaimable
	}
	go func() {
		if !a.askClaimApp(context.Background(), rec) {
			return
		}
		a.logApp(appID, htmlfileapps.Activity{Kind: "claim"})
		a.changed()
	}()
	return nil
}

func (a *app) askClaimApp(ctx context.Context, rec htmlfileapps.Record) bool {
	if !(a.shell || (a.nativeGrants && htmlfileapps.Available())) {
		return false
	}
	data, err := os.ReadFile(rec.DocumentPath)
	if err != nil || len(data) > codeset.MaxDocument {
		return false
	}
	set, err := codeset.Of(data)
	if err != nil || set.HashV2 == "" {
		return false
	}
	folder := filepath.Dir(rec.DocumentPath)
	q := confirm.Ask{
		Kind:     appcore.RequestClaimDocument,
		Document: rec.DocumentPath,
		Folder:   filepath.Base(folder),
		Path:     folder,
		Origin:   ownerOrigin(rec.Owner),
		Owner:    string(rec.Owner),
		Typed:    true,
		Answers:  appcore.AnswersFor(appcore.RequestClaimDocument),
		Raise:    true,
	}
	decl, _ := htmlfileapps.ParseDeclaration(data)
	if snap, err := htmlfileapps.TakeSnapshot(data, set.HashV2, decl.Powers()); err == nil {
		whole := htmlfileapps.Compare(htmlfileapps.Snapshot{}, true, snap, nil)
		q.CodeChange = &whole
	}
	reg := a.registry()
	reply, err := reg.Ask(ctx, q)
	if err != nil {
		return false
	}
	reg.Close(reply.ID)
	if reply.Choice != "allow" || !confirm.PhraseOK(reply.Text) {
		return false
	}
	recNow, ok := a.htmlFileApps.store.Get(rec.ID)
	if !ok || recNow.Owner != htmlfileapps.OwnerElsewhere {
		return false
	}
	nowData, err := os.ReadFile(recNow.DocumentPath)
	if err != nil || len(nowData) > codeset.MaxDocument {
		return false
	}
	if nowSet, err := codeset.Of(nowData); err != nil || nowSet.HashV2 != set.HashV2 {
		return false
	}
	if err := a.claimDocument(recNow.DocumentPath); err != nil {
		a.rt.logger.Printf("Could not record %s as the person's own: %v", recNow.DocumentPath, err)
		return false
	}
	return true
}

// removeAppCommand removes one answer about one command line, by its scope.
func (a *app) removeAppCommand(appID, scope string) error {
	return a.revokeGrants(appID, func(g htmlfileapps.Grant) bool {
		return g.Power == htmlfileapps.PowerCommand && g.Scope == scope
	}, false)
}
