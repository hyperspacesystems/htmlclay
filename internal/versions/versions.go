// Package versions stores the version history of HTML files.
//
// Layout:
//
//	<UserConfigDir>/htmlclay/versions/            0700
//	    notes-a3f19c2b/                           <basename>-<8 hex display suffix>
//	        2026-07-19-14-22-08-431-0400.html     0600, the newest and pinned versions
//	        2026-07-19-14-22-08-431-0400.html.from-2026-07-19-09-31-02-118-0400.zst
//	        2026-07-19-09-31-02-118-0400.key.html.zst
//	        meta.json                             {name, absPath, key, updatedAt, pinned}
//
// A version's id is always its plain .html name. Its bytes live either in that
// plain file, which is the whole version, or in a zstd frame beside it: a keyframe
// holds one version's whole bytes, and a delta holds a version compressed against
// the group's keyframe, named for the version and for the keyframe it is read
// against. The newest version and every pinned version also keep their plain file,
// so the folder always shows something a person can open; the rest are compressed
// once a newer version replaces them.
//
// A version filename carries LOCAL wall time so it reads correctly in a file
// browser, followed by the signed UTC offset that was in force at that moment.
// The offset is what makes the name a single instant: local wall time repeats
// for one hour on every DST fall-back, and this is a delete path, so a name that
// cannot be ordered is a name that can cost the user the version they wanted.
//
// The 8 hex characters in the folder name are a display affordance only. The
// logical key is the full UUID or the full path hash, recorded in meta.json, and
// two distinct keys sharing a display prefix never share a history.
//
// Containment is structural, not lexical. Every mutation runs through an *os.Root
// opened for the duration of one locked operation: the versions directory is
// acquired without trusting its final component, each history is reopened with an
// Lstat + OpenRoot + os.SameFile check, and deletes, links, renames and reads all
// go through the opened root. A history directory swapped for a symlink between a
// path check and a syscall can therefore no longer redirect a delete outside the
// store.
package versions

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/panphora/htmlclay/internal/htmlutil"
	"github.com/panphora/htmlclay/internal/pagename"
)

const (
	// MinKeep is the number of newest versions always retained per history,
	// regardless of age. Pruning retains the union of the two rules.
	MinKeep = 20
	// pruneInterval throttles opportunistic pruning to at most once per hour
	// per history.
	pruneInterval = time.Hour
	// ProvisionalMaxAge is how long a first-open snapshot taken under a freshly
	// minted identity survives when no save ever makes it durable. Past this,
	// PruneAll deletes the whole history at startup, so opening a file and never
	// saving it does not leak a copy forever.
	ProvisionalMaxAge = 7 * 24 * time.Hour
	// maxEntrySize bounds a version read back off disk during a restore.
	maxEntrySize = 50 * 1024 * 1024
)

var (
	// ErrNoHistory is returned when a key has no history folder on disk.
	ErrNoHistory = errors.New("no version history for this file")
	// ErrBadName is returned when a version name is not exactly one generated
	// filename.
	ErrBadName = errors.New("invalid version name")
	// ErrNotRegular is returned when a version path is not a regular file.
	ErrNotRegular = errors.New("version is not a regular file")
)

var uuidRe = regexp.MustCompile(`^[0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12}$`)

// entryRe matches exactly one generated version filename: a timestamp with
// millisecond precision, its zone, and an optional zero-padded numeric collision
// suffix. The zone is either a signed four-digit UTC offset (current form) or a
// bare `Z` (the earlier all-UTC form, still on disk and still readable). Both are
// exact instants. The offset group is fixed width and positional, so `431-0400`
// splits into millis `431` and offset `-0400` with nothing left to guess at.
var entryRe = regexp.MustCompile(`^(\d{4})-(\d{2})-(\d{2})-(\d{2})-(\d{2})-(\d{2})-(\d{3})(Z|[+-]\d{4})(?:-(\d{2,}))?\.html$`)

var unsafeDisplayRe = regexp.MustCompile(`[^A-Za-z0-9._-]+`)

// IsCanonicalUUID reports whether id is a canonical 8-4-4-4-12 hex UUID.
// ReadHTMLClayID returns whatever is in the attribute unvalidated, so a
// hand-edited file can carry `..` or a short string; only a canonical id is
// trusted as a history key.
func IsCanonicalUUID(id string) bool {
	return uuidRe.MatchString(id)
}

// Key returns the logical history key for a file.
//
// A file with one of the app's own endings keys by its htmlclayid, but only after that id validates as a
// canonical UUID. A plain .html file never receives an injected id, so it keys by
// a hash of its absolute path. That key does not survive a move; the same
// fallback applies to one of them carrying an invalid id.
func Key(absPath string, data []byte) string {
	if pagename.IsApp(absPath) {
		if id := htmlutil.ReadHTMLClayID(data); IsCanonicalUUID(id) {
			return "id:" + strings.ToLower(id)
		}
	}
	sum := sha256.Sum256([]byte(absPath))
	return "path:" + hex.EncodeToString(sum[:])
}

// IDFromKey returns the canonical UUID an id: history key carries, or false for a
// path: key. It is the inverse of the id: half of Key, so restore can honor the
// stored identity without re-parsing the key grammar inline.
func IDFromKey(key string) (string, bool) {
	id, ok := strings.CutPrefix(key, "id:")
	if !ok || !IsCanonicalUUID(id) {
		return "", false
	}
	return strings.ToLower(id), true
}

