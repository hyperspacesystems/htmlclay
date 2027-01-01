// Package agentturns holds the private state behind a Cmd+J live-session turn:
// the per-file opaque handles a page names a session by, the 0600 envelope that
// carries a turn's instruction off the wire, and the registry of turns running
// now with the version each one would undo to.
//
// A page never learns a session's id, its socket, its pid or the full folder it
// works in: it receives a handle that names nothing outside the file it was
// minted for.
package agentturns

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/panphora/htmlclay/internal/sessions"
)

const (
	// handleBytes is how many random bytes a handle carries: 16 hex characters.
	handleBytes = 8

	// labelMax is the longest label a page is handed.
	labelMax = 60

	// recentFiles is how many files keep a handle table.
	recentFiles = 64

	// DefaultSweepAge is how old an envelope must be before a sweep removes it.
	DefaultSweepAge = 24 * time.Hour

	// DefaultSettleWindow is how long after a file write Hyperclay Desktop waits for
	// follow-up edits from the same turn before reporting it done. Cooperative
	// agents call `hyperclay agent done` right away; 25s covers ordinary model
	// pacing between multi-edit tool calls when an agent forgets `done`.
	DefaultSettleWindow = 25 * time.Second

	// sweepInterval throttles periodic envelope sweeps during long app runs.
	sweepInterval = time.Hour

	// undoKeep is how long a finished turn's undo stays available.
	undoKeep = time.Hour
	// undoMax bounds the undo records held at once.
	undoMax = 256
)

var (
	turnIDRe   = regexp.MustCompile(`^turn_[0-9a-f]{16,32}$`)
	handleRe   = regexp.MustCompile(`^s_[0-9a-f]{16}$`)
	tableMu    sync.Mutex
	tables     = map[string]map[string]HandleEntry{}
	tableOrder []string
)

// HandleEntry is one opaque handle's session, as the host holds it.
type HandleEntry struct {
	Handle    string
	Kind      sessions.Kind
	SessionID string
	Label     string
	Folder    string
	Cwd       string
	Live      bool
	Busy      bool
}

// SessionOption is one session as a page sees it. It never carries a session
// id, a pid, a socket or a full folder path.
type SessionOption struct {
	Handle string `json:"handle"`
	Kind   string `json:"kind"`
	Label  string `json:"label"`
	Folder string `json:"folder,omitempty"`
	Live   bool   `json:"live"`
	Busy   bool   `json:"busy"`
}

// ListResult is what list-sessions answers.
type ListResult struct {
	Enabled  bool            `json:"enabled"`
	Bound    *SessionOption  `json:"bound"`
	Sessions []SessionOption `json:"sessions"`
}

// EmptyList is the answer for a file that may not list sessions at all.
func EmptyList() ListResult {
	return ListResult{Enabled: false, Sessions: []SessionOption{}}
}

// LabelFor is the short name a session is listed under: the agent's own name for
// it when it has one, else the program's name.
func LabelFor(s sessions.Session) string {
	name := strings.TrimSpace(s.Name)
	if name == "" {
		name = sessions.LabelFor(s.Kind)
	}
	return clampRunes(name, labelMax)
}

// FolderLabel is the folder a session works in as a page may see it: its own
// name, never the path.
func FolderLabel(cwd string) string {
	switch cwd {
	case "", ".", "/":
		return ""
	}
	return filepath.Base(cwd)
}

