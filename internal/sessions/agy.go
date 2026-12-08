package sessions

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"
)

const (
	agyTitleLimit   = 64 << 10
	agyHistoryLimit = 512 << 10
	agyNameRunes    = 80
)

// AgySource reads the sessions Antigravity keeps under its own folder.
type AgySource struct {
	Home     string
	IsLocked func(path string) bool
}

// agyHistoryEntry is one conversation history.jsonl names.
type agyHistoryEntry struct {
	ConversationID string
	Workspace      string
	Display        string
	Timestamp      time.Time
}

type agyHistoryLine struct {
	ConversationID string          `json:"conversationId"`
	Workspace      string          `json:"workspace"`
	Display        string          `json:"display"`
	Timestamp      json.RawMessage `json:"timestamp"`
}

func (a *AgySource) Kind() Kind { return KindAgy }

func (a *AgySource) baseDir() string {
	return filepath.Join(a.Home, ".gemini", "antigravity-cli")
}

func (a *AgySource) isLocked(path string) bool {
	if a.IsLocked != nil {
		return a.IsLocked(path)
	}
	return isPresenceLocked(path)
}

// List answers every live Antigravity session, newest first.
func (a *AgySource) List(ctx context.Context) ([]Session, error) {
	base := a.baseDir()
	history := readAgyHistoryTail(base)
	names, err := os.ReadDir(filepath.Join(base, "presence"))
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
		if name.IsDir() || !strings.HasSuffix(name.Name(), ".lock") {
			continue
		}
		id := strings.TrimSuffix(name.Name(), ".lock")
		if !ValidUUID(id) {
			continue
		}
		if !a.isLocked(filepath.Join(base, "presence", name.Name())) {
			continue
		}
		entry := history[id]
		sess := Session{
			Kind:      KindAgy,
			ID:        id,
			Live:      true,
			Resumable: agyResumable(base, id),
			Cwd:       entry.Workspace,
			UpdatedAt: entry.Timestamp,
		}
		sess.Name = readAgyTitle(base, id)
		if sess.Name == "" {
			sess.Name = entry.Display
		}
		if sess.Name == "" {
			sess.Name = id[:8]
		}
		out = append(out, sess)
	}
	sortSessions(out)
	return out, nil
}

// Get answers one Antigravity session by id, live or resumable.
func (a *AgySource) Get(ctx context.Context, id string) (Session, bool) {
	if !ValidUUID(id) {
		return Session{}, false
	}
	base := a.baseDir()
	live := a.isLocked(filepath.Join(base, "presence", id+".lock"))
	resumable := agyResumable(base, id)
	if !live && !resumable {
		return Session{}, false
	}
	entry := readAgyHistoryTail(base)[id]
	sess := Session{Kind: KindAgy, ID: id, Live: live, Resumable: resumable, Cwd: entry.Workspace, UpdatedAt: entry.Timestamp}
	sess.Name = readAgyTitle(base, id)
	if sess.Name == "" {
		sess.Name = entry.Display
	}
	if sess.Name == "" {
		sess.Name = id[:8]
	}
	return sess, true
}

// readAgyTitle reads the name Antigravity annotated a conversation with.
func readAgyTitle(baseDir, id string) string {
	f, err := os.Open(filepath.Join(baseDir, "annotations", id+".pbtxt"))
	if err != nil {
		return ""
	}
	defer f.Close()
	data, err := io.ReadAll(io.LimitReader(f, agyTitleLimit))
	if err != nil {
		return ""
	}
	const marker = `title:"`
	i := bytes.Index(data, []byte(marker))
	if i < 0 {
		return ""
	}
	rest := data[i+len(marker):]
	var out []byte
	for j := 0; j < len(rest); j++ {
		switch c := rest[j]; c {
		case '\\':
			if j+1 < len(rest) {
				j++
				out = append(out, rest[j])
			}
		case '"':
			return clampRunes(strings.TrimSpace(string(out)), agyNameRunes)
		default:
			out = append(out, c)
		}
	}
	return clampRunes(strings.TrimSpace(string(out)), agyNameRunes)
}

// readAgyHistoryTail reads the newest history entry per conversation from the
// end of history.jsonl.
func readAgyHistoryTail(baseDir string) map[string]agyHistoryEntry {
	out := map[string]agyHistoryEntry{}
	f, err := os.Open(filepath.Join(baseDir, "history.jsonl"))
	if err != nil {
		return out
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return out
	}
	offset := int64(0)
	if info.Size() > agyHistoryLimit {
		offset = info.Size() - agyHistoryLimit
	}
	if _, err := f.Seek(offset, io.SeekStart); err != nil {
		return out
	}
	data, err := io.ReadAll(io.LimitReader(f, agyHistoryLimit))
	if err != nil {
		return out
	}
	if offset > 0 {
		if cut := bytes.IndexByte(data, '\n'); cut >= 0 {
			data = data[cut+1:]
		} else {
			data = nil
		}
	}
	for _, line := range bytes.Split(data, []byte("\n")) {
		line = bytes.TrimSpace(line)
		if len(line) == 0 {
			continue
		}
		var entry agyHistoryLine
		if err := json.Unmarshal(line, &entry); err != nil || !ValidUUID(entry.ConversationID) {
			continue
		}
		next := agyHistoryEntry{
			ConversationID: entry.ConversationID,
			Workspace:      entry.Workspace,
			Display:        entry.Display,
			Timestamp:      agyTime(entry.Timestamp),
		}
		if prev, ok := out[entry.ConversationID]; ok && next.Timestamp.Before(prev.Timestamp) {
			continue
		}
		out[entry.ConversationID] = next
	}
	return out
}

// agyResumable reports a conversation Antigravity kept a brain folder for.
func agyResumable(baseDir, id string) bool {
	if !ValidUUID(id) {
		return false
	}
	fi, err := os.Stat(filepath.Join(baseDir, "brain", id))
	return err == nil && fi.IsDir()
}

// agyTime reads a history stamp written as milliseconds or as RFC 3339.
func agyTime(raw json.RawMessage) time.Time {
	raw = bytes.TrimSpace(raw)
	if len(raw) == 0 {
		return time.Time{}
	}
	if raw[0] == '"' {
		var text string
		if json.Unmarshal(raw, &text) != nil {
			return time.Time{}
		}
		for _, layout := range []string{time.RFC3339Nano, time.RFC3339} {
			if at, err := time.Parse(layout, text); err == nil {
				return at
			}
		}
		return time.Time{}
	}
	var num float64
	if json.Unmarshal(raw, &num) != nil || num <= 0 {
		return time.Time{}
	}
	if num > 1e12 {
		return time.UnixMilli(int64(num))
	}
	return time.Unix(int64(num), 0)
}

// clampRunes cuts text to at most n runes.
func clampRunes(text string, n int) string {
	runes := []rune(text)
	if len(runes) <= n {
		return text
	}
	return string(runes[:n])
}