// Hash returns the hex sha256 of data, the form used for both per-file records.
func Hash(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

// Entry is one stored version.
type Entry struct {
	Name string    `json:"name"`
	Time time.Time `json:"time"`
	Seq  int       `json:"seq"`
	Size int64     `json:"size"`
	// Pinned marks a version that is kept until the user deletes it: pruning
	// never removes it, however old it is.
	Pinned bool `json:"pinned,omitempty"`
	// Change describes what changed from the previous version to this one.
	Change *Change `json:"change,omitempty"`
	// Label is the name a page kept this version under, when it gave one.
	Label string `json:"label,omitempty"`

	// plain records that the version has its own self-contained .html file.
	plain bool
	// delta names the version's compressed delta, "" when it has none.
	delta string
	// keyframe names the compressed copy of the version its delta is read
	// against, "" when the version continues no group.
	keyframe string
	// deltaBytes is the delta file's own size, which the group budget counts.
	deltaBytes int64
}

func (e Entry) before(other Entry) bool {
	if e.Time.Equal(other.Time) {
		if e.Seq != other.Seq {
			return e.Seq < other.Seq
		}
		return e.Name < other.Name
	}
	return e.Time.Before(other.Time)
}

type meta struct {
	Name      string `json:"name"`
	AbsPath   string `json:"absPath"`
	Key       string `json:"key"`
	UpdatedAt string `json:"updatedAt"`
	// Provisional marks a history whose only content is a first-open snapshot
	// taken under a freshly minted identity that no save has yet made durable.
	// writeMeta leaves it false (a normal backup is durable), so the first save's
	// meta rewrite clears it; SetProvisional(true) is what a first-open snapshot
	// sets, and PruneAll deletes a still-provisional history once it ages out.
	Provisional bool `json:"provisional,omitempty"`
	// Pinned names the entries this history keeps until the user deletes them.
	// Pruning removes a pinned entry never, and a pinned copy does not count
	// toward MinKeep: it is kept in addition to the newest ones.
	Pinned []string `json:"pinned,omitempty"`
	// Changes describes each named version relative to the one before it.
	Changes map[string]Change `json:"changes,omitempty"`
	// Labels names the versions a page kept under a name of its own, such as
	// typing it could not place, and Keys the request each one was kept for, so
	// the same request keeps one version however often it is sent.
	Labels map[string]string `json:"labels,omitempty"`
	Keys   map[string]string `json:"keys,omitempty"`
}

type history struct {
	folder  string
	absPath string
}

// Store owns the versions directory. Every exported method takes the store lock.
// The lock hierarchy is one rule: callers acquire session.File's lock BEFORE the
// store lock, never the reverse.
type Store struct {
	mu sync.Mutex
	// parentDir is the canonical (symlink-resolved) parent of the versions
	// directory; leaf is its literal final component. They are kept separate so
	// the final component is never trusted as already-resolved: a planted
	// `versions` symlink must be rejected, not adopted as the root.
	parentDir string
	leaf      string
	// baseDir is parentDir joined with leaf, used only for the HTTP asset-denial
	// classification in Contains. It is not store containment.
	baseDir   string
	index     map[string]history
	loaded    bool
	lastPrune map[string]time.Time
	// now stamps a new version, and nothing else in this file: not the temp-name
	// uniquifier, not the metadata timestamps, not the prune cutoffs. Same-instant
	// versions take a collision suffix, which is a path no test can reach while the
	// wall clock decides whether two backups share a millisecond.
	now func() time.Time
	// afterIdentityLookup runs between ResolveIdentity finding no resident history
	// for a path and the claim that acts on that finding, with s.mu still held.
	// Two concurrent first opens of one id only fork correctly because those two
	// steps are one transaction, and no amount of racing real goroutines can
	// demonstrate that: whichever finishes first makes the other's answer correct.
	// Tests only; nil everywhere else.
	afterIdentityLookup func()
	// keyframe caches the decoded bytes of the last keyframe a publish encoded
	// against, keyed by its name, size and modification instant. One entry is
	// enough: a publish reads only its own group's keyframe, so a group change
	// evicts the last one.
	keyframe struct {
		id   string
		data []byte
	}
}

// New returns a store rooted at baseDir, which is created lazily on first write.
func New(baseDir string) *Store {
	parent, leaf := resolveBase(baseDir)
	return &Store{
		parentDir: parent,
		leaf:      leaf,
		baseDir:   filepath.Join(parent, leaf),
		index:     make(map[string]history),
		lastPrune: make(map[string]time.Time),
		now:       time.Now,
	}
}

// resolveBase canonicalizes the versions directory's existing parent while
// retaining the lexical final component. The internal-directory denial compares
// symlink-resolved request paths, so the parent is resolved for that match; the
// leaf is deliberately NOT resolved, because EvalSymlinks over the full base
// would turn a planted `versions` symlink into the trusted root and erase the
// evidence this store is meant to reject.
func resolveBase(baseDir string) (parent, leaf string) {
	cleaned := filepath.Clean(baseDir)
	parent, leaf = filepath.Dir(cleaned), filepath.Base(cleaned)
	if resolved, err := filepath.EvalSymlinks(parent); err == nil {
		parent = filepath.Clean(resolved)
	}
	return parent, leaf
}

// BaseDir returns the resolved versions directory without creating it.
func (s *Store) BaseDir() string {
	return s.baseDir
}

// Dir returns the versions directory, creating it if needed. Used by the tray
// item so "Backups" opens something that exists.
func (s *Store) Dir() (string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	root, err := s.openVersionsRoot(true)
	if err != nil {
		return "", err
	}
	root.Close()
	return s.baseDir, nil
}

// Folder returns the absolute directory that holds key's versions, materializing
// it when it does not exist yet. It goes through the same locked lookup Backup
// writes with, so the folder it names is the one versions really land in, and a
// file renamed since its last save resolves to the folder that rename moved.
func (s *Store) Folder(key, absPath string) (string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	vroot, err := s.openVersionsRoot(true)
	if err != nil {
		return "", err
	}
	defer vroot.Close()
	ref, err := s.openHistory(vroot, key, absPath, true)
	if err != nil {
		return "", err
	}
	defer ref.Close()
	return filepath.Join(s.baseDir, ref.folder), nil
}

// ExistingFolder returns the absolute directory that holds key's versions, without
// creating anything, and ErrNoHistory when the document has no history yet. A
// reader that must not materialize history on the user's behalf, such as the
// data-loss guard running after a request has returned, uses this instead of
// Folder.
func (s *Store) ExistingFolder(key, absPath string) (string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	vroot, err := s.openVersionsRoot(false)
	if err != nil {
		return "", err
	}
	defer vroot.Close()
	ref, err := s.openHistory(vroot, key, absPath, false)
	if err != nil {
		return "", err
	}
	defer ref.Close()
	return filepath.Join(s.baseDir, ref.folder), nil
}

// Contains reports whether absPath sits inside the versions directory. The server
// uses it to deny requests for internal backup state on the app's own origin: the
// config directory lives under the user's home on every platform, so the static
// path would otherwise be reachable.
func (s *Store) Contains(absPath string) bool {
	return s.contain(absPath) == nil
}

// contain rechecks that child sits strictly inside the versions directory. It
// answers the HTTP asset-denial question only, where an absolute request path
// must be classified. It is NOT store containment; that is now structural, via
// os.Root.
//
// The prefix test folds case on the platforms whose default filesystem ignores
// it, so a request differing only in the casing of an interior segment cannot
// slip past the internal-directory denial.
func (s *Store) contain(child string) error {
	cleaned := filepath.Clean(child)
	prefix := s.baseDir + string(os.PathSeparator)
	if len(cleaned) <= len(prefix) {
		return fmt.Errorf("path %q escapes versions directory", cleaned)
	}
	head := cleaned[:len(prefix)]
	if caseInsensitiveFS() {
		if !strings.EqualFold(head, prefix) {
			return fmt.Errorf("path %q escapes versions directory", cleaned)
		}
		return nil
	}
	if head != prefix {
		return fmt.Errorf("path %q escapes versions directory", cleaned)
	}
	return nil
}

// caseInsensitiveFS reports whether the host platform's default filesystem
// ignores case (Windows and macOS).
func caseInsensitiveFS() bool {
	return runtime.GOOS == "windows" || runtime.GOOS == "darwin"
}

// samePath compares two absolute paths, folding case on the platforms whose
// default filesystem ignores it.
func samePath(a, b string) bool {
	a, b = filepath.Clean(a), filepath.Clean(b)
	if caseInsensitiveFS() {
		return strings.EqualFold(a, b)
	}
	return a == b
}

// randSuffix returns a random hex string for a hidden same-directory temp name.
func randSuffix() string {
	var b [12]byte
	if _, err := rand.Read(b[:]); err != nil {
		return strconv.FormatInt(time.Now().UnixNano(), 16)
	}
	return hex.EncodeToString(b[:])
}

// readDirNames lists name's entries beneath root without following symlinks.
func readDirNames(root *os.Root, name string) ([]os.DirEntry, error) {
	f, err := root.Open(name)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	return f.ReadDir(-1)
}

// openVerifiedChild opens name beneath root as a new *os.Root, rejecting a
// symlink, a non-directory, or an ABA swap between the pre-open Lstat and the
// post-open fstat. This Lstat/open/fstat sequence is what makes containment
// structural: os.Root refuses to traverse the symlink, and os.SameFile catches a
// directory swapped after the check. The caller closes the returned root.
func openVerifiedChild(root *os.Root, name string, create bool) (*os.Root, error) {
	info, err := root.Lstat(name)
	if errors.Is(err, fs.ErrNotExist) {
		if !create {
			return nil, err
		}
		if mErr := root.Mkdir(name, 0700); mErr != nil && !errors.Is(mErr, fs.ErrExist) {
			return nil, mErr
		}
		info, err = root.Lstat(name)
	}
	if err != nil {
		return nil, err
	}
	if info.Mode()&fs.ModeSymlink != 0 {
		return nil, fmt.Errorf("%q is a symlink, not a directory", name)
	}
	if !info.IsDir() {
		return nil, fmt.Errorf("%q is not a directory", name)
	}
	child, err := root.OpenRoot(name)
	if err != nil {
		return nil, err
	}
	after, err := child.Stat(".")
	if err != nil {
		child.Close()
		return nil, err
	}
	if !os.SameFile(info, after) {
		child.Close()
		return nil, fmt.Errorf("%q changed identity during open", name)
	}
	return child, nil
}

// openVersionsRoot opens the versions directory as an *os.Root for one locked
// operation. The parent is already canonical; only the final component is checked
// at use time, so a symlink planted at `versions` cannot redirect a destructive
// syscall. The caller closes the returned root.
func (s *Store) openVersionsRoot(create bool) (*os.Root, error) {
	parentRoot, err := os.OpenRoot(s.parentDir)
	if err != nil {
		if create && errors.Is(err, fs.ErrNotExist) {
			if mErr := os.MkdirAll(s.parentDir, 0700); mErr != nil {
				return nil, mErr
			}
			parentRoot, err = os.OpenRoot(s.parentDir)
		}
		if err != nil {
			return nil, err
		}
	}
	defer parentRoot.Close()
	return openVerifiedChild(parentRoot, s.leaf, create)
}

// historyRef is an opened history directory. The root is the only mutation
// authority; folder is the relative name, kept for meta writes and rename logic.
type historyRef struct {
	folder string
	root   *os.Root
}

// Close releases the opened history root.
func (h *historyRef) Close() {
	if h != nil && h.root != nil {
		h.root.Close()
	}
}

func (s *Store) load(vroot *os.Root) error {
	if s.loaded {
		return nil
	}
	dirents, err := readDirNames(vroot, ".")
	if err != nil {
		return err
	}
	for _, d := range dirents {
		if !d.IsDir() {
			continue
		}
		data, err := vroot.ReadFile(filepath.Join(d.Name(), "meta.json"))
		if err != nil {
			continue
		}
		var m meta
		if json.Unmarshal(data, &m) != nil || m.Key == "" {
			continue
		}
		s.index[m.Key] = history{folder: d.Name(), absPath: m.AbsPath}
	}
	s.loaded = true
	return nil
}

func readMeta(root *os.Root) (meta, error) {
	var m meta
	data, err := root.ReadFile("meta.json")
	if err != nil {
		return m, err
	}
	if err := json.Unmarshal(data, &m); err != nil {
		return m, err
	}
	return m, nil
}

// displayBase builds the human-readable folder stem: a sanitized basename plus
// eight hex characters derived from the logical key.
func displayBase(absPath, key string) string {
	name := filepath.Base(absPath)
	name = strings.TrimSuffix(name, filepath.Ext(name))
	name = unsafeDisplayRe.ReplaceAllString(name, "_")
	name = strings.Trim(name, "._-")
	if len(name) > 40 {
		name = name[:40]
	}
	if name == "" {
		name = "file"
	}
	sum := sha256.Sum256([]byte(key))
	return name + "-" + hex.EncodeToString(sum[:4])
}

// folderMatchesBase reports whether folder is already the right home for base:
// either base itself, or base with a numeric collision suffix.
//
// Matching on base rather than stripping a trailing -<digits> matters, because
// the eight hex display characters can themselves be all digits, and stripping
// those would make every poll look like a rename.
func folderMatchesBase(folder, base string) bool {
	if folder == base {
		return true
	}
	rest, ok := strings.CutPrefix(folder, base+"-")
	if !ok || rest == "" {
		return false
	}
	for _, c := range rest {
		if c < '0' || c > '9' {
			return false
		}
	}
	return true
}

// freeFolder picks a folder name based on base that no other key already owns and
// that does not exist within the versions root.
func (s *Store) freeFolder(vroot *os.Root, base string) (string, error) {
	taken := make(map[string]struct{}, len(s.index))
	for _, h := range s.index {
		taken[h.folder] = struct{}{}
	}
	for i := 0; i < 10000; i++ {
		candidate := base
		if i > 0 {
			candidate = fmt.Sprintf("%s-%d", base, i+1)
		}
		if _, ok := taken[candidate]; ok {
			continue
		}
		if _, err := vroot.Lstat(candidate); errors.Is(err, fs.ErrNotExist) {
			return candidate, nil
		}
	}
	return "", errors.New("cannot find a free history folder name")
}

// openHistory locates the history for key within vroot, creating it or renaming
// it after a file rename, and returns an opened, verified history root. Lookup is
// by key first, so a renamed file keeps its single history instead of growing a
// second folder. It never returns an absolute path as mutation authority.
func (s *Store) openHistory(vroot *os.Root, key, absPath string, create bool) (*historyRef, error) {
	if err := s.load(vroot); err != nil {
		return nil, err
	}

	base := displayBase(absPath, key)

	if h, ok := s.index[key]; ok && h.folder != "" {
		folder := h.folder
		if !folderMatchesBase(folder, base) {
			if renamed, err := s.freeFolder(vroot, base); err == nil {
				if rErr := vroot.Rename(folder, renamed); rErr == nil {
					folder = renamed
				}
			}
		}
		h.folder = folder
		h.absPath = absPath
		s.index[key] = h

		root, err := openVerifiedChild(vroot, folder, create)
		if err != nil {
			if !create && errors.Is(err, fs.ErrNotExist) {
				return nil, ErrNoHistory
			}
			return nil, err
		}
		if create {
			if err := writeMeta(root, key, absPath); err != nil {
				root.Close()
				return nil, err
			}
		}
		return &historyRef{folder: folder, root: root}, nil
	}

	// Either the key is unknown, or Claim reserved it without materializing a
	// folder. Both become a real history only when something is written.
	if !create {
		return nil, ErrNoHistory
	}

	folder, err := s.freeFolder(vroot, base)
	if err != nil {
		return nil, err
	}
	root, err := openVerifiedChild(vroot, folder, true)
	if err != nil {
		return nil, err
	}
	if err := writeMeta(root, key, absPath); err != nil {
		root.Close()
		return nil, err
	}
	s.index[key] = history{folder: folder, absPath: absPath}
	return &historyRef{folder: folder, root: root}, nil
}

// metaChange is one version's description recorded by a meta write.
type metaChange struct {
	name   string
	change Change
}

func writeMeta(root *os.Root, key, absPath string, add ...metaChange) error {
	// A pin outlives the meta rewrites around it: the next backup of the same
	// document must not quietly unpin the copy the guard kept. A description
	// does too, except for a version the folder no longer holds.
	var pinned []string
	var changes map[string]Change
	var labels, keys map[string]string
	if old, err := readMeta(root); err == nil {
		pinned = old.Pinned
		changes = old.Changes
		labels = old.Labels
		keys = old.Keys
	} else if !errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if len(changes) > 0 {
		changes = changesStillStored(root, changes)
	}
	if len(labels) > 0 || len(keys) > 0 {
		labels, keys = labelsStillStored(root, labels, keys)
	}
	if len(add) > 0 {
		if changes == nil {
			changes = make(map[string]Change, len(add))
		}
		for _, c := range add {
			changes[c.name] = c.change
		}
	}
	return publishMeta(root, meta{
		Name:      filepath.Base(absPath),
		AbsPath:   absPath,
		Key:       key,
		UpdatedAt: time.Now().UTC().Format(time.RFC3339),
		Pinned:    pinned,
		Changes:   changes,
		Labels:    labels,
		Keys:      keys,
	})
}

// labelsStillStored drops the labels and request keys of versions a thinning
// has removed. When the listing fails, they are kept rather than lost.
func labelsStillStored(root *os.Root, labels, keys map[string]string) (map[string]string, map[string]string) {
	entries, err := listEntries(root)
	if err != nil {
		return labels, keys
	}
	stored := make(map[string]bool, len(entries))
	for _, e := range entries {
		stored[e.Name] = true
	}
	keptLabels := make(map[string]string, len(labels))
	for name, label := range labels {
		if stored[name] {
			keptLabels[name] = label
		}
	}
	keptKeys := make(map[string]string, len(keys))
	for request, name := range keys {
		if stored[name] {
			keptKeys[request] = name
		}
	}
	return keptLabels, keptKeys
}

// changesStillStored drops descriptions for versions a thinning has removed.
// When the listing fails, they are kept rather than lost.
func changesStillStored(root *os.Root, changes map[string]Change) map[string]Change {
	entries, err := listEntries(root)
	if err != nil {
		return changes
	}
	stored := make(map[string]bool, len(entries))
	for _, e := range entries {
		stored[e.Name] = true
	}
	kept := make(map[string]Change, len(changes))
	for name, change := range changes {
		if stored[name] {
			kept[name] = change
		}
	}
	return kept
}

// publishMeta writes m out as the history's meta.json, atomically.
func publishMeta(root *os.Root, m meta) error {
	data, err := json.MarshalIndent(m, "", "  ")
	if err != nil {
		return err
	}
	return atomicPublishBytes(root, "meta.json", data)
}

// atomicPublishBytes writes data to a hidden same-directory temp beneath root and
// renames it over name. Opening the final name directly would leave a truncated
// but visible file after a crash.
func atomicPublishBytes(root *os.Root, name string, data []byte) error {
	tmpName := ".htmlclay-ver-" + randSuffix()
	tmp, err := root.OpenFile(tmpName, os.O_RDWR|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		return err
	}
	committed := false
	defer func() {
		if !committed {
			root.Remove(tmpName)
		}
	}()

	if _, err := tmp.Write(data); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Sync(); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := root.Rename(tmpName, name); err != nil {
		return err
	}
	committed = true
	// The bytes are already fsynced; the directory entry that names them is not
	// until the containing directory is synced too.
	return syncDirRoot(root)
}

// formatStamp renders local wall time followed by the signed UTC offset in force
// at that instant. The offset is always present and always signed, so UTC itself
// is written as +0000 rather than omitted.
func formatStamp(t time.Time) string {
	_, offset := t.Zone()
	sign := "+"
	if offset < 0 {
		sign = "-"
		offset = -offset
	}
	return fmt.Sprintf("%04d-%02d-%02d-%02d-%02d-%02d-%03d%s%02d%02d",
		t.Year(), int(t.Month()), t.Day(), t.Hour(), t.Minute(), t.Second(),
		t.Nanosecond()/int(time.Millisecond), sign, offset/3600, (offset%3600)/60)
}

// entryName renders a version filename. The collision suffix is zero-padded so
// -10 does not sort before -02.
func entryName(t time.Time, seq int) string {
	if seq == 0 {
		return formatStamp(t) + ".html"
	}
	return fmt.Sprintf("%s-%02d.html", formatStamp(t), seq)
}

// ParseEntryName validates a version filename and returns its ordering key. It
// accepts exactly one generated filename and nothing else.
func ParseEntryName(name string) (time.Time, int, error) {
	m := entryRe.FindStringSubmatch(name)
	if m == nil {
		return time.Time{}, 0, ErrBadName
	}
	n := func(s string) int { v, _ := strconv.Atoi(s); return v }
	loc := time.UTC
	if zone := m[8]; zone != "Z" {
		offset := n(zone[1:3])*3600 + n(zone[3:5])*60
		if zone[0] == '-' {
			offset = -offset
		}
		if offset != 0 {
			loc = time.FixedZone(zone, offset)
		}
	}
	t := time.Date(n(m[1]), time.Month(n(m[2])), n(m[3]), n(m[4]), n(m[5]), n(m[6]),
		n(m[7])*int(time.Millisecond), loc)
	seq := 0
	if m[9] != "" {
		seq = n(m[9])
	}
	return t, seq, nil
}

// listEntries returns the versions in the opened history root sorted oldest
// first, by parsed instant rather than by filename. Names carry a zone, so two
// versions written either side of a DST fall-back order correctly even though
// their wall times repeat.
//
// One version is one entry however it is stored: the plain .html file and the
// delta that names the same stamp are folded together, so a listing answers ids
// exactly as it did before versions were compressed. A keyframe is nobody's
// version; it is found through the deltas that name it.
func listEntries(root *os.Root) ([]Entry, error) {
	dirents, err := readDirNames(root, ".")
	if err != nil {
		return nil, err
	}
	byName := make(map[string]*Entry, len(dirents))
	for _, d := range dirents {
		if d.IsDir() {
			continue
		}
		name, keyframe := d.Name(), ""
		if m := deltaRe.FindStringSubmatch(name); m != nil {
			name, keyframe = m[1], m[2]+keyframeSuffix
		}
		t, seq, err := ParseEntryName(name)
		if err != nil {
			continue
		}
		info, iErr := d.Info()
		if iErr != nil || !info.Mode().IsRegular() {
			continue
		}
		size := info.Size()
		e := byName[name]
		if e == nil {
			e = &Entry{Name: name, Time: t, Seq: seq}
			byName[name] = e
		}
		if keyframe == "" {
			e.plain, e.Size = true, size
		} else {
			e.delta, e.keyframe, e.deltaBytes = d.Name(), keyframe, size
		}
	}
	entries := make([]Entry, 0, len(byName))
	for _, e := range byName {
		entries = append(entries, *e)
	}
	sort.Slice(entries, func(i, j int) bool { return entries[i].before(entries[j]) })
	return entries, nil
}

// withSizes fills in the reported size of every version stored only as a delta,
// reading it out of the frame header rather than decoding the version. Plain
// versions already carry their file size.
func (s *Store) withSizes(ref *historyRef, entries []Entry) []Entry {
	for i := range entries {
		e := &entries[i]
		if e.plain || e.delta == "" {
			continue
		}
		name := e.delta
		if e.deltaBytes == 0 {
			name = e.keyframe
		}
		if size, ok := frameContentSize(ref.root, name); ok {
			e.Size = size
			continue
		}
		// A frame under 256 bytes carries no content size in its header, so the only
		// honest answer is to decode it.
		if data, err := s.readVersion(ref, *e); err == nil {
			e.Size = int64(len(data))
		}
	}
	return entries
}

// findEntry is the one version of that name in the opened history root.
func findEntry(root *os.Root, name string) (Entry, error) {
	entries, err := listEntries(root)
	if err != nil {
		return Entry{}, err
	}
	for _, e := range entries {
		if e.Name == name {
			return e, nil
		}
	}
	return Entry{}, fs.ErrNotExist
}

// ClaimStatus is the outcome of Claim.
type ClaimStatus int

const (
	// ClaimOwned means absPath now owns key: it was unowned, or already bound
	// here. Nothing further is required of the caller.
	ClaimOwned ClaimStatus = iota
	// ClaimRenamed means key was bound to a different path that is definitively
	// gone, so this is a rename. The history has been rebound to absPath.
	ClaimRenamed
	// ClaimClone means key is still owned by a different path, so absPath is a
	// copy and the caller must fork it a fresh identity.
	ClaimClone
)

// Claim checks and claims ownership of key for absPath in one store transaction.
//
// Checking ownership and claiming it in two transactions let two copies of one
// file, first-opened concurrently, both see no owner: neither got a fresh id and
// both landed in a single logical history, whose folder then rebound to whichever
// ran last. Reserving the key here, before any folder exists, makes the second
// caller see an owner.
//
// Only a definitive not-exists means the old path is gone. Any other Lstat error,
// EACCES above all, means "still there", so a transient permission failure cannot
// rebind a history onto a clone.
func (s *Store) Claim(key, absPath string) (ClaimStatus, string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	vroot, err := s.openVersionsRoot(true)
	if err != nil {
		return ClaimOwned, "", err
	}
	defer vroot.Close()
	if err := s.load(vroot); err != nil {
		return ClaimOwned, "", err
	}
	return s.claimLocked(vroot, key, absPath)
}

// claimLocked is Claim's ownership decision, factored out so ResolveIdentity can
// reuse it in the same store transaction. Caller holds s.mu and has loaded the
// index from vroot.
func (s *Store) claimLocked(vroot *os.Root, key, absPath string) (ClaimStatus, string, error) {
	h, ok := s.index[key]
	if !ok {
		s.index[key] = history{absPath: absPath}
		return ClaimOwned, "", nil
	}
	if h.absPath == "" || samePath(h.absPath, absPath) {
		h.absPath = absPath
		s.index[key] = h
		return ClaimOwned, "", nil
	}

	bound := h.absPath
	if _, err := os.Lstat(bound); err != nil && errors.Is(err, fs.ErrNotExist) {
		h.absPath = absPath
		s.index[key] = h
		if h.folder == "" {
			return ClaimRenamed, bound, nil
		}
		hroot, err := openVerifiedChild(vroot, h.folder, false)
		if err != nil {
			return ClaimRenamed, bound, err
		}
		defer hroot.Close()
		return ClaimRenamed, bound, writeMeta(hroot, key, absPath)
	}
	return ClaimClone, bound, nil
}

// ResolveIdentity resolves the durable identity of a .htmlclay file at first
// open, in one store transaction and without writing anything to disk. The
// caller injects the returned id into the bytes it serves; the client's own save
// is what puts it on disk. This is the whole reason serving no longer mutates a
// file.
//
// diskID is the id currently in the file's bytes ("" if absent or not a
// canonical UUID). The rules, in order:
//
//  1. If this exact absPath already owns an id-history, that identity wins over
//     whatever the disk bytes carry. A file clobbered in place by a copy of a
//     different document keeps the resident history instead of forking (model
//     B′): the pre-clobber versions stay restorable.
//  2. Otherwise a valid diskID runs the normal owned / renamed / clone claim.
//  3. A missing diskID, or a clone, mints a fresh id. A freshly minted id is
//     provisional: its only history is the first-open snapshot, which PruneAll
//     deletes if no save ever makes it durable.
func (s *Store) ResolveIdentity(absPath, diskID string) (id string, provisional bool, err error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	vroot, err := s.openVersionsRoot(true)
	if err != nil {
		return "", false, err
	}
	defer vroot.Close()
	if err := s.load(vroot); err != nil {
		return "", false, err
	}

	// Rule 1: this path already owns an id-history, so resume it.
	for k, h := range s.index {
		if samePath(h.absPath, absPath) {
			if uid, ok := IDFromKey(k); ok {
				return uid, false, nil
			}
		}
	}

	if s.afterIdentityLookup != nil {
		s.afterIdentityLookup()
	}

	// Rule 2: a valid disk id runs the normal claim.
	if IsCanonicalUUID(diskID) {
		lowered := strings.ToLower(diskID)
		status, _, cErr := s.claimLocked(vroot, "id:"+lowered, absPath)
		if cErr != nil {
			return "", false, cErr
		}
		if status != ClaimClone {
			return lowered, false, nil
		}
		// A clone falls through to mint a fresh identity.
	}

	// Rule 3: mint a fresh, provisional identity, claiming it in the same
	// transaction so a concurrently opened sibling cannot reserve the same id.
	fresh, err := htmlutil.GenerateHTMLClayID()
	if err != nil {
		return "", false, err
	}
	if _, _, cErr := s.claimLocked(vroot, "id:"+fresh, absPath); cErr != nil {
		return "", false, cErr
	}
	return fresh, true, nil
}

// SetProvisional records whether key's history is a first-open snapshot taken
// under a freshly minted identity that no save has yet made durable. A first-open
// snapshot sets it true; the first save clears it (both explicitly here, and
// implicitly because writeMeta defaults it false on the save's own backup).
func (s *Store) SetProvisional(key, absPath string, provisional bool) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	vroot, err := s.openVersionsRoot(false)
	if err != nil {
		return err
	}
	defer vroot.Close()
	ref, err := s.openHistory(vroot, key, absPath, false)
	if err != nil {
		return err
	}
	defer ref.Close()

	m, err := readMeta(ref.root)
	if err != nil {
		return err
	}
	m.Provisional = provisional
	m.UpdatedAt = time.Now().UTC().Format(time.RFC3339)
	data, err := json.MarshalIndent(m, "", "  ")
	if err != nil {
		return err
	}
	return atomicPublishBytes(ref.root, "meta.json", data)
}

