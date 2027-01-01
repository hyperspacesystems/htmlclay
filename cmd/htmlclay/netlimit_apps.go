package main

import (
	"context"
	"crypto/subtle"
	"fmt"
	"html"
	"io"
	"mime"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/panphora/htmlclay/internal/codeset"
	"github.com/panphora/htmlclay/internal/htmlfileapps"
	"github.com/panphora/htmlclay/internal/netlimit"
)

// appReach is the origin list an app's record keeps for data: what the code
// of an app from somewhere else names, and nil for your app, which has no
// network limit.
func appReach(owner htmlfileapps.Owner, data []byte) []string {
	if owner == htmlfileapps.OwnerYours {
		return nil
	}
	return netlimit.Reach(data)
}

// reachOfFile is appReach of the app's file when the file still holds code,
// and nil when it holds other code now or cannot be read, so a list never moves
// with code it was not found in.
func reachOfFile(rec htmlfileapps.Record, code string) []string {
	if rec.Owner == htmlfileapps.OwnerYours {
		return nil
	}
	data, err := os.ReadFile(rec.DocumentPath)
	if err != nil {
		return nil
	}
	set, err := codeset.Of(data)
	if err != nil || set.HashV2 != code {
		return nil
	}
	return netlimit.Reach(data)
}

// addedOrigins is what reach names that before does not: the addresses the
// code-change question shows, so a yes never widens the limit unseen.
func addedOrigins(reach, before []string) []string {
	var out []string
	for _, o := range reach {
		if !slices.Contains(before, o) {
			out = append(out, o)
		}
	}
	return out
}

// documentPolicy is both servers' DocumentPolicy hook: the network limit of an
// installed app from somewhere else, on every document response at any of its
// addresses, whatever powers it declares. Your apps and other files get none.
func (a *app) documentPolicy(absPath, documentURL string) string {
	d := a.htmlFileApps
	if d == nil {
		return ""
	}
	rec, ok := d.store.ForDocument(canonicalPath(absPath))
	if !ok || a.ownerNow(rec) == htmlfileapps.OwnerYours {
		return ""
	}
	return netlimit.Policy(documentURL, rec.Code.Reach)
}

// backfillAppReach gives an app from somewhere else installed before the
// network limit its reach, found in its file when the file holds the newest
// accepted code. Without it such an app would reach no outside address.
func (a *app) backfillAppReach() {
	d := a.htmlFileApps
	if d == nil {
		return
	}
	// Once only: after it, reach moves with accepted code alone. Run again,
	// it would read addresses an app's own save added outside its code
	// (an <img>, a stylesheet) into its reach on every restart.
	marker := filepath.Join(htmlfileapps.Dir(a.rt.configDir), reachBackfilledName)
	if _, err := os.Stat(marker); err == nil {
		return
	}
	defer func() {
		if err := os.WriteFile(marker, nil, 0o600); err != nil {
			a.rt.logger.Printf("HTML file apps: could not record that reach was backfilled: %v", err)
		}
	}()
	for _, rec := range d.store.List() {
		if rec.Owner == htmlfileapps.OwnerYours || len(rec.Code.Reach) > 0 || rec.Code.Pending != "" || len(rec.Code.Accepted) == 0 {
			continue
		}
		reach := reachOfFile(rec, rec.Code.Accepted[len(rec.Code.Accepted)-1])
		if len(reach) == 0 {
			continue
		}
		if _, err := d.store.Update(rec.ID, func(r *htmlfileapps.Record) {
			if len(r.Code.Reach) == 0 && r.Code.Pending == "" {
				r.Code.Reach = reach
			}
		}); err != nil {
			a.rt.logger.Printf("HTML file apps: could not record the reach of %s: %v", rec.Name, err)
		}
	}
}

// reachBackfilledName marks, in the apps folder, that backfillAppReach ran.
const reachBackfilledName = "reach-backfilled"

// windowCookieName is the cookie each app window sets on its app's address
// before its first load (design 2.7).
const windowCookieName = "clay-window"

// appOpenWindowPath is where the tab placeholder's button posts to open the
// app's window.
const appOpenWindowPath = "/_/open-window"

// windowCookieValid reports whether r carries the app window's key for appID.
// A key that cannot be made (no secret) never matches.
func (a *app) windowCookieValid(r *http.Request, appID string) bool {
	c, err := r.Cookie(windowCookieName)
	if err != nil || c.Value == "" {
		return false
	}
	want := a.windowKey(appID)
	return want != "" && subtle.ConstantTimeCompare([]byte(c.Value), []byte(want)) == 1
}

