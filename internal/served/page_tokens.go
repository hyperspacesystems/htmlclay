package served

import (
	"crypto/rand"
	"crypto/subtle"
	"encoding/hex"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/panphora/htmlclay/internal/session"
	"github.com/panphora/htmlclay/internal/wire"
)

// maxPrevNames is how many earlier names a token keeps. A tab keeps sending the
// address it was opened at, so a page renamed several times while open still
// saves.
const maxPrevNames = 8

// PageToken is one served page's save token as a restart or an update carries
// it.
type PageToken struct {
	// Rel is the page's slash-separated path under the folder.
	Rel   string
	Token string
	// Prev is the page's earlier names, newest first.
	Prev []string
	// Used is the UTC day (session.UnixDay) a request last carried the token.
	Used int64
}

// pageTokenStore mints and tracks one per-document save token per served page
// in a served folder (s.publicHost != ""). The token is injected into
// <html savetoken="..."> on top-level document loads only (never fetch(),
// iframes, Clay-Source reads, or data-API responses) and binds browser writes
// across every lane to the document it was served with.
type pageTokenStore struct {
	baseDir string
	mu      sync.Mutex
	byToken map[string]string   // token -> clean slash-separated root-relative path
	byRel   map[string]string   // canonicalRelKey(rel) -> token
	prevRel map[string][]string // token -> earlier clean rels, newest first (each admitted while its path is absent)
	used    map[string]int64    // token -> UTC day (session.UnixDay) a request last carried it
	// changed hears every change to what snapshot returns; removed is a token
	// that ended. It is called with mu held, so it must not block or take a lock.
	changed func(removed bool)
}

func newPageTokenStore(baseDir string) *pageTokenStore {
	return &pageTokenStore{
		baseDir: baseDir,
		byToken: make(map[string]string),
		byRel:   make(map[string]string),
		prevRel: make(map[string][]string),
		used:    make(map[string]int64),
	}
}

func (p *pageTokenStore) notify(removed bool) {
	if p.changed != nil {
		p.changed(removed)
	}
}

// touchLocked stamps today as token's last use, telling the change hook only
// when the day moves. Caller holds mu.
func (p *pageTokenStore) touchLocked(token string) {
	if today := session.UnixDay(time.Now()); p.used[token] != today {
		p.used[token] = today
		p.notify(false)
	}
}

// notePrevLocked records rel as an earlier name of token, newest first, keeping
// maxPrevNames and never the token's current name. Caller holds mu.
func (p *pageTokenStore) notePrevLocked(token, rel, current string) {
	if rel == "" || sameDocRel(p.baseDir, rel, current) {
		return
	}
	names := []string{rel}
	for _, prev := range p.prevRel[token] {
		if len(names) == maxPrevNames {
			break
		}
		if prev != rel && !sameDocRel(p.baseDir, prev, current) {
			names = append(names, prev)
		}
	}
	p.prevRel[token] = names
}

// dropLocked forgets token entirely. Caller holds mu.
func (p *pageTokenStore) dropLocked(token, rel string) {
	delete(p.byRel, canonicalRelKey(rel))
	delete(p.byToken, token)
	delete(p.prevRel, token)
	delete(p.used, token)
}

// isPageToken reports whether tok has the shape mint gives a token.
func isPageToken(tok string) bool {
	return len(tok) == 64 && strings.Trim(tok, "0123456789abcdef") == ""
}

func canonicalRelKey(rel string) string {
	clean := cleanLensRel(rel)
	if runtime.GOOS == "darwin" || runtime.GOOS == "windows" {
		return strings.ToLower(clean)
	}
	return clean
}

// sameDocRel reports whether two root-relative document paths name the same
// file inside baseDir, accounting for case-insensitive filesystems.
func sameDocRel(baseDir, a, b string) bool {
	ca := cleanLensRel(a)
	cb := cleanLensRel(b)
	if ca == "" || cb == "" {
		return false
	}
	if ca == cb {
		return true
	}
	if !strings.EqualFold(ca, cb) {
		return false
	}
	if baseDir != "" {
		p1 := filepath.Join(baseDir, filepath.FromSlash(ca))
		p2 := filepath.Join(baseDir, filepath.FromSlash(cb))
		if fi1, err1 := os.Stat(p1); err1 == nil {
			if fi2, err2 := os.Stat(p2); err2 == nil {
				return os.SameFile(fi1, fi2)
			}
		}
	}
	return runtime.GOOS == "darwin" || runtime.GOOS == "windows"
}

