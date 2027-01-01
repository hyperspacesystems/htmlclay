// Package pagegrants keeps the person's answers about HTML files running
// commands from a browser tab. A row answers for one HTML file, or for the HTML
// files of one folder, and for one exact command line or for any command. Decide
// is the only place that says which row counts for a run.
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
	"github.com/panphora/htmlclay/internal/pathtree"
)

const (
	fileVersion = 1
	AnswerAllow = "allow"
	AnswerNever = "never"
	// AnswerAllowCommand and AnswerNeverCommand answer for Row.Command only. A
	// Hyperclay Desktop from before they existed keeps such a row and allows nothing
	// from it, because it knows only the two answers above.
	AnswerAllowCommand = "allow-command"
	AnswerNeverCommand = "never-command"
	// maxRan is how many programs a row remembers having run.
	maxRan = 50
)

// Row is one answer. Path is an HTML file, or a folder when Folder is set, and
// for an any-command answer about a trusted folder. Command is the program's full
// path and then its exact arguments, or nothing when the answer is for any
// command, and Dir is the folder it starts in, because `make` or a relative path
// means another program in another folder. Tree says a folder's answer reaches its subfolders too.
//
// Mark is the page's download-mark digest when the person answered, so a new
// download over the page asks again. Code is the page's code hash at its last
// run and Edited is an edit from outside Hyperclay Desktop seen since the answer; Ran
// lists the programs run since. Only an any-command row carries those three.
type Row struct {
	ID      string   `json:"id"`
	Path    string   `json:"path"`
	Name    string   `json:"name"`
	Answer  string   `json:"answer"`
	Owner   string   `json:"owner"`
	Typed   bool     `json:"typed,omitempty"`
	Mark    string   `json:"mark,omitempty"`
	At      string   `json:"at"`
	Code    string   `json:"code,omitempty"`
	Edited  bool     `json:"edited,omitempty"`
	Ran     []string `json:"ran,omitempty"`
	Command []string `json:"command,omitempty"`
	Dir     string   `json:"dir,omitempty"`
	Folder  bool     `json:"folder,omitempty"`
	Tree    bool     `json:"tree,omitempty"`
	extra   map[string]json.RawMessage
}

// Allows reports an answer that lets something run.
func (r Row) Allows() bool { return r.Answer == AnswerAllow || r.Answer == AnswerAllowCommand }

// valid reports a row this version understands in full. Anything else is kept
// as it was and answers nothing.
func (r Row) valid() bool {
	if r.Path == "" || r.ID != IDForCommand(r.Path, r.Command, r.Dir) {
		return false
	}
	switch r.Answer {
	case AnswerAllow, AnswerNever:
		return len(r.Command) == 0 && r.Dir == "" && !r.Folder && !r.Tree
	case AnswerAllowCommand, AnswerNeverCommand:
		return len(r.Command) > 0 && filepath.IsAbs(r.Command[0]) && filepath.IsAbs(r.Dir) && (r.Folder || !r.Tree)
	}
	return false
}

// holds reports whether a folder row's folder holds the HTML file at path.
func (r Row) holds(path string) bool {
	return r.Folder && (pathtree.Same(filepath.Dir(path), r.Path) || r.Tree && !pathtree.Same(path, r.Path) && pathtree.Inside(r.Path, path))
}

func (r Row) clone() Row {
	r.Ran, r.Command = slices.Clone(r.Ran), slices.Clone(r.Command)
	return r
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
	mu   sync.Mutex
	path string
	rows []Row
	// kept is every row this version does not understand, written back as it
	// was so a later Hyperclay Desktop's answers survive a trip through this one.
	kept  []json.RawMessage
	extra map[string]json.RawMessage
	// err is why the file could not be read. Every change refuses with it, so a
	// file a later Hyperclay Desktop wrote is never overwritten.
	err error
}