// BoundPath returns the absolute path a key's history is currently bound to.
func (s *Store) BoundPath(key string) (string, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	vroot, err := s.openVersionsRoot(false)
	if err != nil {
		return "", false
	}
	defer vroot.Close()
	if err := s.load(vroot); err != nil {
		return "", false
	}
	h, ok := s.index[key]
	if !ok || h.absPath == "" {
		return "", false
	}
	return h.absPath, true
}

// HasHistory reports whether key already has at least one stored version. Used
// to decide whether a save is the first one for a file, which is when the
// existing on-disk content is versioned so the pre-Hyperclay state survives.
func (s *Store) HasHistory(key, absPath string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()

	vroot, err := s.openVersionsRoot(false)
	if err != nil {
		return false
	}
	defer vroot.Close()
	ref, err := s.openHistory(vroot, key, absPath, false)
	if err != nil {
		return false
	}
	defer ref.Close()
	entries, err := listEntries(ref.root)
	return err == nil && len(entries) > 0
}

// Rebind points an existing history at a new absolute path. Used when a file with
// a known id turns out to be a rename rather than a clone.
func (s *Store) Rebind(key, absPath string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	vroot, err := s.openVersionsRoot(false)
	if err != nil {
		return err
	}
	defer vroot.Close()
	if err := s.load(vroot); err != nil {
		return err
	}
	h, ok := s.index[key]
	if !ok {
		return ErrNoHistory
	}
	h.absPath = absPath
	s.index[key] = h
	hroot, err := openVerifiedChild(vroot, h.folder, false)
	if err != nil {
		return err
	}
	defer hroot.Close()
	return writeMeta(hroot, key, absPath)
}

