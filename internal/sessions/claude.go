package sessions

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

const (
	defaultProbeTimeout = 300 * time.Millisecond
	transcriptHeadLimit = 64 << 10
)

// ClaudeSource reads the sessions Claude Code keeps under its own folder.
type ClaudeSource struct {
	Home         string
	ProbeTimeout time.Duration
	CheckPID     func(pid int, procStart int64) bool
	ProbeSocket  func(ctx context.Context, socket string) bool
}

// claudeEntry is one Claude Code session record. ProcStart is decoded leniently
// because Claude Code writes an lstart string ("Tue Dec  8 22:58:03 2026") on
// macOS and may write a numeric timestamp on other builds.
type claudeEntry struct {
	PID                 int             `json:"pid"`
	SessionID           string          `json:"sessionId"`
	Cwd                 string          `json:"cwd"`
	StartedAt           int64           `json:"startedAt"`
	ProcStart           json.RawMessage `json:"procStart"`
	MessagingSocketPath string          `json:"messagingSocketPath"`
	Name                string          `json:"name"`
	Status              string          `json:"status"`
	UpdatedAt           int64           `json:"updatedAt"`
}

func (c *ClaudeSource) Kind() Kind { return KindClaude }

func (c *ClaudeSource) checkPID(pid int, procStart int64) bool {
	if c.CheckPID != nil {
		return c.CheckPID(pid, procStart)
	}
	return pidMatches(pid, procStart)
}

func (c *ClaudeSource) probeTimeout() time.Duration {
	if c.ProbeTimeout > 0 {
		return c.ProbeTimeout
	}
	return defaultProbeTimeout
}

func (c *ClaudeSource) probe(ctx context.Context, socket string) bool {
	if !validSocketPath(socket) {
		return false
	}
	if c.ProbeSocket != nil {
		return c.ProbeSocket(ctx, socket)
	}
	return probeSocket(ctx, socket, c.probeTimeout())
}

// List answers every live Claude Code session, newest first.
func (c *ClaudeSource) List(ctx context.Context) ([]Session, error) {
	dir := filepath.Join(c.Home, ".claude", "sessions")
	names, err := os.ReadDir(dir)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, err
	}
	var out []Session
	for _, name := range names {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		if name.IsDir() || !strings.HasSuffix(name.Name(), ".json") {
			continue
		}
		entry, ok := readClaudeEntry(filepath.Join(dir, name.Name()))
		if !ok {
			continue
		}
		if !ValidUUID(entry.SessionID) || entry.PID <= 0 || !validSocketPath(entry.MessagingSocketPath) {
			continue
		}
		procStart := parseProcStart(entry.ProcStart, entry.StartedAt)
		if !c.checkPID(entry.PID, procStart) {
			continue
		}
		if !c.probe(ctx, entry.MessagingSocketPath) {
			continue
		}
		out = append(out, Session{
			Kind:      KindClaude,
			ID:        entry.SessionID,
			Name:      entry.Name,
			Cwd:       entry.Cwd,
			Socket:    entry.MessagingSocketPath,
			PID:       entry.PID,
			Live:      true,
			Busy:      strings.EqualFold(entry.Status, "busy") || strings.EqualFold(entry.Status, "working"),
			Resumable: claudeResumable(c.Home, entry.SessionID),
			UpdatedAt: millisTime(entry.UpdatedAt),
		})
	}
	sortSessions(out)
	return out, nil
}

// Get answers one live Claude Code session by id, or a transcript that can be
// resumed when no live process owns it. It scans directly for id so unrelated
// sockets are never probed, and if a live PID owns id even without an answering
// socket it reports Live: true with an empty Socket so Deliver refuses rather
// than spawning a second concurrent --resume process.
func (c *ClaudeSource) Get(ctx context.Context, id string) (Session, bool) {
	if !ValidUUID(id) {
		return Session{}, false
	}
	dir := filepath.Join(c.Home, ".claude", "sessions")
	var liveNoSocket *Session
	if names, err := os.ReadDir(dir); err == nil {
		for _, name := range names {
			if ctx.Err() != nil {
				return Session{}, false
			}
			if name.IsDir() || !strings.HasSuffix(name.Name(), ".json") {
				continue
			}
			entry, ok := readClaudeEntry(filepath.Join(dir, name.Name()))
			if !ok || entry.SessionID != id || entry.PID <= 0 {
				continue
			}
			procStart := parseProcStart(entry.ProcStart, entry.StartedAt)
			if !c.checkPID(entry.PID, procStart) {
				continue
			}
			sess := Session{
				Kind:      KindClaude,
				ID:        entry.SessionID,
				Name:      entry.Name,
				Cwd:       entry.Cwd,
				PID:       entry.PID,
				Live:      true,
				Busy:      strings.EqualFold(entry.Status, "busy") || strings.EqualFold(entry.Status, "working"),
				Resumable: claudeResumable(c.Home, entry.SessionID),
				UpdatedAt: millisTime(entry.UpdatedAt),
			}
			if validSocketPath(entry.MessagingSocketPath) && c.probe(ctx, entry.MessagingSocketPath) {
				sess.Socket = entry.MessagingSocketPath
				return sess, true
			}
			if liveNoSocket == nil {
				copySess := sess
				liveNoSocket = &copySess
			}
		}
	}
	if liveNoSocket != nil {
		return *liveNoSocket, true
	}
	if transcript := claudeTranscript(c.Home, id); transcript != "" {
		return Session{
			Kind:      KindClaude,
			ID:        id,
			Cwd:       readTranscriptCwd(transcript),
			Live:      false,
			Resumable: true,
		}, true
	}
	return Session{}, false
}

