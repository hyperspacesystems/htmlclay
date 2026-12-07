package htmlfileapps

import (
	"bytes"
	"os"
	"path/filepath"
	"testing"
	"time"
)

// TestLogAppendsRotatesAndReadsNewestFirst: the log rotates at its cap, keeps
// one older file, reads newest first across both, and is private. Bug that
// fails it: rotation renaming over the older file before it is read.
func TestLogAppendsRotatesAndReadsNewestFirst(t *testing.T) {
	dir := t.TempDir()
	saved := activityMax
	activityMax = 400
	t.Cleanup(func() { activityMax = saved })
	id := NewID()
	start := time.Now().UTC()
	for i := 0; i < 20; i++ {
		if err := Log(dir, id, Activity{Kind: "files", Root: "/tmp/x", Reads: i, At: start.Add(time.Duration(i) * time.Second)}); err != nil {
			t.Fatal(err)
		}
	}
	appDir := AppDir(dir, id)
	for _, name := range []string{"activity.jsonl", "activity.1.jsonl"} {
		info, err := os.Stat(filepath.Join(appDir, name))
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if info.Mode().Perm() != 0o600 {
			t.Fatalf("%s is %v, want 0600", name, info.Mode().Perm())
		}
	}
	lines, newest := 0, 0
	for i, name := range []string{"activity.jsonl", "activity.1.jsonl"} {
		data, err := os.ReadFile(filepath.Join(appDir, name))
		if err != nil {
			t.Fatal(err)
		}
		n := bytes.Count(data, []byte("\n"))
		lines += n
		if i == 0 {
			newest = n
		}
	}
	recent := RecentActivity(dir, id, 100)
	if len(recent) != lines || len(recent) <= newest {
		t.Fatalf("read %d records, want all %d in both files", len(recent), lines)
	}
	for i := 1; i < len(recent); i++ {
		if recent[i].At.After(recent[i-1].At) {
			t.Fatalf("record %d is newer than the one before it", i)
		}
	}
	if recent[0].Reads != 19 {
		t.Fatalf("newest record = %+v, want the last one written", recent[0])
	}
	if err := ClearActivity(dir, id); err != nil {
		t.Fatal(err)
	}
	if got := RecentActivity(dir, id, 10); len(got) != 0 {
		t.Fatalf("Clear left %d records", len(got))
	}
}

// TestLogRefusesABadAppID: a log path can never walk out of the apps folder.
func TestLogRefusesABadAppID(t *testing.T) {
	dir := t.TempDir()
	if err := Log(dir, "../x", Activity{Kind: "install"}); err == nil {
		t.Fatal("Log accepted a traversing app id")
	}
	if _, err := os.Stat(filepath.Join(dir, "x")); !os.IsNotExist(err) {
		t.Fatalf("Log wrote outside the apps folder: %v", err)
	}
	if err := ClearActivity(dir, "../x"); err == nil {
		t.Fatal("ClearActivity accepted a traversing app id")
	}
}