// IDFor is the id of the any-command answer for path: "page-" and 16 hex digits
// of the path's SHA-256.
func IDFor(path string) string { return IDForCommand(path, nil, "") }

// IDForCommand is the id of the answer for path about one command line started
// in dir, or IDFor(path) when command is empty.
func IDForCommand(path string, command []string, dir string) string {
	key := []byte(path)
	if len(command) > 0 {
		line, _ := json.Marshal([]any{dir, command}) // strings always marshal
		key = append(append(key, 0), line...)
	}
	sum := sha256.Sum256(key)
	return "page-" + hex.EncodeToString(sum[:8])
}

// Open reads the store. A store that cannot be read answers no rows and
// refuses every change (Err).
func Open(configDir string) *Store {
	if configDir == "" {
		return &Store{err: errors.New("pagegrants: Hyperclay Desktop has no settings folder")}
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
		if json.Unmarshal(raw, &r) == nil && r.valid() {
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

// Get is the any-command row for path.
func (s *Store) Get(path string) (Row, bool) { return s.ByID(IDFor(path)) }

// ByID is the row with id.
func (s *Store) ByID(id string) (Row, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if i := s.index(id); i >= 0 {
		return s.rows[i].clone(), true
	}
	return Row{}, false
}

// Query is one HTML file about to run one command.
type Query struct {
	Path string
	// Command is the program's full path and its arguments, or nothing for a run
	// that only an any-command answer may cover.
	Command []string
	// AnyOnly says only an any-command answer may allow this run, such as one that
	// sets an environment variable. A Never for the command still stops it.
	AnyOnly bool
	// Dir is the folder the command starts in.
	Dir string
	// Anchor is the trusted folder whose pages all share the page's address, or
	// nothing. Pages at one address can act as each other, so there an Allow
	// counts only when it is for the whole folder.
	Anchor string
	// Folders says an Allow for a folder may cover this HTML file. It is false
	// for a file from elsewhere, which asks for itself.
	Folders bool
}

// Decide is the row that answers q. The nearest place wins: the HTML file
// itself, then its folder, then each folder above. In one place a Never beats an
// Allow, and an answer for this command beats one for any command.
func (s *Store) Decide(q Query) (Row, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	best := -1
	for i, r := range s.rows {
		if q.reads(r) && (best < 0 || beats(r, s.rows[best])) {
			best = i
		}
	}
	if best < 0 {
		return Row{}, false
	}
	return s.rows[best].clone(), true
}

// beats compares two rows that both answer one query, so their paths are the
// HTML file or folders above it, and the longer path is the nearer one.
func beats(a, b Row) bool {
	switch {
	case len(a.Path) != len(b.Path):
		return len(a.Path) > len(b.Path)
	case a.Allows() != b.Allows():
		return !a.Allows()
	}
	return len(a.Command) > 0 && len(b.Command) == 0
}

func (q Query) reads(r Row) bool {
	switch {
	case len(r.Command) > 0 && (!pathtree.Same(r.Dir, q.Dir) || !pathtree.SameCommand(r.Command, q.Command) || q.AnyOnly && r.Allows()):
		return false
	case pathtree.Same(r.Path, q.Path) && !r.Folder:
		return !r.Allows() || q.Anchor == ""
	case len(r.Command) == 0:
		return q.Anchor != "" && pathtree.Same(r.Path, q.Anchor)
	case !r.holds(q.Path):
		return false
	case !r.Allows():
		return true
	case q.Anchor != "":
		return r.Tree && pathtree.Inside(r.Path, q.Anchor)
	}
	return q.Folders
}

// MayRun reports whether any Allow, for any command, could cover the HTML file
// at path: its own, or with folders one for a folder above it.
func (s *Store) MayRun(path string, folders bool) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return slices.ContainsFunc(s.rows, func(r Row) bool {
		return r.Allows() && (pathtree.Same(r.Path, path) || folders && (r.holds(path) || len(r.Command) == 0 && pathtree.Inside(r.Path, path)))
	})
}

// Rows is every row, by name, then path, then command.
func (s *Store) Rows() []Row {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]Row, len(s.rows))
	for i, r := range s.rows {
		out[i] = r.clone()
	}
	slices.SortFunc(out, func(a, b Row) int {
		if c := strings.Compare(strings.ToLower(a.Name), strings.ToLower(b.Name)); c != 0 {
			return c
		}
		if c := strings.Compare(a.Path, b.Path); c != 0 {
			return c
		}
		if c := slices.Compare(a.Command, b.Command); c != 0 {
			return c
		}
		return strings.Compare(a.Dir, b.Dir)
	})
	return out
}