// RebindTo points the history stored under key at absPath, moving the history to
// the key the file at absPath now has when that differs. A .html file keys by a
// hash of its absolute path, so a document written to a new path would otherwise
// leave its versions behind under the old key. data is the file's bytes, which
// name an id: key for a .htmlclay document. History already at the new key is
// left alone: the moved history takes a free folder name beside it.
func (s *Store) RebindTo(key string, data []byte, absPath string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	vroot, err := s.openVersionsRoot(false)
	if err != nil {
		return err
	}
	defer vroot.Close()
	if err := s.load(vroot); err != nil {
		return err
	}
	h, ok := s.index[key]
	if !ok {
		return ErrNoHistory
	}
	newKey := Key(absPath, data)
	if newKey != key {
		if other, exists := s.index[newKey]; exists && other.folder != "" && other.folder != h.folder {
			name, err := s.freeFolder(vroot, displayBase(absPath, key))
			if err != nil {
				return err
			}
			if err := vroot.Rename(h.folder, name); err != nil {
				return err
			}
			h.folder = name
		}
		delete(s.index, key)
		s.index[newKey] = h
		key = newKey
	}
	h.absPath = absPath
	s.index[key] = h
	hroot, err := openVerifiedChild(vroot, h.folder, false)
	if err != nil {
		return err
	}
	defer hroot.Close()
	return writeMeta(hroot, key, absPath)
}

// Backup publishes content as a new version of key's history, atomically.
// It reports whether a new version was actually written: identical content is
// deduped and reports false with a nil error.
func (s *Store) Backup(key, absPath string, content []byte) (bool, error) {
	_, wrote, err := s.publish(key, absPath, content, false)
	return wrote, err
}

// Keep publishes content like Backup and returns the name of the version that
// holds exactly those bytes: the newest version when it already matches, else
// the one just written. Callers that pin the result never re-read the version,
// so a version too large for Read is still kept and named.
//
// The version Keep writes stands alone: it is stored plain, never as a delta, and
// never becomes a keyframe. A kept copy is the one file a person is told to open,
// so it must read without the group around it, and the pin that follows must be
// able to point at a whole version.
func (s *Store) Keep(key, absPath string, content []byte) (string, error) {
	name, _, err := s.publish(key, absPath, content, true)
	return name, err
}

