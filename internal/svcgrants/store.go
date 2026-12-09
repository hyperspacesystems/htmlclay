// Package svcgrants keeps the person's answers about which pages may call an
// installed headless service: one row per (service, caller) pair, keyed by the
// caller's origin ("folder:<canonicalRoot>", "file:<canonicalPath>" or
// "app:<appID>"). It decides nothing; HTML Clay's gate reads it.
package svcgrants

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"

	"github.com/panphora/htmlclay/internal/jsonkeep"
)

const (
	fileVersion = 1
	AnswerAllow = "allow"
	AnswerNever = "never"
)

// Row is one answer: this caller may (or may never) call this service. Mark is
// the caller's download mark digest when the person answered, so a new download
// over the caller asks again.
type Row struct {
	ID           string `json:"id"`
	ServiceID    string `json:"serviceId"`
	ServiceName  string `json:"serviceName"`
	CallerOrigin string `json:"callerOrigin"`
	CallerLabel  string `json:"callerLabel"`
	Answer       string `json:"answer"`
	Mark         string `json:"mark,omitempty"`
	// Recursive marks a folder grant that reaches the folder's whole tree (a
	// served-folder root or a trusted-folder anchor), not just its direct files.
	Recursive bool   `json:"recursive,omitempty"`
	At        string `json:"at"`
	extra     map[string]json.RawMessage
}

func (r *Row) UnmarshalJSON(data []byte) error {
	type plain Row
	var p plain
	extra, err := jsonkeep.Split(data, &p)
	if err != nil {
		return err
	}
	*r = Row(p)
	r.extra = extra
	return nil
}

func (r Row) MarshalJSON() ([]byte, error) {
	type plain Row
	return jsonkeep.Join(plain(r), r.extra)
}

type file struct {
	Grants []json.RawMessage `json:"grants"`
}

// Store is <configDir>/services/grants.json.
type Store struct {
	mu   sync.Mutex
	path string
	rows []Row
	// kept is every row this version does not understand, written back as it
	// was so a later HTML Clay's answers survive a trip through this one.
	kept  []json.RawMessage
	extra map[string]json.RawMessage
	// err is why the file could not be read. Every change refuses with it, so a
	// file a later HTML Clay wrote is never overwritten.
	err error
}

// IDFor is a grant's id: "svcg-" and 16 hex digits of the service id and caller
// origin's SHA-256.
func IDFor(serviceID, callerOrigin string) string {
	sum := sha256.Sum256([]byte(serviceID + "\x00" + callerOrigin))
	return "svcg-" + hex.EncodeToString(sum[:8])
}

// Open reads the store. A store that cannot be read answers no rows and
// refuses every change (Err).
func Open(configDir string) *Store {
	if configDir == "" {
		return &Store{err: errors.New("svcgrants: HTML Clay has no settings folder")}
	}
	s := &Store{path: filepath.Join(configDir, "services", "grants.json")}
	data, err := os.ReadFile(s.path)
	if errors.Is(err, os.ErrNotExist) {
		return s
	}
	if err != nil {
		s.err = err
		return s
	}
	var f file
	if _, s.extra, err = jsonkeep.Read(data, fileVersion, &f); err != nil {
		s.err = fmt.Errorf("svcgrants: %s: %w", s.path, err)
		return s
	}
	for _, raw := range f.Grants {
		var r Row
		if json.Unmarshal(raw, &r) == nil && r.ServiceID != "" && r.CallerOrigin != "" &&
			r.ID == IDFor(r.ServiceID, r.CallerOrigin) && (r.Answer == AnswerAllow || r.Answer == AnswerNever) {
			s.rows = append(s.rows, r)
		} else {
			s.kept = append(s.kept, raw)
		}
	}
	return s
}

// Path is the store's file.
func (s *Store) Path() string { return s.path }

// Err is why the store could not be read, or nil.
func (s *Store) Err() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.err
}

// IDFor is the id of the row for one service and caller.
func (s *Store) IDFor(serviceID, callerOrigin string) string { return IDFor(serviceID, callerOrigin) }

// Get is the row for one service and caller.
func (s *Store) Get(serviceID, callerOrigin string) (Row, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if i := s.index(serviceID, callerOrigin); i >= 0 {
		return s.rows[i], true
	}
	return Row{}, false
}

