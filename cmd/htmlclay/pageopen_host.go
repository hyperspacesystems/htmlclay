package main

import (
	"log"
	"path/filepath"
	"sync"
	"time"

	"github.com/panphora/htmlclay/internal/browser"
	"github.com/panphora/htmlclay/internal/pageopen"
)

// A page may ask for five safe actions in ten seconds. Any page may ask with no
// question, so a hostile one must not open a hundred Finder windows.
const (
	openLimitCount  = 5
	openLimitWindow = 10 * time.Second
)

// openLimit counts each page's recent safe actions.
type openLimit struct {
	mu   sync.Mutex
	seen map[string][]time.Time
}

func (l *openLimit) allow(key string, now time.Time) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.seen == nil {
		l.seen = map[string][]time.Time{}
	}
	for k, times := range l.seen {
		kept := times[:0]
		for _, t := range times {
			if now.Sub(t) < openLimitWindow {
				kept = append(kept, t)
			}
		}
		if len(kept) == 0 {
			delete(l.seen, k)
		} else {
			l.seen[k] = kept
		}
	}
	if len(l.seen[key]) >= openLimitCount {
		return false
	}
	l.seen[key] = append(l.seen[key], now)
	return true
}

// openForPage is every server's OpenPath hook. The rules that need no disk
// answer the page; the rest runs after the reply and reaches only the log.
func (a *app) openForPage(pageFile, kind, raw string) string {
	k, err := pageopen.ParseKind(kind)
	if err != nil {
		return err.Error()
	}
	p, err := pageopen.Lexical(a.rt.home, filepath.Dir(pageFile), raw)
	if err == nil {
		err = pageopen.CheckKind(k, p)
	}
	if err != nil {
		return err.Error()
	}
	if !a.pageOpens.allow(pageFile, time.Now()) {
		return pageopen.ErrBusy.Error()
	}
	go func() {
		if err := a.openNow(k, p); err != nil {
			log.Printf("A page's %s of %s did nothing: %v", k, p, err)
		}
	}()
	return ""
}

// openNow checks the disk and does the action.
func (a *app) openNow(k pageopen.Kind, p string) error {
	real, err := pageopen.Real(a.rt.home, p, k, a.rt.configDir, a.rt.mirrorDir)
	if err != nil {
		return err
	}
	if a.rt.openPath != nil {
		return a.rt.openPath(string(k), real)
	}
	switch k {
	case pageopen.Reveal:
		return browser.Reveal(real)
	case pageopen.Folder:
		return browser.OpenFolder(real)
	}
	return browser.OpenDocument(real)
}