// KeepLabeled stores content as a version of key's history under label, once
// per request: a second call with the same request answers the version the
// first one made, while that version is still stored. It answers only once the
// version and its label are on disk. The caller serializes calls for one
// document.
func (s *Store) KeepLabeled(key, absPath string, content []byte, label, request string) (string, error) {
	if name, ok := s.keptFor(key, absPath, request); ok {
		return name, nil
	}
	name, _, err := s.publish(key, absPath, content, true)
	if err != nil {
		return "", err
	}
	if err := s.label(key, absPath, name, label, request); err != nil {
		return "", err
	}
	return name, nil
}

// keptFor answers the version an earlier request kept, if it is still stored.
func (s *Store) keptFor(key, absPath, request string) (string, bool) {
	if request == "" {
		return "", false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	vroot, err := s.openVersionsRoot(false)
	if err != nil {
		return "", false
	}
	defer vroot.Close()
	ref, err := s.openHistory(vroot, key, absPath, false)
	if err != nil {
		return "", false
	}
	defer ref.Close()
	m, err := readMeta(ref.root)
	if err != nil {
		return "", false
	}
	name, ok := m.Keys[request]
	if !ok {
		return "", false
	}
	entries, err := listEntries(ref.root)
	if err != nil {
		return "", false
	}
	for _, e := range entries {
		if e.Name == name {
			return name, true
		}
	}
	return "", false
}

// label records a kept version's label and the request it was kept for.
func (s *Store) label(key, absPath, name, label, request string) error {
	if label == "" && request == "" {
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	vroot, err := s.openVersionsRoot(false)
	if err != nil {
		return err
	}
	defer vroot.Close()
	ref, err := s.openHistory(vroot, key, absPath, false)
	if err != nil {
		return err
	}
	defer ref.Close()
	m, err := readMeta(ref.root)
	if err != nil {
		return err
	}
	if label != "" {
		if m.Labels == nil {
			m.Labels = map[string]string{}
		}
		m.Labels[name] = label
	}
	if request != "" {
		if m.Keys == nil {
			m.Keys = map[string]string{}
		}
		m.Keys[request] = name
	}
	m.UpdatedAt = time.Now().UTC().Format(time.RFC3339)
	data, err := json.MarshalIndent(m, "", "  ")
	if err != nil {
		return err
	}
	return atomicPublishBytes(ref.root, "meta.json", data)
}

// publish stores content under a new version id and leaves the folder in its
// steady state: the newest version and every pinned version have a plain .html
// file, and every other version is compressed.
//
// The write order is what keeps a crash from ever leaving a delta that names a
// missing keyframe: keyframe first, then the delta, then the plain twin, then the
// twins of older versions are dropped, and meta.json last. A failure to encode is
// not a failed backup: the plain file alone then holds the version.
func (s *Store) publish(key, absPath string, content []byte, standalone bool) (string, bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	vroot, err := s.openVersionsRoot(true)
	if err != nil {
		return "", false, err
	}
	defer vroot.Close()
	ref, err := s.openHistory(vroot, key, absPath, true)
	if err != nil {
		return "", false, err
	}
	defer ref.Close()

	entries, err := listEntries(ref.root)
	if err != nil {
		return "", false, err
	}
	// previous is the newest version's bytes, already read for the duplicate
	// check. previousOK is false when there is no earlier version to compare
	// against, or when the newest one could not be read.
	var previous []byte
	hasPrevious := len(entries) > 0
	previousOK := len(entries) == 0
	if hasPrevious {
		newest := entries[len(entries)-1]
		var existing []byte
		var rErr error
		if newest.plain {
			existing, rErr = ref.root.ReadFile(newest.Name)
		} else {
			existing, rErr = s.readVersion(ref, newest)
		}
		if rErr == nil {
			previous = existing
			previousOK = true
			if Hash(existing) == Hash(content) {
				return newest.Name, false, nil
			}
		}
	}

	name := s.nextName(entries)
	if !standalone && len(content) <= maxEntrySize {
		// A damaged keyframe must never block the mandatory safety copy a restore
		// takes, so a failed encode falls through to a plain, self-contained file.
		_ = s.storeEncoded(ref, entries, name, content)
	}
	if err := publishNew(ref.root, name, content); err != nil {
		return "", false, fmt.Errorf("cannot publish version: %w", err)
	}
	if after, lErr := listEntries(ref.root); lErr == nil {
		if pinned, ok := readPins(ref.root); ok {
			_ = dropStaleTwins(ref.root, after, pinned)
		}
	}
	var record []metaChange
	if previousOK {
		if change, ok := Describe(previous, hasPrevious, content); ok {
			record = []metaChange{{name: name, change: change}}
		}
	}
	if err := writeMeta(ref.root, key, absPath, record...); err != nil {
		return name, true, err
	}
	return name, true, nil
}

// nextName picks the new version's id from the listing: the clock's stamp, or, if
// the clock would sort at or before the newest entry (a system clock rollback),
// that entry's stamp with the next free collision suffix.
func (s *Store) nextName(entries []Entry) string {
	t, seq := s.now(), 0
	if len(entries) > 0 {
		newest := entries[len(entries)-1]
		if !newest.before(Entry{Time: t}) {
			t, seq = newest.Time, newest.Seq+1
		}
	}
	taken := make(map[string]bool, len(entries))
	for _, e := range entries {
		taken[e.Name] = true
	}
	for taken[entryName(t, seq)] {
		seq++
	}
	return entryName(t, seq)
}

// publishNew writes content under final beneath root: a synced temp file linked
// into place, so a crash leaves either the whole file or nothing. Filesystems
// without hard links fall back to reserve-then-rename.
func publishNew(root *os.Root, final string, content []byte) error {
	tmp, err := writeTemp(root, content)
	if err != nil {
		return err
	}
	defer root.Remove(tmp)
	if err := root.Link(tmp, final); err != nil {
		if errors.Is(err, fs.ErrExist) {
			return err
		}
		if _, sErr := root.Lstat(final); sErr == nil {
			return fs.ErrExist
		}
		if rErr := root.Rename(tmp, final); rErr != nil {
			return rErr
		}
	}
	return syncDirRoot(root)
}

// readPins returns the pinned version names and whether they are known. They are
// unknown when meta.json exists but cannot be read (held by another program on
// Windows, or damaged), and then nothing may be deleted or rewritten on their account.
func readPins(root *os.Root) (map[string]bool, bool) {
	m, err := readMeta(root)
	if err != nil {
		return map[string]bool{}, errors.Is(err, fs.ErrNotExist)
	}
	pinned := make(map[string]bool, len(m.Pinned))
	for _, name := range m.Pinned {
		pinned[name] = true
	}
	return pinned, true
}

// dropStaleTwins removes the plain file of every version that no longer needs one:
// not the newest, which the Backups folder shows as an ordinary .html, not a
// pinned version, which "Reveal in Finder" opens, and not a version with no delta
// to read instead.
func dropStaleTwins(root *os.Root, entries []Entry, pinned map[string]bool) error {
	removed := false
	var first error
	for i, e := range entries {
		if i == len(entries)-1 || !e.plain || e.delta == "" || pinned[e.Name] {
			continue
		}
		if info, err := root.Lstat(e.keyframe); err != nil || !info.Mode().IsRegular() {
			continue
		}
		if err := root.Remove(e.Name); err != nil && !errors.Is(err, fs.ErrNotExist) {
			if first == nil {
				first = err
			}
			continue
		}
		removed = true
	}
	if removed {
		if err := syncDirRoot(root); err != nil && first == nil {
			first = err
		}
	}
	return first
}

// removeVersion deletes one version's every stored file: its plain twin and its
// delta. A keyframe is not a version's own file; collectKeyframes decides those.
func removeVersion(root *os.Root, e Entry) error {
	for _, name := range []string{e.Name, e.delta} {
		if name == "" || (name == e.Name && !e.plain) {
			continue
		}
		if err := root.Remove(name); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return err
		}
	}
	return nil
}

// collectKeyframes removes every keyframe no remaining delta names. It runs after
// the versions that named them are gone, so a delta is never left pointing at a
// keyframe that has been collected.
func collectKeyframes(root *os.Root) error {
	dirents, err := readDirNames(root, ".")
	if err != nil {
		return err
	}
	used := make(map[string]bool)
	var keyframes []string
	for _, d := range dirents {
		if d.IsDir() {
			continue
		}
		if m := deltaRe.FindStringSubmatch(d.Name()); m != nil {
			used[m[2]+keyframeSuffix] = true
		} else if keyframeRe.MatchString(d.Name()) {
			keyframes = append(keyframes, d.Name())
		}
	}
	removed := false
	var first error
	for _, name := range keyframes {
		if used[name] {
			continue
		}
		if err := root.Remove(name); err != nil && !errors.Is(err, fs.ErrNotExist) {
			if first == nil {
				first = err
			}
			continue
		}
		removed = true
	}
	if removed {
		if err := syncDirRoot(root); err != nil && first == nil {
			first = err
		}
	}
	return first
}

// writeTemp writes content to a hidden same-directory temp beneath root and
// returns its relative name. The file is fsynced and closed before returning.
func writeTemp(root *os.Root, content []byte) (string, error) {
	name := ".htmlclay-ver-" + randSuffix()
	f, err := root.OpenFile(name, os.O_RDWR|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		return "", err
	}
	if _, err := f.Write(content); err != nil {
		f.Close()
		root.Remove(name)
		return "", err
	}
	if err := f.Sync(); err != nil {
		f.Close()
		root.Remove(name)
		return "", err
	}
	if err := f.Close(); err != nil {
		root.Remove(name)
		return "", err
	}
	return name, nil
}

// List returns key's versions, newest first.
func (s *Store) List(key, absPath string) ([]Entry, error) {
	return s.recent(key, absPath, -1)
}

// Recent returns key's newest n versions, newest first, with their sizes. A caller
// that looks through a few of the newest reads no more than the frame headers it
// needs, so a look at three versions does not decode a history.
func (s *Store) Recent(key, absPath string, n int) ([]Entry, error) {
	return s.recent(key, absPath, n)
}

func (s *Store) recent(key, absPath string, n int) ([]Entry, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	vroot, err := s.openVersionsRoot(false)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return nil, nil
		}
		return nil, err
	}
	defer vroot.Close()

	ref, err := s.openHistory(vroot, key, absPath, false)
	if err != nil {
		if errors.Is(err, ErrNoHistory) || errors.Is(err, fs.ErrNotExist) {
			return nil, nil
		}
		return nil, err
	}
	defer ref.Close()

	entries, err := listEntries(ref.root)
	if err != nil {
		return nil, err
	}
	if n >= 0 && len(entries) > n {
		entries = entries[len(entries)-n:]
	}
	entries = entriesWithPins(ref, entries)
	for i, j := 0, len(entries)-1; i < j; i, j = i+1, j-1 {
		entries[i], entries[j] = entries[j], entries[i]
	}
	return s.withSizes(ref, entries), nil
}