// MintHandles gives file a handle table naming bound and live, reusing any
// existing per-file handle for the same (Kind, SessionID) so reopening Cmd+J
// or having two tabs open never drops a selection or duplicates the bound
// session in the dropdown. Handles remain strictly per-file opaque tokens.
func MintHandles(file string, bound *sessions.Session, live []sessions.Session) ListResult {
	file = filepath.Clean(file)

	tableMu.Lock()
	existing := map[string]string{}
	for _, entry := range tables[file] {
		existing[string(entry.Kind)+":"+entry.SessionID] = entry.Handle
	}
	tableMu.Unlock()

	table := make(map[string]HandleEntry, len(live)+1)
	mintedForSession := map[string]string{}
	handleFor := func(kind sessions.Kind, sessionID string) string {
		key := string(kind) + ":" + sessionID
		if h, ok := mintedForSession[key]; ok {
			return h
		}
		if h, ok := existing[key]; ok {
			if _, taken := table[h]; !taken {
				mintedForSession[key] = h
				return h
			}
		}
		for {
			h := newHandle()
			if _, taken := table[h]; !taken {
				mintedForSession[key] = h
				return h
			}
		}
	}

	result := ListResult{Enabled: true, Sessions: make([]SessionOption, 0, len(live))}
	if bound != nil {
		entry := HandleEntry{
			Handle:    handleFor(bound.Kind, bound.ID),
			Kind:      bound.Kind,
			SessionID: bound.ID,
			Label:     LabelFor(*bound),
			Folder:    FolderLabel(bound.Cwd),
			Cwd:       bound.Cwd,
			Live:      bound.Live,
			Busy:      bound.Busy,
		}
		table[entry.Handle] = entry
		option := entry.option()
		result.Bound = &option
	}
	for i := range live {
		s := live[i]
		entry := HandleEntry{
			Handle:    handleFor(s.Kind, s.ID),
			Kind:      s.Kind,
			SessionID: s.ID,
			Label:     LabelFor(s),
			Folder:    FolderLabel(s.Cwd),
			Cwd:       s.Cwd,
			Live:      s.Live,
			Busy:      s.Busy,
		}
		table[entry.Handle] = entry
		result.Sessions = append(result.Sessions, entry.option())
	}

	tableMu.Lock()
	tables[file] = table
	rememberLocked(file)
	tableMu.Unlock()
	return result
}

// ResolveHandle answers the entry a handle names for one file. A handle minted
// for another file, or a raw session id, names nothing.
func ResolveHandle(file, handle string) (HandleEntry, bool) {
	if !handleRe.MatchString(handle) {
		return HandleEntry{}, false
	}
	tableMu.Lock()
	defer tableMu.Unlock()
	entry, ok := tables[filepath.Clean(file)][handle]
	return entry, ok
}

// ForgetFile drops file's handles.
func ForgetFile(file string) {
	tableMu.Lock()
	defer tableMu.Unlock()
	file = filepath.Clean(file)
	delete(tables, file)
	for i, name := range tableOrder {
		if name == file {
			tableOrder = append(tableOrder[:i], tableOrder[i+1:]...)
			break
		}
	}
}

// rememberLocked keeps file at the newest end of the table order and drops the
// oldest files past the cap. Caller holds tableMu.
func rememberLocked(file string) {
	for i, name := range tableOrder {
		if name == file {
			tableOrder = append(tableOrder[:i], tableOrder[i+1:]...)
			break
		}
	}
	tableOrder = append(tableOrder, file)
	for len(tableOrder) > recentFiles {
		delete(tables, tableOrder[0])
		tableOrder = tableOrder[1:]
	}
}

func (e HandleEntry) option() SessionOption {
	return SessionOption{
		Handle: e.Handle,
		Kind:   string(e.Kind),
		Label:  e.Label,
		Folder: e.Folder,
		Live:   e.Live,
		Busy:   e.Busy,
	}
}

func newHandle() string {
	raw := make([]byte, handleBytes)
	if _, err := rand.Read(raw); err != nil {
		// A handle that cannot be random names nothing safely, so it names a
		// value no lookup can reach.
		return "s_" + strings.Repeat("0", handleBytes*2)
	}
	return "s_" + hex.EncodeToString(raw)
}

// ValidTurnID reports whether id names a turn.
func ValidTurnID(id string) bool { return turnIDRe.MatchString(id) }

// NewTurnID names one turn.
func NewTurnID() string {
	raw := make([]byte, 12)
	if _, err := rand.Read(raw); err != nil {
		return ""
	}
	return "turn_" + hex.EncodeToString(raw)
}