func readClaudeEntry(path string) (claudeEntry, bool) {
	data, err := os.ReadFile(path)
	if err != nil {
		return claudeEntry{}, false
	}
	var entry claudeEntry
	if err := json.Unmarshal(bytes.TrimSpace(data), &entry); err != nil {
		return claudeEntry{}, false
	}
	return entry, true
}

// validSocketPath requires an absolute path free of quotes and control bytes
// before it can be probed or placed into a relay prompt.
func validSocketPath(socket string) bool {
	if socket == "" || !filepath.IsAbs(socket) {
		return false
	}
	for i := 0; i < len(socket); i++ {
		if socket[i] < 0x20 || socket[i] == 0x7f || socket[i] == '"' {
			return false
		}
	}
	return true
}

// parseProcStart parses Claude Code's procStart field, which may be a Unix
// timestamp (seconds or milliseconds) or an lstart string ("Tue Dec  8 22:58:03 2026").
// Unknown formats return 0 so a live session is never dropped on format drift.
func parseProcStart(raw json.RawMessage, startedAt int64) int64 {
	raw = bytes.TrimSpace(raw)
	if len(raw) == 0 || bytes.Equal(raw, []byte("null")) {
		return 0
	}
	if raw[0] == '"' {
		var text string
		if json.Unmarshal(raw, &text) != nil {
			return 0
		}
		text = strings.TrimSpace(text)
		for _, layout := range []string{time.RFC3339Nano, time.RFC3339} {
			if at, err := time.Parse(layout, text); err == nil {
				return at.Unix()
			}
		}
		if utc, err := time.Parse(time.ANSIC, text); err == nil {
			if startedAt > 0 {
				want := startedAt
				if want > 1e12 {
					want /= 1000
				}
				if local, err := time.ParseInLocation(time.ANSIC, text, time.Local); err == nil {
					if abs64(local.Unix()-want) < abs64(utc.Unix()-want) {
						return local.Unix()
					}
				}
			}
			return utc.Unix()
		}
		return 0
	}
	var num float64
	if json.Unmarshal(raw, &num) != nil || num <= 0 {
		return 0
	}
	return int64(num)
}

func abs64(v int64) int64 {
	if v < 0 {
		return -v
	}
	return v
}

func claudeTranscript(home, sessionID string) string {
	if !ValidUUID(sessionID) {
		return ""
	}
	matches, err := filepath.Glob(filepath.Join(home, ".claude", "projects", "*", sessionID+".jsonl"))
	if err != nil || len(matches) == 0 {
		return ""
	}
	return matches[0]
}

// claudeResumable reports a transcript Claude Code kept for id, which
// `--resume` can open.
func claudeResumable(home, sessionID string) bool {
	return claudeTranscript(home, sessionID) != ""
}

// readTranscriptCwd recovers the session's working folder from the beginning of
// its JSONL transcript so a CLI-bound session without --cwd resumes in the
// right project folder.
func readTranscriptCwd(transcriptPath string) string {
	f, err := os.Open(transcriptPath)
	if err != nil {
		return ""
	}
	defer f.Close()
	data, err := io.ReadAll(io.LimitReader(f, transcriptHeadLimit))
	if err != nil {
		return ""
	}
	for _, line := range bytes.Split(data, []byte("\n")) {
		line = bytes.TrimSpace(line)
		if len(line) == 0 {
			continue
		}
		var rec struct {
			Cwd string `json:"cwd"`
		}
		if json.Unmarshal(line, &rec) == nil && rec.Cwd != "" && filepath.IsAbs(rec.Cwd) {
			return rec.Cwd
		}
	}
	return ""
}

// millisTime reads a stored millisecond stamp, and the zero time when it is
// missing.
func millisTime(v int64) time.Time {
	if v <= 0 {
		return time.Time{}
	}
	return time.UnixMilli(v)
}

// sortSessions orders sessions newest first.
func sortSessions(list []Session) {
	sort.SliceStable(list, func(i, j int) bool { return list[i].UpdatedAt.After(list[j].UpdatedAt) })
}
