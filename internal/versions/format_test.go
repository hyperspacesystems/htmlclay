package versions

import (
	"bytes"
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func fileExists(t *testing.T, dir, name string) bool {
	t.Helper()
	_, err := os.Lstat(filepath.Join(dir, name))
	return err == nil
}

// TestFormatNewestAndPinnedKeepPlainTwins is the rule a person sees in the Backups
// folder: the newest version and every kept copy are ordinary .html files, and no
// other version is.
func TestFormatNewestAndPinnedKeepPlainTwins(t *testing.T) {
	s, _ := codecStore(t)
	path := "/home/u/twins.html"
	key := Key(path, nil)
	dir := historyDirForTest(t, s, key, path)

	for i := 0; i < 5; i++ {
		if _, err := s.Backup(key, path, codecBody(i)); err != nil {
			t.Fatal(err)
		}
	}
	entries, err := s.List(key, path)
	if err != nil {
		t.Fatal(err)
	}
	kept := entries[2].Name
	if err := s.Pin(key, path, kept); err != nil {
		t.Fatal(err)
	}
	// A later save drops the plain twins of older versions; a pinned one is not its
	// to drop, because "Reveal in Finder" opens that file.
	if _, err := s.Backup(key, path, codecBody(9)); err != nil {
		t.Fatal(err)
	}

	entries, err = s.List(key, path)
	if err != nil {
		t.Fatal(err)
	}
	for i, e := range entries {
		want := i == 0 || e.Name == kept
		if got := fileExists(t, dir, e.Name); got != want {
			t.Fatalf("version %s (%d of %d) has a plain file = %v, want %v", e.Name, i, len(entries), got, want)
		}
		if !want && e.delta == "" {
			t.Fatalf("version %s has no plain file and no delta", e.Name)
		}
		if want && e.delta == "" {
			continue
		}
		if body, err := s.Read(key, path, e.Name); err != nil || len(body) == 0 {
			t.Fatalf("version %s does not read back: %v", e.Name, err)
		}
	}
	pinned := 0
	for _, e := range entries {
		if e.Pinned {
			pinned++
			if e.Name != kept {
				t.Fatalf("version %s reads as pinned, want only %s", e.Name, kept)
			}
		}
	}
	if pinned != 1 {
		t.Fatalf("%d versions read as pinned, want 1", pinned)
	}
}

// TestFormatKeepStoresAStandaloneVersion covers the kept copies: the version Keep
// writes is a whole file of its own, never a delta and never a keyframe for later
// saves, so a kept copy stays readable on its own and the compression of the saves
// around it is unaffected.
func TestFormatKeepStoresAStandaloneVersion(t *testing.T) {
	s, _ := codecStore(t)
	path := "/home/u/standalone.html"
	key := Key(path, nil)
	dir := historyDirForTest(t, s, key, path)

	if _, err := s.Backup(key, path, codecBody(1)); err != nil {
		t.Fatal(err)
	}
	keptBody := codecBody(12)
	name, err := s.Keep(key, path, keptBody)
	if err != nil {
		t.Fatal(err)
	}

	dirents, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	for _, d := range dirents {
		if m := deltaRe.FindStringSubmatch(d.Name()); m != nil && m[1] == name {
			t.Fatalf("the kept version has a delta: %s", d.Name())
		}
		if d.Name() == keyframeName(name) {
			t.Fatal("the kept version was written as a keyframe")
		}
	}
	if !fileExists(t, dir, name) {
		t.Fatal("the kept version has no plain file")
	}
	if got, err := s.Read(key, path, name); err != nil || !bytes.Equal(got, keptBody) {
		t.Fatalf("the kept version does not read back: %v", err)
	}

	if _, err := s.Backup(key, path, codecBody(14)); err != nil {
		t.Fatal(err)
	}
	entries, err := s.List(key, path)
	if err != nil {
		t.Fatal(err)
	}
	newest := entries[0]
	if newest.delta == "" {
		t.Fatal("the save after a kept copy was stored as a plain file")
	}
	if newest.keyframe == keyframeName(name) {
		t.Fatal("the kept copy became the group's keyframe")
	}
	base, err := decodeFrame(nil, readHistoryFile(t, dir, newest.keyframe))
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Equal(base, keptBody) {
		t.Fatal("the group a save joined is keyed by the kept copy's bytes")
	}
	if got, err := s.Read(key, path, name); err != nil || !bytes.Equal(got, keptBody) {
		t.Fatalf("the kept version stopped reading back after a later save: %v", err)
	}
}

// TestFormatAVersionOverTheReadLimitStaysPlain covers the version too big to read
// back for a restore: it keeps its one plain file, and a second backup of the same
// bytes is still recognised as already stored.
func TestFormatAVersionOverTheReadLimitStaysPlain(t *testing.T) {
	s, _ := codecStore(t)
	path := "/home/u/over-limit.html"
	key := Key(path, nil)
	dir := historyDirForTest(t, s, key, path)

	big := make([]byte, maxEntrySize+1)
	for i := range big {
		big[i] = byte('a' + i%26)
	}
	if wrote, err := s.Backup(key, path, big); err != nil || !wrote {
		t.Fatalf("backup of the oversize version = %v, %v", wrote, err)
	}
	if wrote, err := s.Backup(key, path, big); err != nil || wrote {
		t.Fatalf("a second backup of the same %d bytes wrote a version: %v, %v", len(big), wrote, err)
	}
	entries, err := s.List(key, path)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 1 {
		t.Fatalf("versions after two identical backups = %d, want 1", len(entries))
	}
	bigName := entries[0].Name

	if _, err := s.Backup(key, path, codecBody(3)); err != nil {
		t.Fatal(err)
	}

	if !fileExists(t, dir, bigName) {
		t.Fatal("the version over the read limit lost its plain file")
	}
	dirents, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	for _, d := range dirents {
		if m := deltaRe.FindStringSubmatch(d.Name()); m != nil && m[1] == bigName {
			t.Fatalf("the version over the read limit was stored as a delta: %s", d.Name())
		}
		if d.Name() == keyframeName(bigName) {
			t.Fatalf("the version over the read limit was stored as a keyframe: %s", d.Name())
		}
	}
}

// TestFormatLegacyPlainVersionsAreNeverRewritten keeps the old format honest: a
// plain version written before compression existed is read as it is and never
// re-encoded, so an older build and a person's own copy both keep working.
func TestFormatLegacyPlainVersionsAreNeverRewritten(t *testing.T) {
	s, _ := codecStore(t)
	path := "/home/u/legacy.html"
	key := Key(path, nil)
	dir := historyDirForTest(t, s, key, path)

	base := time.Now().UTC().Add(-3 * time.Hour)
	bodies := make(map[string][]byte)
	for i := 0; i < 3; i++ {
		name := entryName(base.Add(time.Duration(i)*time.Minute), 0)
		bodies[name] = doc(fmt.Sprintf("legacy %d", i))
		if err := os.WriteFile(filepath.Join(dir, name), bodies[name], 0600); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := s.Backup(key, path, codecBody(2)); err != nil {
		t.Fatal(err)
	}
	oldest := entryName(base, 0)
	if err := s.Pin(key, path, oldest); err != nil {
		t.Fatal(err)
	}
	pruneHistoryForTest(t, s, key, path)

	for name, want := range bodies {
		got := readHistoryFile(t, dir, name)
		if !bytes.Equal(got, want) {
			t.Fatalf("legacy version %s was rewritten: %q", name, got)
		}
	}
}

// TestFormatAKeyframeRemovedByHandKeepsThePlainFile covers a version whose
// compressed copy a person deleted in Finder: its plain file is then its only copy,
// so nothing may take it away.
func TestFormatAKeyframeRemovedByHandKeepsThePlainFile(t *testing.T) {
	s, _ := codecStore(t)
	path := "/home/u/hand-removed.html"
	key := Key(path, nil)
	dir := historyDirForTest(t, s, key, path)

	body := codecBody(3)
	if _, err := s.Backup(key, path, body); err != nil {
		t.Fatal(err)
	}
	entries, err := s.List(key, path)
	if err != nil {
		t.Fatal(err)
	}
	first := entries[0]
	if !first.plain || first.keyframe == "" {
		t.Fatalf("the version is not a plain twin of a keyframe: %+v", first)
	}
	if err := os.Remove(filepath.Join(dir, first.keyframe)); err != nil {
		t.Fatal(err)
	}

	if _, err := s.Backup(key, path, codecBody(4)); err != nil {
		t.Fatal(err)
	}

	if !fileExists(t, dir, first.Name) {
		t.Fatal("a version whose keyframe is gone lost its only readable copy")
	}
	if got, err := s.Read(key, path, first.Name); err != nil || !bytes.Equal(got, body) {
		t.Fatalf("the version whose keyframe is gone no longer reads back: %v", err)
	}
}

// TestFormatAnOrphanKeyframeIsCollected covers a crash between the keyframe and the
// delta that would have named it: the keyframe belongs to no version, and the next
// prune takes it away.
func TestFormatAnOrphanKeyframeIsCollected(t *testing.T) {
	s, base := codecStore(t)
	path := "/home/u/orphan.html"
	key := Key(path, nil)
	dir := historyDirForTest(t, s, key, path)

	if _, err := s.Backup(key, path, codecBody(0)); err != nil {
		t.Fatal(err)
	}
	orphan := keyframeName(entryName(base.Add(time.Hour), 0))
	packed := mustEncodeKeyframe(t, codecBody(5))
	if err := os.WriteFile(filepath.Join(dir, orphan), packed, 0600); err != nil {
		t.Fatal(err)
	}

	pruneHistoryForTest(t, s, key, path)

	if fileExists(t, dir, orphan) {
		t.Fatal("a keyframe no delta names survived pruning")
	}
}

// TestFormatCollectKeyframesKeepsNamedKeyframes is the other half of the same rule,
// and the reason the invariant "no stored delta names a missing keyframe" holds
// after a prune: a keyframe a remaining delta names is never collected.
func TestFormatCollectKeyframesKeepsNamedKeyframes(t *testing.T) {
	s, _ := codecStore(t)
	path := "/home/u/named.html"
	key := Key(path, nil)
	dir := historyDirForTest(t, s, key, path)
	if _, err := s.Backup(key, path, codecBody(1)); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 2; i++ {
		if _, err := s.Backup(key, path, codecBody(2+i)); err != nil {
			t.Fatal(err)
		}
	}
	entries, err := s.List(key, path)
	if err != nil {
		t.Fatal(err)
	}
	named := entries[0].keyframe
	unused := keyframeName(entryName(time.Now().UTC().Add(-48*time.Hour), 0))
	if err := os.WriteFile(filepath.Join(dir, unused), mustEncodeKeyframe(t, codecBody(3)), 0600); err != nil {
		t.Fatal(err)
	}

	hroot, err := os.OpenRoot(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer hroot.Close()
	if err := collectKeyframes(hroot); err != nil {
		t.Fatal(err)
	}

	if !fileExists(t, dir, named) {
		t.Fatalf("a keyframe a delta names was collected: %s", named)
	}
	if fileExists(t, dir, unused) {
		t.Fatal("a keyframe no delta names survived collection")
	}
	for _, e := range entries {
		if _, err := s.Read(key, path, e.Name); err != nil {
			t.Fatalf("version %s stopped reading after collection: %v", e.Name, err)
		}
	}
}

// TestFormatAVersionStoredOnlyAsADeltaReads covers a crash after the delta was
// linked and before the plain twin was: the version reads, and the next save
// restores the rule that the newest version has a plain file.
func TestFormatAVersionStoredOnlyAsADeltaReads(t *testing.T) {
	s, _ := codecStore(t)
	path := "/home/u/delta-only.html"
	key := Key(path, nil)
	dir := historyDirForTest(t, s, key, path)

	for i := 0; i < 2; i++ {
		if _, err := s.Backup(key, path, codecBody(i)); err != nil {
			t.Fatal(err)
		}
	}
	entries, err := s.List(key, path)
	if err != nil {
		t.Fatal(err)
	}
	crashed := entries[0].Name
	if err := os.Remove(filepath.Join(dir, crashed)); err != nil {
		t.Fatal(err)
	}
	if got, err := s.Read(key, path, crashed); err != nil || !bytes.Equal(got, codecBody(1)) {
		t.Fatalf("a version stored only as a delta does not read: %v", err)
	}

	if _, err := s.Backup(key, path, codecBody(9)); err != nil {
		t.Fatal(err)
	}
	entries, err = s.List(key, path)
	if err != nil {
		t.Fatal(err)
	}
	if !fileExists(t, dir, entries[0].Name) {
		t.Fatal("the next save left the newest version without a plain file")
	}
	if fileExists(t, dir, crashed) {
		t.Fatal("the version that lost its plain file got one back")
	}
	for _, e := range entries {
		if _, err := s.Read(key, path, e.Name); err != nil {
			t.Fatalf("version %s does not read back: %v", e.Name, err)
		}
	}
}

// TestFormatAStalePlainTwinIsDropped covers a crash between writing a new plain
// twin and dropping the old one: two versions with a plain file heal on the next
// publish or prune, and the version that loses its twin is still readable.
func TestFormatAStalePlainTwinIsDropped(t *testing.T) {
	s, _ := codecStore(t)
	path := "/home/u/two-twins.html"
	key := Key(path, nil)
	dir := historyDirForTest(t, s, key, path)

	for i := 0; i < 3; i++ {
		if _, err := s.Backup(key, path, codecBody(i)); err != nil {
			t.Fatal(err)
		}
	}
	entries, err := s.List(key, path)
	if err != nil {
		t.Fatal(err)
	}
	stale := entries[1]
	body, err := s.Read(key, path, stale.Name)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, stale.Name), body, 0600); err != nil {
		t.Fatal(err)
	}
	if !fileExists(t, dir, stale.Name) {
		t.Fatal("the stale twin was not planted")
	}

	pruneHistoryForTest(t, s, key, path)

	if fileExists(t, dir, stale.Name) {
		t.Fatal("a stale plain twin survived pruning")
	}
	if got, err := s.Read(key, path, stale.Name); err != nil || !bytes.Equal(got, body) {
		t.Fatalf("the version lost its bytes with its twin: %v", err)
	}
	if !fileExists(t, dir, entries[0].Name) {
		t.Fatal("pruning removed the newest version's plain file")
	}
}

// TestFormatDeletingAKeptCopyRestoresTheNewestTwin covers the newest version left
// without a plain file by deleting the kept copy that was newer than it: the Backups
// folder shows the newest version as an ordinary .html, so it gets one back.
func TestFormatDeletingAKeptCopyRestoresTheNewestTwin(t *testing.T) {
	s, _ := codecStore(t)
	path := "/home/u/kept-newest.html"
	key := Key(path, nil)
	dir := historyDirForTest(t, s, key, path)

	if _, err := s.Backup(key, path, codecBody(1)); err != nil {
		t.Fatal(err)
	}
	newestBody := codecBody(2)
	if _, err := s.Backup(key, path, newestBody); err != nil {
		t.Fatal(err)
	}
	name, err := s.Keep(key, path, codecBody(3))
	if err != nil {
		t.Fatal(err)
	}
	if err := s.Pin(key, path, name); err != nil {
		t.Fatal(err)
	}
	if err := s.DeleteKept(filepath.Base(dir), name); err != nil {
		t.Fatalf("DeleteKept: %v", err)
	}

	entries, err := s.List(key, path)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 2 {
		t.Fatalf("versions after DeleteKept = %d, want 2", len(entries))
	}
	newest := entries[0]
	if !fileExists(t, dir, newest.Name) {
		t.Fatal("the newest version has no plain file after the kept copy was deleted")
	}
	if got, err := s.Read(key, path, newest.Name); err != nil || !bytes.Equal(got, newestBody) {
		t.Fatalf("the newest version does not read back after DeleteKept: %v", err)
	}
}

// TestFormatPinAndDeleteKeptWorkOnACompressedVersion keeps the kept-copy contract
// intact now that a version can be stored as a delta: pinning makes the plain file
// first, the path it names is a whole file, and deleting the kept copy removes both
// its files without touching the versions around it.
func TestFormatPinAndDeleteKeptWorkOnACompressedVersion(t *testing.T) {
	s, _ := codecStore(t)
	path := "/home/u/kept.html"
	key := Key(path, nil)
	dir := historyDirForTest(t, s, key, path)

	for i := 0; i < 3; i++ {
		if _, err := s.Backup(key, path, codecBody(i)); err != nil {
			t.Fatal(err)
		}
	}
	entries, err := s.List(key, path)
	if err != nil {
		t.Fatal(err)
	}
	middle := entries[1]
	if middle.delta == "" || middle.plain {
		t.Fatalf("the middle version is not stored as a delta alone: %+v", middle)
	}
	if err := s.Pin(key, path, middle.Name); err != nil {
		t.Fatal(err)
	}
	if !fileExists(t, dir, middle.Name) {
		t.Fatal("pinning a compressed version wrote no plain file")
	}

	keptPath, err := s.KeptPath(filepath.Base(dir), middle.Name)
	if err != nil {
		t.Fatalf("KeptPath: %v", err)
	}
	if got, err := os.ReadFile(keptPath); err != nil || !bytes.Equal(got, codecBody(1)) {
		t.Fatalf("the kept path does not hold the version's bytes: %v", err)
	}

	// A kept copy that somehow lost its plain file gets one back from KeptPath.
	if err := os.Remove(keptPath); err != nil {
		t.Fatal(err)
	}
	keptPath, err = s.KeptPath(filepath.Base(dir), middle.Name)
	if err != nil {
		t.Fatalf("KeptPath after the plain file went missing: %v", err)
	}
	if got, err := os.ReadFile(keptPath); err != nil || !bytes.Equal(got, codecBody(1)) {
		t.Fatalf("KeptPath named a file that does not hold the version: %v", err)
	}

	if err := s.DeleteKept(filepath.Base(dir), middle.Name); err != nil {
		t.Fatalf("DeleteKept: %v", err)
	}
	if fileExists(t, dir, middle.Name) {
		t.Fatal("DeleteKept left the plain file")
	}
	if fileExists(t, dir, middle.delta) {
		t.Fatal("DeleteKept left the delta")
	}
	if pinned, err := s.Pinned(key, path); err != nil || len(pinned) != 0 {
		t.Fatalf("pins after DeleteKept = %v, %v", pinned, err)
	}
	remaining, err := s.List(key, path)
	if err != nil {
		t.Fatal(err)
	}
	if len(remaining) != 2 {
		t.Fatalf("versions after DeleteKept = %d, want 2", len(remaining))
	}
	for _, e := range remaining {
		if _, err := s.Read(key, path, e.Name); err != nil {
			t.Fatalf("version %s stopped reading after DeleteKept: %v", e.Name, err)
		}
	}
}
