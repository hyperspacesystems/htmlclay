// Package htmlfileapps installs a .htmlclay document as its own desktop app: the
// install records, the launcher bundle a Mac app is made of, and the socket a
// running launcher asks for its document on. The host is the only authority: a
// launcher holds no URL, no port and no trust, only its install id.
package htmlfileapps

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strings"
	"sync"
	"time"
	"unicode"

	"github.com/panphora/htmlclay/internal/codeset"
	"github.com/panphora/htmlclay/internal/htmlutil"
	"github.com/panphora/htmlclay/internal/jsonkeep"
	"github.com/panphora/htmlclay/internal/macfs"
	"github.com/panphora/htmlclay/internal/platform"
	"github.com/panphora/htmlclay/internal/tier"
)

// The store is installed-v2.json, version 2. Version 1's installed.json is
// never written, so an older Hyperclay Desktop keeps opening the apps it knew. It is
// read whole when installed-v2.json does not exist yet, and at every later
// start for the apps an older Hyperclay Desktop installed after a downgrade.
const (
	storeVersion   = 2
	storeV1Version = 1
	storeFileName  = "installed-v2.json"
	storeV1Name    = "installed.json"
)

// MaxAccepted is how many code versions an app's accepted list keeps; the
// oldest drops off.
const MaxAccepted = 8

// Owner is whose app it is, decided once at install.
type Owner string

const (
	OwnerYours     Owner = "yours"
	OwnerElsewhere Owner = "elsewhere"
)

// Record is one installed HTML file app.
type Record struct {
	ID           string    `json:"id"`
	Name         string    `json:"name"`
	DocumentPath string    `json:"documentPath"`
	DocumentID   string    `json:"documentId,omitempty"`
	LauncherPath string    `json:"launcherPath"`
	BundleID     string    `json:"bundleId,omitempty"`
	CDHash       string    `json:"cdhash,omitempty"`
	InstalledAt  time.Time `json:"installedAt"`
	// Bookmark is macOS bookmark data for the HTML file, which keeps finding it
	// after a move or rename in Finder. FolderBookmark is bookmark data for the
	// file's parent folder, used as a fallback after a rename-save + rename.
	Bookmark       []byte `json:"bookmark,omitempty"`
	FolderBookmark []byte `json:"folderBookmark,omitempty"`
	// Address is the app's own address label, which it keeps for good.
	Address string `json:"address,omitempty"`
	// Owner is set at install and changed only by Claim and by Locate on a
	// different file. Claimed is "I made this" on a marked file: the app is
	// yours, and its first full access asks for the typed phrase.
	Owner   Owner `json:"owner"`
	Claimed bool  `json:"claimed,omitempty"`
	// Mark is the digest of the download mark the file carried when Hyperclay Desktop
	// last accepted it, empty for none.
	Mark string    `json:"mark,omitempty"`
	Code CodeState `json:"code"`
	// Loader is the loader version in the Mac bundle: 0 for a bundle that
	// holds a full copy of the window program, and always 0 elsewhere.
	Loader int `json:"loader,omitempty"`
	// Windowless marks a headless service, which has no app window and no
	// desktop launcher. ServiceName is the name it provides, and Provides what
	// it declared.
	Windowless  bool         `json:"windowless,omitempty"`
	ServiceName string       `json:"serviceName,omitempty"`
	Provides    *ServiceSpec `json:"provides,omitempty"`
	// Extra holds the keys a later Hyperclay Desktop wrote, written back unchanged.
	Extra map[string]json.RawMessage `json:"-"`
}

// IsService reports whether the record is a headless service.
func (r Record) IsService() bool { return r.Windowless && r.ServiceName != "" }

// CodeState is what code the app may run with its grants.
type CodeState struct {
	// Accepted holds the version 2 hashes this app may run, newest last, at
	// most MaxAccepted. Pending is a hash waiting for the person's answer.
	Accepted []string `json:"accepted,omitempty"`
	Pending  string   `json:"pending,omitempty"`
	// Reach is the origins found in the newest accepted code, for an app from
	// elsewhere.
	Reach []string `json:"reach,omitempty"`
	// Edited is set once an outside edit lands and never cleared; Ran lists the
	// programs the app has started under full access.
	Edited bool                       `json:"edited,omitempty"`
	Ran    []string                   `json:"ran,omitempty"`
	Extra  map[string]json.RawMessage `json:"-"`
}