// Count returns how many versions the document at absPath keeps and the name of
// the newest. data is the document's bytes while it is on disk, and nil once it is
// gone; a document whose bytes name no history of its own is found through the
// history bound to its path, exactly as Page finds it. It reads no version.
func (s *Store) Count(absPath string, data []byte) (int, string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	vroot, err := s.openVersionsRoot(false)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return 0, "", nil
		}
		return 0, "", err
	}
	defer vroot.Close()
	if err := s.load(vroot); err != nil {
		return 0, "", err
	}

	key := Key(absPath, data)
	entries, ref, err := s.pageEntries(vroot, key)
	if err != nil {
		return 0, "", err
	}
	if len(entries) == 0 {
		if bound, ok := s.keyBoundTo(absPath); ok && bound != key {
			if ref != nil {
				ref.Close()
			}
			if entries, ref, err = s.pageEntries(vroot, bound); err != nil {
				return 0, "", err
			}
		}
	}
	if ref != nil {
		ref.Close()
	}
	if len(entries) == 0 {
		return 0, "", nil
	}
	newest := entries[0]
	for _, e := range entries[1:] {
		if orderOf(e).newerThan(orderOf(newest)) {
			newest = e
		}
	}
	return len(entries), newest.Name, nil
}

// entriesWithPins marks the versions meta.json names as kept until the user
// deletes them, and attaches the description recorded for each. It only reads.
func entriesWithPins(ref *historyRef, entries []Entry) []Entry {
	m, err := readMeta(ref.root)
	if err != nil {
		return entries
	}
	for i := range entries {
		entries[i].Pinned = false
		entries[i].Change = nil
		entries[i].Label = m.Labels[entries[i].Name]
	}
	for _, name := range m.Pinned {
		for i := range entries {
			if entries[i].Name == name {
				entries[i].Pinned = true
				break
			}
		}
	}
	for i := range entries {
		if change, ok := m.Changes[entries[i].Name]; ok {
			change := change
			entries[i].Change = &change
		}
	}
	return entries
}

// versionOrder is the whole ordering key of one version: the instant it was
// written, then its collision suffix, then its name. The suffix separates two
// versions written in one millisecond, and the name separates two readings of
// one instant (an offset name and the legacy `Z` name), so the key is total and
// a page boundary can never repeat or skip a row.
type versionOrder struct {
	instant time.Time
	seq     int
	id      string
}

func orderOf(e Entry) versionOrder {
	return versionOrder{instant: e.Time, seq: e.Seq, id: e.Name}
}

// newerThan is the one comparison: newest first by instant, then suffix, then
// name. Both the sort and the before cursor use it, so a cursor always lands
// where the listing put that version.
func (o versionOrder) newerThan(other versionOrder) bool {
	if !o.instant.Equal(other.instant) {
		return o.instant.After(other.instant)
	}
	if o.seq != other.seq {
		return o.seq > other.seq
	}
	return o.id > other.id
}

// Page returns up to limit versions of the document at absPath, newest first,
// starting after the before cursor.
//
// data is the document's bytes while it is on disk, and nil once it is gone. A
// document that is gone, or whose bytes name no history of their own, is found
// through the history already bound to its path, so its versions stay readable:
// a .htmlclay file a program saved before its page did carries no id on disk,
// and its versions are kept under the id minted when it was opened. Nothing
// here creates the document, a history folder, a version or a pin, and no stored
// format changes.
//
// An empty before starts at the newest version. Any other value names one
// version, and a version's name carries its whole ordering key, so the next
// page starts where the last one ended even when the cursor's own version has
// since been pruned.
func (s *Store) Page(absPath string, data []byte, before string, limit int) ([]Entry, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	var cursor versionOrder
	if before != "" {
		at, seq, err := ParseEntryName(before)
		if err != nil {
			return nil, err
		}
		cursor = versionOrder{instant: at, seq: seq, id: before}
	}

	vroot, err := s.openVersionsRoot(false)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return nil, nil
		}
		return nil, err
	}
	defer vroot.Close()
	if err := s.load(vroot); err != nil {
		return nil, err
	}

	key := Key(absPath, data)
	entries, ref, err := s.pageEntries(vroot, key)
	if err != nil {
		return nil, err
	}
	if ref != nil {
		defer ref.Close()
	}
	if len(entries) == 0 {
		if bound, ok := s.keyBoundTo(absPath); ok && bound != key {
			if entries, ref, err = s.pageEntries(vroot, bound); err != nil {
				return nil, err
			}
			if ref != nil {
				defer ref.Close()
			}
		}
	}

	sort.Slice(entries, func(i, j int) bool {
		return orderOf(entries[i]).newerThan(orderOf(entries[j]))
	})
	if before != "" {
		older := make([]Entry, 0, len(entries))
		for _, e := range entries {
			if cursor.newerThan(orderOf(e)) {
				older = append(older, e)
			}
		}
		entries = older
	}
	if limit >= 0 && len(entries) > limit {
		entries = entries[:limit]
	}
	return s.withSizes(ref, entries), nil
}

// Newest returns the key the document at absPath is filed under, its newest
// kept version and that version's bytes. The document need not exist: a missing
// file's history is found through the path bound to it. It only reads, so no
// history folder, version or pin is created.
func (s *Store) Newest(absPath string) (string, Entry, []byte, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	vroot, err := s.openVersionsRoot(false)
	if err != nil {
		return "", Entry{}, nil, err
	}
	defer vroot.Close()
	if err := s.load(vroot); err != nil {
		return "", Entry{}, nil, err
	}

	key := Key(absPath, nil)
	h, ok := s.index[key]
	if !ok || h.folder == "" {
		bound, found := s.keyBoundTo(absPath)
		if !found {
			return "", Entry{}, nil, ErrNoHistory
		}
		key, h, ok = bound, s.index[bound], true
	}
	if !ok || h.folder == "" {
		return "", Entry{}, nil, ErrNoHistory
	}

	root, err := openVerifiedChild(vroot, h.folder, false)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return "", Entry{}, nil, ErrNoHistory
		}
		return "", Entry{}, nil, err
	}
	defer root.Close()
	entries, err := listEntries(root)
	if err != nil {
		return "", Entry{}, nil, err
	}
	if len(entries) == 0 {
		return "", Entry{}, nil, ErrNoHistory
	}
	ref := &historyRef{folder: h.folder, root: root}
	newest := entries[len(entries)-1]
	data, err := s.readVersion(ref, newest)
	if err != nil {
		return "", Entry{}, nil, err
	}
	return key, newest, data, nil
}

// pageEntries reads one history as a read leaves it: the versions stay in the
// order the listing put them in, and no folder is renamed because the document
// changed its name. The returned ref is open for the caller to read frame headers
// through; the caller closes it, and it is nil when key has no history.
func (s *Store) pageEntries(vroot *os.Root, key string) ([]Entry, *historyRef, error) {
	h, ok := s.index[key]
	if !ok || h.folder == "" {
		return nil, nil, nil
	}
	root, err := openVerifiedChild(vroot, h.folder, false)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return nil, nil, nil
		}
		return nil, nil, err
	}
	ref := &historyRef{folder: h.folder, root: root}
	entries, err := listEntries(root)
	if err != nil {
		ref.Close()
		return nil, nil, err
	}
	return entriesWithPins(ref, entries), ref, nil
}

// keyBoundTo is the key whose history is bound to absPath. The smallest key
// wins so two keys bound to one path answer the same order every time.
func (s *Store) keyBoundTo(absPath string) (string, bool) {
	found := ""
	for key, h := range s.index {
		if h.absPath == "" || !samePath(h.absPath, absPath) {
			continue
		}
		if found == "" || key < found {
			found = key
		}
	}
	return found, found != ""
}

// Pin marks name as kept until the user deletes it. A pinned version survives
// every pruning rule, so the one copy of data the guard kept can never be aged
// out from under it. Pinning is idempotent, and a name that is not a version in
// this history is refused rather than recorded.
func (s *Store) Pin(key, absPath, name string) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	if _, _, err := ParseEntryName(name); err != nil {
		return err
	}
	vroot, err := s.openVersionsRoot(false)
	if err != nil {
		return err
	}
	defer vroot.Close()
	ref, err := s.openHistory(vroot, key, absPath, false)
	if err != nil {
		return err
	}
	defer ref.Close()

	entries, err := listEntries(ref.root)
	if err != nil {
		return err
	}
	var found *Entry
	for i, e := range entries {
		if e.Name == name {
			found = &entries[i]
			break
		}
	}
	if found == nil {
		return fmt.Errorf("no version named %q in this history: %w", name, fs.ErrNotExist)
	}
	// A kept copy is found by path and opened by a person, so the version must
	// exist as a plain file before the pin that protects it is recorded.
	if !found.plain {
		content, rErr := s.readVersion(ref, *found)
		if rErr != nil {
			return rErr
		}
		if err := publishNew(ref.root, name, content); err != nil && !errors.Is(err, fs.ErrExist) {
			return err
		}
	}
	m, err := readMeta(ref.root)
	if err != nil {
		return err
	}
	for _, pinned := range m.Pinned {
		if pinned == name {
			return nil
		}
	}
	m.Pinned = append(m.Pinned, name)
	return publishMeta(ref.root, m)
}

