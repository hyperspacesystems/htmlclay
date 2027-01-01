// Package sessionbind keeps the links between an HTML file and the agent
// session it talks to. Only a link this package recorded counts: a page cannot
// claim one in its own markup.
package sessionbind

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/panphora/htmlclay/internal/jsonkeep"
	"github.com/panphora/htmlclay/internal/sessions"
)

// DefaultOnNotify is the command a bound file's page is told to run when the
// person sends it to the agent and no other command was chosen.
const DefaultOnNotify = "htmlfile collect {path}"

var onNotifyRe = regexp.MustCompile(`^[a-z][a-z0-9-]* [a-z][a-z0-9-]* \{path\}$`)

// ErrInvalid is a binding the store refuses to write.
var ErrInvalid = errors.New("invalid binding")

// ValidOnNotify reports whether cmd is a command Hyperclay Desktop will put on a
// command line: a program, one verb starting with a letter, and the file's own
// path.
func ValidOnNotify(cmd string) bool { return cmd == "" || onNotifyRe.MatchString(cmd) }

// HasControlChars reports whether s contains ASCII control characters
// (including CR, LF, NUL, or DEL) that must never reach a relay prompt or path.
func HasControlChars(s string) bool {
	for i := 0; i < len(s); i++ {
		if s[i] < 0x20 || s[i] == 0x7f {
			return true
		}
	}
	return false
}

// Binding is one link between an HTML file and an agent session.
type Binding struct {
	ID        string `json:"id"`
	Path      string `json:"path"`
	Kind      string `json:"kind"`
	Session   string `json:"session"`
	Cwd       string `json:"cwd,omitempty"`
	Name      string `json:"name,omitempty"`
	OnNotify  string `json:"onNotify,omitempty"`
	Source    string `json:"source,omitempty"`
	Mark      string `json:"mark,omitempty"`
	CreatedAt string `json:"createdAt"`

	extra map[string]json.RawMessage
}

// Store is one file of bindings, reloaded whenever another process writes it.
type Store struct {
	path string

	mu      sync.Mutex
	loaded  bool
	modTime time.Time
	size    int64
	rows    []Binding
	kept    []json.RawMessage
	err     error
	changed func()

	noted     bool
	notedMod  time.Time
	notedSize int64
}

// Open names the bindings file under configDir. Nothing is read until the
// first question.
func Open(configDir string) *Store {
	return &Store{path: filepath.Join(configDir, "agent", "bindings.json")}
}

// Path is where this store's file lives.
func (s *Store) Path() string { return s.path }

// OnChange runs fn, on a goroutine of its own, after each change this store
// writes to its file.
func (s *Store) OnChange(fn func()) {
	s.mu.Lock()
	s.changed = fn
	s.mu.Unlock()
}

// Changed reports, once, that another process wrote the file since the last
// call, however many reads happened in between. The first call only notes the
// file, and this store's own writes are announced by OnChange instead.
func (s *Store) Changed() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.reloadLocked()
	if s.err != nil {
		return false
	}
	moved := s.noted && (!s.modTime.Equal(s.notedMod) || s.size != s.notedSize)
	s.noted, s.notedMod, s.notedSize = true, s.modTime, s.size
	return moved
}

// reloadLocked reads the file again when it changed on disk since the last
// read, so a binding the command line wrote is answered without a restart.
// Read or parse failures set s.err without wiping prior bindings so mutating
// operations refuse rather than overwriting bindings.json with an empty array.
func (s *Store) reloadLocked() {
	info, err := os.Stat(s.path)
	if err != nil {
		if os.IsNotExist(err) {
			s.loaded, s.rows, s.kept, s.err = true, nil, nil, nil
			s.modTime, s.size = time.Time{}, 0
			return
		}
		s.loaded, s.err = true, err
		return
	}
	if s.loaded && s.err == nil && info.ModTime().Equal(s.modTime) && info.Size() == s.size {
		return
	}
	data, err := os.ReadFile(s.path)
	if err != nil {
		s.loaded, s.err = true, err
		return
	}
	rows, kept, err := decode(data)
	if err != nil {
		s.loaded, s.err = true, err
		return
	}
	s.loaded, s.err = true, nil
	s.rows, s.kept = rows, kept
	s.modTime, s.size = info.ModTime(), info.Size()
}

func decode(data []byte) ([]Binding, []json.RawMessage, error) {
	var raws []json.RawMessage
	if len(strings.TrimSpace(string(data))) == 0 {
		return nil, nil, nil
	}
	if err := json.Unmarshal(data, &raws); err != nil {
		return nil, nil, err
	}
	var rows []Binding
	var kept []json.RawMessage
	for _, raw := range raws {
		var b Binding
		extra, err := jsonkeep.Split(raw, &b)
		if err != nil || !validStoredRow(b) {
			kept = append(kept, raw)
			continue
		}
		b.extra = extra
		rows = append(rows, b)
	}
	return rows, kept, nil
}

func validStoredRow(b Binding) bool {
	return filepath.IsAbs(b.Path) &&
		!HasControlChars(b.Path) &&
		sessions.ValidKind(sessions.Kind(b.Kind)) &&
		sessions.ValidUUID(b.Session) &&
		ValidOnNotify(b.OnNotify)
}