func (r *Record) UnmarshalJSON(data []byte) error {
	type plain Record
	var p plain
	extra, err := jsonkeep.Split(data, &p)
	if err != nil {
		return err
	}
	*r = Record(p)
	r.Extra = extra
	return nil
}

func (r Record) MarshalJSON() ([]byte, error) {
	type plain Record
	return jsonkeep.Join(plain(r), r.Extra)
}

func (c *CodeState) UnmarshalJSON(data []byte) error {
	type plain CodeState
	var p plain
	extra, err := jsonkeep.Split(data, &p)
	if err != nil {
		return err
	}
	*c = CodeState(p)
	c.Extra = extra
	return nil
}

func (c CodeState) MarshalJSON() ([]byte, error) {
	type plain CodeState
	return jsonkeep.Join(plain(c), c.Extra)
}

// Accept adds hash to the accepted list, newest last, keeping MaxAccepted.
func (c *CodeState) Accept(hash string) {
	if hash == "" {
		return
	}
	list := slices.DeleteFunc(slices.Clone(c.Accepted), func(h string) bool { return h == hash })
	list = append(list, hash)
	if len(list) > MaxAccepted {
		list = list[len(list)-MaxAccepted:]
	}
	c.Accepted = list
}

type storeFile struct {
	Apps []Record `json:"apps"`
}

// recordV1 is a record as version 1 wrote it in installed.json.
type recordV1 struct {
	ID           string    `json:"id"`
	Name         string    `json:"name"`
	DocumentPath string    `json:"documentPath"`
	DocumentID   string    `json:"documentId,omitempty"`
	LauncherPath string    `json:"launcherPath"`
	BundleID     string    `json:"bundleId,omitempty"`
	CDHash       string    `json:"cdhash,omitempty"`
	InstalledAt  time.Time `json:"installedAt"`
	Origin       string    `json:"origin,omitempty"`
	Bookmark     []byte    `json:"bookmark,omitempty"`
}

type storeFileV1 struct {
	Version int        `json:"version"`
	Apps    []recordV1 `json:"apps"`
}

// Where an app's HTML file came from, as the install question names it.
const (
	OriginMine      = "mine"
	OriginEcosystem = "ecosystem"
	OriginTeam      = "team"
	OriginUnknown   = "unknown"
)

// ErrNoApp is an install id the store does not hold.
var ErrNoApp = errors.New("htmlfileapps: no such app")

// Store is <configDir>/apps/installed-v2.json. Every method is safe for concurrent use.
type Store struct {
	mu    sync.Mutex
	path  string
	apps  []Record
	extra map[string]json.RawMessage
	added []string // the ids migrateV1 took from installed.json at this start, for Open
}

var validID = regexp.MustCompile(`^[0-9a-f]{16}$`)

// ValidID reports whether id has the shape NewID makes.
func ValidID(id string) bool { return validID.MatchString(id) }

// NewID returns 16 lowercase hex characters.
func NewID() string {
	var b [8]byte
	if _, err := rand.Read(b[:]); err != nil {
		panic(err)
	}
	return hex.EncodeToString(b[:])
}

// AppsFolderName is the folder every Mac launcher goes in.
const AppsFolderName = "Hyperclay Desktop Apps"

// MacAppsFolder is where every launcher goes: Hyperclay Desktop Apps inside the account's
// own ~/Applications, where Claude's and Chrome's apps go too. Each account keeps
// its own apps, and installing never needs an administrator.
func MacAppsFolder(home string) string {
	return filepath.Join(home, "Applications", AppsFolderName)
}

// Seal is what building a launcher produced.
type Seal struct {
	LauncherPath string
	BundleID     string
	CDHash       string
	Loader       int
}

// Dir is the folder every htmlfileapps file lives in under the host's config folder.
func Dir(configDir string) string { return filepath.Join(configDir, "apps") }

// FirstSight is the tier store's first sight of a path: whether the file
// carried a download mark when Hyperclay Desktop first saw it.
type FirstSight func(path string) (tier.SeenRecord, bool)

