package agentturns

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/panphora/htmlclay/internal/sessions"
)

const (
	fileA   = "/Users/david/Notes/page.html"
	fileB   = "/Users/david/Notes/other.html"
	uuidA   = "11111111-2222-3333-4444-555555555555"
	uuidB   = "66666666-7777-8888-9999-aaaaaaaaaaaa"
	fullCwd = "/Users/david/Projects/private-thing"
)

func liveSession(id, name, cwd string) sessions.Session {
	return sessions.Session{Kind: sessions.KindClaude, ID: id, Name: name, Cwd: cwd, Live: true}
}

func TestMintHandlesKeepsIdsAndPathsOffTheWire(t *testing.T) {
	list := MintHandles(fileA, nil, []sessions.Session{
		liveSession(uuidA, "fix the header", fullCwd),
		liveSession(uuidB, "", fullCwd),
	})
	if !list.Enabled || list.Bound != nil || len(list.Sessions) != 2 {
		t.Fatalf("mint answered %+v, want two listed sessions and no bound one", list)
	}
	encoded, err := json.Marshal(list)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	for _, secret := range []string{uuidA, uuidB, fullCwd, "/Users/david"} {
		if strings.Contains(string(encoded), secret) {
			t.Fatalf("the list a page reads carries %q: %s", secret, encoded)
		}
	}
	for _, option := range list.Sessions {
		if !handleRe.MatchString(option.Handle) {
			t.Fatalf("handle %q is not an opaque s_<16 hex> handle", option.Handle)
		}
		if option.Folder != "private-thing" {
			t.Fatalf("folder %q is not the basename of the session's folder", option.Folder)
		}
	}
	if list.Sessions[1].Label != "Claude Code" {
		t.Fatalf("an unnamed session is listed as %q, want the program's name", list.Sessions[1].Label)
	}

	entry, ok := ResolveHandle(fileA, list.Sessions[0].Handle)
	if !ok || entry.SessionID != uuidA || entry.Kind != sessions.KindClaude || entry.Cwd != fullCwd {
		t.Fatalf("resolve answered %+v, %v, want the first session's own entry", entry, ok)
	}
}

func TestResolveHandleNeverAnswersForAnotherFileOrARawId(t *testing.T) {
	handle := MintHandles(fileA, nil, []sessions.Session{liveSession(uuidA, "one", "")}).Sessions[0].Handle
	if _, ok := ResolveHandle(fileB, handle); ok {
		t.Fatal("a handle minted for one file resolved for another")
	}
	if _, ok := ResolveHandle(fileA, uuidA); ok {
		t.Fatal("a raw session id resolved as a handle")
	}
	MintHandles(fileA, nil, []sessions.Session{liveSession(uuidB, "two", "")})
	if _, ok := ResolveHandle(fileA, handle); ok {
		t.Fatal("a replaced handle kept answering")
	}
}

func TestMintHandlesNamesTheBoundSession(t *testing.T) {
	bound := liveSession(uuidB, "the bound one", fullCwd)
	// When the bound session also appears in live, both share one handle so the
	// Cmd+J dropdown deduplicates cleanly and never renders duplicate rows.
	list := MintHandles(fileA, &bound, []sessions.Session{liveSession(uuidA, "another", fullCwd), bound})
	if list.Bound == nil || list.Bound.Label != "the bound one" {
		t.Fatalf("mint answered bound %+v, want the linked session", list.Bound)
	}
	if list.Sessions[1].Handle != list.Bound.Handle {
		t.Fatalf("bound handle %q != live handle %q for the same session", list.Bound.Handle, list.Sessions[1].Handle)
	}
	entry, ok := ResolveHandle(fileA, list.Bound.Handle)
	if !ok || entry.SessionID != uuidB {
		t.Fatalf("the bound handle resolved to %+v, %v", entry, ok)
	}
	// Re-minting for the same file reuses handles for surviving sessions so
	// reopening Cmd+J or having two tabs open never drops a selection.
	again := MintHandles(fileA, &bound, []sessions.Session{liveSession(uuidA, "another", fullCwd), bound})
	if again.Bound.Handle != list.Bound.Handle || again.Sessions[0].Handle != list.Sessions[0].Handle {
		t.Fatalf("re-mint rotated handles for surviving sessions: before=%+v after=%+v", list, again)
	}
	// Another file still gets its own distinct opaque handle for the same session.
	otherFile := MintHandles(fileB, &bound, nil)
	if otherFile.Bound.Handle == list.Bound.Handle {
		t.Fatal("two files shared the same opaque handle")
	}
}

