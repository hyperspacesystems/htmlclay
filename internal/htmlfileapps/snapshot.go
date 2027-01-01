package htmlfileapps

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/panphora/htmlclay/internal/codeset"
)

const (
	// snapshotMax caps the code parts one snapshot keeps.
	snapshotMax = 512 << 10
	// DiffLines is the most diff lines a code-change question carries.
	DiffLines = 400
	// diffWindow is the most lines on each side LCS compares after the common
	// start and end are cut; past it the diff shows the whole middle as changed.
	diffWindow = 2000
)

// Snapshot is the code of one approved version: <configDir>/apps/<appId>/code/<hash>.json.
type Snapshot struct {
	Code  string   `json:"code"`
	Can   []string `json:"can"`
	Parts []string `json:"parts"`
	Cut   bool     `json:"cut,omitempty"`
}

// Change is what a code-change question shows. appcore.Request carries it.
type Change struct {
	Added      []string `json:"added"`
	Removed    []string `json:"removed"`
	Scripts    int      `json:"scripts"`
	Handlers   int      `json:"handlers"`
	Other      int      `json:"other"`
	ValuesOnly bool     `json:"valuesOnly"`
	Diff       []string `json:"diff"`
	DiffCut    bool     `json:"diffCut"`
	NoBefore   bool     `json:"noBefore"` // no snapshot of the approved version: summary of powers only
	Held       []string `json:"held"`
}

// TakeSnapshot reads the code parts of html, the bytes whose hash is code.
func TakeSnapshot(html []byte, code string, can []string) (Snapshot, error) {
	parts, err := codeset.PartsV2(html)
	if err != nil {
		return Snapshot{}, err
	}
	s := Snapshot{Code: code, Can: slices.Clone(can)}
	size := 0
	for _, p := range parts {
		if size+len(p) > snapshotMax {
			s.Cut = true
			break
		}
		size += len(p)
		s.Parts = append(s.Parts, p)
	}
	return s, nil
}

func snapshotPath(configDir, appID, code string) string {
	return filepath.Join(AppDir(configDir, appID), "code", code+".json")
}

// AppDir is <configDir>/apps/<appId>: snapshots and the activity log.
func AppDir(configDir, appID string) string { return filepath.Join(Dir(configDir), appID) }

// SaveSnapshot writes s and deletes every other snapshot of appID whose code
// is not in keep.
func SaveSnapshot(configDir, appID string, s Snapshot, keep []string) error {
	if !ValidID(appID) || !validCode(s.Code) {
		return ErrPathRefused
	}
	data, err := json.Marshal(s)
	if err != nil {
		return err
	}
	if err := writeFileAtomic(snapshotPath(configDir, appID, s.Code), data, 0o600); err != nil {
		return err
	}
	names, _ := filepath.Glob(filepath.Join(AppDir(configDir, appID), "code", "*.json"))
	for _, n := range names {
		code := strings.TrimSuffix(filepath.Base(n), ".json")
		if code != s.Code && !slices.Contains(keep, code) {
			os.Remove(n)
		}
	}
	return nil
}

// LoadSnapshot reads the snapshot of code, if Hyperclay Desktop kept one.
func LoadSnapshot(configDir, appID, code string) (Snapshot, bool) {
	if !ValidID(appID) || !validCode(code) {
		return Snapshot{}, false
	}
	data, err := os.ReadFile(snapshotPath(configDir, appID, code))
	if err != nil {
		return Snapshot{}, false
	}
	var s Snapshot
	if json.Unmarshal(data, &s) != nil || s.Code != code {
		return Snapshot{}, false
	}
	return s, true
}

// LoadPriorSnapshot is the code-change question's "before": the snapshot of
// prior, or else of the newest accepted version that has one. Code that joined
// the accepted list with no question (an outside edit, an own save) has no
// snapshot, and comparing with nothing would list every declared power as new.
func LoadPriorSnapshot(configDir, appID, prior string, accepted []string) (Snapshot, bool) {
	if s, ok := LoadSnapshot(configDir, appID, prior); ok {
		return s, true
	}
	for i := len(accepted) - 1; i >= 0; i-- {
		if s, ok := LoadSnapshot(configDir, appID, accepted[i]); ok {
			return s, true
		}
	}
	return Snapshot{}, false
}

func validCode(code string) bool {
	if len(code) != 64 {
		return false
	}
	for _, c := range code {
		if !(c >= '0' && c <= '9' || c >= 'a' && c <= 'f') {
			return false
		}
	}
	return true
}

