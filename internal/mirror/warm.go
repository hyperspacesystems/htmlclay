package mirror

import (
	"bytes"
	"context"
	"errors"
	"io"
	"io/fs"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"golang.org/x/net/html"
)

const (
	maxWarmRetries = 3
	warmEvery      = 5 * time.Minute
	warmFresh      = 24 * time.Hour
	maxWarmFiles   = 50000
	maxWarmWalk    = 200000
	maxWarmParse   = 10 << 20
	// a whole video can take long; the fetcher gives up after 30 s with no bytes
	warmFetchWait = 6 * time.Hour
)

// Warmer copies the static files that HTML files load, so they open offline: every HTML
// file in the person's folders before any of them is opened, and every file the person
// opened wherever it lives. It polls what it is given, and for each HTML file that is
// new or changed since the last pass it fetches the absolute http and https addresses
// on its static tags into the shared index, following each stylesheet's references.
// Runtime loads (fetch, dynamic import) stay for the first open to fill.
type Warmer struct {
	Fetch   *Fetcher
	Folders func() []string
	// Files lists HTML files the person opened. Each is warmed wherever it lives, and
	// with its images even when the policy fetches none ahead of time: the person
	// already loaded them once. An image some index holds is never fetched again, so
	// a mail's tracking pixel does not hear about the file again.
	Files func() []string
	Off   func() bool
	Hints Hints
	// Skip reports a file whose references the host must not fetch: a page
	// under a network limit writes its own references, so warming them would
	// fetch for it what its limit refuses.
	Skip func(path string) bool
	// Stands says where the list that is kept of a folder stands, empty when none is. A folder whose list did not move
	// since the last pass is not walked.
	Stands func(folder string) string

	mu    sync.Mutex
	seen  map[string]fileStamp
	stood map[string]string
	// pages is what each page named when it was last read, also in earlier runs (pages.go). Only Pass uses it.
	pages *pageList
	// retries counts passes in a row a file failed; it stops being retried after
	// maxWarmRetries until it changes.
	retries map[string]int
}

type fileStamp struct {
	size  int64
	mtime int64
}

// Run polls until ctx ends: once at once, then every five minutes.
func (w *Warmer) Run(ctx context.Context) {
	t := time.NewTimer(0)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
		w.Pass(ctx)
		t.Reset(warmEvery)
	}
}

// Reset forgets which files were warmed, so the next pass copies every file's references
// again. Clear and switching back on call it: the copies those files had are gone.
func (w *Warmer) Reset() {
	w.mu.Lock()
	w.seen = nil
	w.stood = nil
	w.retries = nil
	w.pages = nil
	os.Remove(w.Fetch.Store.pagesPath())
	w.mu.Unlock()
}

// Pass scans every folder once and warms the HTML files that are new or changed.
func (w *Warmer) Pass(ctx context.Context) {
	if w.Off != nil && w.Off() {
		return
	}
	w.mu.Lock()
	if w.seen == nil {
		w.seen = map[string]fileStamp{}
	}
	last, stood := w.seen, w.stood
	policy := w.Fetch.Store.Policy()
	if w.pages == nil || !w.pages.reads(policy) {
		w.pages = loadPages(w.Fetch.Store.pagesPath(), policy)
	}
	pages := w.pages
	w.mu.Unlock()
	now := map[string]fileStamp{}
	stands := map[string]string{}
	var changed []string
	note := func(path string, info fs.FileInfo) {
		if _, dup := now[path]; dup {
			return
		}
		stamp := fileStamp{info.Size(), info.ModTime().UnixNano()}
		now[path] = stamp
		old, had := last[path]
		if !had || old != stamp {
			changed = append(changed, path)
		}
	}
	opened := map[string]bool{}
	if w.Files != nil {
		for _, path := range w.Files() {
			if !warmable(filepath.Base(path)) {
				continue
			}
			info, err := os.Stat(path)
			if err != nil || !info.Mode().IsRegular() {
				continue
			}
			opened[path] = true
			note(path, info)
		}
	}
	for _, root := range w.Folders() {
		if w.Stands != nil {
			stands[root] = w.Stands(root)
		}
		if stands[root] != "" && stands[root] == stood[root] {
			for path, stamp := range last {
				if _, dup := now[path]; !dup && strings.HasPrefix(path, root+string(filepath.Separator)) {
					now[path] = stamp
				}
			}
			continue
		}
		// Each folder gets its own budget, so one huge trusted folder cannot keep the
		// folders after it from being warmed.
		count, walked := 0, 0
		filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
			if err != nil || ctx.Err() != nil {
				if d != nil && d.IsDir() && path != root {
					return fs.SkipDir
				}
				return nil
			}
			if walked++; walked > maxWarmWalk {
				return fs.SkipAll
			}
			name := d.Name()
			if path != root && skippedWhileWarming(name) {
				if d.IsDir() {
					return fs.SkipDir
				}
				return nil
			}
			if d.IsDir() || !warmable(name) {
				return nil
			}
			if count++; count > maxWarmFiles {
				return fs.SkipAll
			}
			// A link's own size and time say nothing about the page it leads to.
			info, err := os.Stat(path)
			if err != nil || !info.Mode().IsRegular() {
				return nil
			}
			note(path, info)
			return nil
		})
	}
	w.mu.Lock()
	if w.pages != pages {
		// The copies were cleared during the walk: the next pass takes every file.
		w.mu.Unlock()
		return
	}
	first := len(w.seen) == 0
	w.seen, w.stood = now, stands
	w.mu.Unlock()
	if ctx.Err() == nil {
		pages.keepOnly(now)
	}
	defer w.savePages(pages)
	// A file whose references could not all be fetched (no network yet at login, a
	// server error), or that this pass never reached, is forgotten so the next pass
	// tries it again.
	for i, path := range changed {
		if ctx.Err() != nil || (w.Off != nil && w.Off()) {
			w.forget(changed[i:])
			return
		}
		if w.warmFile(ctx, path, now[path], pages, !first, opened[path]) {
			w.mu.Lock()
			delete(w.retries, path)
			w.mu.Unlock()
			continue
		}
		w.mu.Lock()
		if w.retries == nil {
			w.retries = map[string]int{}
		}
		w.retries[path]++
		again := w.retries[path] <= maxWarmRetries
		w.mu.Unlock()
		if again {
			w.forget([]string{path})
		}
	}
}