// Put stores the answer r, replacing the one for the same path and command.
func (s *Store) Put(r Row) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.err != nil {
		return s.err
	}
	r = r.clone()
	r.ID = IDForCommand(r.Path, r.Command, r.Dir)
	if !r.valid() {
		return fmt.Errorf("pagegrants: %q is not an answer for %s", r.Answer, r.Path)
	}
	rows := slices.Clone(s.rows)
	if i := s.index(r.ID); i >= 0 {
		rows[i] = r
	} else {
		rows = append(rows, r)
	}
	// The person's new answer replaces a later version's row for the same thing.
	kept := slices.DeleteFunc(slices.Clone(s.kept), func(raw json.RawMessage) bool {
		var k struct {
			ID string `json:"id"`
		}
		return json.Unmarshal(raw, &k) == nil && k.ID == r.ID
	})
	if err := s.writeAll(rows, kept); err != nil {
		return err
	}
	s.rows, s.kept = rows, kept
	return nil
}

// Rebind moves the rows at or under from to the same place under to, when
// Hyperclay Desktop itself renames or moves a page or a folder of pages. Rows already at
// a new path give way to the moved ones. A row's command keeps its program's path.
// ids maps each moved row's old id to its new one, and to nothing the id of a
// row that gave way.
func (s *Store) Rebind(from, to string) (ids map[string]string, err error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.err != nil {
		return nil, s.err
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
		return nil, nil
	}
	ids = map[string]string{}
	var rows []Row
	for i, r := range s.rows {
		switch {
		case moved[i]:
			r.Path = to + strings.TrimPrefix(r.Path, from)
			if rest, ok := strings.CutPrefix(r.Dir, from); ok && (rest == "" || rest[0] == filepath.Separator) {
				r.Dir = to + rest
			}
			old := r.ID
			r.ID, r.Name = IDForCommand(r.Path, r.Command, r.Dir), filepath.Base(r.Path)
			ids[old] = r.ID
		case movedTo[r.Path]:
			ids[r.ID] = ""
			continue
		}
		if j := slices.IndexFunc(rows, func(o Row) bool { return o.ID == r.ID }); j >= 0 {
			// Two answers became one. The Never stays.
			if rows[j].Allows() {
				rows[j] = r
			}
			continue
		}
		rows = append(rows, r)
	}
	if err := s.write(rows); err != nil {
		return nil, err
	}
	s.rows = rows
	return ids, nil
}

// Delete removes the row with id. ok is false when there is none.
func (s *Store) Delete(id string) (Row, bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.err != nil {
		return Row{}, false, s.err
	}
	i := s.index(id)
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
// code. ownWrite says Hyperclay Desktop itself wrote the bytes the page holds now. A
// code change Hyperclay Desktop did not write marks the row edited; notice reports the
// Stop notice's case: an edited page starting a program it never ran before.
func (s *Store) NoteRun(path, program, code string, ownWrite bool) (notice bool, err error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.err != nil {
		return false, s.err
	}
	i := s.index(IDFor(path))
	if i < 0 {
		return false, nil
	}
	r := s.rows[i].clone()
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

func (s *Store) index(id string) int {
	return slices.IndexFunc(s.rows, func(r Row) bool { return r.ID == id })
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