// serveAppPlaceholder answers a browser tab at the address of an installed
// app from somewhere else: a page load without the app window's key gets a
// placeholder with a button that opens the window, and that button's post
// opens it. It reports whether it answered. Your apps, the window itself and
// every other request pass through.
func (a *app) serveAppPlaceholder(w http.ResponseWriter, r *http.Request, rec htmlfileapps.Record) bool {
	if rec.Owner == htmlfileapps.OwnerYours {
		return false
	}
	if r.URL.Path == appOpenWindowPath {
		if r.Method != http.MethodPost || !sameOriginAppPost(r, r.Host) {
			http.Error(w, "Forbidden", http.StatusForbidden)
			return true
		}
		if err := a.openApp(rec); err != nil {
			a.rt.logger.Printf("HTML file apps: could not open %s from its tab: %v", rec.Name, err)
		}
		w.Header().Set("Cache-Control", "no-store")
		http.Redirect(w, r, "/", http.StatusSeeOther)
		return true
	}
	if !sitePageLoad(r) || (r.URL.Path != "/" && extractSiteHTMLRel(r.URL.Path) == "") {
		return false
	}
	if a.windowCookieValid(r, rec.ID) {
		return false
	}
	h := w.Header()
	h.Set("Content-Type", "text/html; charset=utf-8")
	h.Set("Cache-Control", "no-store")
	h.Set("Referrer-Policy", "same-origin")
	h.Set("X-Content-Type-Options", "nosniff")
	h.Set("Content-Security-Policy", "default-src 'none'; style-src 'unsafe-inline'; form-action 'self'; frame-ancestors 'none'; base-uri 'none'")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write([]byte(appPlaceholderPage(rec.Name)))
	return true
}

// localServiceWhy is the reason line above This File Is Mine when an app from
// somewhere else was blocked from a service on this computer: the app's name,
// then the blocked address.
const localServiceWhy = "%[1]s tried to reach %[2]s, a service on this computer. Hyperclay Desktop blocks that for apps from elsewhere. If you made this HTML file, confirm it's yours so the app can reach it."

// serveBlockedReport answers the network limit's reports at an app's word
// address (netlimit.ReportPath). When an app from somewhere else was blocked
// from a service on this computer (Ollama at localhost:11434, a dev server),
// it asks once per app per run whether the file is the person's own, saying
// why (David, 2026-12-04: "the dialog should trigger saying what's happening
// and ask if this file is yours, not just block it"). After a yes the app is
// theirs, its limit is gone, and its window reloads to drop the old one. Only
// a browser's report content types count: a page elsewhere cannot send those
// without a preflight this address never answers.
func (a *app) serveBlockedReport(w http.ResponseWriter, r *http.Request, rec htmlfileapps.Record) bool {
	if r.URL.Path != netlimit.ReportPath {
		return false
	}
	kind, _, _ := mime.ParseMediaType(r.Header.Get("Content-Type"))
	if r.Method != http.MethodPost || kind != "application/csp-report" && kind != "application/reports+json" {
		http.Error(w, "Forbidden", http.StatusForbidden)
		return true
	}
	report, _ := io.ReadAll(io.LimitReader(r.Body, 64<<10))
	w.WriteHeader(http.StatusNoContent)
	d := a.htmlFileApps
	if d == nil || a.ownerNow(rec) == htmlfileapps.OwnerYours {
		return true
	}
	address := netlimit.BlockedLocal(report)
	if address == "" {
		return true
	}
	if _, asked := d.localAsked.LoadOrStore(rec.ID, true); asked {
		return true
	}
	go a.askClaimFor(context.Background(), canonicalPath(rec.DocumentPath), fmt.Sprintf(localServiceWhy, rec.Name, address))
	return true
}

