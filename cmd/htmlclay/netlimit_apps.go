package main

import (
	"crypto/subtle"
	"html"
	"net/http"
	"os"
	"slices"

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
	if !ok || rec.Owner == htmlfileapps.OwnerYours {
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
	h.Set("Referrer-Policy", "no-referrer")
	h.Set("X-Content-Type-Options", "nosniff")
	h.Set("Content-Security-Policy", "default-src 'none'; style-src 'unsafe-inline'; form-action 'self'; frame-ancestors 'none'; base-uri 'none'")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write([]byte(appPlaceholderPage(rec.Name)))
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
<h1>COPY: Installed as an app</h1>
<p>COPY: ` + n + ` opens in its own window, not in a browser tab.</p>
<form method="post" action="` + appOpenWindowPath + `"><button type="submit">COPY: Open ` + n + `</button></form>
</main></body></html>
`
}