func (w *Warmer) forget(paths []string) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.stood = nil
	for _, p := range paths {
		delete(w.seen, p)
	}
}

// skippedWhileWarming names folders and files the warmer never walks into: hidden ones,
// package and build folders, and the system's own application data, which a trusted
// home folder would otherwise walk every pass.
func skippedWhileWarming(name string) bool {
	if strings.HasPrefix(name, ".") {
		return true
	}
	switch name {
	case "node_modules", "sites-versions", "tailwindcss", "Library", "AppData":
		return true
	}
	return false
}

func warmable(name string) bool {
	switch strings.ToLower(filepath.Ext(name)) {
	case ".html", ".htm", ".htmlclay":
		return true
	}
	return false
}

// warmFile fetches the static references of the HTML file at path. A file that changed
// since the last pass revalidates every reference; a file seen for the first time this
// run fetches only references the shared index lacks or got more than a day ago, so a
// restart does not refetch everything. A file the person opened also gets the images
// no index holds yet, when the policy keeps images but fetches none ahead of time.
// A file that is as it was when it was last read, also in an earlier run, is not read
// again: what it named then is looked up.
func (w *Warmer) warmFile(ctx context.Context, path string, stamp fileStamp, pages *pageList, changed, opened bool) bool {
	if w.Skip != nil && w.Skip(path) {
		return true
	}
	p := w.Fetch.Store.Policy()
	refs, known := pages.refs(path, stamp)
	pictures := opened && p.Images && !p.WarmImages
	if known && !pictures && pages.reads(p) {
		return w.fetchReferences(ctx, refs, p, changed)
	}
	// Only regular files: a FIFO or a link to a device named .html would block or never
	// end.
	info, err := os.Stat(path)
	if err != nil || !info.Mode().IsRegular() || info.Size() > maxWarmParse {
		return true
	}
	f, err := os.Open(path)
	if err != nil {
		return true
	}
	data, err := io.ReadAll(io.LimitReader(f, maxWarmParse+1))
	f.Close()
	if err != nil || int64(len(data)) > maxWarmParse {
		return true
	}
	refs = staticReferences(data, p.WarmImages, p.Video, p.Audio)
	if pages.reads(p) {
		pages.note(path, stamp, refs)
	}
	ok := w.fetchReferences(ctx, refs, p, changed)
	if !pictures {
		return ok
	}
	var images []string
	for _, ref := range staticReferences(data, true, p.Video, p.Audio) {
		if !slices.Contains(refs, ref) && !w.Fetch.Store.HeldByAny(ref) {
			images = append(images, ref)
		}
	}
	return w.fetchReferences(ctx, images, p, true) && ok
}

// fetchReferences copies refs: every one of them for a file that changed, and otherwise
// those the shared index lacks or got more than a day ago. It is false when one could
// not be fetched, or the policy is another one by now.
func (w *Warmer) fetchReferences(ctx context.Context, refs []string, p Policy, changed bool) bool {
	ok := true
	fetch := func(ref string) {
		fctx, cancel := context.WithTimeout(ctx, warmFetchWait)
		defer cancel()
		var status *StatusError
		if err := w.Fetch.Fetch(fctx, Shared, ref, w.Hints, "warm"); err != nil && !errors.As(err, &status) && !errors.Is(err, ErrTooBig) && !errors.Is(err, ErrNotKept) && !errors.Is(err, errOff) {
			ok = false
		}
	}
	for _, ref := range refs {
		if w.Fetch.Store.Policy() != p {
			return false
		}
		if !changed {
			if e, ok := w.Fetch.Store.Lookup(Shared, ref); ok && time.Since(e.StoredAt) < warmFresh {
				continue
			}
		}
		fetch(ref)
	}
	return ok
}

