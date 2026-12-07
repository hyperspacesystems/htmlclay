package htmlfileapps

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"sync"
	"time"

	"github.com/panphora/htmlclay/internal/codeset"
	"github.com/panphora/htmlclay/internal/tier"
)

const grantsVersion = 1

// Answers a grant row holds.
const (
	AnswerAllow = "allow"
	AnswerNever = "never"
)

// FollowMine marks a full-access grant that holds for any code while the HTML
// file's verdict stays Mine (David's checkbox; written from milestone 4).
const FollowMine = "mine"

// KeyClipboardRead is the grant key for reading the clipboard, so a silent
// write on a person's own file never covers reading it.
const KeyClipboardRead = "clipboard-read"

// KeyFilesKeep is the grant key of the keep question. Only its never row is
// stored ("never ask to keep a folder"); keeping writes a files row scoped to
// the root, so a never here leaves picks and folders already kept working.
const KeyFilesKeep = "files-keep"

// keptCodeVersions is how many code versions keep their allow rows per app,
// matching the code snapshots kept.
const keptCodeVersions = 3

// Grant is one answer the person gave an app.
type Grant struct {
	AppID  string    `json:"appId"`
	Power  string    `json:"power"`            // a grant key: a clay.use name, or "clipboard-read"
	Scope  string    `json:"scope,omitempty"`  // files: the root's id; shortcuts: the key combination
	Answer string    `json:"answer"`           // "allow" | "never"
	Code   string    `json:"code,omitempty"`   // the code hash the answer covers; empty for "never"
	Follow string    `json:"follow,omitempty"` // "mine": full access only
	Tier   string    `json:"tier"`             // the verdict when the person answered
	Typed  bool      `json:"typed,omitempty"`  // I UNDERSTAND was typed
	Root   *Root     `json:"root,omitempty"`   // files only
	At     time.Time `json:"at"`
}

// Root is a folder or file the person picked for an app.
type Root struct {
	ID       string `json:"id"`
	Kind     string `json:"kind"` // "file" | "directory"
	Path     string `json:"path"` // the real path when it was picked
	Writable bool   `json:"writable"`
	Bookmark []byte `json:"bookmark,omitempty"`
}

type grantsFile struct {
	Version int     `json:"version"`
	Grants  []Grant `json:"grants"`
}

// Grants is <configDir>/apps/grants.json. Every method is safe for concurrent use.
type Grants struct {
	mu   sync.Mutex
	path string
	rows []Grant
}

// OpenGrants reads the grants, or starts with none when the file is missing.
func OpenGrants(configDir string) (*Grants, error) {
	g := &Grants{path: filepath.Join(Dir(configDir), "grants.json")}
	data, err := os.ReadFile(g.path)
	if errors.Is(err, os.ErrNotExist) {
		return g, nil
	}
	if err != nil {
		return nil, err
	}
	var file grantsFile
	if err := json.Unmarshal(data, &file); err != nil {
		return nil, fmt.Errorf("htmlfileapps: %s: %w", g.path, err)
	}
	if file.Version != grantsVersion {
		return nil, fmt.Errorf("htmlfileapps: %s has version %d, want %d", g.path, file.Version, grantsVersion)
	}
	for _, r := range file.Grants {
		if ValidID(r.AppID) && (r.Answer == AnswerAllow || r.Answer == AnswerNever) {
			g.rows = append(g.rows, r)
		}
	}
	return g, nil
}

// Rows returns a copy of every row for appID.
func (g *Grants) Rows(appID string) []Grant {
	g.mu.Lock()
	defer g.mu.Unlock()
	var out []Grant
	for _, r := range g.rows {
		if r.AppID == appID {
			out = append(out, r)
		}
	}
	return out
}

