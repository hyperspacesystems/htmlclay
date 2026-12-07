package config

import (
	_ "embed"
	"math/rand/v2"
	"regexp"
	"strings"
)

//go:embed words.txt
var rawSlugWords string

var slugWords = parseSlugWords(rawSlugWords)

var wordSlug = regexp.MustCompile(`^htmlclay-[a-z]{2,8}(-[a-z]{2,8}){0,2}$`)

func parseSlugWords(raw string) []string {
	var out []string
	seen := make(map[string]bool)
	for _, line := range strings.Split(raw, "\n") {
		w := strings.TrimSpace(line)
		if w == "" || seen[w] {
			continue
		}
		seen[w] = true
		out = append(out, w)
	}
	return out
}

// IsWordSlug reports whether slug has the htmlclay-<word> (or multi-word) shape
// given to installed apps and loose single files.
func IsWordSlug(slug string) bool {
	return wordSlug.MatchString(slug)
}

// SetSlugTaken registers an external check (such as installed app records'
// addresses) that SlugInUse, AllocateSiteSlug and AllocateWordSlug consult in
// addition to SiteSlugs and RetiredSlugs.
func (c *Config) SetSlugTaken(taken func(label string) bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.slugTaken = taken
}

// RetireSlug permanently retires slug so no site or app is ever given it again.
func (c *Config) RetireSlug(slug string) {
	slug = strings.ToLower(strings.TrimSpace(slug))
	if slug == "" {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	c.retireLocked(slug)
}

// AllocateWordSlug returns a pleasant unused word label: free one-word labels
// (htmlclay-<word>) first, then free two-word labels (htmlclay-<w1>-<w2>). A
// label is taken when it is in SiteSlugs, in RetiredSlugs, reported by
// SetSlugTaken, or reported by taken.
func (c *Config) AllocateWordSlug(taken func(label string) bool, pick func(n int) int) string {
	if pick == nil {
		pick = rand.IntN
	}
	c.mu.Lock()
	defer c.mu.Unlock()

	inUse := func(label string) bool {
		return c.slugInUseLocked(label) || (taken != nil && taken(label))
	}

	var free []string
	for _, w := range slugWords {
		label := "htmlclay-" + w
		if !inUse(label) {
			free = append(free, label)
		}
	}
	if len(free) > 0 {
		return free[clampPick(pick, len(free))]
	}

	n := len(slugWords)
	if total := n * n; total > 0 {
		start := clampPick(pick, total)
		for offset := 0; offset < total; offset++ {
			idx := (start + offset) % total
			label := "htmlclay-" + slugWords[idx/n] + "-" + slugWords[idx%n]
			if !inUse(label) {
				return label
			}
		}
	}

	for _, w1 := range slugWords {
		for _, w2 := range slugWords {
			for _, w3 := range slugWords {
				label := "htmlclay-" + w1 + "-" + w2 + "-" + w3
				if !inUse(label) {
					return label
				}
			}
		}
	}
	return ""
}

func clampPick(pick func(n int) int, n int) int {
	if n <= 1 {
		return 0
	}
	i := pick(n)
	if i < 0 {
		i = -i
	}
	return i % n
}