func TestWriteEnvelopeIsPrivateAndRemovable(t *testing.T) {
	dir := t.TempDir()
	env := Envelope{
		TurnID:         NewTurnID(),
		File:           fileA,
		AgentLaneDocID: "p_abc",
		OperationID:    "session-turn:" + "x",
		Instruction:    "make the title bigger",
		CreatedAt:      time.Now().UTC().Format(time.RFC3339),
	}
	jsonPath, htmlPath, err := WriteEnvelope(dir, env, "<h1>old</h1>")
	if err != nil {
		t.Fatalf("write: %v", err)
	}
	for _, path := range []string{jsonPath, htmlPath} {
		info, statErr := os.Stat(path)
		if statErr != nil {
			t.Fatalf("stat %s: %v", path, statErr)
		}
		if perm := info.Mode().Perm(); runtime.GOOS != "windows" && perm != 0o600 {
			t.Fatalf("%s is %o, want 0600", filepath.Base(path), perm)
		}
	}
	if info, statErr := os.Stat(filepath.Dir(jsonPath)); statErr != nil || (runtime.GOOS != "windows" && info.Mode().Perm() != 0o700) {
		t.Fatalf("the turns folder is not 0700: %v", statErr)
	}
	data, err := os.ReadFile(jsonPath)
	if err != nil {
		t.Fatalf("read envelope: %v", err)
	}
	var read Envelope
	if err := json.Unmarshal(data, &read); err != nil {
		t.Fatalf("the envelope is not JSON: %v", err)
	}
	if read.Instruction != env.Instruction || read.ElementHTMLPath != htmlPath {
		t.Fatalf("the envelope round-tripped as %+v", read)
	}

	RemoveEnvelope(dir, env.TurnID)
	if _, err := os.Stat(jsonPath); !os.IsNotExist(err) {
		t.Fatalf("the envelope outlived its turn: %v", err)
	}
	if _, err := os.Stat(htmlPath); !os.IsNotExist(err) {
		t.Fatalf("the element outlived its turn: %v", err)
	}
}

func TestWriteEnvelopeRefusesAnInventedTurnId(t *testing.T) {
	if _, _, err := WriteEnvelope(t.TempDir(), Envelope{TurnID: "../../escape"}, ""); err == nil {
		t.Fatal("an envelope was written under a path a turn id must never name")
	}
}

func TestSweepStaleKeepsTheDaysTurnsAndDropsTheOlderOnes(t *testing.T) {
	dir := t.TempDir()
	now := time.Now()
	fresh := NewTurnID()
	old := NewTurnID()
	if _, _, err := WriteEnvelope(dir, Envelope{TurnID: fresh}, "new"); err != nil {
		t.Fatalf("write fresh: %v", err)
	}
	oldJSON, oldHTML, err := WriteEnvelope(dir, Envelope{TurnID: old}, "old")
	if err != nil {
		t.Fatalf("write old: %v", err)
	}
	stale := now.Add(-25 * time.Hour)
	for _, path := range []string{oldJSON, oldHTML} {
		if err := os.Chtimes(path, stale, stale); err != nil {
			t.Fatalf("age %s: %v", path, err)
		}
	}

	SweepStale(dir, DefaultSweepAge, now)

	if _, err := os.Stat(oldJSON); !os.IsNotExist(err) {
		t.Fatalf("a day-old envelope survived the sweep: %v", err)
	}
	if _, err := os.Stat(oldHTML); !os.IsNotExist(err) {
		t.Fatalf("a day-old element survived the sweep: %v", err)
	}
	if _, err := os.Stat(filepath.Join(dir, "agent", "turns", fresh+".json")); err != nil {
		t.Fatalf("this run's envelope was swept: %v", err)
	}
}

func newTestTurn(id, file string) (*ActiveTurn, context.Context) {
	ctx, cancel := context.WithCancel(context.Background())
	return &ActiveTurn{TurnID: id, File: file, TargetLabel: "Claude Code", Kind: sessions.KindClaude, Started: time.Now(), Cancel: cancel}, ctx
}