// OpenStore is OpenStoreSeen with no first sights to read.
func OpenStore(configDir string) (*Store, error) { return OpenStoreSeen(configDir, nil) }

// OpenStoreSeen reads the store, or starts an empty one when the file is
// missing. The first time, when only version 1's installed.json exists, it
// migrates every record into installed-v2.json, deciding whose app each is as
// install does, with seen for the first sights; installed.json stays as it was.
// At a later start it adds the records of installed.json whose apps it lacks
// and whose launcher is still there: apps an older Hyperclay Desktop installed after
// a downgrade. An installed.json it cannot read then changes nothing.
func OpenStoreSeen(configDir string, seen FirstSight) (*Store, error) {
	s := &Store{path: filepath.Join(Dir(configDir), storeFileName)}
	v1Path := filepath.Join(Dir(configDir), storeV1Name)
	data, err := os.ReadFile(s.path)
	if errors.Is(err, os.ErrNotExist) {
		return s, s.migrateV1(v1Path, seen, true)
	}
	if err != nil {
		return nil, err
	}
	var file storeFile
	if _, s.extra, err = jsonkeep.Read(data, storeVersion, &file); err != nil {
		return nil, fmt.Errorf("htmlfileapps: %s: %w", s.path, err)
	}
	for _, r := range file.Apps {
		if ValidID(r.ID) {
			s.apps = append(s.apps, r)
		}
	}
	_ = s.migrateV1(v1Path, seen, false)
	return s, nil
}

// migrateV1 turns version 1's records that the store lacks into version 2 ones
// and writes them: every one at the first start, and later only those whose
// launcher is still there. A record whose file is marked, or was marked at its
// first sight, is from elsewhere, unless version 1 had made it the person's own
// (This File Is Mine), which carries over as "I made this". Its current code
// is accepted. A file that cannot be read is yours only when version 1 called
// it Mine. A file moved since version 1 last saw it is found by its bookmark.
func (s *Store) migrateV1(path string, seen FirstSight, first bool) error {
	data, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	var old storeFileV1
	if err := json.Unmarshal(data, &old); err != nil {
		return fmt.Errorf("htmlfileapps: %s: %w", path, err)
	}
	if old.Version != storeV1Version {
		return fmt.Errorf("htmlfileapps: %s has version %d, want %d", path, old.Version, storeV1Version)
	}
	apps := slices.Clone(s.apps)
	for _, v1 := range old.Apps {
		if !ValidID(v1.ID) || slices.ContainsFunc(apps, func(r Record) bool { return r.ID == v1.ID }) {
			continue
		}
		if !first && !LauncherPresent(v1.LauncherPath) {
			continue
		}
		apps = append(apps, migrateRecord(v1, seen))
	}
	if !first && len(apps) == len(s.apps) {
		return nil
	}
	if err := s.writeLocked(apps); err != nil {
		return err
	}
	for _, r := range apps[len(s.apps):] {
		s.added = append(s.added, r.ID)
	}
	s.apps = apps
	return nil
}

func migrateRecord(v1 recordV1, seen FirstSight) Record {
	path := v1.DocumentPath
	if moved, ok := movedByBookmark(v1); ok {
		path = moved
	}
	r := Record{ID: v1.ID, Name: v1.Name, DocumentPath: path, DocumentID: v1.DocumentID, LauncherPath: v1.LauncherPath,
		BundleID: v1.BundleID, CDHash: v1.CDHash, InstalledAt: v1.InstalledAt, Bookmark: v1.Bookmark}
	var first tier.SeenRecord
	if seen != nil {
		first, _ = seen(path)
	}
	owner, mark, err := DecideOwner(path, first)
	if err != nil {
		owner, mark = OwnerElsewhere, ""
		if !first.Downloaded && v1.Origin == OriginMine {
			owner = OwnerYours
		}
	}
	r.Owner, r.Mark = owner, mark
	if owner == OwnerElsewhere && v1.Origin == OriginMine {
		r.Owner, r.Claimed = OwnerYours, true
	}
	if code, err := os.ReadFile(path); err == nil && len(code) <= codeset.MaxDocument {
		if set, err := codeset.Of(code); err == nil {
			r.Code.Accept(set.HashV2)
		}
	}
	return r
}

