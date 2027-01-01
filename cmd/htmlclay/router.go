package main

import (
	"context"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/panphora/htmlclay/internal/agentlane"
	"github.com/panphora/htmlclay/internal/appcore"
	"github.com/panphora/htmlclay/internal/mirror"
	"github.com/panphora/htmlclay/internal/server"
	"github.com/panphora/htmlclay/internal/session"
	"github.com/panphora/htmlclay/internal/trust"
)

// oldDashboardHost is where the dashboard answered before it moved to
// appcore.DashboardHost. It answers a redirect to the same path there, so a bookmark
// still opens the dashboard.
const oldDashboardHost = "dashboard." + appcore.ServedParent

// dashboardFrameLoad reports the dashboard loading a file into its pane at the
// file's folder address. Safari can send that load as cross-site, with no Referer
// (the dashboard sends none), so EligibleNavigation cannot place it; serveHost lets it
// through with a frame-ancestors naming only the dashboard, so the same load
// framed by any other page shows nothing.
func dashboardFrameLoad(r *http.Request) bool {
	return r.Method == http.MethodGet && r.Header.Get("Sec-Fetch-Dest") == "iframe" && r.URL.Query().Has("workspace-frame")
}

// serveHost is the one handler on the one port. It routes by the Host header and nothing
// else: an issued slug reaches its site, a retired slug reaches the recovery flow, the
// bare loopback names reach a fixed page, and every other name is refused, which is the
// DNS-rebinding defense the per-port servers had. It never takes a.mu.
func (a *app) serveHost(w http.ResponseWriter, r *http.Request) {
	name, port, err := net.SplitHostPort(r.Host)
	if err != nil || port != strconv.Itoa(a.rt.port) {
		http.Error(w, "Forbidden", http.StatusForbidden)
		return
	}
	if r.Method == http.MethodConnect {
		a.serveConnect(w, r, name)
		return
	}
	if name == "127.0.0.1" || name == "localhost" || name == "::1" {
		if strings.HasPrefix(r.URL.Path, agentlane.Prefix) {
			a.agentLane().ServeHTTP(w, r)
			return
		}
	}
	if r.Header.Get("Sec-Fetch-Site") == "cross-site" && !server.EligibleNavigation(r, a.ownsOrigin) {
		if !dashboardFrameLoad(r) {
			http.Error(w, "Forbidden", http.StatusForbidden)
			return
		}
		w = &policyWriter{ResponseWriter: w, policy: "frame-ancestors " + a.dashboardOrigin()}
	}
	name = strings.ToLower(name)
	if name == "127.0.0.1" && programsPath(r.URL.Path) {
		a.servePrograms(w, r)
		return
	}
	if name == "127.0.0.1" && keptPath(r.URL.Path) {
		a.serveKept(w, r)
		return
	}
	if name == "localhost" || name == "127.0.0.1" || name == "::1" {
		if apiPath, ok := scriptAPIPath(r); ok {
			abs := filepath.Join(a.rt.home, filepath.FromSlash(apiPath))
			canon := canonicalPath(abs)
			if rec, ok := a.installedAppAtPath(abs); ok {
				if owner, err := a.ResolveDocument(abs); err == nil && owner.Kind == OwnerServed {
					rec = a.ensureAppAddress(rec)
					writeServedElsewhere(w, fileURL(siteHost(rec.Address, a.rt.port), owner.RelativePath))
					return
				}
				a.mu.Lock()
				live, _, open := a.lookupLocked(canon)
				a.mu.Unlock()
				if open && live != nil {
					a.dispatch(w, r, live, "")
					return
				}
				if a.trustedLive(canon) {
					if s, _, ok := a.routeAppSite(a.ensureAppAddress(rec), canonicalPath(rec.DocumentPath), session.ViaTrusted); ok {
						a.dispatch(w, r, s, "")
						return
					}
				}
				writeNoFolder(w)
				return
			}
			if owner, err := a.ResolveDocument(abs); err == nil && owner.Kind == OwnerServed {
				writeServedElsewhere(w, owner.URL())
				return
			}
			a.mu.Lock()
			live, _, open := a.lookupLocked(canon)
			a.mu.Unlock()
			if open && live != nil {
				a.dispatch(w, r, live, "")
				return
			}
			// A document with an origin of its own is served there, not by
			// the folder it happens to sit in, and only when already live or
			// covered by a live trusted folder.
			if a.trustedLive(canon) && a.ownOrigin(canon) {
				if s, _, ok := a.route(canon, session.ViaTrusted); ok {
					a.dispatch(w, r, s, "")
					return
				}
			}
			if s := a.siteServingPath(apiPath); s != nil && (!a.ownOrigin(canon) || s.key == canon) {
				a.dispatch(w, r, s, "")
				return
			}
			writeNoFolder(w)
			return
		}
		recoveryHeaders(w)
		w.Header().Set("Referrer-Policy", "no-referrer")
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.WriteHeader(http.StatusOK)
		w.Write(indexPage)
		return
	}
	if name == oldDashboardHost {
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("Referrer-Policy", "no-referrer")
		w.Header().Set("Location", "http://"+appcore.DashboardHost+":"+port+r.URL.RequestURI())
		w.WriteHeader(http.StatusFound)
		return
	}
	if name == appcore.DashboardHost {
		if target, ok := a.movedSiteTarget(r); ok {
			recoveryHeaders(w)
			w.Header().Set("Referrer-Policy", "strict-origin")
			w.Header().Set("Location", target)
			w.WriteHeader(http.StatusFound)
			return
		}
		if a.refuseMovedFirstSiteWrite(w, r) {
			return
		}
		if a.dashboard == nil {
			http.Error(w, "The workspace is unavailable", http.StatusServiceUnavailable)
			return
		}
		a.dashboard.ServeHTTP(w, r)
		return
	}
	if served, ok := strings.CutSuffix(name, "."+appcore.ServedParent); ok {
		a.serveServed(w, r, served)
		return
	}
	slug, ok := strings.CutSuffix(name, ".localhost")
	if !ok || !server.ValidSlug(slug) {
		http.Error(w, "Forbidden", http.StatusForbidden)
		return
	}
	if a.serveAppSlug(w, r, slug) {
		return
	}
	a.hostMu.RLock()
	s := a.bySlug[slug]
	a.hostMu.RUnlock()
	if s != nil && s.isAppSite() {
		if appID, ok := appIDFromSiteKey(s.key); ok {
			a.closeAppSite(appID)
		}
		a.serveRetired(w, r, slug)
		return
	}
	if s == nil {
		// An ad-hoc address with tokens kept at the last quit rebuilds its site here.
		if s = a.restoreKeptSlug(slug); s == nil {
			a.serveRetired(w, r, slug)
			return
		}
	}
	a.dispatch(w, r, s, slug)
}