// Unpin stops keeping name until the user deletes it. Unpinning a version that
// was not pinned is not an error; a name that is not a version in this history
// is refused with fs.ErrNotExist.
func (s *Store) Unpin(key, absPath, name string) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	if _, _, err := ParseEntryName(name); err != nil {
		return err
	}
	vroot, err := s.openVersionsRoot(false)
	if err != nil {
		return err
	}
	defer vroot.Close()
	ref, err := s.openHistory(vroot, key, absPath, false)
	if err != nil {
		return err
	}
	defer ref.Close()

	entries, err := listEntries(ref.root)
	if err != nil {
		return err
	}
	found := false
	for _, e := range entries {
		if e.Name == name {
			found = true
			break
		}
	}
	if !found {
		return fs.ErrNotExist
	}
	m, err := readMeta(ref.root)
	if err != nil {
		return err
	}
	kept := make([]string, 0, len(m.Pinned))
	for _, pinned := range m.Pinned {
		if pinned != name {
			kept = append(kept, pinned)
		}
	}
	if len(kept) == len(m.Pinned) {
		return nil
	}
	m.Pinned = kept
	return publishMeta(ref.root, m)
}

// Pinned returns the entries of key's history that are kept until the user
// deletes them.
func (s *Store) Pinned(key, absPath string) ([]string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	vroot, err := s.openVersionsRoot(false)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return nil, nil
		}
		return nil, err
	}
	defer vroot.Close()
	ref, err := s.openHistory(vroot, key, absPath, false)
	if err != nil {
		if errors.Is(err, ErrNoHistory) || errors.Is(err, fs.ErrNotExist) {
			return nil, nil
		}
		return nil, err
	}
	defer ref.Close()
	m, err := readMeta(ref.root)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return nil, nil
		}
		return nil, err
	}
	return m.Pinned, nil
}

// KeptHistory is one document's kept copies: the history folder that holds them,
// the document the history is bound to, and the versions the user has not deleted.
type KeptHistory struct {
	Folder  string
	Name    string
	AbsPath string
	Entries []Entry
}

// ErrNotKept is returned when a version is not one of the kept copies.
var ErrNotKept = errors.New("version is not a kept copy")

// openKept opens the history folder named folder beneath vroot and reads its
// meta. A folder that is not listed, is a symlink, or is not a directory is
// refused, so nothing outside the store can be reached through this path.
func openKept(vroot *os.Root, folder string) (*os.Root, meta, error) {
	dirents, err := readDirNames(vroot, ".")
	if err != nil {
		return nil, meta{}, err
	}
	listed := false
	for _, d := range dirents {
		if d.IsDir() && d.Name() == folder {
			listed = true
			break
		}
	}
	if !listed {
		return nil, meta{}, ErrNoHistory
	}
	hroot, err := openVerifiedChild(vroot, folder, false)
	if err != nil {
		return nil, meta{}, err
	}
	m, err := readMeta(hroot)
	if err != nil {
		hroot.Close()
		return nil, meta{}, err
	}
	return hroot, m, nil
}

// removeKept deletes the kept copies for which drop returns true. The pin is
// dropped from meta.json before any file is removed, so a crash between the two
// leaves an ordinary unpinned version rather than a pin pointing at nothing.
// Only names in meta.Pinned can be removed.
func removeKept(hroot *os.Root, m meta, drop func(name string) bool) (int, error) {
	entries, err := listEntries(hroot)
	if err != nil {
		return 0, err
	}
	present := make(map[string]bool, len(entries))
	for _, e := range entries {
		present[e.Name] = true
	}
	var keep, remove []string
	for _, name := range m.Pinned {
		switch {
		case !present[name]:
		case drop(name):
			remove = append(remove, name)
		default:
			keep = append(keep, name)
		}
	}
	if len(remove) == 0 {
		return 0, ErrNotKept
	}
	m.Pinned = keep
	if err := publishMeta(hroot, m); err != nil {
		return 0, err
	}
	versions := make(map[string]Entry, len(entries))
	for _, e := range entries {
		versions[e.Name] = e
	}
	for _, name := range remove {
		if err := removeVersion(hroot, versions[name]); err != nil {
			return 0, err
		}
	}
	if err := syncDirRoot(hroot); err != nil {
		return 0, err
	}
	return len(remove), collectKeyframes(hroot)
}

// ListKept returns every kept copy in the store, newest version first per
// document, with the documents sorted by name. A document with nothing kept is
// omitted, and a pin whose file is gone from disk is not listed.
func (s *Store) ListKept() ([]KeptHistory, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	vroot, err := s.openVersionsRoot(false)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return nil, nil
		}
		return nil, err
	}
	defer vroot.Close()

	dirents, err := readDirNames(vroot, ".")
	if err != nil {
		return nil, err
	}
	var kept []KeptHistory
	for _, d := range dirents {
		if !d.IsDir() {
			continue
		}
		hroot, err := openVerifiedChild(vroot, d.Name(), false)
		if err != nil {
			continue
		}
		m, mErr := readMeta(hroot)
		if mErr != nil || len(m.Pinned) == 0 {
			hroot.Close()
			continue
		}
		entries, err := listEntries(hroot)
		if err != nil {
			hroot.Close()
			continue
		}
		pinned := make(map[string]bool, len(m.Pinned))
		for _, name := range m.Pinned {
			pinned[name] = true
		}
		var history []Entry
		for i := len(entries) - 1; i >= 0; i-- {
			if !pinned[entries[i].Name] {
				continue
			}
			entries[i].Pinned = true
			history = append(history, entries[i])
		}
		history = s.withSizes(&historyRef{folder: d.Name(), root: hroot}, history)
		hroot.Close()
		if len(history) == 0 {
			continue
		}
		kept = append(kept, KeptHistory{
			Folder:  d.Name(),
			Name:    m.Name,
			AbsPath: m.AbsPath,
			Entries: history,
		})
	}
	sort.Slice(kept, func(i, j int) bool { return kept[i].Name < kept[j].Name })
	return kept, nil
}

// DeleteKept removes one kept copy: the pin and the file both go. Other versions
// of the document are left alone, and a name that is not a kept copy is refused.
func (s *Store) DeleteKept(folder, name string) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	if _, _, err := ParseEntryName(name); err != nil {
		return ErrNotKept
	}
	vroot, err := s.openVersionsRoot(false)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return ErrNoHistory
		}
		return err
	}
	defer vroot.Close()

	hroot, m, err := openKept(vroot, folder)
	if err != nil {
		return err
	}
	defer hroot.Close()
	if _, err := removeKept(hroot, m, func(n string) bool { return n == name }); err != nil {
		return err
	}
	s.ensureNewestTwin(&historyRef{folder: folder, root: hroot})
	return nil
}

// DeleteKeptNames removes the named kept copies of one document and reports how
// many files were deleted. A name that is no longer pinned is skipped, and an
// unpinned version of that document is untouched.
func (s *Store) DeleteKeptNames(folder string, names []string) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	drop := make(map[string]bool, len(names))
	for _, name := range names {
		if _, _, err := ParseEntryName(name); err != nil {
			return 0, ErrNotKept
		}
		drop[name] = true
	}

	vroot, err := s.openVersionsRoot(false)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return 0, ErrNoHistory
		}
		return 0, err
	}
	defer vroot.Close()

	hroot, m, err := openKept(vroot, folder)
	if err != nil {
		return 0, err
	}
	defer hroot.Close()
	n, err := removeKept(hroot, m, func(name string) bool { return drop[name] })
	if err != nil {
		return 0, err
	}
	s.ensureNewestTwin(&historyRef{folder: folder, root: hroot})
	return n, nil
}

// ensureNewestTwin gives the newest version its plain file back after a kept copy
// is deleted. The newest version is the one the Backups folder shows as an ordinary
// .html, and deleting a kept copy is the one removal that can leave it compressed.
func (s *Store) ensureNewestTwin(ref *historyRef) {
	entries, err := listEntries(ref.root)
	if err != nil || len(entries) == 0 {
		return
	}
	newest := entries[len(entries)-1]
	if newest.plain {
		return
	}
	content, err := s.readVersion(ref, newest)
	if err != nil {
		return
	}
	if err := publishNew(ref.root, newest.Name, content); err != nil && !errors.Is(err, fs.ErrExist) {
		return
	}
}

// KeptPath returns the on-disk path of one kept copy. It answers only for a name
// that is pinned and still present, so a caller can serve exactly what the user
// has kept and nothing else.
func (s *Store) KeptPath(folder, name string) (string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	vroot, err := s.openVersionsRoot(false)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return "", ErrNotKept
		}
		return "", err
	}
	defer vroot.Close()

	hroot, m, err := openKept(vroot, folder)
	if err != nil {
		if errors.Is(err, ErrNoHistory) || errors.Is(err, fs.ErrNotExist) {
			return "", ErrNotKept
		}
		return "", err
	}
	defer hroot.Close()

	listed := false
	for _, pinned := range m.Pinned {
		if pinned == name {
			listed = true
			break
		}
	}
	if !listed {
		return "", ErrNotKept
	}
	entries, err := listEntries(hroot)
	if err != nil {
		return "", err
	}
	for _, e := range entries {
		if e.Name != name {
			continue
		}
		// The answer is a path a person opens, so a version stored only as a delta
		// gets its plain twin before it is named.
		if !e.plain {
			content, rErr := s.readVersion(&historyRef{folder: folder, root: hroot}, e)
			if rErr != nil {
				return "", rErr
			}
			if err := publishNew(hroot, name, content); err != nil && !errors.Is(err, fs.ErrExist) {
				return "", err
			}
		}
		return filepath.Join(s.baseDir, folder, name), nil
	}
	return "", ErrNotKept
}