// Compare is the code-change question's summary and diff from the approved
// version before to the loaded version after.
func Compare(before Snapshot, haveBefore bool, after Snapshot, held []string) Change {
	c := Change{Held: append([]string{}, held...), Added: []string{}, Removed: []string{}, Diff: []string{}}
	for _, p := range after.Can {
		if !slices.Contains(before.Can, p) {
			c.Added = append(c.Added, p)
		}
	}
	for _, p := range before.Can {
		if !slices.Contains(after.Can, p) {
			c.Removed = append(c.Removed, p)
		}
	}
	if !haveBefore {
		c.NoBefore = true
		return c
	}
	gone, came := multisetDiff(before.Parts, after.Parts)
	count := func(blocks []string, kind string) int {
		n := 0
		for _, b := range blocks {
			if codeset.PartKind(b) == kind {
				n++
			}
		}
		return n
	}
	c.Scripts = max(count(gone, "script"), count(came, "script"))
	c.Handlers = max(count(gone, "attr"), count(came, "attr"))
	c.Other = max(count(gone, "tag"), count(came, "tag"))
	c.ValuesOnly = valuesOnly(gone, came)
	c.Diff, c.DiffCut = CodeDiff(strings.Join(before.Parts, "\n"), strings.Join(after.Parts, "\n"), DiffLines)
	if c.Diff == nil {
		c.Diff = []string{}
	}
	return c
}

// multisetDiff returns the blocks only in a and only in b, counting repeats.
func multisetDiff(a, b []string) (onlyA, onlyB []string) {
	seen := map[string]int{}
	for _, x := range b {
		seen[x]++
	}
	for _, x := range a {
		if seen[x] > 0 {
			seen[x]--
			continue
		}
		onlyA = append(onlyA, x)
	}
	left := map[string]int{}
	for _, x := range a {
		left[x]++
	}
	for _, x := range b {
		if left[x] > 0 {
			left[x]--
			continue
		}
		onlyB = append(onlyB, x)
	}
	return onlyA, onlyB
}

// valuesOnly reports a change where only attribute values moved: every
// changed part is a handler or framework attribute, and each new one has an
// old one on the same element name and attribute.
func valuesOnly(gone, came []string) bool {
	if len(gone) == 0 || len(gone) != len(came) {
		return false
	}
	key := func(b string) string { k, _, _ := strings.Cut(b, "="); return k }
	keys := map[string]int{}
	for _, b := range gone {
		if codeset.PartKind(b) != "attr" {
			return false
		}
		keys[key(b)]++
	}
	for _, b := range came {
		if codeset.PartKind(b) != "attr" || keys[key(b)] == 0 {
			return false
		}
		keys[key(b)]--
	}
	return true
}

// CodeDiff is a line diff of two snapshots' text: "- line" and "+ line" for
// changed lines, nothing for lines both share, at most maxLines lines.
func CodeDiff(before, after string, maxLines int) ([]string, bool) {
	a, b := strings.Split(before, "\n"), strings.Split(after, "\n")
	start := 0
	for start < len(a) && start < len(b) && a[start] == b[start] {
		start++
	}
	ea, eb := len(a), len(b)
	for ea > start && eb > start && a[ea-1] == b[eb-1] {
		ea--
		eb--
	}
	a, b = a[start:ea], b[start:eb]
	var out []string
	if len(a) > diffWindow || len(b) > diffWindow {
		for _, l := range a {
			out = append(out, "- "+l)
		}
		for _, l := range b {
			out = append(out, "+ "+l)
		}
	} else {
		out = lcsDiff(a, b)
	}
	if len(out) > maxLines {
		return out[:maxLines], true
	}
	return out, false
}

func lcsDiff(a, b []string) []string {
	n, m := len(a), len(b)
	t := make([][]int32, n+1)
	for i := range t {
		t[i] = make([]int32, m+1)
	}
	for i := n - 1; i >= 0; i-- {
		for j := m - 1; j >= 0; j-- {
			if a[i] == b[j] {
				t[i][j] = t[i+1][j+1] + 1
			} else {
				t[i][j] = max(t[i+1][j], t[i][j+1])
			}
		}
	}
	var out []string
	i, j := 0, 0
	for i < n && j < m {
		switch {
		case a[i] == b[j]:
			i++
			j++
		case t[i+1][j] >= t[i][j+1]:
			out = append(out, "- "+a[i])
			i++
		default:
			out = append(out, "+ "+b[j])
			j++
		}
	}
	for ; i < n; i++ {
		out = append(out, "- "+a[i])
	}
	for ; j < m; j++ {
		out = append(out, "+ "+b[j])
	}
	return out
}