// saveLocked writes every row and every row this build did not understand,
// replacing the file in one rename.
func (s *Store) saveLocked() error {
	raws := make([]json.RawMessage, 0, len(s.kept)+len(s.rows))
	raws = append(raws, s.kept...)
	for _, b := range s.rows {
		raw, err := jsonkeep.Join(b, b.extra)
		if err != nil {
			return err
		}
		raws = append(raws, raw)
	}
	data, err := json.MarshalIndent(raws, "", "  ")
	if err != nil {
		return err
	}
	data = append(data, '\n')
	dir := filepath.Dir(s.path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, "bindings-*.json")
	if err != nil {
		return err
	}
	name := tmp.Name()
	defer os.Remove(name)
	if err := tmp.Chmod(0o600); err != nil {
		tmp.Close()
		return err
	}
	if _, err := tmp.Write(data); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := os.Rename(name, s.path); err != nil {
		return err
	}
	if info, err := os.Stat(s.path); err == nil {
		s.modTime, s.size = info.ModTime(), info.Size()
		s.notedMod, s.notedSize = s.modTime, s.size
	}
	if s.changed != nil {
		go s.changed()
	}
	return nil
}

// Put records b, replacing any binding the same file already had, and answers
// the binding as stored.
func (s *Store) Put(b Binding) (Binding, error) {
	if !filepath.IsAbs(b.Path) || HasControlChars(b.Path) {
		return Binding{}, fmt.Errorf("%w: the path must be absolute and contain no control characters", ErrInvalid)
	}
	if !sessions.ValidKind(sessions.Kind(b.Kind)) {
		return Binding{}, fmt.Errorf("%w: %q is not an agent program", ErrInvalid, b.Kind)
	}
	if !sessions.ValidUUID(b.Session) {
		return Binding{}, fmt.Errorf("%w: %q is not a session id", ErrInvalid, b.Session)
	}
	if !ValidOnNotify(b.OnNotify) {
		return Binding{}, fmt.Errorf("%w: %q is not a command Hyperclay Desktop runs", ErrInvalid, b.OnNotify)
	}
	b.Name = clampRunes(b.Name, 80)
	if b.ID == "" {
		b.ID = newID()
	}
	if b.CreatedAt == "" {
		b.CreatedAt = time.Now().UTC().Format(time.RFC3339)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.reloadLocked()
	if s.err != nil {
		return Binding{}, s.err
	}
	rows := make([]Binding, 0, len(s.rows)+1)
	for _, row := range s.rows {
		if row.Path == b.Path {
			continue
		}
		rows = append(rows, row)
	}
	s.rows = append(rows, b)
	if err := s.saveLocked(); err != nil {
		return Binding{}, err
	}
	return b, nil
}

// ForPath answers the binding a file has.
func (s *Store) ForPath(path string) (Binding, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.reloadLocked()
	for _, row := range s.rows {
		if row.Path == path {
			return row, true
		}
	}
	return Binding{}, false
}

// Delete forgets one binding by its id.
func (s *Store) Delete(id string) (bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.reloadLocked()
	if s.err != nil {
		return false, s.err
	}
	rows := make([]Binding, 0, len(s.rows))
	found := false
	for _, row := range s.rows {
		if row.ID == id {
			found = true
			continue
		}
		rows = append(rows, row)
	}
	if !found {
		return false, nil
	}
	s.rows = rows
	return true, s.saveLocked()
}

// DeletePath forgets the binding a file has.
func (s *Store) DeletePath(path string) (bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.reloadLocked()
	if s.err != nil {
		return false, s.err
	}
	rows := make([]Binding, 0, len(s.rows))
	found := false
	for _, row := range s.rows {
		if row.Path == path {
			found = true
			continue
		}
		rows = append(rows, row)
	}
	if !found {
		return false, nil
	}
	s.rows = rows
	return true, s.saveLocked()
}

// List answers every binding, in the order the file holds them.
func (s *Store) List() []Binding {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.reloadLocked()
	return append([]Binding(nil), s.rows...)
}

// Rebind follows a file or a folder that moved, replacing any existing binding
// at the destination path so a rename over another bound file never leaves
// duplicate rows.
func (s *Store) Rebind(oldPath, newPath string) error {
	if !filepath.IsAbs(newPath) || HasControlChars(newPath) {
		return fmt.Errorf("%w: the destination path is not valid", ErrInvalid)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.reloadLocked()
	if s.err != nil {
		return s.err
	}
	prefix := oldPath + string(filepath.Separator)
	movedTo := map[string]bool{}
	movedIdx := map[int]string{}
	for i, row := range s.rows {
		switch {
		case row.Path == oldPath:
			movedIdx[i] = newPath
			movedTo[newPath] = true
		case strings.HasPrefix(row.Path, prefix):
			target := newPath + row.Path[len(oldPath):]
			movedIdx[i] = target
			movedTo[target] = true
		}
	}
	if len(movedIdx) == 0 {
		return nil
	}
	rows := make([]Binding, 0, len(s.rows))
	for i, row := range s.rows {
		if target, moved := movedIdx[i]; moved {
			row.Path = target
			rows = append(rows, row)
			continue
		}
		if movedTo[row.Path] {
			continue
		}
		rows = append(rows, row)
	}
	s.rows = rows
	return s.saveLocked()
}

func newID() string {
	buf := make([]byte, 16)
	if _, err := rand.Read(buf); err != nil {
		return fmt.Sprintf("%d", time.Now().UnixNano())
	}
	return hex.EncodeToString(buf)
}

func clampRunes(text string, n int) string {
	runes := []rune(text)
	if len(runes) <= n {
		return text
	}
	return string(runes[:n])
}