// Envelope is one turn's private request: the instruction, the element and the
// operation the agent lane write must name. It is written 0600 outside every
// page's reach and never travels in a prompt.
type Envelope struct {
	TurnID          string   `json:"turnId"`
	File            string   `json:"file"`
	AgentLaneDocID  string   `json:"agentLaneDocId"`
	ETag            string   `json:"etag,omitempty"`
	OperationID     string   `json:"operationId"`
	EditID          string   `json:"editId,omitempty"`
	Tag             string   `json:"tag,omitempty"`
	Instruction     string   `json:"instruction"`
	Quote           string   `json:"quote,omitempty"`
	ContextRefs     []string `json:"contextRefs,omitempty"`
	ElementHTMLPath string   `json:"elementHtmlPath,omitempty"`
	CreatedAt       string   `json:"createdAt"`
}

// TurnsDir is where a config folder keeps its turn envelopes.
func TurnsDir(configDir string) string { return filepath.Join(configDir, "agent", "turns") }

// WriteEnvelope writes one turn's envelope and its element, both 0600 in a 0700
// folder, each by a temporary file renamed into place.
func WriteEnvelope(configDir string, env Envelope, elementHTML string) (jsonPath, htmlPath string, err error) {
	if !turnIDRe.MatchString(env.TurnID) {
		return "", "", errors.New("agentturns: invalid turn id")
	}
	dir := TurnsDir(configDir)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", "", err
	}
	if elementHTML != "" {
		htmlPath = filepath.Join(dir, env.TurnID+".target.html")
		if err := writePrivate(htmlPath, []byte(elementHTML)); err != nil {
			return "", "", err
		}
	}
	env.ElementHTMLPath = htmlPath
	data, err := json.MarshalIndent(env, "", "  ")
	if err != nil {
		return "", "", err
	}
	jsonPath = filepath.Join(dir, env.TurnID+".json")
	if err := writePrivate(jsonPath, append(data, '\n')); err != nil {
		return "", "", err
	}
	return jsonPath, htmlPath, nil
}

// writePrivate writes data to path 0600 through a temporary file in the same
// folder.
func writePrivate(path string, data []byte) error {
	dir := filepath.Dir(path)
	tmp, err := os.CreateTemp(dir, filepath.Base(path)+".*.tmp")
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
	return os.Rename(name, path)
}

// RemoveEnvelope deletes a turn's envelope and element, ignoring ones already
// gone.
func RemoveEnvelope(configDir, turnID string) {
	if !turnIDRe.MatchString(turnID) {
		return
	}
	dir := TurnsDir(configDir)
	os.Remove(filepath.Join(dir, turnID+".target.html"))
	os.Remove(filepath.Join(dir, turnID+".json"))
}

// SweepStale removes the envelopes in configDir older than olderThan.
func SweepStale(configDir string, olderThan time.Duration, now time.Time) {
	if olderThan <= 0 {
		olderThan = DefaultSweepAge
	}
	dir := TurnsDir(configDir)
	entries, err := os.ReadDir(dir)
	if err != nil {
		return
	}
	for _, entry := range entries {
		if entry.IsDir() {
			continue
		}
		info, infoErr := entry.Info()
		if infoErr != nil {
			continue
		}
		if now.Sub(info.ModTime()) < olderThan {
			continue
		}
		os.Remove(filepath.Join(dir, entry.Name()))
	}
}

// Completion is what ended a turn's watch and what the page is told about it.
type Completion struct {
	Source string
	Note   string
}

// ActiveTurn is one turn a person is waiting on.
type ActiveTurn struct {
	TurnID        string
	File          string
	TargetLabel   string
	Kind          sessions.Kind
	Started       time.Time
	BeforeVersion string
	Cancel        context.CancelFunc
	OnStatus      func(string)
	Done          chan Completion

	agentWrote          bool
	tabEditedAfterAgent bool
	pendingTabBytes     []byte
	settleTimer         *time.Timer
	completed           bool
}

// RunningTurn is one turn in flight, as Running now lists it.
type RunningTurn struct {
	TurnID      string
	File        string
	TargetLabel string
	Kind        sessions.Kind
	Started     time.Time
}