// Read returns the bytes of one version. name must be exactly one generated
// filename; the file is opened beneath the resolved history root through os.Root
// so a swapped symlink cannot escape, and must be a regular file.
func (s *Store) Read(key, absPath, name string) ([]byte, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	if _, _, err := ParseEntryName(name); err != nil {
		return nil, err
	}

	vroot, err := s.openVersionsRoot(false)
	if err != nil {
		return nil, err
	}
	defer vroot.Close()

	ref, err := s.openHistory(vroot, key, absPath, false)
	if err != nil {
		return nil, err
	}
	defer ref.Close()

	entry, err := findEntry(ref.root, name)
	if err != nil {
		return nil, err
	}
	return s.readVersion(ref, entry)
}

func readEntry(hroot *os.Root, name string) ([]byte, error) {
	if info, lErr := hroot.Lstat(name); lErr != nil {
		return nil, lErr
	} else if !info.Mode().IsRegular() {
		return nil, ErrNotRegular
	}

	f, err := hroot.Open(name)
	if err != nil {
		return nil, err
	}
	defer f.Close()

	info, err := f.Stat()
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() {
		return nil, ErrNotRegular
	}
	if info.Size() > maxEntrySize {
		return nil, fmt.Errorf("version is larger than %d bytes", int64(maxEntrySize))
	}

	return io.ReadAll(io.LimitReader(f, maxEntrySize))
}

// MaybePrune prunes key's history at most once per hour. Called opportunistically
// after a successful backup, on the store lock only, never inside the file lock.
func (s *Store) MaybePrune(key, absPath string) {
	s.mu.Lock()
	defer s.mu.Unlock()

	if last, ok := s.lastPrune[key]; ok && time.Since(last) < pruneInterval {
		return
	}
	vroot, err := s.openVersionsRoot(false)
	if err != nil {
		return
	}
	defer vroot.Close()
	ref, err := s.openHistory(vroot, key, absPath, false)
	if err != nil {
		return
	}
	defer ref.Close()
	s.lastPrune[key] = time.Now()
	s.pruneDir(ref, time.Now())
}

// PruneAll prunes every history, including folders left behind by a failed
// rename. Called once at startup. A history whose folder is a symlink or is
// otherwise not a real directory is refused, deleting nothing.
//
// The store lock is taken per history, not for the whole sweep: the first run
// after an update can delete thousands of files, and a save must wait for one
// history at most rather than for all of them.
func (s *Store) PruneAll() {
	s.mu.Lock()
	vroot, err := s.openVersionsRoot(false)
	if err != nil {
		s.mu.Unlock()
		return
	}
	if err := s.load(vroot); err != nil {
		vroot.Close()
		s.mu.Unlock()
		return
	}
	dirents, err := readDirNames(vroot, ".")
	vroot.Close()
	if err != nil {
		s.mu.Unlock()
		return
	}
	var folders []string
	for _, d := range dirents {
		if d.IsDir() {
			folders = append(folders, d.Name())
		}
	}
	s.mu.Unlock()

	now := time.Now()
	for _, folder := range folders {
		s.mu.Lock()
		s.pruneFolder(folder, now)
		s.mu.Unlock()
	}
}

// pruneFolder prunes one history beneath the versions directory, deleting a
// provisional history whole once it has aged out. Caller holds s.mu.
func (s *Store) pruneFolder(folder string, now time.Time) {
	vroot, err := s.openVersionsRoot(false)
	if err != nil {
		return
	}
	defer vroot.Close()
	hroot, err := openVerifiedChild(vroot, folder, false)
	if err != nil {
		return
	}
	m, mErr := readMeta(hroot)

	// A provisional history is a first-open snapshot that no save ever made
	// durable. Once it ages out, delete it whole (pruneDir only trims within a
	// history and always keeps MinKeep, so a one-entry snapshot is otherwise
	// immortal). Deleting an opened-but-never-saved file's snapshot is
	// deliberate: recovery of pre-first-save state is best-effort. A pin is the
	// exception: it marks real data the guard kept, so a pinned history is never
	// reclaimed this way.
	if mErr == nil && m.Provisional && len(m.Pinned) == 0 && provisionalExpired(m.UpdatedAt, now) {
		hroot.Close()
		if rErr := vroot.RemoveAll(folder); rErr == nil {
			if h, ok := s.index[m.Key]; ok && h.folder == folder {
				delete(s.index, m.Key)
			}
		}
		return
	}

	s.pruneDir(&historyRef{folder: folder, root: hroot}, now)
	if mErr == nil && m.Key != "" {
		s.lastPrune[m.Key] = now
	}
	hroot.Close()
}

// provisionalExpired reports whether a provisional history's last update is older
// than ProvisionalMaxAge. An unparseable stamp is treated as not expired, so a
// malformed meta never triggers deletion.
func provisionalExpired(updatedAt string, now time.Time) bool {
	t, err := time.Parse(time.RFC3339, updatedAt)
	if err != nil {
		return false
	}
	return now.Sub(t) > ProvisionalMaxAge
}

// pruneDir thins one history to the tiered schedule and leaves the folder in its
// steady state: every version the schedule does not keep loses its plain twin and
// its delta, the newest unpinned MinKeep are always retained, stale twins go, and
// finally the keyframes no remaining delta names.
//
// A pinned version is never thinned and does not count toward MinKeep: it is kept
// in addition to the newest ones. A legacy plain version is self-contained, so the
// schedule applies to it too, and deleting one affects nothing else. Deletion goes
// through the opened history root, so it can never resolve outside the store.
//
// A version left behind by a thinning no longer has the predecessor its summary
// was worked out against, so its change is recomputed against the nearest
// surviving earlier version, and meta.json is written once with those.
func (s *Store) pruneDir(ref *historyRef, now time.Time) {
	hroot := ref.root
	entries, err := listEntries(hroot)
	if err != nil {
		return
	}
	// Pins live in meta.json. When it exists but cannot be read, the pins are
	// unknown, and thinning could delete the copies the data guard kept, so this
	// history is left alone until meta.json reads again.
	pinned, ok := readPins(hroot)
	if !ok {
		return
	}
	// Pinned versions never take a schedule slot: one that did would push out the
	// ordinary version of its hour, day, week or month, and deleting the kept copy
	// later would then leave that whole period empty.
	// A labeled version (typing a page kept because it could not place it) is thinned on the
	// same schedule, but among labeled versions only: a later save in its hour never pushes it
	// out, because the browser journal that held the typing is gone once it is kept.
	labels := map[string]string{}
	if m, err := readMeta(hroot); err == nil && m.Labels != nil {
		labels = m.Labels
	}
	var unpinned, labeled []Entry
	for _, e := range entries {
		switch {
		case pinned[e.Name]:
		case labels[e.Name] != "":
			labeled = append(labeled, e)
		default:
			unpinned = append(unpinned, e)
		}
	}
	labeledTimes := make([]time.Time, len(labeled))
	for i, e := range labeled {
		labeledTimes[i] = e.Time
	}
	labeledRetained := Retained(labeledTimes, now, time.UTC)
	times := make([]time.Time, len(unpinned))
	for i, e := range unpinned {
		times[i] = e.Time
	}
	retained := Retained(times, now, time.UTC)
	removed := make(map[string]bool)
	for i := len(unpinned) - 1; i >= 0; i-- {
		if len(unpinned)-i <= MinKeep || retained[i] {
			continue
		}
		removeVersion(hroot, unpinned[i])
		removed[unpinned[i].Name] = true
	}
	for i, e := range labeled {
		if !labeledRetained[i] {
			removeVersion(hroot, e)
			removed[e.Name] = true
		}
	}
	syncDirRoot(hroot)
	if after, err := listEntries(hroot); err == nil {
		dropStaleTwins(hroot, after, pinned)
	}
	collectKeyframes(hroot)
	s.recomputeChanges(ref, entries, removed)
}

// recomputeChanges rewrites the change recorded for every surviving version
// whose immediate predecessor a thinning removed, so its summary still
// describes the difference from a version a person can compare against. A
// survivor with no earlier survivor is the history's first version again.
//
// The pins were read before the thinning and meta.json is only rewritten through
// writeMeta, which refuses to rewrite one it cannot read.
func (s *Store) recomputeChanges(ref *historyRef, before []Entry, removed map[string]bool) {
	if len(removed) == 0 {
		return
	}
	var record []metaChange
	for i, e := range before {
		if i == 0 || removed[e.Name] || !removed[before[i-1].Name] {
			continue
		}
		change := Change{First: true}
		if earlier := nearestSurvivor(before, i, removed); earlier != nil {
			was, wasErr := s.readVersion(ref, *earlier)
			now, nowErr := s.readVersion(ref, e)
			if wasErr != nil || nowErr != nil {
				continue
			}
			described, ok := Describe(was, true, now)
			if !ok {
				continue
			}
			change = described
		}
		record = append(record, metaChange{name: e.Name, change: change})
	}
	if len(record) == 0 {
		return
	}
	m, err := readMeta(ref.root)
	if err != nil {
		return
	}
	_ = writeMeta(ref.root, m.Key, m.AbsPath, record...)
}

// nearestSurvivor is the latest version before index i that the thinning kept,
// or nil when every earlier version was removed.
func nearestSurvivor(entries []Entry, i int, removed map[string]bool) *Entry {
	for k := i - 1; k >= 0; k-- {
		if !removed[entries[k].Name] {
			return &entries[k]
		}
	}
	return nil
}

// PublishBytes writes data as name beneath root durably: a synced temp file renamed over name, then
// the folder synced. Other private stores beside the versions (recovery copies) use it.
func PublishBytes(root *os.Root, name string, data []byte) error {
	return atomicPublishBytes(root, name, data)
}

// SyncRoot syncs the folder root names, so a file just created in it survives a crash.
func SyncRoot(root *os.Root) error {
	return syncDirRoot(root)
}
