package config

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
)

// TestWordSlugNeverReissuesRetiredOrTakenAndFallsBackToTwoWords guards C5.1:
//   - AllocateWordSlug issues free one-word htmlclay-<word> labels first, then
//     two-word htmlclay-<w1>-<w2> labels once one-word labels are exhausted.
//   - A label in RetiredSlugs, SiteSlugs, taken, or SetSlugTaken is never
//     reissued, including across Save/LoadFrom and after a config reset when
//     app records are passed via SetSlugTaken.
//   - Word slugs in SiteSlugs survive LoadFrom (retireNamedSlugs retires legacy
//     <folder>-<4hex> labels while keeping htmlclay-<word> and two-word labels).
//   - The word list contains pleasant short lowercase words (including cat, bug,
//     wit, hat, fig) and excludes big, wig and wet.
//
// Bugs that fail it: AllocateWordSlug ignoring RetiredSlugs or taken,
// retireNamedSlugs retiring word slugs on LoadFrom, or AllocateSiteSlug
// ignoring SetSlugTaken after a config reset.
func TestWordSlugNeverReissuesRetiredOrTakenAndFallsBackToTwoWords(t *testing.T) {
	wordShape := regexp.MustCompile(`^[a-z]{3,6}$`)
	lines := strings.Split(strings.TrimSuffix(rawSlugWords, "\n"), "\n")
	if len(lines) < 200 || len(lines) != len(slugWords) {
		t.Fatalf("words.txt has %d raw lines and %d parsed words; want >=200 distinct clean lines", len(lines), len(slugWords))
	}
	for i, w := range lines {
		if !wordShape.MatchString(w) {
			t.Fatalf("word[%d] = %q, want 3-6 lowercase ASCII letters with no spaces", i, w)
		}
		if i > 0 && lines[i-1] >= w {
			t.Fatalf("words.txt not strictly sorted at %q >= %q", lines[i-1], w)
		}
	}
	for _, mustHave := range []string{"bug", "cat", "fig", "hat", "wit"} {
		if !slices.Contains(slugWords, mustHave) {
			t.Fatalf("slugWords missing %q", mustHave)
		}
	}
	for _, mustExclude := range []string{"big", "wig", "wet"} {
		if slices.Contains(slugWords, mustExclude) {
			t.Fatalf("slugWords contains excluded word %q", mustExclude)
		}
	}

	base := t.TempDir()
	cfg, _, err := LoadFrom(base, noIdentity)
	if err != nil {
		t.Fatalf("LoadFrom: %v", err)
	}

	// 1. Deterministic first allocation, active SiteSlugs skip, RetireSlug skip, and ForgetSiteSlug skip.
	first := cfg.AllocateWordSlug(nil, func(int) int { return 0 })
	wantFirst := "htmlclay-" + slugWords[0]
	if first != wantFirst || !IsWordSlug(first) {
		t.Fatalf("first word slug = %q, want %q", first, wantFirst)
	}
	cfg.RememberSiteSlug("/loose/one.html", first)
	if got := cfg.AllocateWordSlug(nil, func(int) int { return 0 }); got == first {
		t.Fatalf("reissued active SiteSlugs label %q", got)
	}

	retired := cfg.ForgetSiteSlug("/loose/one.html")
	if retired != first {
		t.Fatalf("ForgetSiteSlug = %q, want %q", retired, first)
	}
	if got := cfg.AllocateWordSlug(nil, func(int) int { return 0 }); got == first {
		t.Fatalf("reissued retired label %q before reload", got)
	}

	appHeld := "htmlclay-" + slugWords[1]
	cfg.RetireSlug("htmlclay-" + slugWords[2])
	gotThird := cfg.AllocateWordSlug(func(label string) bool { return label == appHeld }, func(int) int { return 0 })
	wantFourth := "htmlclay-" + slugWords[3]
	if gotThird != wantFourth {
		t.Fatalf("AllocateWordSlug with retired + taken = %q, want %q", gotThird, wantFourth)
	}

	// 2. Word slugs in SiteSlugs and RetiredSlugs survive Save + LoadFrom, while legacy <folder>-<4hex> retires.
	cfg.RememberSiteSlug("/loose/kept.html", gotThird)
	cfg.RememberSiteSlug("/legacy/notes", "notes-3f2a")
	if err := cfg.Save(); err != nil {
		t.Fatalf("Save: %v", err)
	}
	reloaded, _, err := LoadFrom(base, noIdentity)
	if err != nil {
		t.Fatalf("reload: %v", err)
	}
	if got := reloaded.SiteSlug("/loose/kept.html"); got != gotThird {
		t.Fatalf("word slug in SiteSlugs lost on reload: got %q, want %q", got, gotThird)
	}
	if got := reloaded.SiteSlug("/legacy/notes"); got != "" || !reloaded.SlugInUse("notes-3f2a") {
		t.Fatalf("legacy named slug not retired on reload: SiteSlug=%q SlugInUse=%v", got, reloaded.SlugInUse("notes-3f2a"))
	}
	for _, neverAgain := range []string{first, "htmlclay-" + slugWords[2], gotThird} {
		if !reloaded.SlugInUse(neverAgain) {
			t.Fatalf("after reload SlugInUse(%q) = false, want true", neverAgain)
		}
	}
	if next := reloaded.AllocateWordSlug(nil, func(int) int { return 0 }); next == first || next == "htmlclay-"+slugWords[2] || next == gotThird {
		t.Fatalf("after reload AllocateWordSlug reissued %q", next)
	}

	// 3. Exhausting all remaining one-word labels moves cleanly to two-word labels,
	//    and retired two-word labels are skipped and survive reload too.
	takenSet := make(map[string]bool, len(slugWords)+4)
	for i := 0; i < len(slugWords)-3; i++ {
		s := reloaded.AllocateWordSlug(func(l string) bool { return takenSet[l] }, func(int) int { return 0 })
		if takenSet[s] || reloaded.SlugInUse(s) {
			t.Fatalf("duplicate or in-use label %q at step %d", s, i)
		}
		if strings.Count(s, "-") != 1 {
			t.Fatalf("allocated %q before one-word labels ran out (step %d)", s, i)
		}
		takenSet[s] = true
	}
	twoWord := reloaded.AllocateWordSlug(func(l string) bool { return takenSet[l] }, func(int) int { return 0 })
	wantTwoWord := "htmlclay-" + slugWords[0] + "-" + slugWords[0]
	if twoWord != wantTwoWord || !IsWordSlug(twoWord) {
		t.Fatalf("two-word fallback = %q, want %q", twoWord, wantTwoWord)
	}
	reloaded.RetireSlug(twoWord)
	nextTwo := reloaded.AllocateWordSlug(func(l string) bool { return takenSet[l] }, func(int) int { return 0 })
	wantNextTwo := "htmlclay-" + slugWords[0] + "-" + slugWords[1]
	if nextTwo != wantNextTwo {
		t.Fatalf("second two-word fallback = %q, want %q", nextTwo, wantNextTwo)
	}
	reloaded.RememberSiteSlug("/loose/two.html", nextTwo)
	if err := reloaded.Save(); err != nil {
		t.Fatalf("Save two-word: %v", err)
	}
	reloaded2, _, err := LoadFrom(base, noIdentity)
	if err != nil {
		t.Fatalf("reload two-word: %v", err)
	}
	if got := reloaded2.SiteSlug("/loose/two.html"); got != nextTwo {
		t.Fatalf("reloaded two-word SiteSlug = %q, want %q", got, nextTwo)
	}

	// 4. Reset config with SetSlugTaken protects both adopted numbered app addresses and word app addresses.
	resetCfg, _, err := LoadFrom(t.TempDir(), noIdentity)
	if err != nil {
		t.Fatalf("reset LoadFrom: %v", err)
	}
	appOwned := map[string]bool{
		"htmlclay1":                true,
		"htmlclay-" + slugWords[0]: true,
	}
	resetCfg.SetSlugTaken(func(label string) bool { return appOwned[label] })
	if gotNum := resetCfg.AllocateSiteSlug("/folder"); gotNum != "htmlclay2" {
		t.Fatalf("AllocateSiteSlug after reset with htmlclay1 owned by app = %q, want htmlclay2", gotNum)
	}
	if gotWord := resetCfg.AllocateWordSlug(nil, func(int) int { return 0 }); gotWord != "htmlclay-"+slugWords[1] {
		t.Fatalf("AllocateWordSlug after reset with first word owned by app = %q, want %q", gotWord, "htmlclay-"+slugWords[1])
	}
}

