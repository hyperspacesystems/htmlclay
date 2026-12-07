// Package pagegrants keeps the person's answers about pages HTML Clay serves in
// a browser tab running commands (page scripts P2): one row per page, keyed by
// the page's real path. It decides nothing; HTML Clay's gate reads it.
package pagegrants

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
	// maxRan is how many programs a row remembers having run.
	maxRan = 50
)

// Row is the answer for one page. Mark is the page's download-mark digest when
// the person answered, so a new download over the page asks again. Code is the
// page's code hash at its last run and Edited is an edit from outside HTML
// Clay seen since the answer; Ran lists the programs run since.
type Row struct {
	ID     string   `json:"id"`
	Path   string   `json:"path"`
	Name   string   `json:"name"`
	Answer string   `json:"answer"`
	Owner  string   `json:"owner"`
	Typed  bool     `json:"typed,omitempty"`
	Mark   string   `json:"mark,omitempty"`
	At     string   `json:"at"`
	Code   string   `json:"code,omitempty"`
	Edited bool     `json:"edited,omitempty"`
	Ran    []string `json:"ran,omitempty"`
	extra  map[string]json.RawMessage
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
	Pages []json.RawMessage `json:"pages"`
}

// Store is <configDir>/pages/grants.json.
type Store struct {
	mu    sync.Mutex
	path  string
	rows  []Row
	// kept is every row this version does not understand, written back as it
	// was so a later HTML Clay's answers survive a trip through this one.
	kept  []json.RawMessage
	extra map[string]json.RawMessage
	// err is why the file could not be read. Every change refuses with it, so a
	// file a later HTML Clay wrote is never overwritten.
	err error
}

// IDFor is a page's id: "page-" and 16 hex digits of its path's SHA-256.
func IDFor(path string) string {
	sum := sha256.Sum256([]byte(path))
	return "page-" + hex.EncodeToString(sum[:8])
}

// Open reads the store. A store that cannot be read answers no rows and
// refuses every change (Err).
func Open(configDir string) *Store {
	if configDir == "" {
		return &Store{err: errors.New("pagegrants: HTML Clay has no settings folder")}
	}
	s := &Store{path: filepath.Join(configDir, "pages", "grants.json")}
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
		s.err = fmt.Errorf("pagegrants: %s: %w", s.path, err)
		return s
	}
	for _, raw := range f.Pages {
		var r Row
		if json.Unmarshal(raw, &r) == nil && r.Path != "" && r.ID == IDFor(r.Path) && (r.Answer == AnswerAllow || r.Answer == AnswerNever) {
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

// Get is the row for the page at path.
func (s *Store) Get(path string) (Row, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if i := s.index(path); i >= 0 {
		r := s.rows[i]
		r.Ran = slices.Clone(r.Ran)
		return r, true
	}
	return Row{}, false
}

// Rows is every row, by name and then path.
func (s *Store) Rows() []Row {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]Row, len(s.rows))
	for i, r := range s.rows {
		r.Ran = slices.Clone(r.Ran)
		out[i] = r
	}
	slices.SortFunc(out, func(a, b Row) int {
		if c := strings.Compare(strings.ToLower(a.Name), strings.ToLower(b.Name)); c != 0 {
			return c
		}
		return strings.Compare(a.Path, b.Path)
	})
	return out
}

// Put stores the answer r for r.Path, replacing the page's row.
func (s *Store) Put(r Row) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.err != nil {
		return s.err
	}
	r.ID = IDFor(r.Path)
	rows := slices.Clone(s.rows)
	if i := s.index(r.Path); i >= 0 {
		rows[i] = r
	} else {
		rows = append(rows, r)
	}
	// The person's new answer replaces a later version's row for the page too.
	kept := slices.DeleteFunc(slices.Clone(s.kept), func(raw json.RawMessage) bool {
		var k struct {
			Path string `json:"path"`
		}
		return json.Unmarshal(raw, &k) == nil && k.Path == r.Path
	})
	if err := s.writeAll(rows, kept); err != nil {
		return err
	}
	s.rows, s.kept = rows, kept
	return nil
}

// Rebind moves the rows at or under from to the same place under to, when
// HTML Clay itself renames or moves a page or a folder of pages. A row already
// at the new path gives way to the moved one.
func (s *Store) Rebind(from, to string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.err != nil {
		return s.err
	}
	from, to = filepath.Clean(from), filepath.Clean(to)
	movedTo := map[string]bool{}
	moved := make([]bool, len(s.rows))
	for i, r := range s.rows {
		if rest, ok := strings.CutPrefix(r.Path, from); ok && (rest == "" || rest[0] == filepath.Separator) {
			movedTo[to+rest], moved[i] = true, true
		}
	}
	if len(movedTo) == 0 {
		return nil
	}
	var rows []Row
	for i, r := range s.rows {
		switch {
		case moved[i]:
			r.Path = to + strings.TrimPrefix(r.Path, from)
			r.ID, r.Name = IDFor(r.Path), filepath.Base(r.Path)
		case movedTo[r.Path]:
			continue
		}
		rows = append(rows, r)
	}
	if err := s.write(rows); err != nil {
		return err
	}
	s.rows = rows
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

// NoteRun records that the page at path starts program while its code hash is
// code. ownWrite says HTML Clay itself wrote the bytes the page holds now. A
// code change HTML Clay did not write marks the row edited; notice reports the
// Stop notice's case: an edited page starting a program it never ran before.
func (s *Store) NoteRun(path, program, code string, ownWrite bool) (notice bool, err error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.err != nil {
		return false, s.err
	}
	i := s.index(path)
	if i < 0 {
		return false, nil
	}
	r := s.rows[i]
	r.Ran = slices.Clone(r.Ran)
	changed := false
	if code != "" && code != r.Code {
		if r.Code != "" && !ownWrite {
			r.Edited = true
		}
		r.Code = code
		changed = true
	}
	if !slices.Contains(r.Ran, program) {
		notice = r.Edited
		r.Ran = append(r.Ran, program)
		if len(r.Ran) > maxRan {
			r.Ran = r.Ran[len(r.Ran)-maxRan:]
		}
		changed = true
	}
	if !changed {
		return false, nil
	}
	rows := slices.Clone(s.rows)
	rows[i] = r
	if err := s.write(rows); err != nil {
		return false, err
	}
	s.rows = rows
	return notice, nil
}

func (s *Store) index(path string) int {
	return slices.IndexFunc(s.rows, func(r Row) bool { return r.Path == path })
}

func (s *Store) write(rows []Row) error {
	return s.writeAll(rows, s.kept)
}

func (s *Store) writeAll(rows []Row, kept []json.RawMessage) error {
	pages := make([]json.RawMessage, 0, len(rows)+len(kept))
	for _, r := range rows {
		raw, err := json.Marshal(r)
		if err != nil {
			return err
		}
		pages = append(pages, raw)
	}
	pages = append(pages, kept...)
	data, err := jsonkeep.Write(file{Pages: pages}, jsonkeep.Header{Version: fileVersion, MinReader: fileVersion}, s.extra)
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
