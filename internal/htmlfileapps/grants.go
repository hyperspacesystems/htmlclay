package htmlfileapps

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"time"

	"github.com/panphora/htmlclay/internal/codeset"
	"github.com/panphora/htmlclay/internal/jsonkeep"
	"github.com/panphora/htmlclay/internal/pathtree"
)

const (
	grantsVersion   = 2
	grantsV1Version = 1
	grantsFileName  = "grants-v2.json"
	grantsV1Name    = "grants.json"
)

// Answers a grant row holds.
const (
	AnswerAllow = "allow"
	AnswerNever = "never"
)

// KeyAIHourly names the question an app meets at 60 Ask AI requests in an
// hour, in its request, its activity lines and the Settings never list. Its
// Never is stored as an "ai" row scoped ScopeAIHourly: it stops Ask AI past the
// hourly cap without asking, while only an "ai" Never row with no scope turns
// Ask AI off.
const (
	KeyAIHourly   = "ai-hourly"
	ScopeAIHourly = "hourly"
)

// KeyClipboardRead is the grant key for reading the clipboard, separate from
// writing it.
const KeyClipboardRead = "clipboard-read"

// PowerCommand is the grant key of an answer about one exact command line: the
// row's Command started in its Dir, with CommandScope of both as its Scope. It
// is a power of its own, so a Hyperclay Desktop from before it keeps the row and lets
// nothing run on it.
const PowerCommand = "command"

// CommandScope is the scope of a PowerCommand row.
func CommandScope(command []string, dir string) string {
	line, _ := json.Marshal([]any{dir, command}) // strings always marshal
	sum := sha256.Sum256(line)
	return hex.EncodeToString(sum[:8])
}

// Grant is one answer the person gave an app, stored in grants-v2.json.
type Grant struct {
	AppID  string `json:"appId"`
	Power  string `json:"power"`           // a clay.use name, or clipboard-read
	Scope  string `json:"scope,omitempty"` // command, key combination, or root id
	Answer string `json:"answer"`          // "allow" | "never"
	Typed  bool   `json:"typed,omitempty"`
	Root   *Root  `json:"root,omitempty"` // files only
	// Command and Dir are a PowerCommand row's program, by its full path, with
	// its arguments, and the folder it starts in.
	Command []string                   `json:"command,omitempty"`
	Dir     string                     `json:"dir,omitempty"`
	Code    string                     `json:"code,omitempty"` // version 2 hash when answered: shown, never matched
	At      time.Time                  `json:"at"`
	Extra   map[string]json.RawMessage `json:"-"`
}

func (g *Grant) UnmarshalJSON(data []byte) error {
	type plain Grant
	var p plain
	extra, err := jsonkeep.Split(data, &p)
	if err != nil {
		return err
	}
	*g = Grant(p)
	g.Extra = extra
	return nil
}

func (g Grant) MarshalJSON() ([]byte, error) {
	type plain Grant
	return jsonkeep.Join(plain(g), g.Extra)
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
	Grants []Grant `json:"grants"`
}

type grantV1 struct {
	AppID  string    `json:"appId"`
	Power  string    `json:"power"`
	Scope  string    `json:"scope,omitempty"`
	Answer string    `json:"answer"`
	Code   string    `json:"code,omitempty"`
	Follow string    `json:"follow,omitempty"`
	Tier   string    `json:"tier,omitempty"`
	Typed  bool      `json:"typed,omitempty"`
	Root   *Root     `json:"root,omitempty"`
	At     time.Time `json:"at"`
}

type grantsFileV1 struct {
	Version int       `json:"version"`
	Grants  []grantV1 `json:"grants"`
}

// Grants is <configDir>/apps/grants-v2.json. Every method is safe for
// concurrent use.
type Grants struct {
	mu    sync.Mutex
	path  string
	rows  []Grant
	extra map[string]json.RawMessage
}

// normalizePower maps retired version 1 keys onto their version 2 names.
func normalizePower(power string) string {
	switch power {
	case KeyAIHourly:
		return "ai"
	case "files-keep":
		return "files"
	}
	return power
}

// Open opens the install records and the grants as every start does: the
// grants take version 1's rows for the apps the store took from installed.json
// at this start.
func Open(configDir string, seen FirstSight) (*Store, *Grants, error) {
	store, err := OpenStoreSeen(configDir, seen)
	if err != nil {
		return nil, nil, err
	}
	grants, err := openGrants(configDir, store.added)
	if err != nil {
		return nil, nil, err
	}
	return store, grants, nil
}

