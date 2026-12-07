package main

import (
	"context"
	"slices"
	"time"

	"github.com/panphora/htmlclay/internal/appcore"
	"github.com/panphora/htmlclay/internal/htmlfileapps"
	"github.com/panphora/htmlclay/internal/tier"
)

// runningItem is one thing an app runs now: an Ask AI call, or one of its
// commands.
type runningItem struct {
	ID      string
	AppID   string
	AppName string
	Kind    string // "ai" | "command" | "menu-bar"
	Engine  string
	Label   string
	Started time.Time
	call    *appCall
	session *appSession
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
	for _, r := range a.htmlFileApps.grants.Rows(appID) {
		if r.Answer == htmlfileapps.AnswerAllow && r.Code != "" && !slices.Contains(codes, r.Code) {
			codes = append(codes, r.Code)
		}
	}
	if err := htmlfileapps.SaveSnapshot(a.rt.configDir, appID, snap, codes); err != nil {
		a.rt.logger.Printf("Could not save %s's code snapshot: %v", appID, err)
	}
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
	d.countMu.Unlock()
	for _, act := range ready {
		a.logApp(appID, act)
	}
}

// addRun records one thing an app runs, for Running now.
func (d *htmlFileAppsHost) addRun(item *runningItem) string {
	item.ID = newHandleID()[:16]
	item.Started = time.Now()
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
	item := &runningItem{AppID: rec.ID, AppName: rec.Name, Kind: kind, Engine: engine, Label: label, call: c}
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
func (a *app) revokeGrants(appID string, match func(htmlfileapps.Grant) bool, forgetPicks bool) error {
	d := a.htmlFileApps
	if d == nil {
		return errNoSuchApp
	}
	gone, err := d.grants.Delete(func(g htmlfileapps.Grant) bool { return g.AppID == appID && match(g) })
	if err != nil {
		return err
	}
	var powers []string
	var dropPicks []string
	for _, g := range gone {
		if g.Answer == htmlfileapps.AnswerAllow && !slices.Contains(powers, g.Power) {
			powers = append(powers, g.Power)
		}
		if g.Power == "files" && g.Scope != "" {
			dropPicks = append(dropPicks, g.Scope)
		}
		root := ""
		if g.Root != nil {
			root = g.Root.Path
		}
		a.logApp(appID, htmlfileapps.Activity{Kind: "revoke", Power: g.Power, Code: g.Code, Root: root})
	}
	if forgetPicks {
		// Revoke All takes back the powers that need no row too: Ask AI and the
		// folders picked in this load.
		for _, power := range []string{"files", "ai"} {
			if !slices.Contains(powers, power) {
				powers = append(powers, power)
			}
		}
	}
	if v, ok := d.sessions.Load(appID); ok {
		v.(*appSession).revoke(powers, forgetPicks, dropPicks)
	}
	return nil
}

// revoke stops this window's calls of powers, answering them revoked, and
// tells the page through app.onRevoke. dropPicks are handle ids of removed kept
// roots, forgotten even if this load picked them.
func (s *appSession) revoke(powers []string, forgetPicks bool, dropPicks []string) {
	if len(powers) == 0 {
		return
	}
	s.mu.Lock()
	var stop []*appCall
	for _, c := range s.calls {
		readsRevoked := slices.Contains(powers, "files") && len(c.reads) > 0 &&
			(forgetPicks || slices.ContainsFunc(c.reads, func(id string) bool { return slices.Contains(dropPicks, id) }))
		if slices.Contains(powers, c.power) || c.fullAccess && slices.Contains(powers, "full-access") || readsRevoked {
			c.revoked = true
			stop = append(stop, c)
		}
	}
	if forgetPicks {
		s.picks = map[string]htmlfileapps.Root{}
	}
	for _, id := range dropPicks {
		delete(s.picks, id)
	}
	s.mu.Unlock()
	if slices.Contains(powers, "full-access") {
		s.stopCommands("revoked")
	}
	if slices.Contains(powers, "menu-bar") {
		s.endMenuBarRun()
	}
	for _, c := range stop {
		c.cancel()
	}
	s.send(htmlfileapps.Frame{Type: "push", Name: "revoke", Powers: powers})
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
// stops the one running; on deletes that row.
func (a *app) setAppAskAI(appID string, on bool) error {
	d := a.htmlFileApps
	if d == nil {
		return errNoSuchApp
	}
	if on {
		_, err := d.grants.Delete(func(g htmlfileapps.Grant) bool {
			return g.AppID == appID && g.Power == "ai" && g.Answer == htmlfileapps.AnswerNever
		})
		if err == nil {
			a.changed()
		}
		return err
	}
	at := time.Now().UTC()
	verdict, _ := a.readTier(htmlFileAppPath(d, appID))
	if err := d.grants.Put(htmlfileapps.Grant{AppID: appID, Power: "ai", Answer: htmlfileapps.AnswerNever, Tier: verdict.Tier.String(), At: at}); err != nil {
		return err
	}
	a.logApp(appID, htmlfileapps.Activity{Kind: "never", Power: "ai", Tier: verdict.Tier.String()})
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
	if _, err := d.grants.Delete(func(g htmlfileapps.Grant) bool {
		return g.AppID == appID && g.Answer == htmlfileapps.AnswerNever && (g.Power == power || g.Power == htmlfileapps.GrantKey(power, ""))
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
	for _, item := range a.htmlFileApps.runningNow() {
		out = append(out, appcore.RunningItem{ID: item.ID, AppID: item.AppID, AppName: item.AppName,
			Kind: item.Kind, Engine: item.Engine, Label: item.Label, Started: item.Started.UTC().Format(time.RFC3339)})
	}
	return out
}

// putAllow writes one allow the person just gave. It follows the file when
// the person ticked the box (tick) or the app already follows, and only while
// the file is the person's own at the code they were shown; a tick then makes
// every row the app holds follow too. followed reports whether it follows.
func (d *htmlFileAppsHost) putAllow(row htmlfileapps.Grant, verdict tier.Verdict, tick bool) (followed bool, err error) {
	mine := verdict.Tier == tier.Mine && verdict.Code == row.Code
	if mine && (tick || htmlfileapps.Following(d.grants.Rows(row.AppID))) {
		row.Follow = htmlfileapps.FollowMine
	}
	if err := d.grants.Put(row); err != nil {
		return false, err
	}
	if row.Follow != "" && tick {
		if _, err := d.grants.FollowAll(row.AppID); err != nil {
			return true, err
		}
	}
	return row.Follow != "", nil
}

// endFollow ends an app's follow once its file is no longer the person's own:
// full access goes and must be asked again, and the rest stays for the code
// each was answered for.
func (a *app) endFollow(appID string, verdict tier.Verdict, end string) []htmlfileapps.Grant {
	gone, err := a.htmlFileApps.grants.Unfollow(appID, "", time.Now().UTC())
	if err != nil {
		return nil
	}
	for _, r := range gone {
		a.logApp(appID, htmlfileapps.Activity{Kind: "revoke", Power: r.Power, Code: r.Code, Tier: verdict.Tier.String()})
	}
	a.logApp(appID, htmlfileapps.Activity{Kind: "unfollow", Tier: verdict.Tier.String(), End: end})
	a.changed()
	return gone
}

// unfollowApp is Ask Again on Code Changes: the app stops following its HTML
// file. On a file still the person's own, everything it held stays allowed
// for the code the file has now, so only the next code change asks; on a file
// no longer theirs, it ends as Decide's rule 6 does.
func (a *app) unfollowApp(appID string) error {
	d := a.htmlFileApps
	if d == nil {
		return errNoSuchApp
	}
	rec, ok := d.store.Get(appID)
	if !ok {
		return errNoSuchApp
	}
	if !htmlfileapps.Following(d.grants.Rows(appID)) {
		return nil
	}
	verdict, data := a.readTier(rec.DocumentPath)
	if verdict.Tier != tier.Mine || data == nil {
		gone := a.endFollow(appID, verdict, "not-mine")
		if len(gone) > 0 {
			if v, ok := d.sessions.Load(appID); ok {
				v.(*appSession).revoke([]string{"full-access"}, false, nil)
			}
		}
		return nil
	}
	if _, err := d.grants.Unfollow(appID, verdict.Code, time.Now().UTC()); err != nil {
		return err
	}
	decl, _ := htmlfileapps.ParseDeclaration(data)
	if snap, err := htmlfileapps.TakeSnapshot(data, verdict.Code, decl.Powers()); err == nil {
		a.saveSnapshot(appID, snap)
	}
	a.logApp(appID, htmlfileapps.Activity{Kind: "unfollow", Code: verdict.Code, Tier: verdict.Tier.String(), End: "ask-again"})
	a.changed()
	return nil
}

// claimApp opens This File Is Mine's typed question for an installed app's
// HTML file and returns at once; the answer arrives in the Request window.
func (a *app) claimApp(appID string) error {
	d := a.htmlFileApps
	if d == nil {
		return errNoSuchApp
	}
	rec, ok := d.store.Get(appID)
	if !ok {
		return errNoSuchApp
	}
	if v, _ := a.readTier(rec.DocumentPath); !a.claimable(rec.DocumentPath, v) {
		return errNotClaimable
	}
	go func() {
		if !a.askClaim(context.Background(), rec.DocumentPath) {
			return
		}
		a.logApp(appID, htmlfileapps.Activity{Kind: "claim", Tier: tier.Mine.String()})
		a.refreshHelperDispatchers()
		a.changed()
	}()
	return nil
}