func TestManagerRefusesTwoTurnsOnOneFile(t *testing.T) {
	m := New(t.TempDir())
	first, _ := newTestTurn(NewTurnID(), fileA)
	if err := m.Start(first); err != nil {
		t.Fatalf("start: %v", err)
	}
	second, _ := newTestTurn(NewTurnID(), fileA)
	if err := m.Start(second); err == nil {
		t.Fatal("a second turn started on a file that already had one")
	}
	other, _ := newTestTurn(NewTurnID(), fileB)
	if err := m.Start(other); err != nil {
		t.Fatalf("another file's turn was refused: %v", err)
	}
	m.Finish(first.TurnID)
	again, _ := newTestTurn(NewTurnID(), fileA)
	if err := m.Start(again); err != nil {
		t.Fatalf("a turn after the first finished was refused: %v", err)
	}
}

func TestNotifyFileUpdatedReachesOnlyTheWatchingFile(t *testing.T) {
	m := New(t.TempDir())
	m.SetSettleWindow(25 * time.Millisecond)
	turn, _ := newTestTurn(NewTurnID(), fileA)
	var statuses []string
	turn.OnStatus = func(text string) { statuses = append(statuses, text) }
	if err := m.Start(turn); err != nil {
		t.Fatalf("start: %v", err)
	}
	m.NotifyFileUpdated(fileB, "file-watcher")
	select {
	case done := <-turn.Done:
		t.Fatalf("another file's write ended this turn: %+v", done)
	default:
	}
	m.NotifyFileUpdated(fileA, "file-watcher")
	// A follow-up edit inside the settle window resets the timer so multi-edit
	// turns produce one completion after the final write.
	time.Sleep(12 * time.Millisecond)
	select {
	case done := <-turn.Done:
		t.Fatalf("turn completed before the settle window elapsed: %+v", done)
	default:
	}
	m.NotifyFileUpdated(fileA, "file-watcher")
	select {
	case done := <-turn.Done:
		if done.Source != "file-watcher" {
			t.Fatalf("the completion named %q", done.Source)
		}
	case <-time.After(time.Second):
		t.Fatal("the file's own write did not finish its turn")
	}
	if len(statuses) != 1 || statuses[0] != "Editing in Claude Code" {
		t.Fatalf("status lines = %v, want one Editing in Claude Code line", statuses)
	}
}

func TestReportStatusAndDoneAnswerOnlyForARunningTurn(t *testing.T) {
	m := New(t.TempDir())
	turn, _ := newTestTurn(NewTurnID(), fileA)
	var seen []string
	turn.OnStatus = func(text string) { seen = append(seen, text) }
	if err := m.Start(turn); err != nil {
		t.Fatalf("start: %v", err)
	}
	if !m.ReportStatus(turn.TurnID, "halfway") {
		t.Fatal("a running turn did not report its status")
	}
	if len(seen) != 1 || seen[0] != "halfway" {
		t.Fatalf("the page was told %v", seen)
	}
	if m.ReportStatus("turn_ffffffffffffffffffffffff", "halfway") {
		t.Fatal("a status reached a turn that is not running")
	}
	if !m.ReportDone(turn.TurnID, "done") {
		t.Fatal("a running turn did not report done")
	}
	select {
	case done := <-turn.Done:
		if done.Source != "cli-done" || done.Note != "done" {
			t.Fatalf("the completion was %+v", done)
		}
	case <-time.After(time.Second):
		t.Fatal("done did not finish the turn")
	}
	// A late status or done for a completed turn stays idempotent (true / 200)
	// so cooperative agents calling `hyperclay agent done` after a settle do not
	// get an error exit code.
	if !m.ReportStatus(turn.TurnID, "late status") {
		t.Fatal("a late status on a completed turn should answer true")
	}
	if !m.ReportDone(turn.TurnID, "late done") {
		t.Fatal("a late done on a completed turn should answer true")
	}
	m.Complete(turn.TurnID, "", "")
	if !m.ReportDone(turn.TurnID, "after complete") || !m.ReportStatus(turn.TurnID, "after complete") {
		t.Fatal("a late done/status after Complete should stay idempotent for the undo window")
	}
	// Long status on an active turn is clamped to 200 runes.
	longTurn, _ := newTestTurn(NewTurnID(), fileB)
	var longSeen []string
	longTurn.OnStatus = func(text string) { longSeen = append(longSeen, text) }
	if err := m.Start(longTurn); err != nil {
		t.Fatalf("start longTurn: %v", err)
	}
	if !m.ReportStatus(longTurn.TurnID, strings.Repeat("x", 500)) {
		t.Fatal("a long status on an active turn was refused")
	}
	if got := longSeen[len(longSeen)-1]; len([]rune(got)) != 200 {
		t.Fatalf("the status kept %d runes, want 200", len([]rune(got)))
	}
}