// OpenGrants reads grants-v2.json, migrating from grants.json when
// grants-v2.json does not exist yet. grants.json is never modified, renamed or
// deleted.
func OpenGrants(configDir string) (*Grants, error) {
	return openGrants(configDir, nil)
}

// openGrants is OpenGrants that, at a later start, also migrates the rows of
// readded, the apps the store took from installed.json at this start (apps an
// older Hyperclay Desktop installed after a downgrade), when they hold no row yet; an
// app whose rows the person revoked holds a record already, so its old rows
// never come back.
func openGrants(configDir string, readded []string) (*Grants, error) {
	g := &Grants{path: filepath.Join(Dir(configDir), grantsFileName)}
	v1Path := filepath.Join(Dir(configDir), grantsV1Name)
	data, err := os.ReadFile(g.path)
	if errors.Is(err, os.ErrNotExist) {
		if err := g.migrateV1(configDir, v1Path, func(string) bool { return true }); err != nil {
			return g, err
		}
		// The migration runs once: with nothing to carry over it still leaves
		// a grants file, or a later start would migrate again against records
		// that have changed since (an app claimed as yours would turn a
		// dropped full-access row into a typed one).
		if _, statErr := os.Stat(g.path); errors.Is(statErr, os.ErrNotExist) {
			return g, g.writeLocked(nil)
		}
		return g, nil
	}
	if err != nil {
		return nil, err
	}
	var file grantsFile
	if _, g.extra, err = jsonkeep.Read(data, grantsVersion, &file); err != nil {
		return nil, fmt.Errorf("htmlfileapps: %s: %w", g.path, err)
	}
	for _, r := range file.Grants {
		if ValidID(r.AppID) && (r.Answer == AnswerAllow || r.Answer == AnswerNever) {
			r.Power = normalizePower(r.Power)
			g.rows = append(g.rows, r)
		}
	}
	if len(readded) > 0 {
		_ = g.migrateV1(configDir, v1Path, func(appID string) bool {
			return slices.Contains(readded, appID) && !slices.ContainsFunc(g.rows, func(r Grant) bool { return r.AppID == appID })
		})
	}
	return g, nil
}

// migrateV1 adds version 1's rows for the apps want accepts to grants-v2.json.
// Never rows keep their power and scope, except the hourly question's, which
// becomes an "ai" never scoped ScopeAIHourly, and the keep question's, which
// is dropped because the system picker is the answer now. Full access on an
// app the store made claimed is typed, because claiming it in version 1 (This
// File Is Mine) already took the typed phrase. Otherwise a typed full access
// survives only while the file holds the code it was typed for, and an untyped
// one is dropped on an app from elsewhere, where Decide never reads it. Other
// allow rows lose code and tier.
func (g *Grants) migrateV1(configDir, v1Path string, want func(appID string) bool) error {
	data, err := os.ReadFile(v1Path)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	var old grantsFileV1
	if err := json.Unmarshal(data, &old); err != nil {
		return fmt.Errorf("htmlfileapps: %s: %w", v1Path, err)
	}
	if old.Version != grantsV1Version {
		return fmt.Errorf("htmlfileapps: %s has version %d, want %d", v1Path, old.Version, grantsV1Version)
	}
	apps := appsForMigration(configDir)
	v1Hashes := map[string]string{}
	currentV1Hash := func(appID string) string {
		if h, seen := v1Hashes[appID]; seen {
			return h
		}
		p := apps[appID].path
		if p == "" {
			v1Hashes[appID] = ""
			return ""
		}
		raw, err := os.ReadFile(p)
		if err != nil || len(raw) > codeset.MaxDocument {
			v1Hashes[appID] = ""
			return ""
		}
		set, err := codeset.Of(raw)
		if err != nil {
			v1Hashes[appID] = ""
			return ""
		}
		v1Hashes[appID] = set.Hash
		return set.Hash
	}

	var migrated []Grant
	putMigrated := func(row Grant) {
		migrated = slices.DeleteFunc(migrated, func(r Grant) bool { return replaces(row, r) })
		// A pre-existing never row covering this scope blocks an older allow row.
		if row.Answer == AnswerAllow && slices.ContainsFunc(migrated, func(r Grant) bool {
			return r.Answer == AnswerNever && replaces(r, row)
		}) {
			return
		}
		migrated = append(migrated, row)
	}

	// Sort-stable pass keeping newer timestamps when multiple per-code rows collapse.
	ordered := slices.Clone(old.Grants)
	slices.SortStableFunc(ordered, func(a, b grantV1) int { return a.At.Compare(b.At) })
	for _, v1 := range ordered {
		if !ValidID(v1.AppID) || (v1.Answer != AnswerAllow && v1.Answer != AnswerNever) || !want(v1.AppID) {
			continue
		}
		power, scope := normalizePower(v1.Power), v1.Scope
		switch {
		case v1.Power == "files-keep" && v1.Answer == AnswerNever:
			continue
		case v1.Power == KeyAIHourly && v1.Answer == AnswerNever:
			scope = ScopeAIHourly
		case v1.Power == KeyAIHourly:
			continue
		}
		if v1.Answer == AnswerNever {
			putMigrated(Grant{AppID: v1.AppID, Power: power, Scope: scope, Answer: AnswerNever, At: v1.At})
			continue
		}
		typed := v1.Typed
		if power == "full-access" {
			switch app := apps[v1.AppID]; {
			case app.claimed:
				typed = true
			case typed && v1.Follow != "mine" && (v1.Code == "" || currentV1Hash(v1.AppID) != v1.Code):
				continue
			case !typed && app.owner == OwnerElsewhere:
				continue
			}
		}
		var root *Root
		if v1.Root != nil {
			cp := *v1.Root
			cp.Bookmark = slices.Clone(v1.Root.Bookmark)
			root = &cp
		}
		putMigrated(Grant{
			AppID:  v1.AppID,
			Power:  power,
			Scope:  v1.Scope,
			Answer: AnswerAllow,
			Typed:  typed,
			Root:   root,
			At:     v1.At,
		})
	}
	if len(migrated) == 0 {
		return nil
	}
	next := append(slices.Clone(g.rows), migrated...)
	if err := g.writeLocked(next); err != nil {
		return err
	}
	g.rows = next
	return nil
}