func (p *pageTokenStore) mint(rel string) string {
	if strings.Contains(rel, `\`) || hasDotDotSegment(rel) {
		return ""
	}
	clean := cleanLensRel(rel)
	if clean == "" {
		return ""
	}
	key := canonicalRelKey(clean)
	p.mu.Lock()
	defer p.mu.Unlock()
	if tok, ok := p.byRel[key]; ok {
		return tok
	}
	var raw [32]byte
	if _, err := rand.Read(raw[:]); err != nil {
		return ""
	}
	tok := hex.EncodeToString(raw[:])
	p.byToken[tok] = clean
	p.byRel[key] = tok
	p.touchLocked(tok)
	return tok
}

func (p *pageTokenStore) lookup(token string) (string, bool) {
	if token == "" {
		return "", false
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	rel, ok := p.byToken[token]
	if ok {
		p.touchLocked(token)
	}
	return rel, ok
}

func (p *pageTokenStore) matches(token, targetRel string) bool {
	bound, ok := p.lookup(token)
	if !ok {
		return false
	}
	return sameDocRel(p.baseDir, bound, targetRel)
}

// matchesPrev reports whether targetRel names one of token's earlier paths and
// no new file exists at that old path, so an open window that still sends the
// address it was opened at keeps saving after renames, without reopening an
// old path once a replacement file exists there.
func (p *pageTokenStore) matchesPrev(token, targetRel string) bool {
	if token == "" || targetRel == "" || p.baseDir == "" {
		return false
	}
	p.mu.Lock()
	prevs := append([]string(nil), p.prevRel[token]...)
	p.mu.Unlock()
	for _, prev := range prevs {
		if !sameDocRel(p.baseDir, prev, targetRel) {
			continue
		}
		_, err := os.Stat(filepath.Join(p.baseDir, filepath.FromSlash(prev)))
		return os.IsNotExist(err)
	}
	return false
}

// move rebinds any minted token(s) under from to to after a rename or move, so
// an open tab keeps saving to the moved file and cannot write to a new file
// later created at the old path.
func (p *pageTokenStore) move(from, to string, isDir bool) {
	cleanFrom := cleanLensRel(from)
	cleanTo := cleanLensRel(to)
	if cleanFrom == "" || cleanTo == "" {
		return
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	moved := false
	if !isDir {
		for tok, rel := range p.byToken {
			if sameDocRel(p.baseDir, rel, cleanFrom) {
				delete(p.byRel, canonicalRelKey(rel))
				p.byToken[tok] = cleanTo
				p.byRel[canonicalRelKey(cleanTo)] = tok
				p.notePrevLocked(tok, rel, cleanTo)
				moved = true
			}
		}
	} else {
		prefix := cleanFrom + "/"
		foldPrefix := strings.ToLower(prefix)
		for tok, rel := range p.byToken {
			matched := strings.HasPrefix(rel, prefix)
			if !matched && (runtime.GOOS == "darwin" || runtime.GOOS == "windows") {
				matched = strings.HasPrefix(strings.ToLower(rel), foldPrefix)
			}
			if matched {
				newRel := cleanTo + "/" + rel[len(prefix):]
				delete(p.byRel, canonicalRelKey(rel))
				p.byToken[tok] = newRel
				p.byRel[canonicalRelKey(newRel)] = tok
				p.notePrevLocked(tok, rel, newRel)
				moved = true
			}
		}
	}
	if moved {
		p.notify(false)
	}
}

// retire removes minted token(s) for a trashed or removed file/directory so a
// later file created at the same path cannot inherit an old tab's token.
func (p *pageTokenStore) retire(name string, isDir bool) {
	clean := cleanLensRel(name)
	if clean == "" {
		return
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	retired := false
	if !isDir {
		for tok, rel := range p.byToken {
			if sameDocRel(p.baseDir, rel, clean) {
				p.dropLocked(tok, rel)
				retired = true
			}
		}
	} else {
		prefix := clean + "/"
		foldPrefix := strings.ToLower(prefix)
		for tok, rel := range p.byToken {
			matched := strings.HasPrefix(rel, prefix)
			if !matched && (runtime.GOOS == "darwin" || runtime.GOOS == "windows") {
				matched = strings.HasPrefix(strings.ToLower(rel), foldPrefix)
			}
			if matched {
				p.dropLocked(tok, rel)
				retired = true
			}
		}
	}
	if retired {
		p.notify(true)
	}
}

// peek returns the minted token for rel, if any, without retiring it.
func (p *pageTokenStore) peek(rel string) string {
	clean := cleanLensRel(rel)
	if clean == "" {
		return ""
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	for tok, cur := range p.byToken {
		if sameDocRel(p.baseDir, cur, clean) {
			return tok
		}
	}
	return ""
}

// take removes and returns the minted token for rel, if any.
func (p *pageTokenStore) take(rel string) string {
	clean := cleanLensRel(rel)
	if clean == "" {
		return ""
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	for tok, cur := range p.byToken {
		if sameDocRel(p.baseDir, cur, clean) {
			p.dropLocked(tok, cur)
			p.notify(true)
			return tok
		}
	}
	return ""
}

// adopt binds an existing token to rel (used when an installed app moves from
// one served folder to another while keeping its permanent word address).
func (p *pageTokenStore) adopt(token, rel, prev string) {
	cleanTo := cleanLensRel(rel)
	if token == "" || cleanTo == "" {
		return
	}
	key := canonicalRelKey(cleanTo)
	p.mu.Lock()
	defer p.mu.Unlock()
	replaced := false
	if existing, ok := p.byRel[key]; ok && existing != token {
		p.dropLocked(existing, cleanTo)
		replaced = true
	}
	p.byToken[token] = cleanTo
	p.byRel[key] = token
	p.notePrevLocked(token, cleanLensRel(prev), cleanTo)
	p.used[token] = session.UnixDay(time.Now())
	p.notify(replaced)
}

// snapshot is every page's token, by path, for the record that carries them
// across a restart or an update.
func (p *pageTokenStore) snapshot() []PageToken {
	p.mu.Lock()
	defer p.mu.Unlock()
	pages := make([]PageToken, 0, len(p.byToken))
	for tok, rel := range p.byToken {
		pages = append(pages, PageToken{Rel: rel, Token: tok, Prev: append([]string(nil), p.prevRel[tok]...), Used: p.used[tok]})
	}
	sort.Slice(pages, func(i, j int) bool { return pages[i].Rel < pages[j].Rel })
	return pages
}

// restore binds kept tokens back to their pages after a restart or an update,
// and answers how many came back. A page whose file is gone, or whose path or
// token is already bound, is skipped, so a later file at a deleted page's path
// never inherits the old tab's token.
func (p *pageTokenStore) restore(pages []PageToken) int {
	if p.baseDir == "" {
		return 0
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	n := 0
	for _, page := range pages {
		clean := cleanLensRel(page.Rel)
		if !isPageToken(page.Token) || clean == "" || clean != page.Rel || hasDotDotSegment(page.Rel) {
			continue
		}
		if info, err := os.Stat(filepath.Join(p.baseDir, filepath.FromSlash(clean))); err != nil || !info.Mode().IsRegular() {
			continue
		}
		key := canonicalRelKey(clean)
		if _, taken := p.byRel[key]; taken {
			continue
		}
		if _, taken := p.byToken[page.Token]; taken {
			continue
		}
		p.byToken[page.Token] = clean
		p.byRel[key] = page.Token
		p.used[page.Token] = page.Used
		for i := len(page.Prev) - 1; i >= 0; i-- {
			if prev := cleanLensRel(page.Prev[i]); prev == page.Prev[i] && !hasDotDotSegment(prev) {
				p.notePrevLocked(page.Token, prev, clean)
			}
		}
		n++
	}
	if n > 0 {
		p.notify(false)
	}
	return n
}

func (s *rootServer) tokenStore() *pageTokenStore {
	if s.tokens == nil {
		s.tokens = newPageTokenStore(s.baseDir)
	}
	return s.tokens
}

func (s *rootServer) tokenFor(rel string) string {
	return s.tokenStore().mint(rel)
}

func (s *rootServer) lookupToken(tok string) (string, bool) {
	if s.tokens == nil {
		return "", false
	}
	return s.tokens.lookup(tok)
}

func (s *rootServer) tokenMatchesRel(tok, targetRel string) bool {
	if s.tokens == nil {
		return false
	}
	return s.tokens.matches(tok, targetRel)
}

func (s *rootServer) tokenMatchesPrevRel(tok, targetRel string) bool {
	if s.tokens == nil {
		return false
	}
	return s.tokens.matchesPrev(tok, targetRel)
}

// namesTokenPage reports whether rel names the page tok is bound to (boundRel),
// or a name that page had before it was renamed: a browser tab open across the
// rename keeps sending its old address.
func (s *rootServer) namesTokenPage(tok, boundRel, rel string) bool {
	return sameDocRel(s.baseDir, boundRel, rel) || s.tokenMatchesPrevRel(tok, rel)
}

// fromService reports whether r carries the attached JS service's own bearer
// secret (service/shell.cjs goFetch for dashboard source saves and restores).
// Never honoured on an app's word-address alias host.
func (s *rootServer) fromService(r *http.Request) bool {
	if aliasHost(r) != "" {
		return false
	}
	svc := s.service.active()
	if svc == nil {
		return false
	}
	secret := svc.currentPeer().Secret
	if secret == "" {
		return false
	}
	auth := r.Header.Get("Authorization")
	if !strings.HasPrefix(auth, controlScheme) {
		return false
	}
	return subtle.ConstantTimeCompare([]byte(auth[len(controlScheme):]), []byte(secret)) == 1
}

// hasDotDotSegment reports whether href's URL path contains a ".." segment
// (raw or percent-decoded), before any SPA truncation or dot-segment collapse.
func hasDotDotSegment(href string) bool {
	p := href
	if u, err := url.Parse(href); err == nil {
		if u.RawPath != "" {
			p = u.RawPath
		} else {
			p = u.Path
		}
	}
	if decoded, err := url.PathUnescape(p); err == nil {
		p = decoded
	}
	for _, seg := range strings.Split(p, "/") {
		if seg == ".." {
			return true
		}
	}
	return false
}

// singleSegmentTail extracts one non-empty path segment immediately after
// prefix (such as "/save/<token>" or "/meta/<token>"). A token is hex and never
// holds a dot, so a tail that names a file ("/save/list.html") keeps the route
// it had before tokens.
func singleSegmentTail(urlPath, prefix string) (string, bool) {
	if !strings.HasPrefix(urlPath, prefix) {
		return "", false
	}
	tail := strings.TrimSuffix(urlPath[len(prefix):], "/")
	if tail == "" || strings.ContainsAny(tail, "/.") {
		return "", false
	}
	return tail, true
}

// requestToken extracts the save token from pathToken and/or Save-Token. When
// both are sent they must match.
func requestToken(r *http.Request, pathToken string) (string, bool) {
	pathToken = strings.TrimSpace(pathToken)
	headerToken := strings.TrimSpace(r.Header.Get(wire.TokenHeader))
	if pathToken != "" && headerToken != "" {
		if subtle.ConstantTimeCompare([]byte(pathToken), []byte(headerToken)) != 1 {
			return "", false
		}
		return pathToken, true
	}
	if pathToken != "" {
		return pathToken, true
	}
	return headerToken, true
}

// authorizePageTarget enforces C6.2 on served folders (s.publicHost != ""):
// a browser write must carry the save token served with the target document,
// and any Document-URL/href supplied with the request must point to this origin
// and resolve to that same document.
//
// Returns the resolved document name and true when admitted. On the trial host
// (s.publicHost == "") or for the dashboard service (fromService), it passes
// through using targetRel / href without requiring a page token.
func (s *rootServer) authorizePageTarget(r *http.Request, pathToken, targetRel, href string) (string, bool) {
	if s.publicHost == "" || s.fromService(r) {
		if targetRel != "" {
			return targetRel, true
		}
		if href != "" {
			return resolveResourceFromHref(href), true
		}
		return "", true
	}
	tok, ok := requestToken(r, pathToken)
	if !ok || tok == "" {
		return "", false
	}
	boundRel, ok := s.lookupToken(tok)
	if !ok {
		return "", false
	}
	var checkHrefs []string
	for _, cand := range []string{href, r.Header.Get("Document-URL"), r.Header.Get("Page-URL")} {
		cand = strings.TrimSpace(cand)
		if cand == "" {
			continue
		}
		seen := false
		for _, prev := range checkHrefs {
			if prev == cand {
				seen = true
				break
			}
		}
		if !seen {
			checkHrefs = append(checkHrefs, cand)
		}
	}
	for _, cand := range checkHrefs {
		if !hrefIsThisOrigin(r, cand) || strings.Contains(cand, `\`) || hasDotDotSegment(cand) {
			return "", false
		}
		if !s.namesTokenPage(tok, boundRel, resolveResourceFromHref(cand)) {
			return "", false
		}
	}
	if targetRel != "" {
		if !sameDocRel(s.baseDir, boundRel, targetRel) {
			return "", false
		}
		return targetRel, true
	}
	return boundRel, true
}

// authorizeAPIWrite enforces C6.2 on data-API and ?data= POSTs from browser
// pages (admittedAsPage(r) == true) on served folders (s.publicHost != ""):
// a page must carry the target document's Save-Token header. Program writes
// (neither Origin nor Sec-Fetch-Site) pass through untouched.
func (s *rootServer) authorizeAPIWrite(w http.ResponseWriter, r *http.Request, name string) bool {
	if s.publicHost == "" || !admittedAsPage(r) {
		return true
	}
	if _, ok := s.authorizePageTarget(r, "", name, ""); !ok {
		_ = apiAnswer(w, r, http.StatusForbidden, orderedObject{
			{Key: "error", Value: "Save-Token required"},
			{Key: "message", Value: "A page writes JSON only with the target file's Save-Token header."},
		})
		return false
	}
	return true
}