// undoRecord is the version a finished turn can put back, together with the
// document stamp recorded when the turn settled so a later edit is never
// overwritten by Undo.
type undoRecord struct {
	File          string
	BeforeVersion string
	AfterETag     string
	RecordedAt    time.Time
}

// Manager is the registry of turns running now and of the versions they can
// restore.
type Manager struct {
	configDir string

	mu           sync.Mutex
	byID         map[string]*ActiveTurn
	byFile       map[string]*ActiveTurn
	undo         map[string]undoRecord
	undoOrder    []string
	recentDone   map[string]time.Time
	lastSweep    time.Time
	settleWindow time.Duration
	now          func() time.Time
}

// New names the config folder a manager keeps envelopes in.
func New(configDir string) *Manager {
	return &Manager{
		configDir:    configDir,
		byID:         map[string]*ActiveTurn{},
		byFile:       map[string]*ActiveTurn{},
		undo:         map[string]undoRecord{},
		recentDone:   map[string]time.Time{},
		settleWindow: DefaultSettleWindow,
		now:          time.Now,
	}
}

// SetSettleWindow overrides the post-write quiet window (tests use a short one).
func (m *Manager) SetSettleWindow(d time.Duration) {
	m.mu.Lock()
	m.settleWindow = d
	m.mu.Unlock()
}

// Sweep removes envelopes older than age.
func (m *Manager) Sweep(age time.Duration) {
	SweepStale(m.configDir, age, m.now())
}

// Start registers a turn. A file runs one turn at a time.
func (m *Manager) Start(turn *ActiveTurn) error {
	if turn == nil || turn.TurnID == "" || turn.File == "" {
		return errors.New("agentturns: a turn needs an id and a file")
	}
	if turn.Done == nil {
		turn.Done = make(chan Completion, 1)
	}
	shouldSweep := false
	m.mu.Lock()
	if _, busy := m.byFile[turn.File]; busy {
		m.mu.Unlock()
		return errors.New("agentturns: a turn is already running on this file")
	}
	m.byID[turn.TurnID] = turn
	m.byFile[turn.File] = turn
	now := m.now()
	if m.lastSweep.IsZero() || now.Sub(m.lastSweep) >= sweepInterval {
		m.lastSweep = now
		shouldSweep = true
	}
	m.mu.Unlock()
	if shouldSweep && m.configDir != "" {
		SweepStale(m.configDir, DefaultSweepAge, now)
	}
	return nil
}

// Complete closes a finished turn, records the version and completion stamp
// Undo needs (when both are present), remembers the id so late `agent done`
// or `agent status` calls still answer 200, and deletes its request envelope.
func (m *Manager) Complete(turnID, beforeVersion, afterETag string) {
	m.mu.Lock()
	turn, ok := m.byID[turnID]
	if ok {
		if turn.settleTimer != nil {
			turn.settleTimer.Stop()
			turn.settleTimer = nil
		}
		turn.completed = true
		delete(m.byID, turnID)
		if current, held := m.byFile[turn.File]; held && current == turn {
			delete(m.byFile, turn.File)
		}
		now := m.now()
		m.recentDone[turnID] = now
		m.pruneRecentDoneLocked(now)
		if beforeVersion != "" && afterETag != "" {
			m.undo[turnID] = undoRecord{
				File:          turn.File,
				BeforeVersion: beforeVersion,
				AfterETag:     afterETag,
				RecordedAt:    now,
			}
			m.undoOrder = append(m.undoOrder, turnID)
			m.pruneUndoLocked()
		}
	}
	m.mu.Unlock()
	RemoveEnvelope(m.configDir, turnID)
}

func (m *Manager) pruneRecentDoneLocked(now time.Time) {
	for id, at := range m.recentDone {
		if now.Sub(at) > undoKeep {
			delete(m.recentDone, id)
		}
	}
}