func (a *app) serveConnect(w http.ResponseWriter, r *http.Request, name string) {
	if r.Context().Value(tunneledConnKey{}) != nil ||
		!strings.HasSuffix(strings.ToLower(name), ".localhost") ||
		a.rt.bound == nil || a.rt.bound.tunnel == nil {
		http.Error(w, "Forbidden", http.StatusForbidden)
		return
	}
	conn, buf, err := http.NewResponseController(w).Hijack()
	if err != nil {
		http.Error(w, "Bad Gateway", http.StatusBadGateway)
		return
	}
	_ = conn.SetDeadline(time.Time{})
	if _, err := conn.Write([]byte("HTTP/1.1 200 Connection Established\r\n\r\n")); err != nil {
		conn.Close()
		return
	}
	var rdr io.Reader = conn
	if buf != nil && buf.Reader.Buffered() > 0 {
		rdr = io.MultiReader(io.LimitReader(buf.Reader, int64(buf.Reader.Buffered())), conn)
	}
	if !a.rt.bound.tunnel.hand(&tunneledConn{Conn: conn, r: rdr}) {
		conn.Close()
	}
}

// dispatch hands r to a live site: it arms the site on its first request, ties the
// request's context to the site's so closing the site ends it, and rewrites Host to the
// site's own so its gate and same-origin checks see the hostname the site answers. slug is
// the hostname label the request named, used for the retired answer when the site closed
// between the lookup and the arm; empty when the request reached the site through the bare
// host, which then gets the no-folder answer instead.
func (a *app) dispatch(w http.ResponseWriter, r *http.Request, s *site, slug string) {
	if a.rt.afterLookup != nil {
		a.rt.afterLookup(s)
	}
	if !s.closed.Load() {
		s.armOnce.Do(s.arm)
	}
	if s.closed.Load() {
		// Closed between the lookup and the arm, or before it: the session manager refuses
		// the arm (ErrRevoked), and the retired answer is the only honest one.
		if slug == "" {
			writeNoFolder(w)
			return
		}
		a.serveRetired(w, r, slug)
		return
	}
	ctx, cancel := context.WithCancel(r.Context())
	defer cancel()
	stop := context.AfterFunc(s.ctx, cancel)
	defer stop()
	r = r.WithContext(ctx)
	r.Host = s.host
	if slug != "" && a.rt.mirror != nil && mirror.Owns(r.URL.Path) {
		name, _, _ := net.SplitHostPort(s.host)
		a.rt.mirror.Serve(w, r, name)
		return
	}
	if slug != "" && a.interceptSiteRequest(w, r, s) {
		return
	}
	s.srv.ServeHTTP(w, r)
}

// scriptAPIPath reports the home-relative file path of a data API request from a program
// rather than a browser: a /_/api/<path> request with neither Origin nor Sec-Fetch-Site,
// the classifier the wire uses. Only those reach a site through the bare host, so a
// script needs no folder hostname, and a browser page still cannot drive the data API of
// an origin it is not on.
func scriptAPIPath(r *http.Request) (string, bool) {
	if r.Header.Get("Origin") != "" || r.Header.Get("Sec-Fetch-Site") != "" {
		return "", false
	}
	if r.Method != http.MethodGet && r.Method != http.MethodPost {
		return "", false
	}
	rel, ok := strings.CutPrefix(r.URL.Path, "/_/api/")
	if !ok || strings.Trim(rel, "/") == "" {
		return "", false
	}
	return rel, true
}

