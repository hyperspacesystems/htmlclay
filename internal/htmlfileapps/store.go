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
	"slices"
	"strings"
	"sync"
	"time"
	"unicode"
)

const storeVersion = 1

// Record is one installed document app.
type Record struct {
	ID           string    `json:"id"`
	Name         string    `json:"name"`
	DocumentPath string    `json:"documentPath"`
	DocumentID   string    `json:"documentId,omitempty"`
	LauncherPath string    `json:"launcherPath"`
	BundleID     string    `json:"bundleId,omitempty"`
	CDHash       string    `json:"cdhash,omitempty"`
	InstalledAt  time.Time `json:"installedAt"`
	// Origin is where the HTML file came from when HTML Clay last looked: one of
	// the Origin constants. Refreshed at install and at every launch.
	Origin string `json:"origin,omitempty"`
	// Bookmark is macOS bookmark data for the HTML file, which keeps finding it
	// after a move or rename in Finder.
	Bookmark []byte `json:"bookmark,omitempty"`
}

type storeFile struct {
	Version int      `json:"version"`
	Apps    []Record `json:"apps"`
}

// Where an app's HTML file came from, as the install question and Settings name it.
const (
	OriginMine      = "mine"
	OriginEcosystem = "ecosystem"
	OriginTeam      = "team"
	OriginUnknown   = "unknown"
)

// ErrNoApp is an install id the store does not hold.
var ErrNoApp = errors.New("htmlfileapps: no such app")

// Store is <configDir>/apps/installed.json. Every method is safe for concurrent use.
type Store struct {
	mu   sync.Mutex
	path string
	apps []Record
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
const AppsFolderName = "HTML Clay Apps"

// MacAppsFolder is where every launcher goes: HTML Clay Apps inside the account's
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
}

// Dir is the folder every htmlfileapps file lives in under the host's config folder.
func Dir(configDir string) string { return filepath.Join(configDir, "apps") }

// OpenStore reads the store, or starts an empty one when the file is missing.
func OpenStore(configDir string) (*Store, error) {
	s := &Store{path: filepath.Join(Dir(configDir), "installed.json")}
	data, err := os.ReadFile(s.path)
	if errors.Is(err, os.ErrNotExist) {
		return s, nil
	}
	if err != nil {
		return nil, err
	}
	var file storeFile
	if err := json.Unmarshal(data, &file); err != nil {
		return nil, fmt.Errorf("htmlfileapps: %s: %w", s.path, err)
	}
	if file.Version != storeVersion {
		return nil, fmt.Errorf("htmlfileapps: %s has version %d, want %d", s.path, file.Version, storeVersion)
	}
	for _, r := range file.Apps {
		if ValidID(r.ID) {
			s.apps = append(s.apps, r)
		}
	}
	return s, nil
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

// ForDocument returns the app installed for the document at absPath. A record whose
// launcher is gone from disk does not count: the person threw it away.
func (s *Store) ForDocument(absPath string) (Record, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, r := range s.apps {
		if r.DocumentPath == absPath && LauncherPresent(r.LauncherPath) {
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
	data, err := json.MarshalIndent(storeFile{Version: storeVersion, Apps: apps}, "", "  ")
	if err != nil {
		return err
	}
	return writeFileAtomic(s.path, append(data, '\n'), 0o600)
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

func cleanName(s string) string {
	clean := strings.Map(func(r rune) rune {
		switch {
		case r == '/' || r == '\\' || r == ':':
			return '-'
		case unicode.IsControl(r):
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