// resolveBookmark finds the file a bookmark points at now. Tests replace it.
var resolveBookmark = macfs.ResolveBookmark

// movedByBookmark is where version 1's bookmark finds an app's HTML file that
// moved after version 1 last recorded it: never a file in the Trash, and one
// that carries the app's documentid when the app recorded one.
func movedByBookmark(v1 recordV1) (string, bool) {
	if len(v1.Bookmark) == 0 {
		return "", false
	}
	if _, err := os.Stat(v1.DocumentPath); err == nil {
		return "", false
	}
	path, _, err := resolveBookmark(v1.Bookmark)
	if err != nil || InTrash(path) {
		return "", false
	}
	data, err := os.ReadFile(path)
	if err != nil || (v1.DocumentID != "" && htmlutil.ReadHTMLClayID(data) != v1.DocumentID) {
		return "", false
	}
	return path, true
}

// DecideOwner is whose app the HTML file at path is: from elsewhere when it
// carries a download mark now, or carried one when Hyperclay Desktop first saw it, and
// yours otherwise. A first sight Hyperclay Desktop 2.0 recorded for a file a program
// on this computer saved (platform.LocalSaveMark) does not count. mark is the
// digest of the mark it carries now.
func DecideOwner(path string, seen tier.SeenRecord) (owner Owner, mark string, err error) {
	if mark, err = platform.MarkDigest(path); err != nil {
		return "", "", err
	}
	if mark != "" || seen.Downloaded && !platform.LocalSaveMark(path) {
		return OwnerElsewhere, mark, nil
	}
	return OwnerYours, "", nil
}

// Claim records "I made this" for an app that is not yours: it becomes yours,
// the code that waited for an answer is accepted, since your app never asks
// about its code, its network limit goes, and Claimed makes its first full
// access ask for the typed phrase. An app that is already yours stays as it is.
func (s *Store) Claim(id string) error {
	_, err := s.Update(id, func(r *Record) {
		if r.Owner != OwnerYours {
			r.Owner, r.Claimed = OwnerYours, true
			if r.Code.Pending != "" {
				r.Code.Accept(r.Code.Pending)
				r.Code.Pending = ""
			}
			r.Code.Reach = nil
		}
	})
	return err
}

// Pick is the file the person picked in Locate File…, read as install reads it:
// its documentid, its version 2 hash, a fresh bookmark, and whose app it would
// be, with its mark.
type Pick struct {
	Path           string
	DocumentID     string
	Code           string
	Bookmark       []byte
	FolderBookmark []byte
	Owner          Owner
	Mark           string
	// Claimed is a downloaded file the person already said they made.
	Claimed bool
	// Reach is the picked file's network limit when it is not yours.
	Reach []string
}

// LocateResult is what Locate did: Same is the app's own file at a new place,
// and Dropped the grant powers a different file lost.
type LocateResult struct {
	Same    bool
	Owner   Owner
	Dropped []string
}

// SameFile reports whether a picked file is the app's own: its documentid is
// the record's, or its code is one the app accepted, and it carries no download
// mark but the one the app was installed with. A new mark is a new download,
// whatever documentid it carries.
func (r Record) SameFile(p Pick) bool {
	if p.Mark != "" && p.Mark != r.Mark {
		return false
	}
	return (p.DocumentID != "" && p.DocumentID == r.DocumentID) || (p.Code != "" && slices.Contains(r.Code.Accepted, p.Code))
}

