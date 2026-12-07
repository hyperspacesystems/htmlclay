package main

import (
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"time"

	"github.com/panphora/htmlclay/internal/browser"
	"github.com/panphora/htmlclay/internal/pageopen"
)

// openRule is one limit: at most count actions within window.
type openRule struct {
	count  int
	window time.Duration
}

// Any page may ask with no question, so a hostile one must not open a hundred
// Finder windows. Each page gets five actions in ten seconds and thirty in ten
// minutes; all pages together get fifteen in ten seconds and sixty in ten
// minutes, so pages sharing a folder's address cannot add up their allowances.
var (
	openPageRule     = openRule{count: 5, window: 10 * time.Second}
	openPageLongRule = openRule{count: 30, window: 10 * time.Minute}
	openAllRule      = openRule{count: 15, window: 10 * time.Second}
	openAllLongRule  = openRule{count: 60, window: 10 * time.Minute}
)

// openAllKey counts every page's actions together; no page file is "".
const openAllKey = ""

// openRepeatGap is how close a repeat of the same request counts as one: a
// double-click on a page's list.
const openRepeatGap = 2 * time.Second

// openLimit counts recent safe actions, per page file and across all pages, and
// remembers the last few requests so a double-click counts once.
type openLimit struct {
	mu     sync.Mutex
	seen   map[string][]time.Time
	recent map[string]time.Time
}

// allow takes one action for the page file key unless a limit is reached.
func (l *openLimit) allow(key string, now time.Time) bool { return l.take(key, now) == nil }

// take is allow with the reason: ErrBusy for a ten-second limit, ErrBusyLong
// for a ten-minute one.
func (l *openLimit) take(key string, now time.Time) error {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.seen == nil {
		l.seen = map[string][]time.Time{}
	}
	for k, times := range l.seen {
		kept := times[:0]
		for _, t := range times {
			if now.Sub(t) < openPageLongRule.window {
				kept = append(kept, t)
			}
		}
		if len(kept) == 0 {
			delete(l.seen, k)
		} else {
			l.seen[k] = kept
		}
	}
	within := func(k string, r openRule) bool {
		n := 0
		for _, t := range l.seen[k] {
			if now.Sub(t) < r.window {
				n++
			}
		}
		return n < r.count
	}
	if !within(key, openPageRule) || !within(openAllKey, openAllRule) {
		return pageopen.ErrBusy
	}
	if !within(key, openPageLongRule) || !within(openAllKey, openAllLongRule) {
		return pageopen.ErrBusyLong
	}
	l.seen[key] = append(l.seen[key], now)
	l.seen[openAllKey] = append(l.seen[openAllKey], now)
	return nil
}

// repeated reports whether the same request came within openRepeatGap, and
// remembers this one.
func (l *openLimit) repeated(request string, now time.Time) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.recent == nil {
		l.recent = map[string]time.Time{}
	}
	for r, t := range l.recent {
		if now.Sub(t) >= openRepeatGap {
			delete(l.recent, r)
		}
	}
	_, seen := l.recent[request]
	l.recent[request] = now
	return seen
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
	now := time.Now()
	if a.pageOpens.repeated(pageFile+"\x00"+string(k)+"\x00"+p, now) {
		return ""
	}
	if err := a.pageOpens.take(pageFile, now); err != nil {
		return err.Error()
	}
	go func() {
		if err := a.openNow(k, p); err != nil {
			a.rt.logger.Printf("A page's %s of %q did nothing: %q", k, p, err.Error())
		}
	}()
	return ""
}

// revealSplitsCommas is true where the file manager call splits its argument at
// commas (explorer /select, on Windows): a reveal of a path holding one opens
// its folder instead.
var revealSplitsCommas = runtime.GOOS == "windows"

// openNow checks the disk and does the action.
func (a *app) openNow(k pageopen.Kind, p string) error {
	deny := []string{a.rt.configDir, a.rt.mirrorDir}
	if cache, err := offlineCopiesDir(); err == nil {
		deny = append(deny, filepath.Dir(cache))
	}
	real, err := pageopen.Real(a.rt.home, p, k, deny...)
	if err != nil {
		return err
	}
	if k == pageopen.Reveal && revealSplitsCommas && strings.Contains(real, ",") {
		k = pageopen.Folder
		if real, err = pageopen.Real(a.rt.home, filepath.Dir(real), k, deny...); err != nil {
			return err
		}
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