// Finish forgets an active turn that ended without completing (cancel, timeout,
// or delivery error). It stops any settle timer, records no undo, and leaves
// the envelope on disk for the 24-hour sweep so a busy queued session never
// reads a missing file.
func (m *Manager) Finish(turnID string) {
	m.mu.Lock()
	turn, ok := m.byID[turnID]
	if ok {
		if turn.settleTimer != nil {
			turn.settleTimer.Stop()
			turn.settleTimer = nil
		}
		turn.completed = true
		delete(m.byID, turnID)
		if current, held := m.byFile[turn.File]; held && current == turn {
			delete(m.byFile, turn.File)
		}
	}
	m.mu.Unlock()
}

// NoteTabSave records a browser tab save landing while a turn is watching file.
// Before the agent's first write, the tab's saved bytes become the latest
// pre-agent snapshot so Undo preserves what the user typed while waiting.
// After the agent's first write, Undo is disabled so clicking it never reverts
// edits the user made on top of the agent's work.
func (m *Manager) NoteTabSave(file string, data []byte) {
	m.mu.Lock()
	defer m.mu.Unlock()
	turn, ok := m.byFile[file]
	if !ok || turn.completed {
		return
	}
	if turn.agentWrote {
		turn.tabEditedAfterAgent = true
		return
	}
	if len(data) > 0 {
		copied := make([]byte, len(data))
		copy(copied, data)
		turn.pendingTabBytes = copied
	}
}

// TabState reports any tab save that arrived while turnID was active and
// whether the agent wrote to the file during the turn.
func (m *Manager) TabState(turnID string) (pendingTabBytes []byte, editedAfterAgent bool, agentWrote bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	turn, ok := m.byID[turnID]
	if !ok {
		return nil, false, false
	}
	if len(turn.pendingTabBytes) > 0 {
		pendingTabBytes = make([]byte, len(turn.pendingTabBytes))
		copy(pendingTabBytes, turn.pendingTabBytes)
	}
	return pendingTabBytes, turn.tabEditedAfterAgent, turn.agentWrote
}

// pruneUndoLocked drops undo records past their hour and the oldest past the cap.
// Caller holds m.mu.
func (m *Manager) pruneUndoLocked() {
	now := m.now()
	kept := m.undoOrder[:0]
	for _, id := range m.undoOrder {
		record, ok := m.undo[id]
		if !ok {
			continue
		}
		if now.Sub(record.RecordedAt) > undoKeep {
			delete(m.undo, id)
			continue
		}
		kept = append(kept, id)
	}
	m.undoOrder = kept
	for len(m.undoOrder) > undoMax {
		delete(m.undo, m.undoOrder[0])
		m.undoOrder = m.undoOrder[1:]
	}
}

// NotifyFileUpdated tells a turn watching file that its bytes changed. Multiple
// edits from one turn reset a short settle window so the turn finishes after
// the last write rather than cutting off mid-edit.
func (m *Manager) NotifyFileUpdated(file, source string) {
	var onStatus func(string)
	var statusText string

	m.mu.Lock()
	turn, ok := m.byFile[file]
	if !ok || turn.completed {
		m.mu.Unlock()
		return
	}
	if !turn.agentWrote {
		turn.agentWrote = true
		if turn.OnStatus != nil && turn.TargetLabel != "" {
			onStatus = turn.OnStatus
			statusText = fmt.Sprintf("Editing in %s", turn.TargetLabel)
		}
	}
	window := m.settleWindow
	turnID := turn.TurnID
	if window <= 0 {
		m.completeLocked(turn, Completion{Source: source})
	} else {
		if turn.settleTimer != nil {
			turn.settleTimer.Stop()
		}
		turn.settleTimer = time.AfterFunc(window, func() {
			m.completeTurn(turnID, Completion{Source: source})
		})
	}
	m.mu.Unlock()

	if onStatus != nil {
		onStatus(statusText)
	}
}

func (m *Manager) completeTurn(turnID string, comp Completion) {
	m.mu.Lock()
	defer m.mu.Unlock()
	turn, ok := m.byID[turnID]
	if !ok || turn.completed {
		return
	}
	m.completeLocked(turn, comp)
}