// Locate points the app at the picked file. Its own file at a new place keeps
// everything but where it is. A different file is decided again: drop runs
// first and removes the app's grants for full access and kept folders, then
// the record takes the pick's owner, mark and code with nothing pending,
// claimed, edited or run. When drop fails nothing changes, so a crash between
// the two files leaves an app that asks again, never one that keeps full
// access for a new file.
func (s *Store) Locate(id string, pick Pick, drop func() ([]string, error)) (LocateResult, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	i := slices.IndexFunc(s.apps, func(x Record) bool { return x.ID == id })
	if i < 0 {
		return LocateResult{}, ErrNoApp
	}
	next := slices.Clone(s.apps)
	r := &next[i]
	res := LocateResult{Same: r.SameFile(pick), Owner: r.Owner}
	if !res.Same {
		dropped, err := drop()
		if err != nil {
			return LocateResult{}, err
		}
		res.Owner, res.Dropped = pick.Owner, dropped
		r.Owner, r.Claimed, r.Mark = pick.Owner, pick.Claimed, pick.Mark
		r.Code = CodeState{}
		r.Code.Accept(pick.Code)
		r.Code.Reach = slices.Clone(pick.Reach)
	}
	r.DocumentPath, r.DocumentID = pick.Path, pick.DocumentID
	if pick.Bookmark != nil {
		r.Bookmark = pick.Bookmark
	}
	if pick.FolderBookmark != nil {
		r.FolderBookmark = pick.FolderBookmark
	}
	if err := s.writeLocked(next); err != nil {
		return LocateResult{}, err
	}
	s.apps = next
	return res, nil
}

// Get returns the record with id.
func (s *Store) Get(id string) (Record, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, r := range s.apps {
		if r.ID == id {
			return r, true
		}
	}
	return Record{}, false
}

func sameDocumentPath(a, b string) bool {
	x, y := filepath.Clean(a), filepath.Clean(b)
	if x == y {
		return true
	}
	if !strings.EqualFold(x, y) {
		return false
	}
	if fi1, err1 := os.Stat(x); err1 == nil {
		if fi2, err2 := os.Stat(y); err2 == nil {
			return os.SameFile(fi1, fi2)
		}
	}
	return runtime.GOOS == "darwin" || runtime.GOOS == "windows"
}

// ForDocument returns the app installed for the document at absPath. On the Mac a
// record whose launcher is gone from disk does not count: the person threw it
// away. A headless service has no launcher, so it always counts. On Windows and
// Linux the record is the app, and a missing shortcut never loses it.
func (s *Store) ForDocument(absPath string) (Record, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, r := range s.apps {
		if sameDocumentPath(r.DocumentPath, absPath) && (r.Windowless || runtime.GOOS != "darwin" || LauncherPresent(r.LauncherPath)) {
			return r, true
		}
	}
	return Record{}, false
}

// ByServiceName returns the windowless service that provides name, ignoring
// case, as a service name is judged.
func (s *Store) ByServiceName(name string) (Record, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, r := range s.apps {
		if r.Windowless && strings.EqualFold(r.ServiceName, name) {
			return r, true
		}
	}
	return Record{}, false
}

// ServiceNameTaken returns the service other than exceptID that provides name,
// ignoring case.
func (s *Store) ServiceNameTaken(name, exceptID string) (Record, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, r := range s.apps {
		if r.ID != exceptID && r.Windowless && strings.EqualFold(r.ServiceName, name) {
			return r, true
		}
	}
	return Record{}, false
}