// siteServingPath picks the live site that serves the home-relative path rel: the site
// keyed by the file itself (a file loose in home), else the live site with the longest
// anchor containing the file. It is lexical and takes only hostMu, like the rest of the
// router, so a stalled disk cannot block it.
func (a *app) siteServingPath(rel string) *site {
	abs := filepath.Join(a.rt.home, filepath.FromSlash(rel))
	if !session.EqualOrUnder(abs, a.rt.home) {
		return nil
	}
	a.hostMu.RLock()
	defer a.hostMu.RUnlock()
	var best *site
	for _, s := range a.bySlug {
		if s.closed.Load() {
			continue
		}
		if s.key == abs {
			return s
		}
		if s.ownSite() || !session.EqualOrUnder(abs, s.anchor) {
			continue
		}
		if best == nil || len(s.anchor) > len(best.anchor) {
			best = s
		}
	}
	return best
}

// writeNoFolder answers a bare-host data API request no live site serves.
func writeNoFolder(w http.ResponseWriter) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(http.StatusNotFound)
	w.Write([]byte(`{"error":"No open folder","message":"No folder Hyperclay Desktop is serving right now contains this file. Open the file in Hyperclay Desktop first, or send the request to its folder's address, which hyperclay wire where <file> prints."}` + "\n"))
}

// writeServedElsewhere answers a bare-host data API request for a file a served
// folder holds: the served host is that file's only writer, so the request has to
// go to the address the folder answers at.
func writeServedElsewhere(w http.ResponseWriter, address string) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(http.StatusNotFound)
	json.NewEncoder(w).Encode(map[string]string{
		"error":   "Served elsewhere",
		"message": "This file's folder is served at its own address. Send the request there.",
		"address": address,
	})
}

func recoveryHeaders(w http.ResponseWriter) {
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Frame-Options", "DENY")
	w.Header().Set("Content-Security-Policy", "frame-ancestors 'none'")
}

// serveRetired answers a well-formed slug with no live site. It serves no file and
// registers nothing; it either sends an eligible navigation to the site that owns the
// file now, or explains itself with a fixed page that never echoes the request. A slug
// on the retired list has no key and always gets the recovery page.
func (a *app) serveRetired(w http.ResponseWriter, r *http.Request, slug string) {
	recoveryHeaders(w)
	page := recoveryPage
	if key, known := a.rt.cfg.SiteKeyForSlug(slug); known {
		dead := a.retiredIsDead(key)
		if target, ok := a.recoveryTargetFor(key, r, dead); ok {
			w.Header().Set("Referrer-Policy", "strict-origin")
			w.Header().Set("Location", target)
			w.WriteHeader(http.StatusFound)
			return
		}
		if dead {
			page = deadFolderPage
		}
	}
	w.Header().Set("Referrer-Policy", "no-referrer")
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.WriteHeader(http.StatusNotFound)
	w.Write(page)
}

// retiredIsDead reports whether key is a trusted folder that is missing or whose identity
// pin no longer matches, which is startSites's dead-folder test applied at request time.
func (a *app) retiredIsDead(key string) bool {
	for _, tf := range a.rt.cfg.TrustedFolderList() {
		if tf.Path != key {
			continue
		}
		if info, err := os.Stat(tf.Path); err != nil || !info.IsDir() {
			return true
		}
		return !trust.IdentityOK(tf.Path, tf.Identity, a.rt.home)
	}
	return false
}

// publishLocked makes s live: appended to sites and visible to the router. Caller holds
// a.mu.
func (a *app) publishLocked(s *site) {
	a.sites = append(a.sites, s)
	a.hostMu.Lock()
	if a.bySlug == nil {
		a.bySlug = make(map[string]*site)
	}
	a.bySlug[s.slug] = s
	a.hostMu.Unlock()
}

var indexPage = []byte(`<!doctype html>
<html lang="en">
<head>
<meta charset="utf-8">
<meta name="viewport" content="width=device-width,initial-scale=1">
<title>Hyperclay Desktop</title>
<style>
  :root { color-scheme: light dark; }
  body { margin:0; min-height:100vh; display:flex; align-items:center; justify-content:center;
         font:15px/1.55 -apple-system,system-ui,Segoe UI,sans-serif; background:#f6f6f7; color:#1c1c1e; }
  @media (prefers-color-scheme: dark) { body { background:#141416; color:#f2f2f7; } }
  main { max-width:29rem; padding:2rem; }
  h1 { font-size:1.15rem; margin:0 0 .75rem; }
  p { margin:0 0 .75rem; }
</style>
</head>
<body>
<main>
  <h1>Hyperclay Desktop is running</h1>
  <p>Each folder you open has its own address ending in <code>.localhost</code>. Nothing is served at this one.</p>
  <p>To open a file, double-click it in Finder or your file manager, or use the Hyperclay Desktop menu.</p>
</main>
</body>
</html>
`)
