package main

import (
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"net/http"
	"strings"
	"sync"
	"time"
)

// The Programs page is gone: programs are retired, so /programs answers with a
// redirect to Settings, where Folders, AI Editing and Apps hold what is left.
// The auth session helpers here are shared with the Recovered changes page,
// which still opens through a one-time link.
const (
	programsCookie      = "htmlclay_programs"
	programsTicketTTL   = time.Minute
	programsTicketMax   = 8
	programsSessionIdle = 30 * time.Minute
	programsSessionMax  = 12 * time.Hour
	programsSessionCap  = 4
	keptFormLimit       = 4096
)

const programsPathPrefix = "/programs"

type programsAuth struct {
	mu       sync.Mutex
	tickets  map[string]time.Time
	sessions map[string]*programsSession
}

type programsSession struct {
	csrf    string
	created time.Time
	seen    time.Time
}

func randomHex() (string, error) {
	var raw [32]byte
	if _, err := rand.Read(raw[:]); err != nil {
		return "", err
	}
	return hex.EncodeToString(raw[:]), nil
}

func (p *programsAuth) mintTicket(now time.Time) (string, error) {
	ticket, err := randomHex()
	if err != nil {
		return "", err
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.tickets == nil {
		p.tickets = make(map[string]time.Time)
	}
	for t, expires := range p.tickets {
		if !now.Before(expires) {
			delete(p.tickets, t)
		}
	}
	if len(p.tickets) >= programsTicketMax {
		return "", fmt.Errorf("too many page links are waiting to be opened")
	}
	p.tickets[ticket] = now.Add(programsTicketTTL)
	return ticket, nil
}

// redeem burns ticket and, when it was live, starts a session.
func (p *programsAuth) redeem(ticket string, now time.Time) (string, bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	expires, ok := p.tickets[ticket]
	delete(p.tickets, ticket)
	if !ok || !now.Before(expires) {
		return "", false
	}
	sid, err := randomHex()
	if err != nil {
		return "", false
	}
	csrf, err := randomHex()
	if err != nil {
		return "", false
	}
	if p.sessions == nil {
		p.sessions = make(map[string]*programsSession)
	}
	p.pruneLocked(now)
	for len(p.sessions) >= programsSessionCap {
		oldest, at := "", now
		for id, s := range p.sessions {
			if s.seen.Before(at) || oldest == "" {
				oldest, at = id, s.seen
			}
		}
		delete(p.sessions, oldest)
	}
	p.sessions[sid] = &programsSession{csrf: csrf, created: now, seen: now}
	return sid, true
}

func (p *programsAuth) pruneLocked(now time.Time) {
	for id, s := range p.sessions {
		if now.Sub(s.seen) > programsSessionIdle || now.Sub(s.created) > programsSessionMax {
			delete(p.sessions, id)
		}
	}
}

// session returns the CSRF token of the request's live session.
func (p *programsAuth) session(r *http.Request, cookie string, now time.Time) (string, bool) {
	ck, err := r.Cookie(cookie)
	if err != nil || ck.Value == "" {
		return "", false
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	p.pruneLocked(now)
	s, ok := p.sessions[ck.Value]
	if !ok {
		return "", false
	}
	s.seen = now
	return s.csrf, true
}

func programsHeaders(w http.ResponseWriter, nonce string) {
	h := w.Header()
	h.Set("Content-Security-Policy", "default-src 'none'; style-src 'nonce-"+nonce+"'; form-action 'self'; frame-ancestors 'none'; base-uri 'none'")
	h.Set("X-Frame-Options", "DENY")
	h.Set("X-Content-Type-Options", "nosniff")
	h.Set("Cache-Control", "no-store")
	// same-origin, not no-referrer: under no-referrer a browser sends a form
	// POST with Origin: null, which the action check refuses.
	h.Set("Referrer-Policy", "same-origin")
	h.Set("Cross-Origin-Opener-Policy", "same-origin")
	h.Set("Cross-Origin-Resource-Policy", "same-origin")
}

// servePrograms sends every /programs path on the bare 127.0.0.1 host to
// Settings: programs are retired, so there is no page left to answer.
func (a *app) servePrograms(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		w.Header().Set("Allow", "GET, HEAD")
		http.Error(w, "Method Not Allowed", http.StatusMethodNotAllowed)
		return
	}
	target := fmt.Sprintf("http://htmlclay.localhost:%d/settings", a.rt.port)
	if a.dashboard != nil {
		target = a.dashboard.Origin() + "/settings"
	}
	w.Header().Set("Cache-Control", "no-store")
	http.Redirect(w, r, target, http.StatusFound)
}

// programsPath reports whether path is under /programs, which the bare
// 127.0.0.1 host sends on to Settings.
func programsPath(path string) bool {
	return path == programsPathPrefix || strings.HasPrefix(path, programsPathPrefix+"/")
}