// Match is the row that decides one service for a caller of several origins,
// given most specific first ("file:<path>", then "folder:<dir>"): the first
// origin with a row wins, so an answer about this file overrides one about its
// folder.
func (s *Store) Match(serviceID string, origins []string) (Row, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, origin := range origins {
		if origin == "" {
			continue
		}
		if i := s.index(serviceID, origin); i >= 0 {
			return s.rows[i], true
		}
	}
	return Row{}, false
}

// MatchForPath is the row that decides one service for the file at canonPath:
// an answer about this file, then one about its direct folder, then the deepest
// recursive folder answer above it. It agrees with HasActiveGrantForPath.
func (s *Store) MatchForPath(serviceID, canonPath string) (Row, bool) {
	if canonPath == "" {
		return Row{}, false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if i := s.index(serviceID, "file:"+canonPath); i >= 0 {
		return s.rows[i], true
	}
	if i := s.index(serviceID, "folder:"+filepath.Clean(filepath.Dir(canonPath))); i >= 0 {
		return s.rows[i], true
	}
	best, at := -1, 0
	for i, r := range s.rows {
		if r.ServiceID != serviceID || !r.Recursive {
			continue
		}
		dir, ok := strings.CutPrefix(r.CallerOrigin, "folder:")
		if !ok || !inside(dir, canonPath) {
			continue
		}
		if best < 0 || len(filepath.Clean(dir)) > at {
			best, at = i, len(filepath.Clean(dir))
		}
	}
	if best >= 0 {
		return s.rows[best], true
	}
	return Row{}, false
}

// Put stores the answer r for its service and caller, replacing that pair's row.
func (s *Store) Put(r Row) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.err != nil {
		return s.err
	}
	r.ID = IDFor(r.ServiceID, r.CallerOrigin)
	rows := slices.Clone(s.rows)
	if i := s.index(r.ServiceID, r.CallerOrigin); i >= 0 {
		rows[i] = r
	} else {
		rows = append(rows, r)
	}
	// The person's new answer replaces a later version's row for the pair too.
	kept := slices.DeleteFunc(slices.Clone(s.kept), func(raw json.RawMessage) bool {
		var k struct {
			ServiceID    string `json:"serviceId"`
			CallerOrigin string `json:"callerOrigin"`
		}
		return json.Unmarshal(raw, &k) == nil && k.ServiceID == r.ServiceID && k.CallerOrigin == r.CallerOrigin
	})
	if err := s.writeAll(rows, kept); err != nil {
		return err
	}
	s.rows, s.kept = rows, kept
	return nil
}

// Delete removes the row with id. ok is false when there is none.
func (s *Store) Delete(id string) (Row, bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.err != nil {
		return Row{}, false, s.err
	}
	i := slices.IndexFunc(s.rows, func(r Row) bool { return r.ID == id })
	if i < 0 {
		return Row{}, false, nil
	}
	gone := s.rows[i]
	rows := slices.Delete(slices.Clone(s.rows), i, i+1)
	if err := s.write(rows); err != nil {
		return Row{}, false, err
	}
	s.rows = rows
	return gone, true, nil
}

// DeleteForCaller removes every row for one caller origin (or, when allowOnly,
// only its allow rows) and returns them, so a caller that goes away takes its
// answers with it.
func (s *Store) DeleteForCaller(callerOrigin string, allowOnly bool) ([]Row, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.err != nil {
		return nil, s.err
	}
	var gone []Row
	rows := slices.DeleteFunc(slices.Clone(s.rows), func(r Row) bool {
		if r.CallerOrigin != callerOrigin || (allowOnly && r.Answer != AnswerAllow) {
			return false
		}
		gone = append(gone, r)
		return true
	})
	kept := slices.DeleteFunc(slices.Clone(s.kept), func(raw json.RawMessage) bool {
		var k struct {
			CallerOrigin string `json:"callerOrigin"`
			Answer       string `json:"answer"`
		}
		return json.Unmarshal(raw, &k) == nil && k.CallerOrigin == callerOrigin && (!allowOnly || k.Answer == AnswerAllow)
	})
	if len(rows) == len(s.rows) && len(kept) == len(s.kept) {
		return nil, nil
	}
	if err := s.writeAll(rows, kept); err != nil {
		return nil, err
	}
	s.rows, s.kept = rows, kept
	return gone, nil
}