func TestUndoInfoStaysWithTheFileItWatched(t *testing.T) {
	dir := t.TempDir()
	m := New(dir)
	turn, _ := newTestTurn(NewTurnID(), fileA)
	turn.BeforeVersion = "2026-01-01T00-00-00.000Z.html"
	envPath, _, err := WriteEnvelope(dir, Envelope{TurnID: turn.TurnID, File: fileA}, "<h1>x</h1>")
	if err != nil {
		t.Fatalf("write envelope: %v", err)
	}
	if err := m.Start(turn); err != nil {
		t.Fatalf("start: %v", err)
	}
	m.Complete(turn.TurnID, turn.BeforeVersion, `"after-etag"`)

	if version, etag, ok := m.UndoInfo(fileA, turn.TurnID); !ok || version != turn.BeforeVersion || etag != `"after-etag"` {
		t.Fatalf("undo answered %q, %q, %v, want the recorded version and etag", version, etag, ok)
	}
	if _, _, ok := m.UndoInfo(fileB, turn.TurnID); ok {
		t.Fatal("another file could undo with this turn's id")
	}
	if _, _, ok := m.UndoInfo(fileA, NewTurnID()); ok {
		t.Fatal("an invented turn id answered a version")
	}
	if _, err := os.Stat(envPath); !os.IsNotExist(err) {
		t.Fatalf("Complete left the envelope behind: %v", err)
	}

	// Finish (cancel/timeout) leaves the envelope on disk for the 24h sweep
	// and records no undo.
	cancelled, _ := newTestTurn(NewTurnID(), fileB)
	cancelled.BeforeVersion = "2026-01-01T00-00-01.000Z.html"
	cancelEnv, _, err := WriteEnvelope(dir, Envelope{TurnID: cancelled.TurnID, File: fileB}, "")
	if err != nil {
		t.Fatalf("write cancel envelope: %v", err)
	}
	if err := m.Start(cancelled); err != nil {
		t.Fatalf("start cancelled: %v", err)
	}
	m.Finish(cancelled.TurnID)
	if _, _, ok := m.UndoInfo(fileB, cancelled.TurnID); ok {
		t.Fatal("a cancelled turn recorded an undo entry")
	}
	if _, err := os.Stat(cancelEnv); err != nil {
		t.Fatalf("Finish removed the envelope of a cancelled/timed-out turn: %v", err)
	}
}

func TestNoteTabSaveTracksPreAndPostAgentEdits(t *testing.T) {
	m := New(t.TempDir())
	m.SetSettleWindow(200 * time.Millisecond)
	turn, _ := newTestTurn(NewTurnID(), fileA)
	if err := m.Start(turn); err != nil {
		t.Fatalf("start: %v", err)
	}
	// Tab save before agent writes advances the pre-agent snapshot.
	m.NoteTabSave(fileA, []byte("<html><body>typo fixed</body></html>"))
	pending, after, wrote := m.TabState(turn.TurnID)
	if after || wrote || string(pending) != "<html><body>typo fixed</body></html>" {
		t.Fatalf("TabState before agent write = (%q, %v, %v)", pending, after, wrote)
	}
	// Agent writes, then tab saves again -> undo must be disabled.
	m.NotifyFileUpdated(fileA, "agent-lane")
	m.NoteTabSave(fileA, []byte("<html><body>user typed on top</body></html>"))
	_, after, wrote = m.TabState(turn.TurnID)
	if !after || !wrote {
		t.Fatal("a tab save after the agent wrote did not disable undo")
	}
	m.Finish(turn.TurnID)
}

func TestRunningListsTurnsOldestFirst(t *testing.T) {
	m := New(t.TempDir())
	older, olderCtx := newTestTurn(NewTurnID(), fileA)
	older.Started = time.Now().Add(-time.Minute)
	newer, _ := newTestTurn(NewTurnID(), fileB)
	for _, turn := range []*ActiveTurn{newer, older} {
		if err := m.Start(turn); err != nil {
			t.Fatalf("start: %v", err)
		}
	}
	running := m.Running()
	if len(running) != 2 || running[0].TurnID != older.TurnID || running[1].TurnID != newer.TurnID {
		t.Fatalf("running answered %+v, want the older turn first", running)
	}
	if !m.Cancel(older.TurnID) {
		t.Fatal("cancel did not find the running turn")
	}
	select {
	case <-olderCtx.Done():
	case <-time.After(time.Second):
		t.Fatal("cancel did not stop watching")
	}
	select {
	case <-newer.Done:
		t.Fatal("cancelling one turn finished another")
	default:
	}
}
