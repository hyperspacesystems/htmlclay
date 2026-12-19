package versions

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func keptPage(body string) []byte {
	return []byte("<!doctype html><html><body>" + body + "</body></html>")
}

// A page keeps typing it could not place as a version named for it, once per
// request: a retry after a lost reply, or a second tab, gets the version the first
// request made instead of a second copy.
func TestKeepLabeledKeepsOneVersionPerRequest(t *testing.T) {
	s := newStore(t)
	path := "/home/u/notes.html"
	key := Key(path, nil)
	if _, err := s.Backup(key, path, keptPage("saved")); err != nil {
		t.Fatal(err)
	}

	first, err := s.KeepLabeled(key, path, keptPage("saved and typed"), "Unsaved typing from 14:02", "capsule:w-1:0")
	if err != nil {
		t.Fatal(err)
	}
	again, err := s.KeepLabeled(key, path, keptPage("saved and typed, rebuilt by another tab"), "Unsaved typing from 14:02", "capsule:w-1:0")
	if err != nil {
		t.Fatal(err)
	}
	if again != first {
		t.Fatalf("the same request kept a second version: %q then %q", first, again)
	}

	entries, err := s.List(key, path)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 2 {
		t.Fatalf("versions = %d, want the save and one kept version", len(entries))
	}
	if entries[0].Name != first || entries[0].Label != "Unsaved typing from 14:02" {
		t.Fatalf("newest version = %+v, want %q labelled", entries[0], first)
	}
	if entries[1].Label != "" {
		t.Fatalf("the save's own version carries a label: %+v", entries[1])
	}
	data, err := s.Read(key, path, first)
	if err != nil || !strings.Contains(string(data), "saved and typed") {
		t.Fatalf("kept version reads %q, %v", data, err)
	}

	other, err := s.KeepLabeled(key, path, keptPage("other typing"), "Unsaved typing from 14:05", "capsule:w-2:0")
	if err != nil {
		t.Fatal(err)
	}
	if other == first {
		t.Fatal("another request was answered with the first request's version")
	}
}

// A label and a request outlive the backups written after them, and leave with
// the version they name.
func TestKeepLabeledSurvivesLaterBackups(t *testing.T) {
	s := newStore(t)
	path := "/home/u/notes.html"
	key := Key(path, nil)
	kept, err := s.KeepLabeled(key, path, keptPage("typed"), "Unsaved typing from 09:30", "capsule:w-1:3")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.Backup(key, path, keptPage("a later save")); err != nil {
		t.Fatal(err)
	}

	entries, err := s.List(key, path)
	if err != nil {
		t.Fatal(err)
	}
	var label string
	for _, e := range entries {
		if e.Name == kept {
			label = e.Label
		}
	}
	if label != "Unsaved typing from 09:30" {
		t.Fatalf("label after a later backup = %q", label)
	}
	again, err := s.KeepLabeled(key, path, keptPage("typed"), "Unsaved typing from 09:30", "capsule:w-1:3")
	if err != nil || again != kept {
		t.Fatalf("retry after a later backup = %q, %v; want %q", again, err, kept)
	}
}

// A kept "Unsaved typing" version is the only copy of that typing once the journal is
// forgotten, so a later save in the same hour must not thin it away.
func TestPruneKeepsALabeledVersionAgainstLaterSavesInItsHour(t *testing.T) {
	s := newStore(t)
	path := "/home/u/kept.html"
	key := Key(path, nil)
	dir := historyDirForTest(t, s, key, path)
	ancient := time.Date(2020, 1, 15, 12, 0, 0, 0, time.UTC)
	var names []string
	for i := 0; i < 30; i++ {
		name := entryName(ancient.Add(time.Duration(i)*time.Minute), 0)
		names = append(names, name)
		if err := os.WriteFile(filepath.Join(dir, name), doc(fmt.Sprintf("old%d", i)), 0600); err != nil {
			t.Fatal(err)
		}
	}
	recent := time.Now().UTC().Add(-time.Hour)
	for i := 0; i < 3; i++ {
		if err := os.WriteFile(filepath.Join(dir, entryName(recent.Add(time.Duration(i)*time.Minute), 0)), doc(fmt.Sprintf("new%d", i)), 0600); err != nil {
			t.Fatal(err)
		}
	}
	if err := s.label(key, path, names[5], "Unsaved typing from 12:05", "capsule:w-1:0"); err != nil {
		t.Fatal(err)
	}
	pruneHistoryForTest(t, s, key, path)
	if _, err := os.Lstat(filepath.Join(dir, names[5])); err != nil {
		t.Fatalf("the kept typing was thinned away by later saves in its hour: %v", err)
	}
	if _, err := os.Lstat(filepath.Join(dir, names[0])); err == nil {
		t.Fatal("an ordinary old version survived pruning")
	}
}