// StaticReferences lists the absolute http and https addresses an HTML document loads
// from its static tags: scripts, stylesheets, icons, preloads, images, picture sources
// inside <picture>, and video posters. It leaves out relative addresses (the document's own folder),
// credentialed loads (crossorigin="use-credentials") and clayjs.com, which Hyperclay Desktop
// bundles.
func StaticReferences(doc []byte) []string { return staticReferences(doc, true, true, true) }

// staticReferences lists what StaticReferences does, leaving out images (img, picture
// sources, video posters, image preloads) unless images is true, and video or audio
// elements, sources and preloads unless video or audio is true.
func staticReferences(doc []byte, images, video, audio bool) []string {
	z := html.NewTokenizer(bytes.NewReader(doc))
	var out []string
	seen := map[string]bool{}
	add := func(raw string) {
		raw = strings.TrimSpace(raw)
		if strings.HasPrefix(raw, "//") {
			raw = "https:" + raw
		}
		u, err := url.Parse(raw)
		if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
			return
		}
		host := strings.ToLower(u.Hostname())
		if host == "clayjs.com" || strings.HasSuffix(host, ".clayjs.com") {
			return
		}
		key, err := NormalizeURL(u.String())
		if err != nil || seen[key] {
			return
		}
		seen[key] = true
		out = append(out, key)
	}
	addSrcset := func(v string) {
		for _, u := range srcsetURLs(v) {
			add(u)
		}
	}
	inPicture, inVideo, inAudio := 0, 0, 0
	for {
		tt := z.Next()
		if tt == html.ErrorToken {
			return out
		}
		if tt == html.EndTagToken {
			name, _ := z.TagName()
			switch string(name) {
			case "picture":
				if inPicture > 0 {
					inPicture--
				}
			case "video":
				if inVideo > 0 {
					inVideo--
				}
			case "audio":
				if inAudio > 0 {
					inAudio--
				}
			}
			continue
		}
		if tt != html.StartTagToken && tt != html.SelfClosingTagToken {
			continue
		}
		name, hasAttr := z.TagName()
		if tt == html.StartTagToken {
			switch string(name) {
			case "picture":
				inPicture++
			case "video":
				inVideo++
			case "audio":
				inAudio++
			}
		}
		if !hasAttr {
			continue
		}
		attrs := map[string]string{}
		for {
			k, v, more := z.TagAttr()
			attrs[string(k)] = string(v)
			if !more {
				break
			}
		}
		if strings.EqualFold(attrs["crossorigin"], "use-credentials") {
			continue
		}
		switch string(name) {
		case "script":
			add(attrs["src"])
		case "link":
			if linkWarmed(attrs["rel"]) && preloadWarmed(attrs["rel"], attrs["as"], images, video, audio) {
				add(attrs["href"])
			}
		case "img":
			if images {
				add(attrs["src"])
				addSrcset(attrs["srcset"])
			}
		case "source":
			if images && inPicture > 0 {
				add(attrs["src"])
				addSrcset(attrs["srcset"])
			}
			if video && inVideo > 0 {
				add(attrs["src"])
			}
			if audio && inAudio > 0 {
				add(attrs["src"])
			}
		case "video":
			if images {
				add(attrs["poster"])
			}
			if video {
				add(attrs["src"])
			}
		case "audio":
			if audio {
				add(attrs["src"])
			}
		}
	}
}

// preloadWarmed says whether a preload's destination is warmed: images only when images
// are, video and audio only when those are, and a track never.
func preloadWarmed(rel, as string, images, video, audio bool) bool {
	if !strings.Contains(" "+strings.ToLower(rel)+" ", " preload ") {
		return true
	}
	switch strings.ToLower(strings.TrimSpace(as)) {
	case "video":
		return video
	case "audio":
		return audio
	case "track":
		return false
	case "image":
		return images
	}
	return true
}

func linkWarmed(rel string) bool {
	for _, r := range strings.Fields(strings.ToLower(rel)) {
		switch r {
		case "stylesheet", "icon", "apple-touch-icon", "preload", "modulepreload":
			return true
		}
	}
	return false
}

// srcsetURLs lists a srcset's candidate URLs as the HTML standard reads them: a URL runs
// to the next whitespace, so commas inside it (image CDNs put them in paths) stay part of
// it, and a trailing comma ends a candidate with no descriptor.
func srcsetURLs(v string) []string {
	var out []string
	isSpace := func(c byte) bool { return c == ' ' || c == '\t' || c == '\n' || c == '\r' || c == '\f' }
	i := 0
	for i < len(v) {
		for i < len(v) && (isSpace(v[i]) || v[i] == ',') {
			i++
		}
		start := i
		for i < len(v) && !isSpace(v[i]) {
			i++
		}
		u := v[start:i]
		trailing := strings.HasSuffix(u, ",")
		u = strings.TrimRight(u, ",")
		if u != "" {
			out = append(out, u)
		}
		if trailing {
			continue
		}
		depth := 0
		for i < len(v) {
			c := v[i]
			if c == '(' {
				depth++
			} else if c == ')' && depth > 0 {
				depth--
			} else if c == ',' && depth == 0 {
				i++
				break
			}
			i++
		}
	}
	return out
}