// Put adds r, or replaces the record with the same id, and writes the file.
func (s *Store) Put(r Record) error {
	if !ValidID(r.ID) {
		return fmt.Errorf("htmlfileapps: bad id %q", r.ID)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	next := slices.Clone(s.apps)
	if i := slices.IndexFunc(next, func(x Record) bool { return x.ID == r.ID }); i >= 0 {
		next[i] = r
	} else {
		next = append(next, r)
	}
	if err := s.writeLocked(next); err != nil {
		return err
	}
	s.apps = next
	return nil
}

// Remove drops the record with id and writes the file.
func (s *Store) Remove(id string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	next := slices.DeleteFunc(slices.Clone(s.apps), func(x Record) bool { return x.ID == id })
	if err := s.writeLocked(next); err != nil {
		return err
	}
	s.apps = next
	return nil
}

// List returns every record, sorted by name.
func (s *Store) List() []Record {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := slices.Clone(s.apps)
	slices.SortFunc(out, func(a, b Record) int {
		return strings.Compare(strings.ToLower(a.Name), strings.ToLower(b.Name))
	})
	return out
}

// Update changes the record with id under the store's lock and writes the file.
func (s *Store) Update(id string, change func(*Record)) (Record, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	i := slices.IndexFunc(s.apps, func(x Record) bool { return x.ID == id })
	if i < 0 {
		return Record{}, ErrNoApp
	}
	next := slices.Clone(s.apps)
	change(&next[i])
	next[i].ID = id
	if err := s.writeLocked(next); err != nil {
		return Record{}, err
	}
	s.apps = next
	return next[i], nil
}

// NameTaken reports whether a record other than exceptID already has name,
// ignoring case, as Finder does.
func (s *Store) NameTaken(name, exceptID string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return slices.ContainsFunc(s.apps, func(r Record) bool {
		return r.ID != exceptID && strings.EqualFold(r.Name, name)
	})
}

func (s *Store) writeLocked(apps []Record) error {
	if apps == nil {
		apps = []Record{}
	}
	data, err := jsonkeep.Write(storeFile{Apps: apps}, jsonkeep.Header{Version: storeVersion, MinReader: storeVersion}, s.extra)
	if err != nil {
		return err
	}
	return writeFileAtomic(s.path, data, 0o600)
}

func writeFileAtomic(path string, data []byte, mode os.FileMode) error {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, "."+filepath.Base(path)+".*")
	if err != nil {
		return err
	}
	name := tmp.Name()
	defer os.Remove(name)
	if _, err := tmp.Write(data); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Chmod(mode); err != nil {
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
	return os.Rename(name, path)
}

// InTrash reports whether path is inside a Trash or Recycle Bin folder, where a
// launcher is as good as gone: macOS and Linux keep it under .Trash, .Trash-<uid>
// or Trash/files, Windows under $Recycle.Bin.
func InTrash(path string) bool {
	slashed := strings.ReplaceAll(filepath.ToSlash(path), `\`, "/")
	low := strings.ToLower(slashed)
	return strings.Contains(slashed, "/.Trash/") ||
		strings.Contains(slashed, "/Trash/files/") ||
		strings.Contains(slashed, "/.Trash-") ||
		strings.Contains(low, "/$recycle.bin/")
}

// LauncherPresent reports whether a launcher bundle is at path and not in the Trash.
func LauncherPresent(path string) bool {
	if path == "" || InTrash(path) {
		return false
	}
	switch strings.ToLower(filepath.Ext(path)) {
	case ".desktop", ".lnk":
		info, err := os.Lstat(path)
		return err == nil && info.Mode().IsRegular()
	}
	info, err := os.Stat(path)
	return err == nil && info.IsDir()
}

// LauncherOf reports whether the app bundle at path is the launcher installed
// with id: a folder outside the Trash whose Info.plist carries that install id.
// A recorded path can come to hold another app after the person renames
// launchers in Finder, and nothing may trash or adopt that app.
func LauncherOf(path, id string) bool {
	return id != "" && LauncherPresent(path) && InstallIDOf(path) == id
}

// SafeName turns a document title into a launcher name: no path separators, no
// control characters, no leading dot, at most 64 characters. Empty becomes fallback.
func SafeName(title, fallback string) string {
	if clean := cleanName(title); clean != "" {
		return clean
	}
	if clean := cleanName(fallback); clean != "" {
		return clean
	}
	return "Untitled"
}

// NameOK reports whether title leaves a usable launcher name once cleaned.
func NameOK(title string) bool { return cleanName(title) != "" }

// HiddenRune reports characters page text could use to disguise an app name or
// question: control characters, Unicode format characters (bidi overrides,
// isolates and marks, zero-width characters, soft hyphens, invisible operators),
// and line/paragraph separators. Shared by SafeName and the window question
// text cleaners so every surface enforces one rule.
func HiddenRune(r rune) bool {
	return unicode.IsControl(r) || unicode.Is(unicode.Cf, r) || unicode.Is(unicode.Zl, r) || unicode.Is(unicode.Zp, r)
}

func cleanName(s string) string {
	clean := strings.Map(func(r rune) rune {
		switch {
		case r == '/' || r == '\\' || r == ':':
			return '-'
		case HiddenRune(r):
			return -1
		}
		return r
	}, s)
	clean = strings.Join(strings.Fields(clean), " ")
	clean = strings.TrimLeft(clean, ". ")
	if runes := []rune(clean); len(runes) > 64 {
		clean = strings.TrimSpace(string(runes[:64]))
	}
	return clean
}