// Put records one answer. A never row replaces every allow row of its power
// for the app; an allow row replaces one with the same power, scope and code.
// Allow rows for more than the newest three code versions are dropped.
func (g *Grants) Put(row Grant) error {
	if !ValidID(row.AppID) || (row.Answer != AnswerAllow && row.Answer != AnswerNever) {
		return fmt.Errorf("htmlfileapps: bad grant %+v", row)
	}
	if row.Answer == AnswerNever {
		row.Code, row.Follow, row.Root = "", "", nil
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	next := slices.DeleteFunc(slices.Clone(g.rows), func(r Grant) bool {
		if r.AppID != row.AppID {
			return false
		}
		if row.Answer == AnswerNever {
			return r.Power == row.Power && (row.Scope == "" || r.Scope == row.Scope)
		}
		return r.Answer == AnswerAllow && r.Power == row.Power && r.Scope == row.Scope && r.Code == row.Code
	})
	next = pruneCodeVersions(append(next, row), row.AppID)
	if err := g.writeLocked(next); err != nil {
		return err
	}
	g.rows = next
	return nil
}

// Delete removes every row match accepts and returns them.
func (g *Grants) Delete(match func(Grant) bool) ([]Grant, error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	var gone []Grant
	next := slices.DeleteFunc(slices.Clone(g.rows), func(r Grant) bool {
		if match(r) {
			gone = append(gone, r)
			return true
		}
		return false
	})
	if len(gone) == 0 {
		return nil, nil
	}
	if err := g.writeLocked(next); err != nil {
		return nil, err
	}
	g.rows = next
	return gone, nil
}

// Approve copies every allow row of code version from to code version to, for
// the code-change question's Allow. It returns the powers it covered.
func (g *Grants) Approve(appID, from, to, verdict string, at time.Time, except ...string) ([]string, error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	next := slices.Clone(g.rows)
	var powers []string
	for _, r := range g.rows {
		if r.AppID != appID || r.Answer != AnswerAllow || r.Follow != "" || r.Code != from || slices.Contains(except, r.Power) {
			continue
		}
		exists := slices.ContainsFunc(next, func(x Grant) bool {
			return x.AppID == appID && x.Answer == AnswerAllow && x.Power == r.Power && x.Scope == r.Scope && x.Code == to
		})
		if !exists {
			copied := r
			copied.Code, copied.Tier, copied.At = to, verdict, at
			next = append(next, copied)
		}
		if !slices.Contains(powers, r.Power) {
			powers = append(powers, r.Power)
		}
	}
	next = pruneCodeVersions(next, appID)
	if err := g.writeLocked(next); err != nil {
		return nil, err
	}
	g.rows = next
	return powers, nil
}

// PriorCode is the newest code version, other than current, that has allow
// rows for appID, or empty. It is what a code-change question compares with.
func PriorCode(rows []Grant, current string) string {
	best, at := "", time.Time{}
	for _, r := range rows {
		if r.Answer == AnswerAllow && r.Follow == "" && r.Code != "" && r.Code != current && r.At.After(at) {
			best, at = r.Code, r.At
		}
	}
	return best
}

// HeldFor lists the distinct powers appID holds plain allow rows for at code.
// A follow row is not tied to one code version, so it never makes a code
// change ask (item 49).
func HeldFor(rows []Grant, code string) []string {
	var out []string
	for _, r := range rows {
		if r.Answer == AnswerAllow && r.Follow == "" && r.Code == code && !slices.Contains(out, r.Power) {
			out = append(out, r.Power)
		}
	}
	return out
}

func pruneCodeVersions(rows []Grant, appID string) []Grant {
	newest := map[string]time.Time{}
	for _, r := range rows {
		if r.AppID == appID && r.Answer == AnswerAllow && r.Follow == "" && r.Code != "" && r.At.After(newest[r.Code]) {
			newest[r.Code] = r.At
		}
	}
	if len(newest) <= keptCodeVersions {
		return rows
	}
	codes := make([]string, 0, len(newest))
	for c := range newest {
		codes = append(codes, c)
	}
	sort.Slice(codes, func(i, j int) bool { return newest[codes[i]].After(newest[codes[j]]) })
	keep := codes[:keptCodeVersions]
	return slices.DeleteFunc(rows, func(r Grant) bool {
		return r.AppID == appID && r.Answer == AnswerAllow && r.Follow == "" && r.Code != "" && !slices.Contains(keep, r.Code)
	})
}

func (g *Grants) writeLocked(rows []Grant) error {
	if rows == nil {
		rows = []Grant{}
	}
	data, err := json.MarshalIndent(grantsFile{Version: grantsVersion, Grants: rows}, "", "  ")
	if err != nil {
		return err
	}
	return writeFileAtomic(g.path, append(data, '\n'), 0o600)
}

// Kind is what Decide says about one gated call.
type Kind int

const (
	Granted Kind = iota
	Ask
	AskTyped
	Never
	Refused
)

// Decision is Decide's answer. Code is the error code for Never and Refused,
// URL the unpinned script's address. Checkbox is David's checkbox, shown
// unticked: full access on a file that is Mine only. DropRow is the index in
// Input.Rows of a follow row the host must delete, or -1.
type Decision struct {
	Kind     Kind
	Code     string
	URL      string
	Checkbox bool
	DropRow  int
}

// Input is everything Decide reads. Verdict, Loaded and Declared all describe
// the code the window loaded, never the file as it is now.
type Input struct {
	Verdict  tier.Verdict
	Loaded   codeset.Set
	Declared []string
	Key      string
	Scope    string
	Rows     []Grant
}

// GrantKey is the grant key a call is judged under: reading the clipboard is
// its own key.
func GrantKey(power, method string) string {
	if power == "clipboard" && method == "readText" {
		return KeyClipboardRead
	}
	return power
}

func powerOfKey(key string) string {
	switch key {
	case KeyClipboardRead:
		return "clipboard"
	case KeyFilesKeep:
		return "files"
	}
	return key
}

// Decide is the whole prompt policy. Nothing else in the host answers a call.
// The rules run in order (01-design.md, "One function decides"), plus rule 5b:
// a files call with no scope is a pick, or a handle picked in this page load,
// and the system panel was the person's consent.
func Decide(in Input) Decision {
	power := powerOfKey(in.Key)
	free := power == "app" || power == "ai"
	if in.Loaded.Hash == "" && !free {
		return Decision{Kind: Refused, Code: "code_changed", DropRow: -1}
	}
	// 1. Not declared.
	if !free && !slices.Contains(in.Declared, power) {
		return Decision{Kind: Refused, Code: "not_declared", DropRow: -1}
	}
	// 2. Never, whatever the code.
	for _, r := range in.Rows {
		if r.Answer == AnswerNever && (r.Power == in.Key || r.Power == power) && (r.Scope == "" || r.Scope == in.Scope) {
			return Decision{Kind: Never, Code: "never", DropRow: -1}
		}
	}
	// 3. Free powers.
	if free {
		return Decision{Kind: Granted, DropRow: -1}
	}
	// 4. Full access with an outside script the hash cannot cover.
	if in.Key == "full-access" && len(in.Loaded.Unpinned) > 0 {
		return Decision{Kind: Refused, Code: "unpinned_script", URL: in.Loaded.Unpinned[0], DropRow: -1}
	}
	// 5. Silent on files someone vouches for.
	if (in.Key == "notifications" || in.Key == "clipboard") && in.Verdict.Trusted() {
		return Decision{Kind: Granted, DropRow: -1}
	}
	// 5b. A pick.
	if in.Key == "files" && in.Scope == "" {
		return Decision{Kind: Granted, DropRow: -1}
	}
	drop := -1
	for i, r := range in.Rows {
		// 6. A follow row on a file that is no longer Mine is deleted before anything can use it.
		if in.Key == "full-access" && r.Power == "full-access" && r.Answer == AnswerAllow && r.Follow == FollowMine && in.Verdict.Tier != tier.Mine {
			if drop < 0 {
				drop = i
			}
			continue
		}
		if r.Answer != AnswerAllow || r.Power != in.Key {
			continue
		}
		// 7. An allow row for this exact code and scope, or a follow row while Mine.
		if r.Follow == "" && r.Code == in.Loaded.Hash && r.Scope == in.Scope {
			return Decision{Kind: Granted, DropRow: drop}
		}
		if r.Follow == FollowMine && in.Key == "full-access" && in.Verdict.Tier == tier.Mine {
			return Decision{Kind: Granted, DropRow: drop}
		}
	}
	// 8. Full access asks by tier.
	if in.Key == "full-access" {
		switch in.Verdict.Tier {
		case tier.Mine:
			return Decision{Kind: Ask, Checkbox: true, DropRow: drop}
		case tier.Ecosystem:
			return Decision{Kind: Ask, DropRow: drop}
		}
		return Decision{Kind: AskTyped, DropRow: drop}
	}
	// 9. Everything else asks.
	return Decision{Kind: Ask, DropRow: drop}
}