// DeleteForService removes every row for one service, which HTML Clay calls when
// the person uninstalls it: its callers are forgotten with it.
func (s *Store) DeleteForService(serviceID string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.err != nil {
		return s.err
	}
	rows := slices.DeleteFunc(slices.Clone(s.rows), func(r Row) bool { return r.ServiceID == serviceID })
	kept := slices.DeleteFunc(slices.Clone(s.kept), func(raw json.RawMessage) bool {
		var k struct {
			ServiceID string `json:"serviceId"`
		}
		return json.Unmarshal(raw, &k) == nil && k.ServiceID == serviceID
	})
	if len(rows) == len(s.rows) && len(kept) == len(s.kept) {
		return nil
	}
	if err := s.writeAll(rows, kept); err != nil {
		return err
	}
	s.rows, s.kept = rows, kept
	return nil
}

// List is every row, by service name and then caller label.
func (s *Store) List() []Row {
	s.mu.Lock()
	defer s.mu.Unlock()
	return sorted(s.rows)
}

// ListForService is one service's rows, by caller label.
func (s *Store) ListForService(serviceID string) []Row {
	s.mu.Lock()
	defer s.mu.Unlock()
	var out []Row
	for _, r := range s.rows {
		if r.ServiceID == serviceID {
			out = append(out, r)
		}
	}
	return sorted(out)
}

// HasActiveGrantForPath reports whether the person allowed this file, or a
// folder it is in, to call a service: a file that may call a service reaches
// code the person handed their computer's powers to, so live sync keeps its
// snapshots away from it.
func (s *Store) HasActiveGrantForPath(canonPath string) bool {
	if canonPath == "" {
		return false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, r := range s.rows {
		if r.Answer != AnswerAllow {
			continue
		}
		if r.CallerOrigin == "file:"+canonPath {
			return true
		}
		if dir, ok := strings.CutPrefix(r.CallerOrigin, "folder:"); ok {
			if r.Recursive {
				if inside(dir, canonPath) {
					return true
				}
			} else if filepath.Clean(filepath.Dir(canonPath)) == filepath.Clean(dir) {
				return true
			}
		}
	}
	return false
}

// inside reports whether path is at or under dir, so /a/bc is not inside /a/b.
func inside(dir, path string) bool {
	if dir == "" || path == "" {
		return false
	}
	dir, path = filepath.Clean(dir), filepath.Clean(path)
	if path == dir {
		return true
	}
	rel, err := filepath.Rel(dir, path)
	if err != nil {
		return false
	}
	return rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
}

func sorted(rows []Row) []Row {
	out := slices.Clone(rows)
	if out == nil {
		out = []Row{}
	}
	slices.SortFunc(out, func(a, b Row) int {
		if c := strings.Compare(strings.ToLower(a.ServiceName), strings.ToLower(b.ServiceName)); c != 0 {
			return c
		}
		if c := strings.Compare(strings.ToLower(a.CallerLabel), strings.ToLower(b.CallerLabel)); c != 0 {
			return c
		}
		return strings.Compare(a.CallerOrigin, b.CallerOrigin)
	})
	return out
}

func (s *Store) index(serviceID, callerOrigin string) int {
	return slices.IndexFunc(s.rows, func(r Row) bool { return r.ServiceID == serviceID && r.CallerOrigin == callerOrigin })
}

func (s *Store) write(rows []Row) error {
	return s.writeAll(rows, s.kept)
}

func (s *Store) writeAll(rows []Row, kept []json.RawMessage) error {
	grants := make([]json.RawMessage, 0, len(rows)+len(kept))
	for _, r := range rows {
		raw, err := json.Marshal(r)
		if err != nil {
			return err
		}
		grants = append(grants, raw)
	}
	grants = append(grants, kept...)
	data, err := jsonkeep.Write(file{Grants: grants}, jsonkeep.Header{Version: fileVersion, MinReader: fileVersion}, s.extra)
	if err != nil {
		return err
	}
	return writeFileAtomic(s.path, data)
}

func writeFileAtomic(path string, data []byte) error {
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
	if err := tmp.Chmod(0o600); err != nil {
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
