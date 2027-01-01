package mirror

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
)

// pagesVersion goes up when staticReferences lists something else for the same page, so
// that every page is read again.
const pagesVersion = 1

// pageList is what every page in the person's folders loads from the network, as it was
// when the page was last read. It is kept in a file, so a start reads only the pages that
// are new or changed since the last run, and not all of them.
type pageList struct {
	policy pagePolicy
	pages  map[string]pageRefs
	// same holds one copy of each address: many pages name the same few.
	same  map[string]string
	dirty bool
}

type pageRefs struct {
	stamp fileStamp
	refs  []string
}

// pagePolicy is the part of the policy that decides what staticReferences lists.
type pagePolicy struct {
	Images bool `json:"images"`
	Video  bool `json:"video"`
	Audio  bool `json:"audio"`
}

func pagePolicyOf(p Policy) pagePolicy { return pagePolicy{p.WarmImages, p.Video, p.Audio} }

// pagesFile is the list on disk: each page's size, time and the places of its addresses in Refs.
type pagesFile struct {
	Version int                 `json:"version"`
	Policy  pagePolicy          `json:"policy"`
	Refs    []string            `json:"refs"`
	Pages   map[string]pageLine `json:"pages"`
}

type pageLine struct {
	Size  int64 `json:"size"`
	Mtime int64 `json:"mtime"`
	Refs  []int `json:"refs,omitempty"`
}

func (s *Store) pagesPath() string { return filepath.Join(s.dir, "pages.json") }

// loadPages reads the kept list. One that cannot be read, or was made under another
// policy, is an empty one: every page is then read again.
func loadPages(path string, p Policy) *pageList {
	l := &pageList{policy: pagePolicyOf(p), pages: map[string]pageRefs{}, same: map[string]string{}}
	data, err := os.ReadFile(path)
	if err != nil {
		return l
	}
	var f pagesFile
	if json.Unmarshal(data, &f) != nil || f.Version != pagesVersion || f.Policy != l.policy {
		return l
	}
	for page, line := range f.Pages {
		refs := make([]string, 0, len(line.Refs))
		for _, i := range line.Refs {
			if i < 0 || i >= len(f.Refs) {
				return &pageList{policy: l.policy, pages: map[string]pageRefs{}, same: map[string]string{}}
			}
			refs = append(refs, l.one(f.Refs[i]))
		}
		l.pages[page] = pageRefs{fileStamp{line.Size, line.Mtime}, refs}
	}
	return l
}

func (l *pageList) one(ref string) string {
	if kept, ok := l.same[ref]; ok {
		return kept
	}
	l.same[ref] = ref
	return ref
}

// reads says whether the list was made under what p keeps.
func (l *pageList) reads(p Policy) bool { return l.policy == pagePolicyOf(p) }

func (l *pageList) refs(path string, stamp fileStamp) ([]string, bool) {
	page, ok := l.pages[path]
	return page.refs, ok && page.stamp == stamp
}

func (l *pageList) note(path string, stamp fileStamp, refs []string) {
	kept := make([]string, len(refs))
	for i, ref := range refs {
		kept[i] = l.one(ref)
	}
	if old, ok := l.pages[path]; ok && old.stamp == stamp && slices.Equal(old.refs, kept) {
		return
	}
	l.pages[path] = pageRefs{stamp, kept}
	l.dirty = true
}

// keepOnly drops the pages that are gone.
func (l *pageList) keepOnly(now map[string]fileStamp) {
	for path := range l.pages {
		if _, there := now[path]; !there {
			delete(l.pages, path)
			l.dirty = true
		}
	}
}

func (l *pageList) save(path string) error {
	f := pagesFile{Version: pagesVersion, Policy: l.policy, Pages: make(map[string]pageLine, len(l.pages))}
	at := map[string]int{}
	for page, known := range l.pages {
		line := pageLine{Size: known.stamp.size, Mtime: known.stamp.mtime}
		for _, ref := range known.refs {
			i, ok := at[ref]
			if !ok {
				i = len(f.Refs)
				at[ref] = i
				f.Refs = append(f.Refs, ref)
			}
			line.Refs = append(line.Refs, i)
		}
		f.Pages[page] = line
	}
	data, err := json.Marshal(f)
	if err != nil {
		return err
	}
	return writeAtomic(path, data)
}

// savePages keeps the list for the next run, unless a Reset has dropped it meanwhile.
func (w *Warmer) savePages(pages *pageList) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.pages != pages || !pages.dirty {
		return
	}
	if pages.save(w.Fetch.Store.pagesPath()) == nil {
		pages.dirty = false
	}
}