func (m *Manager) completeLocked(turn *ActiveTurn, comp Completion) {
	if turn.completed {
		return
	}
	turn.completed = true
	if turn.settleTimer != nil {
		turn.settleTimer.Stop()
		turn.settleTimer = nil
	}
	select {
	case turn.Done <- comp:
	default:
	}
}

// ReportStatus passes an agent's own line on to the page. A late status for a
// recently completed turn still answers true so the agent CLI does not fail.
func (m *Manager) ReportStatus(turnID, text string) bool {
	m.mu.Lock()
	turn, ok := m.byID[turnID]
	if !ok {
		at, recent := m.recentDone[turnID]
		alive := recent && m.now().Sub(at) <= undoKeep
		m.mu.Unlock()
		return alive
	}
	if turn.completed {
		m.mu.Unlock()
		return true
	}
	onStatus := turn.OnStatus
	m.mu.Unlock()
	if onStatus == nil {
		return false
	}
	onStatus(clampRunes(text, 200))
	return true
}

// ReportDone ends a turn an agent said it finished, bypassing any settle wait.
// A late done call for a recently completed turn is idempotent and answers true.
func (m *Manager) ReportDone(turnID, note string) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	turn, ok := m.byID[turnID]
	if !ok {
		at, recent := m.recentDone[turnID]
		return recent && m.now().Sub(at) <= undoKeep
	}
	if turn.completed {
		return true
	}
	m.completeLocked(turn, Completion{Source: "cli-done", Note: clampRunes(note, 200)})
	return true
}

// Cancel stops watching a turn's file. It never touches the agent session.
func (m *Manager) Cancel(turnID string) bool {
	m.mu.Lock()
	turn, ok := m.byID[turnID]
	m.mu.Unlock()
	if !ok {
		return false
	}
	if turn.Cancel != nil {
		turn.Cancel()
	}
	return true
}

// UndoInfo answers the pre-turn version and post-turn stamp a finished turn
// can restore, for the file it watched and that file alone.
func (m *Manager) UndoInfo(file, turnID string) (beforeVersion, afterETag string, ok bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	record, exists := m.undo[turnID]
	if !exists || record.File != file || record.BeforeVersion == "" || record.AfterETag == "" {
		return "", "", false
	}
	if m.now().Sub(record.RecordedAt) > undoKeep {
		delete(m.undo, turnID)
		return "", "", false
	}
	return record.BeforeVersion, record.AfterETag, true
}

// Running lists the turns in flight, oldest first.
func (m *Manager) Running() []RunningTurn {
	m.mu.Lock()
	defer m.mu.Unlock()
	turns := make([]RunningTurn, 0, len(m.byID))
	for _, turn := range m.byID {
		turns = append(turns, RunningTurn{
			TurnID:      turn.TurnID,
			File:        turn.File,
			TargetLabel: turn.TargetLabel,
			Kind:        turn.Kind,
			Started:     turn.Started,
		})
	}
	sort.Slice(turns, func(i, j int) bool {
		if turns[i].Started.Equal(turns[j].Started) {
			return turns[i].TurnID < turns[j].TurnID
		}
		return turns[i].Started.Before(turns[j].Started)
	})
	return turns
}

// clampRunes keeps the first n runes of text.
func clampRunes(text string, n int) string {
	runes := []rune(text)
	if len(runes) <= n {
		return text
	}
	return string(runes[:n])
}

// Prompt is the whole message a turn relays into an agent session: the quoted
// file and envelope paths, and nothing the page wrote. program is this app's own
// quoted path: npm has an unrelated program called hyperclay.
func Prompt(quotedFile, quotedJSONPath, program, turnID string) string {
	return fmt.Sprintf("Hyperclay Desktop edit request for %s.\nRead the instruction and target details from: %s\nEdit the HTML file through Hyperclay Desktop's agent lane (/_/agent/v1) using the operationId and etag in that file (on 412, re-read the file and reapply), or edit the file directly. Report progress with: %s agent status %s \"<note>\". When finished, run: %s agent done %s [--note \"<summary>\"].", quotedFile, quotedJSONPath, program, turnID, program, turnID)
}