// TestCapSiteSlugsPreservesExistingLooseFiles guards C5 review fix 10:
// capSiteSlugs never retires the label of a file or folder that still exists
// on disk even when more than siteSlugCap (64) loose files are remembered,
// while still capping and retiring entries whose paths are gone.
// Bug that fails it: capSiteSlugs evicting present entries past siteSlugCap.
func TestCapSiteSlugsPreservesExistingLooseFiles(t *testing.T) {
	base := t.TempDir()
	bulkDir := t.TempDir()
	cfg, _, err := LoadFrom(base, noIdentity)
	if err != nil {
		t.Fatal(err)
	}
	firstFile := filepath.Join(bulkDir, "a-important.htmlclay")
	if err := os.WriteFile(firstFile, []byte("<html></html>"), 0o644); err != nil {
		t.Fatal(err)
	}
	firstSlug := cfg.AllocateWordSlug(nil, nil)
	cfg.RememberSiteSlug(firstFile, firstSlug)
	allFiles := map[string]string{firstFile: firstSlug}
	for i := 0; i < siteSlugCap+5; i++ {
		p := filepath.Join(bulkDir, fmt.Sprintf("z-item-%03d.htmlclay", i))
		if err := os.WriteFile(p, []byte("<html></html>"), 0o644); err != nil {
			t.Fatal(err)
		}
		slug := cfg.AllocateWordSlug(nil, nil)
		cfg.RememberSiteSlug(p, slug)
		allFiles[p] = slug
	}
	// Also record a missing file; with >siteSlugCap total entries, missing ones retire while existing ones stay.
	missingPath := filepath.Join(bulkDir, "gone.htmlclay")
	missingSlug := cfg.AllocateWordSlug(nil, nil)
	cfg.RememberSiteSlug(missingPath, missingSlug)
	if err := cfg.Save(); err != nil {
		t.Fatal(err)
	}
	reloaded, _, err := LoadFrom(base, noIdentity)
	if err != nil {
		t.Fatal(err)
	}
	for p, want := range allFiles {
		if got := reloaded.SiteSlug(p); got != want {
			t.Fatalf("existing file %s lost its slug on reload: got %q, want %q", filepath.Base(p), got, want)
		}
	}
	if got := reloaded.SiteSlug(missingPath); got != "" || !reloaded.SlugInUse(missingSlug) {
		t.Fatalf("missing path slug after reload = %q (inUse=%v), want evicted and retired", got, reloaded.SlugInUse(missingSlug))
	}
}
