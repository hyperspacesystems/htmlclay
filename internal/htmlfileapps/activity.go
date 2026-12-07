package htmlfileapps

import (
	"bytes"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"time"
)

// errBadActivityID refuses a log for anything but an install id.
var errBadActivityID = errors.New("htmlfileapps: bad app id for the activity log")

// <configDir>/apps/<appId>/activity.jsonl: 0600, one object per line, appended
// only by the host, rotated at 2 MB with one older file kept, deleted at
// uninstall.
type Activity struct {
	At      time.Time `json:"at"`
	Kind    string    `json:"kind"` // install | uninstall | grant | never | revoke | code-change | command | files | ai | stop | clipboard-read | claim
	Power   string    `json:"power,omitempty"`
	Code    string    `json:"code,omitempty"` // the code hash in force
	Tier    string    `json:"tier,omitempty"`
	Typed   bool      `json:"typed,omitempty"`
	Follow  bool      `json:"follow,omitempty"` // code-change: a follow grant covered it
	Run     string    `json:"run,omitempty"`    // pairs a command's start and end
	Phase   string    `json:"phase,omitempty"`  // start | end
	Argv    []string  `json:"argv,omitempty"`   // 2 KiB in all, the rest cut
	Dir     string    `json:"dir,omitempty"`
	PID     int       `json:"pid,omitempty"`
	Exit    *int      `json:"exit,omitempty"`
	End     string    `json:"end,omitempty"` // exited | stopped | timeout | revoked | reload | quit | code-change | host-gone
	Ms      int64     `json:"ms,omitempty"`
	Root    string    `json:"root,omitempty"`  // files and ai: the folder
	Files   int       `json:"files,omitempty"` // ai: number of attached files
	Reads   int       `json:"reads,omitempty"` // files: counts since the last record for this folder
	Writes  int       `json:"writes,omitempty"`
	Trashed int       `json:"trashed,omitempty"`
	Engine  string    `json:"engine,omitempty"`
	Model   string    `json:"model,omitempty"`
	In      int       `json:"in,omitempty"`  // ai: prompt bytes
	Out     int       `json:"out,omitempty"` // ai: answer bytes
}

// activityMax is when the log rotates; one older file is kept.
var activityMax int64 = 2 << 20

// activityMu serializes appends, so two records never interleave a line.
var activityMu sync.Mutex

// Log appends one record to <configDir>/apps/<appId>/activity.jsonl (0600, in
// a 0700 folder), rotating to activity.1.jsonl past activityMax.
func Log(configDir, appID string, a Activity) error {
	if !ValidID(appID) {
		return errBadActivityID
	}
	if a.At.IsZero() {
		a.At = time.Now().UTC()
	}
	a.Argv = cutArgv(a.Argv, 2<<10)
	line, err := json.Marshal(a)
	if err != nil {
		return err
	}
	dir := AppDir(configDir, appID)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	path := filepath.Join(dir, "activity.jsonl")
	activityMu.Lock()
	defer activityMu.Unlock()
	if info, err := os.Stat(path); err == nil && info.Size()+int64(len(line))+1 > activityMax {
		if err := os.Rename(path, filepath.Join(dir, "activity.1.jsonl")); err != nil {
			return err
		}
	}
	f, err := os.OpenFile(path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	defer f.Close()
	if err := f.Chmod(0o600); err != nil {
		return err
	}
	_, err = f.Write(append(line, '\n'))
	return err
}

// cutArgv keeps argv to at most limit bytes in all, cutting the rest.
func cutArgv(argv []string, limit int) []string {
	if len(argv) == 0 {
		return nil
	}
	var out []string
	size := 0
	for _, arg := range argv {
		if size+len(arg) > limit {
			break
		}
		size += len(arg)
		out = append(out, arg)
	}
	return out
}

// RecentActivity is the newest n records, newest first, from both files.
func RecentActivity(configDir, appID string, n int) []Activity {
	if !ValidID(appID) || n <= 0 {
		return nil
	}
	dir := AppDir(configDir, appID)
	var out []Activity
	for _, name := range []string{"activity.jsonl", "activity.1.jsonl"} {
		recs := cachedActivity(filepath.Join(dir, name))
		if len(recs) > n {
			recs = recs[len(recs)-n:]
		}
		out = append(out, recs...)
	}
	slices.SortStableFunc(out, func(a, b Activity) int { return b.At.Compare(a.At) })
	if len(out) > n {
		out = out[:n]
	}
	return out
}

// activityCache holds each log file's parsed records with the size and
// modification time they were read at, so a rebuild that finds the file
// unchanged parses nothing.
var activityCache sync.Map // path → activityCacheEntry

type activityCacheEntry struct {
	size int64
	mod  time.Time
	recs []Activity
}

// cachedActivity is readActivity through activityCache. The slice it returns
// is shared: callers copy before changing it.
func cachedActivity(path string) []Activity {
	info, err := os.Stat(path)
	if err != nil {
		activityCache.Delete(path)
		return nil
	}
	if v, ok := activityCache.Load(path); ok {
		e := v.(activityCacheEntry)
		if e.size == info.Size() && e.mod.Equal(info.ModTime()) {
			return e.recs
		}
	}
	recs := readActivity(path)
	activityCache.Store(path, activityCacheEntry{size: info.Size(), mod: info.ModTime(), recs: recs})
	return recs
}

// readActivity reads one file's records, oldest first.
func readActivity(path string) []Activity {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil
	}
	var out []Activity
	for _, line := range bytes.Split(data, []byte("\n")) {
		if len(line) == 0 {
			continue
		}
		var a Activity
		if json.Unmarshal(line, &a) == nil {
			out = append(out, a)
		}
	}
	return out
}

// ClearActivity deletes both files.
func ClearActivity(configDir, appID string) error {
	if !ValidID(appID) {
		return errBadActivityID
	}
	dir := AppDir(configDir, appID)
	for _, name := range []string{"activity.jsonl", "activity.1.jsonl"} {
		if err := os.Remove(filepath.Join(dir, name)); err != nil && !os.IsNotExist(err) {
			return err
		}
	}
	return nil
}

// ClipboardReads sums the clipboard reads recorded across both activity files.
func ClipboardReads(configDir, appID string) int {
	if !ValidID(appID) {
		return 0
	}
	dir := AppDir(configDir, appID)
	total := 0
	for _, name := range []string{"activity.jsonl", "activity.1.jsonl"} {
		for _, a := range cachedActivity(filepath.Join(dir, name)) {
			if a.Kind == "clipboard-read" {
				total += a.Reads
			}
		}
	}
	return total
}