// migratingApp is what the grants migration knows of one app: its file, and
// whose app the store decided it is.
type migratingApp struct {
	path    string
	owner   Owner
	claimed bool
}

// appsForMigration reads installed-v2.json, which the store writes before the
// grants open, or else installed.json, where This File Is Mine (Origin mine)
// is all there is to tell a claimed app by and whose app it is stays unknown.
func appsForMigration(configDir string) map[string]migratingApp {
	out := map[string]migratingApp{}
	dir := Dir(configDir)
	if data, err := os.ReadFile(filepath.Join(dir, storeFileName)); err == nil {
		var f storeFile
		if _, _, err := jsonkeep.Read(data, storeVersion, &f); err == nil {
			for _, a := range f.Apps {
				if ValidID(a.ID) && a.DocumentPath != "" {
					out[a.ID] = migratingApp{path: a.DocumentPath, owner: a.Owner, claimed: a.Claimed}
				}
			}
		}
	}
	if len(out) > 0 {
		return out
	}
	if data, err := os.ReadFile(filepath.Join(dir, storeV1Name)); err == nil {
		var f storeFileV1
		if json.Unmarshal(data, &f) == nil && f.Version == storeV1Version {
			for _, a := range f.Apps {
				if ValidID(a.ID) && a.DocumentPath != "" {
					out[a.ID] = migratingApp{path: a.DocumentPath, claimed: a.Origin == OriginMine}
				}
			}
		}
	}
	return out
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

// Answer records one answer for rec.
func (g *Grants) Answer(rec Record, power, scope, answer string, typed bool, code string) error {
	return g.Put(Grant{
		AppID:  rec.ID,
		Power:  normalizePower(power),
		Scope:  scope,
		Answer: answer,
		Typed:  typed,
		Code:   code,
		At:     time.Now().UTC(),
	})
}

// replaces reports whether row, once recorded, takes r's place. A never row
// replaces every row of its power in its scope, or in every scope when it has
// none, except the hourly Ask AI question's, which only an answer to that
// question replaces. An allow row replaces the allow row of its power and scope.
func replaces(row, r Grant) bool {
	if r.AppID != row.AppID || r.Power != row.Power {
		return false
	}
	if row.Answer == AnswerNever {
		return r.Scope == row.Scope || row.Scope == "" && (r.Power != "ai" || r.Scope != ScopeAIHourly)
	}
	return r.Answer == AnswerAllow && r.Scope == row.Scope
}

// Put records one answer, in place of the rows it replaces.
func (g *Grants) Put(row Grant) error {
	row.Power = normalizePower(row.Power)
	if !ValidID(row.AppID) || (row.Answer != AnswerAllow && row.Answer != AnswerNever) {
		return fmt.Errorf("htmlfileapps: bad grant %+v", row)
	}
	if row.Answer == AnswerNever {
		row.Code, row.Typed, row.Root = "", false, nil
	}
	if row.At.IsZero() {
		row.At = time.Now().UTC()
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	next := slices.DeleteFunc(slices.Clone(g.rows), func(r Grant) bool { return replaces(row, r) })
	next = append(next, row)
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

// DropForNewFile removes appID's allow rows for full access and for one command,
// for the folders and files it keeps and for reading the clipboard, the grants
// Locate File on a different file must not carry over, and returns the powers it
// removed, sorted. Never rows stay.
func (g *Grants) DropForNewFile(appID string) ([]string, error) {
	gone, err := g.Delete(func(r Grant) bool {
		return r.AppID == appID && r.Answer == AnswerAllow &&
			(r.Power == "full-access" || r.Power == PowerCommand || r.Power == "files" || r.Power == KeyClipboardRead)
	})
	var powers []string
	for _, r := range gone {
		if !slices.Contains(powers, r.Power) {
			powers = append(powers, r.Power)
		}
	}
	slices.Sort(powers)
	return powers, err
}

// HeldPowers lists the distinct powers an app holds allow rows for.
func HeldPowers(rows []Grant) []string {
	var out []string
	for _, r := range rows {
		if r.Answer == AnswerAllow && !slices.Contains(out, r.Power) {
			out = append(out, r.Power)
		}
	}
	return out
}

func (g *Grants) writeLocked(rows []Grant) error {
	if rows == nil {
		rows = []Grant{}
	}
	data, err := jsonkeep.Write(grantsFile{Grants: rows}, jsonkeep.Header{Version: grantsVersion, MinReader: grantsVersion}, g.extra)
	if err != nil {
		return err
	}
	return writeFileAtomic(g.path, data, 0o600)
}

// Kind is what Decide says about one gated call.
type Kind int

const (
	Granted Kind = iota
	AskOnce
	AskTyped
	AskCodeChange
	Refused
)

// Verdict is Decide's answer.
type Verdict struct {
	Kind Kind
	// Command is the scope of the answer about its exact command line that
	// Granted a full-access call, or "" when full access did.
	Command string
	Code    string // Refused: "not_declared", "never", "unpinned_script", "no_root"
	URL     string // unpinned_script: the first outside script
}

// Input is everything Decide reads.
type Input struct {
	Rec   Record
	Power string
	Scope string
	// Command and Dir are a full-access call's exact command line and the folder
	// it starts in, or nothing when only full access may cover the call.
	Command []string
	Dir     string
	// AnyOnly says only full access may allow the call. A Never for the command
	// still stops it.
	AnyOnly  bool
	Rows     []Grant
	Declared []string // the declaration's powers, re-read on every disk change
	Unpinned []string // UnpinnedV2 of this window load, less siblings and Hyperclay Desktop's copies
	Code     string   // the version 2 hash of the code this window loaded
	Shared   bool     // the folder's shared switch is on (C8)
	Danger   bool     // the danger switch (A1); false until it lands
}

// Checked reports whether this call's app is checked: Checked of its owner
// and the shared switch, where the danger switch makes any app yours.
func (in Input) Checked() bool {
	owner := in.Rec.Owner
	if in.Danger {
		owner = OwnerYours
	}
	return Checked(owner, in.Shared)
}

// codeGated reports whether a call waits for the code-change question while
// code waits: full access, a kept folder and reading the clipboard (David,
// 2026-12-04: under a shared folder's switch, clipboard reads wait too).
func codeGated(power, scope string) bool {
	power = normalizePower(power)
	return power == "full-access" || power == KeyClipboardRead || power == "files" && scope != ""
}

// GrantKey is the grant key a call is judged under: reading the clipboard is
// its own key.
func GrantKey(power, method string) string {
	if power == "clipboard" && method == "readText" {
		return KeyClipboardRead
	}
	return power
}

func declaredPowerOf(power string) string {
	if power == KeyClipboardRead {
		return "clipboard"
	}
	return power
}

func rowForApp(r Grant, appID string) bool {
	return r.AppID == "" || appID == "" || r.AppID == appID
}

func hasAllow(rows []Grant, appID, power, scope string, exactScope bool) bool {
	for _, r := range rows {
		if !rowForApp(r, appID) || r.Answer != AnswerAllow || r.Power != power {
			continue
		}
		if exactScope {
			if r.Scope == scope {
				return true
			}
			continue
		}
		if r.Scope == "" || r.Scope == scope {
			return true
		}
	}
	return false
}

func hasTypedAllow(rows []Grant, appID, power string) bool {
	for _, r := range rows {
		if rowForApp(r, appID) && r.Answer == AnswerAllow && r.Power == power && r.Typed {
			return true
		}
	}
	return false
}

// isAbout reports a row about the exact command line this call runs.
func (in Input) isAbout(r Grant) bool {
	return len(in.Command) > 0 && r.Power == PowerCommand && rowForApp(r, in.Rec.ID) &&
		pathtree.Same(r.Dir, in.Dir) && pathtree.SameCommand(r.Command, in.Command)
}

// orOneCommand is what a full-access call without full access gets: granted by
// an Allow for its exact command line, which must be typed where full access
// must be (ask is AskTyped), or else the question.
func (in Input) orOneCommand(ask Kind) Verdict {
	for _, r := range in.Rows {
		if !in.AnyOnly && in.isAbout(r) && r.Answer == AnswerAllow && (r.Typed || ask == AskOnce) {
			return Verdict{Kind: Granted, Command: r.Scope}
		}
	}
	return Verdict{Kind: ask}
}

// Decide is the nine-row permission table (design.md 2.4.1).
func Decide(in Input) Verdict {
	power := normalizePower(in.Power)
	decl := declaredPowerOf(power)
	free := decl == "app" || decl == "ai"

	// 1. Not declared (except app and Ask AI).
	if !free && !slices.Contains(in.Declared, decl) {
		return Verdict{Kind: Refused, Code: "not_declared"}
	}
	// 2. A never row for (app, power, scope).
	for _, r := range in.Rows {
		if rowForApp(r, in.Rec.ID) && r.Answer == AnswerNever &&
			(r.Power == power || r.Power == decl) && (r.Scope == "" || r.Scope == in.Scope) {
			return Verdict{Kind: Refused, Code: "never"}
		}
		if r.Answer == AnswerNever && in.isAbout(r) {
			return Verdict{Kind: Refused, Code: "never"}
		}
	}
	// 3. app.
	if power == "app" {
		return Verdict{Kind: Granted}
	}
	// 4. full-access while the window load has an unpinned outside script.
	if power == "full-access" && len(in.Unpinned) > 0 {
		return Verdict{Kind: Refused, Code: "unpinned_script", URL: in.Unpinned[0]}
	}
	owner := in.Rec.Owner
	if in.Danger {
		owner = OwnerYours
	}
	// 5. full-access or a kept folder on a checked app while Pending code waits
	// for an answer, or while the window runs code it never accepted (a write
	// Hyperclay Desktop did not hear).
	if codeGated(power, in.Scope) && in.Checked() &&
		(NeedsAnswer(in.Rec) || in.Code != "" && !slices.Contains(in.Rec.Code.Accepted, in.Code)) {
		return Verdict{Kind: AskCodeChange}
	}
	// 6. files: a pick (no scope) is granted; a root scope requires its allow row.
	if power == "files" {
		if in.Scope == "" || hasAllow(in.Rows, in.Rec.ID, "files", in.Scope, true) {
			return Verdict{Kind: Granted}
		}
		return Verdict{Kind: Refused, Code: "no_root"}
	}

	// 7. Yours (unclaimed, or claimed with a typed full-access allow row already).
	if owner == OwnerYours && (!in.Rec.Claimed || hasTypedAllow(in.Rows, in.Rec.ID, "full-access")) {
		if power == "full-access" {
			if hasAllow(in.Rows, in.Rec.ID, "full-access", "", false) {
				return Verdict{Kind: Granted}
			}
			return in.orOneCommand(AskOnce)
		}
		return Verdict{Kind: Granted}
	}
	// 8. Yours and claimed, with no typed full-access allow row yet.
	if owner == OwnerYours && in.Rec.Claimed {
		if power == "full-access" {
			return in.orOneCommand(AskTyped)
		}
		return Verdict{Kind: Granted}
	}
	// 9. Elsewhere.
	switch power {
	case "notifications", "clipboard", "menu-bar", "always-on-top":
		return Verdict{Kind: Granted}
	case "shortcuts", KeyClipboardRead, "ai":
		if hasAllow(in.Rows, in.Rec.ID, power, in.Scope, false) {
			return Verdict{Kind: Granted}
		}
		return Verdict{Kind: AskOnce}
	case "full-access":
		if hasTypedAllow(in.Rows, in.Rec.ID, "full-access") {
			return Verdict{Kind: Granted}
		}
		return in.orOneCommand(AskTyped)
	}
	return Verdict{Kind: Refused, Code: "not_declared"}
}
