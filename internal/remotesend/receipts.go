// Package remotesend keeps this computer's record of the Sends that came
// through hyperclay.com, so one Send reaches an agent session at most once.
package remotesend

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"sync"
	"time"
)

// Receipt states. A Send is delivering from the moment before its relay starts
// until the relay answers; one still delivering when Hyperclay Desktop stops is
// uncertain forever after, because nobody knows whether the agent got it.
const (
	StateDelivering = "delivering"
	StateDelivered  = "delivered"
	StateRefused    = "refused"
	StateUncertain  = "uncertain"
)

// CodeUncertain is the refusal hyperclay.com is told for an uncertain Send.
const CodeUncertain = "delivery_uncertain"

const (
	receiptsVersion = 1
	keepFor         = 8 * 24 * time.Hour
	keepMax         = 2000
)

// ErrUnreadable is a receipts file this build cannot read. Every Send is then
// refused rather than risking a second relay.
var ErrUnreadable = errors.New("remotesend: the receipts file cannot be read")

// Receipt is what this computer did with one Send.
type Receipt struct {
	ID    string `json:"id"`
	State string `json:"state"`
	Code  string `json:"code,omitempty"`
	At    string `json:"at"`
}

// Store is the receipts file, read once per process.
type Store struct {
	path string
	now  func() time.Time

	mu     sync.Mutex
	loaded bool
	rows   []Receipt
	err    error
}

// Open names the receipts file under configDir. Nothing is read until the
// first question.
func Open(configDir string) *Store {
	return &Store{path: filepath.Join(configDir, "agent", "remote-receipts.json"), now: time.Now}
}

// Path is where the receipts file lives.
func (s *Store) Path() string { return s.path }

// Get answers the receipt a Send has.
func (s *Store) Get(id string) (Receipt, bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.loadLocked(); err != nil {
		return Receipt{}, false, err
	}
	r, ok := s.findLocked(id)
	return r, ok, nil
}

// Begin records that the relay of one Send is about to start, on disk, before
// it answers. A Send that already has a receipt is not begun again: begun is
// false and the receipt it has is answered.
func (s *Store) Begin(id string) (Receipt, bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.loadLocked(); err != nil {
		return Receipt{}, false, err
	}
	if r, ok := s.findLocked(id); ok {
		return r, false, nil
	}
	r := Receipt{ID: id, State: StateDelivering, At: s.stamp()}
	s.rows = append(s.rows, r)
	if err := s.saveLocked(); err != nil {
		s.rows = s.rows[:len(s.rows)-1]
		return Receipt{}, false, err
	}
	return r, true, nil
}

// Settle records how a begun Send ended: delivered, or refused with code. It
// changes only a receipt that is delivering, so a Send that was never begun
// gets no receipt and every final receipt stays as it is.
func (s *Store) Settle(id, state, code string) error {
	if state != StateDelivered && state != StateRefused {
		return fmt.Errorf("remotesend: %q is not a final state", state)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.loadLocked(); err != nil {
		return err
	}
	for i := range s.rows {
		if s.rows[i].ID != id || s.rows[i].State != StateDelivering {
			continue
		}
		s.rows[i] = Receipt{ID: id, State: state, Code: code, At: s.stamp()}
		return s.saveLocked()
	}
	return nil
}

// Abandon drops the receipt of a begun Send whose relay sent nothing (a resume
// still cooling down), so a later pass may relay it. It drops only a receipt
// that is delivering.
func (s *Store) Abandon(id string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.loadLocked(); err != nil {
		return err
	}
	for i := range s.rows {
		if s.rows[i].ID != id || s.rows[i].State != StateDelivering {
			continue
		}
		row := s.rows[i]
		s.rows = slices.Delete(s.rows, i, i+1)
		if err := s.saveLocked(); err != nil {
			s.rows = slices.Insert(s.rows, i, row)
			return err
		}
		return nil
	}
	return nil
}

func (s *Store) stamp() string { return s.now().UTC().Format(time.RFC3339) }

func (s *Store) findLocked(id string) (Receipt, bool) {
	for _, r := range s.rows {
		if r.ID == id {
			return r, true
		}
	}
	return Receipt{}, false
}

// loadLocked reads the file the first time it is asked. Only this process
// relays, and it has relayed nothing before its first read, so a receipt that
// says delivering was left by a process that stopped mid relay.
func (s *Store) loadLocked() error {
	if s.loaded {
		return s.err
	}
	s.loaded = true
	data, err := os.ReadFile(s.path)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		s.err = fmt.Errorf("%w: %v", ErrUnreadable, err)
		return s.err
	}
	var file struct {
		V        int       `json:"v"`
		Receipts []Receipt `json:"receipts"`
	}
	if err := json.Unmarshal(data, &file); err != nil || file.V != receiptsVersion {
		s.err = ErrUnreadable
		return s.err
	}
	s.rows = file.Receipts
	stopped := false
	for i := range s.rows {
		if s.rows[i].State == StateDelivering {
			s.rows[i].State, s.rows[i].Code = StateUncertain, CodeUncertain
			stopped = true
		}
	}
	if stopped {
		if err := s.saveLocked(); err != nil {
			s.err = err
			return err
		}
	}
	return nil
}

// saveLocked keeps the newest receipts and writes the file through a synced
// temporary file and a rename, so a crash leaves the old file or the new one.
func (s *Store) saveLocked() error {
	s.pruneLocked()
	return writeJSON(s.path, struct {
		V        int       `json:"v"`
		Receipts []Receipt `json:"receipts"`
	}{receiptsVersion, s.rows})
}

// writeJSON writes one of this package's files through a synced temporary
// file and a rename, readable only by this user.
func writeJSON(path string, v any) error {
	data, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return err
	}
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, "."+filepath.Base(path)+"-*")
	if err != nil {
		return err
	}
	name := tmp.Name()
	defer os.Remove(name)
	if err := tmp.Chmod(0o600); err != nil {
		tmp.Close()
		return err
	}
	if _, err := tmp.Write(append(data, '\n')); err != nil {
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
	if err := os.Rename(name, path); err != nil {
		return err
	}
	if runtime.GOOS != "windows" {
		if d, err := os.Open(dir); err == nil {
			_ = d.Sync()
			d.Close()
		}
	}
	return nil
}

// pruneLocked drops final receipts older than the longest a Send waits on
// hyperclay.com, then the oldest beyond the cap. A delivering receipt is never
// dropped.
func (s *Store) pruneLocked() {
	cutoff := s.now().Add(-keepFor)
	kept := s.rows[:0:0]
	for _, r := range s.rows {
		at, err := time.Parse(time.RFC3339, r.At)
		if r.State != StateDelivering && err == nil && at.Before(cutoff) {
			continue
		}
		kept = append(kept, r)
	}
	drop := len(kept) - keepMax
	newest := kept[:0:0]
	for _, r := range kept {
		if drop > 0 && r.State != StateDelivering {
			drop--
			continue
		}
		newest = append(newest, r)
	}
	s.rows = newest
}