// appPlaceholderPage is the tab placeholder. Its wording is a placeholder
// until the copy pass (A2).
func appPlaceholderPage(name string) string {
	n := html.EscapeString(name)
	return `<!doctype html>
<html lang="en"><head><meta charset="utf-8"><meta name="viewport" content="width=device-width, initial-scale=1">
<title>` + n + `</title>
<style>
:root{color-scheme:light dark;font-family:system-ui,sans-serif}
body{margin:0;min-height:100vh;display:grid;place-items:center;background:light-dark(#F6F7F9,#0B0C13);color:light-dark(#1B1D24,#E6E8EE)}
main{max-width:28rem;padding:2rem;text-align:center}
h1{font-size:1.25rem;font-weight:600;margin:0 0 .5rem}
p{margin:0 0 1.25rem;line-height:1.5}
button{font:inherit;padding:.4rem 1rem;border-radius:4px;border:1px solid light-dark(#C9CDD6,#3A3E4A);background:light-dark(#FFFFFE,#1B1D24);color:inherit;cursor:pointer}
</style></head>
<body><main>
<h1>Installed as an app</h1>
<p>` + n + ` opens in its own window, not in a browser tab.</p>
<form method="post" action="` + appOpenWindowPath + `"><button type="submit">Open ` + n + `</button></form>
</main></body></html>
`
}

// offlineFetchAllowed is the offline copies' Allow: at the word address of an
// app from somewhere else (origin is "<address>.localhost", the name the
// offline route is served under) the host fetches only the origins on the
// app's reach list, the same limit its policy puts on the page.
func (a *app) offlineFetchAllowed(origin, rawURL string) bool {
	reach, limited := a.offlineReach(origin)
	if !limited {
		return true
	}
	u, err := url.Parse(rawURL)
	if err != nil || u.Host == "" {
		return false
	}
	return netlimit.Allows(reach, strings.ToLower(u.Scheme+"://"+u.Host))
}

// offlineReach is the network limit of the page at origin (the hostname the
// offline routes are served under): limited only at the word address of an app
// that is not yours, with its reach list.
func (a *app) offlineReach(origin string) ([]string, bool) {
	address, ok := strings.CutSuffix(strings.ToLower(origin), ".localhost")
	if !ok {
		return nil, false
	}
	rec, found := a.appRecordByAddress(address)
	if !found || a.ownerNow(rec) == htmlfileapps.OwnerYours {
		return nil, false
	}
	return slices.DeleteFunc(slices.Clone(rec.Code.Reach), func(o string) bool { return !netlimit.ValidOrigin(o) }), true
}

// warmSkips is the offline warmer's Skip: an installed app that is not yours
// writes its own references, so the host never fetches them for it.
func (a *app) warmSkips(path string) bool {
	rec, ok := a.installedAppAtPath(path)
	return ok && a.ownerNow(rec) != htmlfileapps.OwnerYours
}

// policyWriter adds one Content-Security-Policy to every response, whatever
// the handler set: an app's network limit at its word address, so no answer
// there (a ?data= reply, an error page, an upload) runs as a page without it,
// and the dashboard-only frame-ancestors on a dashboard frame let in cross-site.
type policyWriter struct {
	http.ResponseWriter
	policy string
	added  bool
}

func (l *policyWriter) addPolicy() {
	if l.added {
		return
	}
	l.added = true
	h := l.ResponseWriter.Header()
	if !slices.Contains(h.Values("Content-Security-Policy"), l.policy) {
		h.Add("Content-Security-Policy", l.policy)
	}
}

func (l *policyWriter) WriteHeader(code int) {
	l.addPolicy()
	l.ResponseWriter.WriteHeader(code)
}

func (l *policyWriter) Write(b []byte) (int, error) {
	l.addPolicy()
	return l.ResponseWriter.Write(b)
}

func (l *policyWriter) Flush() {
	l.addPolicy()
	_ = http.NewResponseController(l.ResponseWriter).Flush()
}

// Unwrap lets http.NewResponseController reach the connection, for live
// sync's socket.
func (l *policyWriter) Unwrap() http.ResponseWriter { return l.ResponseWriter }

// limitAppResponses wraps w so every response for an app that is not yours,
// with the danger switch off, carries its network limit. The offline worker is
// Hyperclay Desktop's own code and goes without: a worker keeps the policy it was
// installed with until its script's bytes change, so a limit on it would
// outlive "This File Is Mine" or a wider reach, and the page's own limit stops
// a request before the worker sees it.
func (a *app) limitAppResponses(w http.ResponseWriter, r *http.Request, rec htmlfileapps.Record) http.ResponseWriter {
	if a.ownerNow(rec) == htmlfileapps.OwnerYours || r.URL.Path == htmlfileapps.OfflineWorkerPath {
		return w
	}
	return &policyWriter{ResponseWriter: w, policy: netlimit.Policy("http://"+r.Host+"/", rec.Code.Reach)}
}
