package versions

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"testing"
	"time"
)

const validUUID = "3f2a1b4c-5d6e-4f70-8a9b-0c1d2e3f4a5b"

func newStore(t *testing.T) *Store {
	t.Helper()
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	return New(filepath.Join(dir, "versions"))
}

// historyDirForTest materializes key's history and returns its absolute folder
// path so a test can plant fixture version files with plain os calls. Production
// code opens the folder through an *os.Root and never joins this path for a
// mutation; this is a test affordance only.
func historyDirForTest(t *testing.T, s *Store, key, absPath string) string {
	t.Helper()
	s.mu.Lock()
	defer s.mu.Unlock()
	vroot, err := s.openVersionsRoot(true)
	if err != nil {
		t.Fatal(err)
	}
	defer vroot.Close()
	ref, err := s.openHistory(vroot, key, absPath, true)
	if err != nil {
		t.Fatal(err)
	}
	defer ref.Close()
	return filepath.Join(s.baseDir, ref.folder)
}

// lookupHistoryDirForTest returns the absolute folder path of an existing
// history without materializing anything, so a test can assert lookups do not
// rename a stable folder.
func lookupHistoryDirForTest(t *testing.T, s *Store, key, absPath string) string {
	t.Helper()
	s.mu.Lock()
	defer s.mu.Unlock()
	vroot, err := s.openVersionsRoot(false)
	if err != nil {
		t.Fatal(err)
	}
	defer vroot.Close()
	ref, err := s.openHistory(vroot, key, absPath, false)
	if err != nil {
		t.Fatal(err)
	}
	defer ref.Close()
	return filepath.Join(s.baseDir, ref.folder)
}

// pruneHistoryForTest prunes one history directly, bypassing the once-per-hour
// throttle, the way the pruner's per-history deletion runs.
func pruneHistoryForTest(t *testing.T, s *Store, key, absPath string) {
	t.Helper()
	pruneHistoryAtForTest(t, s, key, absPath, time.Now())
}

// pruneHistoryAtForTest prunes one history at an explicit clock, so a test can
// reach a thinning cutoff without waiting for real time.
func pruneHistoryAtForTest(t *testing.T, s *Store, key, absPath string, now time.Time) {
	t.Helper()
	s.mu.Lock()
	defer s.mu.Unlock()
	vroot, err := s.openVersionsRoot(false)
	if err != nil {
		t.Fatal(err)
	}
	defer vroot.Close()
	ref, err := s.openHistory(vroot, key, absPath, false)
	if err != nil {
		t.Fatal(err)
	}
	defer ref.Close()
	s.pruneDir(ref, now)
}

func doc(body string) []byte {
	return []byte("<!DOCTYPE html>\n<html><body>" + body + "</body></html>")
}

func docWithID(id, body string) []byte {
	return []byte("<!DOCTYPE html>\n<html documentid=\"" + id + "\"><body>" + body + "</body></html>")
}

func TestIsCanonicalUUID(t *testing.T) {
	cases := map[string]bool{
		validUUID:                               true,
		strings.ToUpper(validUUID):              true,
		"":                                      false,
		"..":                                    false,
		"short":                                 false,
		"3f2a1b4c5d6e4f708a9b0c1d2e3f4a5b":      false,
		"3f2a1b4c-5d6e-4f70-8a9b-0c1d2e3f4a5":   false,
		"3f2a1b4c-5d6e-4f70-8a9b-0c1d2e3f4a5bb": false,
		"../../etc/passwd":                      false,
	}
	for id, want := range cases {
		if got := IsCanonicalUUID(id); got != want {
			t.Errorf("IsCanonicalUUID(%q) = %v, want %v", id, got, want)
		}
	}
}

// A .htmlclay file keys by its id only when that id is a canonical UUID. A
// hand-edited file carrying `..` or a short string must fall back to the
// path-derived key rather than being trusted.
func TestKeyMalformedIDFallsBackToPath(t *testing.T) {
	path := "/home/u/notes.htmlclay"
	for _, bad := range []string{"..", "x", "", "../../escape"} {
		key := Key(path, docWithID(bad, "hi"))
		if !strings.HasPrefix(key, "path:") {
			t.Errorf("id %q produced key %q, want a path: key", bad, key)
		}
		if strings.Contains(key, bad) && bad != "" {
			t.Errorf("key %q leaked the raw id %q", key, bad)
		}
	}
}

func TestKeyValidIDUsesID(t *testing.T) {
	key := Key("/home/u/notes.htmlclay", docWithID(validUUID, "hi"))
	if key != "id:"+validUUID {
		t.Fatalf("got %q, want id:%s", key, validUUID)
	}
	// The same id in a different location is the same history.
	other := Key("/home/u/elsewhere/notes.htmlclay", docWithID(validUUID, "hi"))
	if other != key {
		t.Fatalf("id key changed with path: %q vs %q", other, key)
	}
}

// A plain .html file never receives an injected id, so it keys by a hash of its
// absolute path even when the bytes happen to carry an documentid.
func TestKeyPlainHTMLAlwaysUsesPath(t *testing.T) {
	withID := Key("/home/u/page.html", docWithID(validUUID, "hi"))
	withoutID := Key("/home/u/page.html", doc("hi"))
	if withID != withoutID {
		t.Fatalf("plain .html key depends on id: %q vs %q", withID, withoutID)
	}
	if !strings.HasPrefix(withID, "path:") {
		t.Fatalf("got %q, want a path: key", withID)
	}
	if same := Key("/home/u/other.html", doc("hi")); same == withID {
		t.Fatal("two different paths produced the same key")
	}
}

// The eight hex characters in a folder name are a display affordance only. Two
// distinct keys that share a display prefix must not share a history.
func TestDistinctKeysNeverShareHistory(t *testing.T) {
	s := newStore(t)
	keyA := Key("/home/u/notes.htmlclay", docWithID(validUUID, "a"))
	keyB := Key("/home/u/notes.htmlclay", doc("b"))

	if _, err := s.Backup(keyA, "/home/u/notes.htmlclay", doc("a")); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Backup(keyB, "/home/u/notes.htmlclay", doc("b")); err != nil {
		t.Fatal(err)
	}

	a, err := s.List(keyA, "/home/u/notes.htmlclay")
	if err != nil {
		t.Fatal(err)
	}
	b, err := s.List(keyB, "/home/u/notes.htmlclay")
	if err != nil {
		t.Fatal(err)
	}
	if len(a) != 1 || len(b) != 1 {
		t.Fatalf("expected one version each, got %d and %d", len(a), len(b))
	}
}

func TestBackupDedupesIdenticalContent(t *testing.T) {
	s := newStore(t)
	key := Key("/home/u/a.html", nil)

	created, err := s.Backup(key, "/home/u/a.html", doc("one"))
	if err != nil || !created {
		t.Fatalf("first backup: created=%v err=%v", created, err)
	}
	created, err = s.Backup(key, "/home/u/a.html", doc("one"))
	if err != nil {
		t.Fatal(err)
	}
	if created {
		t.Fatal("identical content was versioned twice")
	}
	entries, _ := s.List(key, "/home/u/a.html")
	if len(entries) != 1 {
		t.Fatalf("expected 1 version, got %d", len(entries))
	}
}

func TestEntryNameRoundTripAndZeroPadding(t *testing.T) {
	when := time.Date(2026, 7, 19, 14, 22, 8, 431*int(time.Millisecond), time.UTC)

	// UTC is written as +0000, not omitted and not `Z`: the offset is always
	// present and always signed.
	if got := entryName(when, 0); got != "2026-07-19-14-22-08-431+0000.html" {
		t.Fatalf("got %q", got)
	}
	if got := entryName(when, 2); got != "2026-07-19-14-22-08-431+0000-02.html" {
		t.Fatalf("got %q", got)
	}
	if got := entryName(when, 10); got != "2026-07-19-14-22-08-431+0000-10.html" {
		t.Fatalf("got %q", got)
	}

	// Zero padding is what keeps -02 ordering before -10 by parsed sequence.
	_, seq2, err := ParseEntryName(entryName(when, 2))
	if err != nil {
		t.Fatal(err)
	}
	parsedTime, seq10, err := ParseEntryName(entryName(when, 10))
	if err != nil {
		t.Fatal(err)
	}
	if seq2 >= seq10 {
		t.Fatalf("seq ordering wrong: %d vs %d", seq2, seq10)
	}
	if !parsedTime.Equal(when) {
		t.Fatalf("timestamp round trip failed: %v vs %v", parsedTime, when)
	}
	if parsedTime.Location() != time.UTC {
		t.Fatal("parsed timestamp is not UTC")
	}
}

func TestParseEntryNameRejectsAnythingElse(t *testing.T) {
	bad := []string{
		"meta.json",
		"../../etc/passwd",
		"2026-07-19-14-22-08-431Z.html.bak",
		"2026-7-19-14-22-08-431Z.html",
		"2026-07-19-14-22-08-431.html",
		"2026-07-19-14-22-08-431Z-1.html",
		"",
		".",
		"2026-07-19-14-22-08-431Z/../x.html",
		// A zone is mandatory. A bare local wall time is genuinely ambiguous,
		// and this store does not invent an instant for it.
		"2026-07-19-14-22-08-431-0400.html.bak",
		"2026-07-19-14-22-08-431-040.html",
		"2026-07-19-14-22-08-431-04000.html",
		"2026-07-19-14-22-08-4310400.html",
	}
	for _, name := range bad {
		if _, _, err := ParseEntryName(name); err == nil {
			t.Errorf("ParseEntryName(%q) accepted an invalid name", name)
		}
	}
}

// A name carries LOCAL wall time plus the offset in force at that moment, so
// format-then-parse must land back on the same instant on both sides of UTC.
func TestEntryNameRoundTripsSignedOffsets(t *testing.T) {
	cases := []struct {
		zone   *time.Location
		want   string
		utcHHM string
	}{
		{time.FixedZone("EDT", -4*3600), "2026-11-01-01-30-00-431-0400.html", "05:30"},
		{time.FixedZone("IST", 5*3600+30*60), "2026-11-01-01-30-00-431+0530.html", "20:00"},
	}
	for _, tc := range cases {
		when := time.Date(2026, 11, 1, 1, 30, 0, 431*int(time.Millisecond), tc.zone)

		got := entryName(when, 0)
		if got != tc.want {
			t.Fatalf("entryName = %q, want %q", got, tc.want)
		}

		parsed, seq, err := ParseEntryName(got)
		if err != nil {
			t.Fatalf("ParseEntryName(%q): %v", got, err)
		}
		if seq != 0 {
			t.Fatalf("seq = %d, want 0", seq)
		}
		if !parsed.Equal(when) {
			t.Fatalf("round trip lost the instant: %v vs %v", parsed, when)
		}
		if got := parsed.UTC().Format("15:04"); got != tc.utcHHM {
			t.Fatalf("parsed to UTC %s, want %s", got, tc.utcHHM)
		}
	}
}

// The earlier all-UTC form is still on disk and must keep parsing to the exact
// instant it always did.
func TestParseEntryNameAcceptsLegacyZulu(t *testing.T) {
	parsed, seq, err := ParseEntryName("2026-07-19-14-22-08-431Z-02.html")
	if err != nil {
		t.Fatal(err)
	}
	want := time.Date(2026, 7, 19, 14, 22, 8, 431*int(time.Millisecond), time.UTC)
	if !parsed.Equal(want) {
		t.Fatalf("legacy Z parsed to %v, want %v", parsed, want)
	}
	if seq != 2 {
		t.Fatalf("seq = %d, want 2", seq)
	}
}

// THE REASON THE OFFSET IS NOT OPTIONAL.
//
// During an autumn fall-back local wall time repeats for an hour, so a collision
// suffix cannot save us: it only fires when two names are byte-identical, and
// these are not. With bare local time the sequence below ranks B as newest when
// C actually is, and this is a delete path. The recorded offset resolves each
// name to one instant and the order comes out right.
func TestFallBackDSTOrdersByInstantNotWallClock(t *testing.T) {
	s := newStore(t)
	path := "/home/u/dst.html"
	key := Key(path, nil)

	dir := historyDirForTest(t, s, key, path)

	// Written in real-time order A, B, C. C is the newest despite wearing the
	// same wall clock as A.
	a := "2026-11-01-01-30-00-431-0400.html" // 05:30:00.431Z
	b := "2026-11-01-01-45-00-123-0400.html" // 05:45:00.123Z
	c := "2026-11-01-01-30-00-431-0500.html" // 06:30:00.431Z, after the fall-back
	for _, name := range []string{a, b, c} {
		if err := os.WriteFile(filepath.Join(dir, name), doc(name), 0600); err != nil {
			t.Fatal(err)
		}
	}

	entries, err := s.List(key, path)
	if err != nil {
		t.Fatal(err)
	}
	got := []string{entries[0].Name, entries[1].Name, entries[2].Name}
	want := []string{c, b, a}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("newest-first order = %v, want %v", got, want)
		}
	}

	// And the wall-clock-only reading is genuinely the wrong one, which is what
	// makes the offset load-bearing rather than decorative.
	if strings.Compare(b, c) <= 0 {
		t.Fatal("test no longer exercises the trap: b must sort after c lexically")
	}
}

// Backups that share one instant take a collision suffix, and must still be
// distinct, parse, and sort strictly after the one before them.
//
// The clock is pinned rather than raced. A tight loop only *hopes* two backups
// land in the same millisecond, and on a machine slow enough to spread 40 writes
// across 40 milliseconds the collision path is never entered at all: every name
// gets Seq 0, every assertion below still holds, and the test passes without
// testing anything. Pinning makes the collision the only possible outcome.
func TestTimestampCollisionsStayOrdered(t *testing.T) {
	s := newStore(t)
	path := "/home/u/burst.html"
	key := Key(path, nil)

	instant := time.Date(2026, 8, 25, 14, 30, 0, 0, time.UTC)
	s.now = func() time.Time { return instant }

	const n = 40
	for i := 0; i < n; i++ {
		if _, err := s.Backup(key, path, doc(fmt.Sprintf("v%d", i))); err != nil {
			t.Fatalf("backup %d: %v", i, err)
		}
	}

	entries, err := s.List(key, path)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != n {
		t.Fatalf("expected %d versions, got %d", n, len(entries))
	}

	// Every one of them really did collide, which is the fact the old loop left to
	// the scheduler. List is newest-first, so the suffixes run n-1 down to 0.
	for i, e := range entries {
		if !e.Time.Equal(instant) {
			t.Fatalf("entry %d is stamped %v, want the pinned %v", i, e.Time, instant)
		}
		if want := n - 1 - i; e.Seq != want {
			t.Fatalf("entry %d has suffix %d, want %d", i, e.Seq, want)
		}
	}

	seen := make(map[string]bool, n)
	// List returns newest first; walk backwards for ascending order.
	for i := len(entries) - 1; i > 0; i-- {
		older, newer := entries[i], entries[i-1]
		if seen[older.Name] {
			t.Fatalf("duplicate version name %q", older.Name)
		}
		seen[older.Name] = true
		if !older.before(newer) {
			t.Fatalf("ordering broken: %q not before %q", older.Name, newer.Name)
		}
	}
}

// Two names for one instant are two versions, and the listing puts them in one
// order every time. Without the name tie-break the order came from the directory
// read, so a page could show them in either order.
func TestSameInstantVersionsSortTheSameWayEveryTime(t *testing.T) {
	s := newStore(t)
	path := "/home/u/one-instant.html"
	key := Key(path, nil)
	dir := historyDirForTest(t, s, key, path)

	offset := "2026-08-25-14-30-00-000+0000.html"
	legacy := "2026-08-25-14-30-00-000Z.html"
	for _, name := range []string{offset, legacy} {
		if err := os.WriteFile(filepath.Join(dir, name), doc(name), 0600); err != nil {
			t.Fatal(err)
		}
	}
	hroot, err := os.OpenRoot(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer hroot.Close()

	var first []string
	for i := 0; i < 50; i++ {
		entries, err := listEntries(hroot)
		if err != nil {
			t.Fatal(err)
		}
		names := make([]string, len(entries))
		for j, e := range entries {
			names[j] = e.Name
		}
		if i == 0 {
			first = names
			continue
		}
		if strings.Join(names, ",") != strings.Join(first, ",") {
			t.Fatalf("listing %d put the same instant in the order %v, the first listing put %v", i, names, first)
		}
	}
	if len(first) != 2 {
		t.Fatalf("listing returned %d versions, want 2: %v", len(first), first)
	}
}

// UTC removes DST repetition but not a system clock rollback. When the clock
// would produce a name at or before the newest existing entry, the new version is
// appended after that entry instead of being trusted.
func TestClockRollbackAppendsAfterNewest(t *testing.T) {
	s := newStore(t)
	path := "/home/u/rollback.html"
	key := Key(path, nil)

	if _, err := s.Backup(key, path, doc("first")); err != nil {
		t.Fatal(err)
	}

	// Stand in for a clock that has since been rolled back: plant an entry dated
	// far in the future, so "now" is behind the newest entry.
	dir := historyDirForTest(t, s, key, path)
	future := time.Now().UTC().Add(72 * time.Hour)
	futureName := entryName(future, 0)
	if err := os.WriteFile(filepath.Join(dir, futureName), doc("future"), 0600); err != nil {
		t.Fatal(err)
	}

	if _, err := s.Backup(key, path, doc("after rollback")); err != nil {
		t.Fatal(err)
	}

	entries, err := s.List(key, path)
	if err != nil {
		t.Fatal(err)
	}
	if entries[0].Name == futureName {
		t.Fatal("post-rollback version sorted before the newest existing entry")
	}
	got, err := s.Read(key, path, entries[0].Name)
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != string(doc("after rollback")) {
		t.Fatalf("newest version is not the one just written: %q", got)
	}
}

// A renamed file keeps its single history rather than growing a second folder,
// because lookup is by key first.
func TestRenameKeepsOneHistory(t *testing.T) {
	s := newStore(t)
	key := "id:" + validUUID

	if _, err := s.Backup(key, "/home/u/before.htmlclay", doc("one")); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Backup(key, "/home/u/after.htmlclay", doc("two")); err != nil {
		t.Fatal(err)
	}

	base, err := s.Dir()
	if err != nil {
		t.Fatal(err)
	}
	dirents, err := os.ReadDir(base)
	if err != nil {
		t.Fatal(err)
	}
	folders := 0
	var name string
	for _, d := range dirents {
		if d.IsDir() {
			folders++
			name = d.Name()
		}
	}
	if folders != 1 {
		t.Fatalf("expected 1 history folder after rename, got %d", folders)
	}
	if !strings.HasPrefix(name, "after-") {
		t.Fatalf("folder %q was not renamed to follow the file", name)
	}

	entries, _ := s.List(key, "/home/u/after.htmlclay")
	if len(entries) != 2 {
		t.Fatalf("expected 2 versions in the single history, got %d", len(entries))
	}
}

// Regression: the eight hex display characters can themselves be all digits, and
// a rule that strips a trailing -<digits> would read that as a collision suffix
// and rename the history folder on every single lookup.
func TestFolderMatchesBase(t *testing.T) {
	cases := []struct {
		folder, base string
		want         bool
	}{
		{"notes-a3f19c2b", "notes-a3f19c2b", true},
		{"notes-a3f19c2b-2", "notes-a3f19c2b", true},
		{"notes-12345678", "notes-12345678", true},
		{"notes-12345678-3", "notes-12345678", true},
		{"other-a3f19c2b", "notes-a3f19c2b", false},
		{"notes-a3f19c2b", "notes-99999999", false},
		{"notes-a3f19c2b-x", "notes-a3f19c2b", false},
		{"notes-a3f19c2b-", "notes-a3f19c2b", false},
	}
	for _, c := range cases {
		if got := folderMatchesBase(c.folder, c.base); got != c.want {
			t.Errorf("folderMatchesBase(%q, %q) = %v, want %v", c.folder, c.base, got, c.want)
		}
	}
}

func TestLookupDoesNotRenameStableFolder(t *testing.T) {
	s := newStore(t)
	path := "/home/u/big.html"
	key := Key(path, nil)

	dir := historyDirForTest(t, s, key, path)
	for i := 0; i < 5; i++ {
		again := lookupHistoryDirForTest(t, s, key, path)
		if again != dir {
			t.Fatalf("history folder moved on lookup %d: %q -> %q", i, dir, again)
		}
	}
}

func TestBoundPathAndRebind(t *testing.T) {
	s := newStore(t)
	key := "id:" + validUUID

	if _, ok := s.BoundPath(key); ok {
		t.Fatal("unknown key reported a bound path")
	}
	if _, err := s.Backup(key, "/home/u/one.htmlclay", doc("x")); err != nil {
		t.Fatal(err)
	}
	if p, ok := s.BoundPath(key); !ok || p != "/home/u/one.htmlclay" {
		t.Fatalf("BoundPath = %q, %v", p, ok)
	}
	if err := s.Rebind(key, "/home/u/two.htmlclay"); err != nil {
		t.Fatal(err)
	}
	if p, _ := s.BoundPath(key); p != "/home/u/two.htmlclay" {
		t.Fatalf("Rebind did not take effect, got %q", p)
	}
}

func TestReadRejectsNonGeneratedNames(t *testing.T) {
	s := newStore(t)
	path := "/home/u/a.html"
	key := Key(path, nil)
	if _, err := s.Backup(key, path, doc("x")); err != nil {
		t.Fatal(err)
	}

	for _, name := range []string{"meta.json", "../meta.json", "../../../etc/passwd", "x.html"} {
		if _, err := s.Read(key, path, name); err == nil {
			t.Errorf("Read accepted %q", name)
		}
	}
}

func TestReadRejectsSymlinkedVersion(t *testing.T) {
	s := newStore(t)
	path := "/home/u/a.html"
	key := Key(path, nil)
	if _, err := s.Backup(key, path, doc("x")); err != nil {
		t.Fatal(err)
	}
	dir := historyDirForTest(t, s, key, path)

	secret := filepath.Join(t.TempDir(), "secret.txt")
	if err := os.WriteFile(secret, []byte("classified"), 0600); err != nil {
		t.Fatal(err)
	}
	link := entryName(time.Now().UTC().Add(time.Hour), 0)
	if err := os.Symlink(secret, filepath.Join(dir, link)); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}

	if data, err := s.Read(key, path, link); err == nil {
		t.Fatalf("Read followed a symlink out of the history: %q", data)
	}
}

func TestPruneKeepsNewestAndRecentUnion(t *testing.T) {
	s := newStore(t)
	path := "/home/u/big.html"
	key := Key(path, nil)
	dir := historyDirForTest(t, s, key, path)

	// 30 ancient versions plus 3 recent ones.
	ancient := time.Date(2020, 1, 15, 12, 0, 0, 0, time.UTC)
	var ancientNames []string
	for i := 0; i < 30; i++ {
		name := entryName(ancient.Add(time.Duration(i)*time.Minute), 0)
		ancientNames = append(ancientNames, name)
		if err := os.WriteFile(filepath.Join(dir, name), doc(fmt.Sprintf("old%d", i)), 0600); err != nil {
			t.Fatal(err)
		}
	}
	recent := time.Now().UTC().Add(-time.Hour)
	for i := 0; i < 3; i++ {
		name := entryName(recent.Add(time.Duration(i)*time.Minute), 0)
		if err := os.WriteFile(filepath.Join(dir, name), doc(fmt.Sprintf("new%d", i)), 0600); err != nil {
			t.Fatal(err)
		}
	}

	pruneHistoryForTest(t, s, key, path)

	entries, err := s.List(key, path)
	if err != nil {
		t.Fatal(err)
	}
	// Union: the 3 recent ones plus enough ancient ones to reach the 20 floor.
	if len(entries) != MinKeep {
		t.Fatalf("expected %d versions retained, got %d", MinKeep, len(entries))
	}
	// The oldest ancient versions are the ones that went.
	if _, err := os.Lstat(filepath.Join(dir, ancientNames[0])); err == nil {
		t.Fatal("oldest ancient version survived pruning")
	}
	// Every recent version survived.
	for i := 0; i < 3; i++ {
		name := entryName(recent.Add(time.Duration(i)*time.Minute), 0)
		if _, err := os.Lstat(filepath.Join(dir, name)); err != nil {
			t.Fatalf("recent version %q was pruned", name)
		}
	}
}

// An unreadable meta.json means the pins are unknown, and then neither a backup nor
// a prune may act as if there were none: the pin the guard kept is the only copy of
// data the user cannot get back any other way.
func TestUnreadableMetaNeitherDropsPinsNorRewritesIt(t *testing.T) {
	s := newStore(t)
	path := "/home/u/damaged-meta.html"
	key := Key(path, nil)
	dir := historyDirForTest(t, s, key, path)

	pinnedAt := time.Date(2020, 1, 15, 12, 0, 0, 0, time.UTC)
	s.now = func() time.Time { return pinnedAt }
	if _, err := s.Backup(key, path, doc("pinned data")); err != nil {
		t.Fatal(err)
	}
	entries, err := s.List(key, path)
	if err != nil {
		t.Fatal(err)
	}
	pinned := entries[0].Name
	if err := s.Pin(key, path, pinned); err != nil {
		t.Fatal(err)
	}

	// meta.json is unreadable, the way a damaged file or another program holding it
	// on Windows leaves it.
	if err := os.WriteFile(filepath.Join(dir, "meta.json"), []byte("{"), 0600); err != nil {
		t.Fatal(err)
	}

	now := time.Date(2026, 12, 7, 12, 0, 0, 0, time.UTC)
	for i := 0; i < MinKeep; i++ {
		s.now = func() time.Time { return now.Add(time.Duration(i) * time.Minute) }
		if _, err := s.Backup(key, path, doc(fmt.Sprintf("later save %d", i))); err != nil {
			t.Fatal(err)
		}
	}

	if got, err := os.ReadFile(filepath.Join(dir, "meta.json")); err != nil || string(got) != "{" {
		t.Fatalf("meta.json after the backups = %q, %v, want the unreadable bytes left alone", got, err)
	}

	pruneHistoryAtForTest(t, s, key, path, now.Add(time.Hour))

	if _, err := os.Lstat(filepath.Join(dir, pinned)); err != nil {
		t.Fatalf("thinning removed the pinned version whose pins were unknown: %v", err)
	}
	if got, err := os.ReadFile(filepath.Join(dir, "meta.json")); err != nil || string(got) != "{" {
		t.Fatalf("meta.json after the prune = %q, %v, want the unreadable bytes left alone", got, err)
	}
}

func TestPruneNeverDeletesWhenUnderFloor(t *testing.T) {
	s := newStore(t)
	path := "/home/u/small.html"
	key := Key(path, nil)
	dir := historyDirForTest(t, s, key, path)
	ancient := time.Now().UTC().Add(-365 * 24 * time.Hour)
	for i := 0; i < 5; i++ {
		name := entryName(ancient.Add(time.Duration(i)*time.Minute), 0)
		if err := os.WriteFile(filepath.Join(dir, name), doc(fmt.Sprintf("v%d", i)), 0600); err != nil {
			t.Fatal(err)
		}
	}

	pruneHistoryForTest(t, s, key, path)

	entries, _ := s.List(key, path)
	if len(entries) != 5 {
		t.Fatalf("pruning deleted below the %d-version floor: %d left", MinKeep, len(entries))
	}
}

// A summary describes the difference from the version before it. Once a thinning
// removes that version, the survivor's summary is recomputed against the nearest
// surviving earlier version, so it still describes a difference a person can see.
func TestPruneRecomputesChangeOfSurvivorWhosePredecessorWent(t *testing.T) {
	s := newStore(t)
	path := "/home/u/summaries.html"
	key := Key(path, nil)

	table := func(rows int) string {
		body := ""
		for i := 0; i < rows; i++ {
			body += fmt.Sprintf("<tr><td>bed %d</td></tr>", i)
		}
		return "<table><caption>Beds</caption>" + body + "</table>"
	}
	// Five versions inside two months, so the month tier keeps only the newest of
	// each and the three older ones go.
	old := []time.Time{
		time.Date(2020, 1, 1, 12, 0, 0, 0, time.UTC),
		time.Date(2020, 1, 2, 12, 0, 0, 0, time.UTC),
		time.Date(2020, 1, 3, 12, 0, 0, 0, time.UTC),
		time.Date(2020, 2, 1, 12, 0, 0, 0, time.UTC),
		time.Date(2020, 2, 2, 12, 0, 0, 0, time.UTC),
	}
	for i, at := range old {
		at := at
		s.now = func() time.Time { return at }
		if _, err := s.Backup(key, path, doc(table(i+1))); err != nil {
			t.Fatal(err)
		}
	}
	// Enough newer versions to lift the retention floor off the five above.
	newer := time.Date(2026, 12, 7, 12, 0, 0, 0, time.UTC)
	for i := 0; i < MinKeep; i++ {
		at := newer.Add(time.Duration(i) * time.Minute)
		s.now = func() time.Time { return at }
		if _, err := s.Backup(key, path, doc(fmt.Sprintf("filler %d", i))); err != nil {
			t.Fatal(err)
		}
	}

	pruneHistoryAtForTest(t, s, key, path, newer.Add(time.Hour))

	entries, err := s.List(key, path)
	if err != nil {
		t.Fatal(err)
	}
	byName := make(map[string]Entry, len(entries))
	for _, e := range entries {
		byName[e.Name] = e
	}
	january := byName[entryName(old[2], 0)]
	february := byName[entryName(old[4], 0)]
	if january.Name == "" || february.Name == "" {
		t.Fatalf("the thinning removed a version the month tier keeps: %d left", len(entries))
	}
	if january.Change == nil || !january.Change.First {
		t.Fatalf("the oldest survivor's change = %+v, want first", january.Change)
	}
	want := Change{Rows: 2, Text: true, Where: "Beds"}
	if february.Change == nil || *february.Change != want {
		t.Fatalf("the survivor's change = %+v, want %+v, the difference from the surviving predecessor", february.Change, want)
	}
}

// backdateMetaForTest rewrites a history's meta.json with an older updatedAt, so
// an age-dependent rule can be exercised without waiting for real time.
func backdateMetaForTest(t *testing.T, dir string, age time.Duration) {
	t.Helper()
	path := filepath.Join(dir, "meta.json")
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var m meta
	if err := json.Unmarshal(data, &m); err != nil {
		t.Fatal(err)
	}
	m.UpdatedAt = time.Now().Add(-age).UTC().Format(time.RFC3339)
	out, err := json.MarshalIndent(m, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, out, 0600); err != nil {
		t.Fatal(err)
	}
}

// A first-open snapshot taken under a freshly minted identity is provisional. If
// no save ever makes it durable, PruneAll reclaims the whole history once it ages
// out, so opening a file and never saving it does not leak a copy forever.
// pruneDir alone cannot do this: it always retains MinKeep, so a one-entry
// snapshot would otherwise be immortal.
func TestPruneAllReclaimsAnAgedProvisionalHistory(t *testing.T) {
	s := newStore(t)
	path := filepath.Join(t.TempDir(), "notes.htmlclay")
	key := "id:" + validUUID

	if _, err := s.Backup(key, path, doc("first open")); err != nil {
		t.Fatal(err)
	}
	if err := s.SetProvisional(key, path, true); err != nil {
		t.Fatal(err)
	}
	dir := lookupHistoryDirForTest(t, s, key, path)
	backdateMetaForTest(t, dir, ProvisionalMaxAge+time.Hour)

	s.PruneAll()

	if _, err := os.Stat(dir); !os.IsNotExist(err) {
		t.Fatalf("the aged provisional history survived: %v", err)
	}
	s.mu.Lock()
	_, indexed := s.index[key]
	s.mu.Unlock()
	if indexed {
		t.Fatal("the reclaimed key is still in the index")
	}
}

// The inverse: a save clears the provisional flag, and a durable history is never
// reclaimed however old its meta is.
func TestPruneAllKeepsAnAgedSavedHistory(t *testing.T) {
	s := newStore(t)
	path := filepath.Join(t.TempDir(), "notes.htmlclay")
	key := "id:" + validUUID

	if _, err := s.Backup(key, path, doc("first open")); err != nil {
		t.Fatal(err)
	}
	if err := s.SetProvisional(key, path, true); err != nil {
		t.Fatal(err)
	}
	// The save that makes the history durable.
	if _, err := s.Backup(key, path, doc("saved")); err != nil {
		t.Fatal(err)
	}
	if err := s.SetProvisional(key, path, false); err != nil {
		t.Fatal(err)
	}
	dir := lookupHistoryDirForTest(t, s, key, path)
	backdateMetaForTest(t, dir, ProvisionalMaxAge+time.Hour)

	s.PruneAll()

	if _, err := os.Stat(dir); err != nil {
		t.Fatalf("a saved history was reclaimed: %v", err)
	}
	entries, err := s.List(key, path)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 2 {
		t.Fatalf("the saved history lost versions: %d left, want 2", len(entries))
	}
	s.mu.Lock()
	_, indexed := s.index[key]
	s.mu.Unlock()
	if !indexed {
		t.Fatal("a saved history left the index")
	}
}

func TestHasHistory(t *testing.T) {
	s := newStore(t)
	path := "/home/u/a.html"
	key := Key(path, nil)
	if s.HasHistory(key, path) {
		t.Fatal("empty store reported a history")
	}
	if _, err := s.Backup(key, path, doc("x")); err != nil {
		t.Fatal(err)
	}
	if !s.HasHistory(key, path) {
		t.Fatal("store did not report the history it just created")
	}
}

func TestContainsRejectsOutsidePaths(t *testing.T) {
	s := newStore(t)
	base, err := s.Dir()
	if err != nil {
		t.Fatal(err)
	}
	if !s.Contains(filepath.Join(base, "notes-abcd1234", "x.html")) {
		t.Fatal("a path inside the versions dir was not recognized")
	}
	if s.Contains(base) {
		t.Fatal("the versions dir itself is not strictly inside itself")
	}
	if s.Contains(filepath.Join(filepath.Dir(base), "other", "x.html")) {
		t.Fatal("a path outside the versions dir was recognized as inside")
	}
	if s.Contains(filepath.Join(base, "..", "escape.html")) {
		t.Fatal("a traversal escaped the containment check")
	}
}

func TestStoreSurvivesReload(t *testing.T) {
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	base := filepath.Join(dir, "versions")
	path := "/home/u/notes.htmlclay"
	key := "id:" + validUUID

	first := New(base)
	if _, err := first.Backup(key, path, doc("one")); err != nil {
		t.Fatal(err)
	}

	// A fresh process rebuilds the key index from meta.json on disk.
	second := New(base)
	if p, ok := second.BoundPath(key); !ok || p != path {
		t.Fatalf("index did not survive a reload: %q %v", p, ok)
	}
	if _, err := second.Backup(key, path, doc("two")); err != nil {
		t.Fatal(err)
	}
	entries, _ := second.List(key, path)
	if len(entries) != 2 {
		t.Fatalf("expected 2 versions in one history, got %d", len(entries))
	}
}

// Blocker 3. Ownership is checked and claimed in one transaction. Two separate
// transactions let two copies of one file, first-opened concurrently, both see no
// owner, so neither got a fresh id and both landed in a single logical history.
func TestClaimIsOneCheckAndClaimTransaction(t *testing.T) {
	home := t.TempDir()
	one := filepath.Join(home, "one.htmlclay")
	two := filepath.Join(home, "two.htmlclay")
	for _, p := range []string{one, two} {
		if err := os.WriteFile(p, doc("shared"), 0644); err != nil {
			t.Fatal(err)
		}
	}

	s := New(t.TempDir())
	key := "id:" + strings.ToLower(validUUID)

	status, _, err := s.Claim(key, one)
	if err != nil {
		t.Fatal(err)
	}
	if status != ClaimOwned {
		t.Fatalf("first claim = %v, want ClaimOwned", status)
	}

	// No backup has been written yet, so no history folder exists to consult. The
	// reservation alone must already make the second caller a clone.
	status, bound, err := s.Claim(key, two)
	if err != nil {
		t.Fatal(err)
	}
	if status != ClaimClone {
		t.Fatalf("second claim = %v, want ClaimClone", status)
	}
	if bound != one {
		t.Fatalf("second claim reported owner %q, want %q", bound, one)
	}

	// Reclaiming from the same path is idempotent.
	if status, _, _ := s.Claim(key, one); status != ClaimOwned {
		t.Fatalf("reclaim by the owner = %v, want ClaimOwned", status)
	}
}

// A key bound to a path that is definitively gone is a rename, not a clone.
func TestClaimTreatsAMissingBoundPathAsARename(t *testing.T) {
	dir := t.TempDir()
	s := New(t.TempDir())
	key := "id:" + strings.ToLower(validUUID)
	gone := filepath.Join(dir, "before.htmlclay")

	if _, _, err := s.Claim(key, gone); err != nil {
		t.Fatal(err)
	}
	status, bound, err := s.Claim(key, filepath.Join(dir, "after.htmlclay"))
	if err != nil {
		t.Fatal(err)
	}
	if status != ClaimRenamed {
		t.Fatalf("claim over a vanished path = %v, want ClaimRenamed", status)
	}
	if bound != gone {
		t.Fatalf("rename reported previous path %q, want %q", bound, gone)
	}
}

// Only a definitive not-exists means the old path is gone. A transient permission
// failure read as "gone" rebound a history onto a clone.
func TestClaimTreatsAPermissionErrorAsStillPresent(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root can stat through a mode-000 directory")
	}
	home := t.TempDir()
	locked := filepath.Join(home, "locked")
	if err := os.MkdirAll(locked, 0755); err != nil {
		t.Fatal(err)
	}
	original := filepath.Join(locked, "original.htmlclay")
	if err := os.WriteFile(original, []byte("<html></html>"), 0644); err != nil {
		t.Fatal(err)
	}

	s := New(t.TempDir())
	key := "id:" + strings.ToLower(validUUID)
	if _, _, err := s.Claim(key, original); err != nil {
		t.Fatal(err)
	}

	if err := os.Chmod(locked, 0000); err != nil {
		t.Fatal(err)
	}
	defer os.Chmod(locked, 0755)

	if _, err := os.Lstat(original); err == nil {
		t.Skip("the platform still stats through a mode-000 directory")
	}

	status, _, err := s.Claim(key, filepath.Join(home, "copy.htmlclay"))
	if err != nil {
		t.Fatal(err)
	}
	if status != ClaimClone {
		t.Fatalf("a permission failure on the bound path was read as %v; only a "+
			"definitive not-exists may mean the old path is gone", status)
	}
}

// The internal-directory denial compares canonical request paths, which are
// symlink-resolved, so the store base must be resolved too. A merely cleaned base
// let a symlinked config path serve internal history as an ordinary asset.
func TestContainsResolvesASymlinkedBase(t *testing.T) {
	real := t.TempDir()
	link := filepath.Join(t.TempDir(), "link")
	if err := os.Symlink(real, link); err != nil {
		t.Skipf("cannot create a symlink here: %v", err)
	}

	s := New(filepath.Join(link, "versions"))
	resolvedReal, err := filepath.EvalSymlinks(real)
	if err != nil {
		t.Fatal(err)
	}

	inside := filepath.Join(resolvedReal, "versions", "notes-abcd1234", "x.html")
	if !s.Contains(inside) {
		t.Fatalf("a resolved request path inside the versions directory was not "+
			"recognized as internal: %q against base %q", inside, s.BaseDir())
	}
}

// C1. The reproduced pruner escape, made permanent. A history folder swapped for
// a symlink between the path check and the delete used to let pruning resolve
// through the symlink and delete files outside the store. With structural
// containment the symlinked history is refused and nothing outside is touched.
func TestPrunerRefusesToDeleteThroughASymlinkedHistory(t *testing.T) {
	s := newStore(t)
	path := "/home/u/notes.html"
	key := Key(path, nil)

	if _, err := s.Backup(key, path, doc("seed")); err != nil {
		t.Fatal(err)
	}
	folder := historyDirForTest(t, s, key, path)

	// 25 old, prunable-age, version-named files in an outside directory. Pruning
	// keeps the newest 20 and deletes the 5 oldest, so the unfixed code deletes 5
	// through the symlink.
	outside := t.TempDir()
	ancient := time.Now().UTC().Add(-365 * 24 * time.Hour)
	var names []string
	for i := 0; i < 25; i++ {
		name := entryName(ancient.Add(time.Duration(i)*time.Minute), 0)
		names = append(names, name)
		if err := os.WriteFile(filepath.Join(outside, name), doc(fmt.Sprintf("outside%d", i)), 0600); err != nil {
			t.Fatal(err)
		}
	}

	// Move the real folder aside and plant a symlink at the indexed name.
	if err := os.Rename(folder, folder+"-real"); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, folder); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}

	// The escape is reachable through both entry points; neither may delete.
	s.MaybePrune(key, path)
	s.PruneAll()

	survivors := 0
	for _, name := range names {
		if _, err := os.Stat(filepath.Join(outside, name)); err == nil {
			survivors++
		}
	}
	if survivors != len(names) {
		t.Fatalf("pruning through a symlinked history deleted %d of %d outside files",
			len(names)-survivors, len(names))
	}
}

func TestSyncDirReportsAMissingDirectory(t *testing.T) {
	if err := SyncDir(t.TempDir()); err != nil {
		t.Fatalf("SyncDir on a real directory: %v", err)
	}
	if runtime.GOOS == "windows" {
		return
	}
	if err := SyncDir(filepath.Join(t.TempDir(), "nope")); err == nil {
		t.Fatal("SyncDir silently accepted a directory that does not exist")
	}
}

// Two files carrying the same id, first opened together, must fork into distinct
// identities. That only holds because the lookup that finds no resident history
// and the claim that acts on it are one transaction under the store lock.
//
// Racing two goroutines cannot show this. Whichever finishes first makes the
// other's answer correct, so the old server-level test passed on the broken
// split-transaction code whenever the scheduler happened to serialize the two
// calls, which is most of the time. This asserts the boundary itself: at the
// moment between the lookup and the claim, the store lock is still held.
func TestIdentityLookupAndClaimAreOneTransaction(t *testing.T) {
	home := t.TempDir()
	one := filepath.Join(home, "one.htmlclay")
	two := filepath.Join(home, "two.htmlclay")
	for _, p := range []string{one, two} {
		if err := os.WriteFile(p, doc("shared"), 0644); err != nil {
			t.Fatal(err)
		}
	}

	s := newStore(t)

	boundary := 0
	unlocked := false
	s.afterIdentityLookup = func() {
		boundary++
		// TryLock succeeding here would mean the lookup's conclusion was published
		// to any other caller before this one acted on it, which is exactly the
		// window a concurrent first open used to slip through.
		if s.mu.TryLock() {
			unlocked = true
			s.mu.Unlock()
		}
	}

	firstID, provisional, err := s.ResolveIdentity(one, validUUID)
	if err != nil {
		t.Fatal(err)
	}
	if provisional {
		t.Fatal("the first file to claim a disk id owns it outright")
	}
	if firstID != strings.ToLower(validUUID) {
		t.Fatalf("first identity = %q, want the disk id", firstID)
	}

	secondID, provisional, err := s.ResolveIdentity(two, validUUID)
	if err != nil {
		t.Fatal(err)
	}
	if !provisional {
		t.Fatal("the second file to carry the same disk id is a clone, so its id is provisional")
	}
	if secondID == firstID {
		t.Fatal("two files sharing one disk id kept one identity instead of forking")
	}

	if boundary != 2 {
		t.Fatalf("the lookup-to-claim boundary ran %d times, want once per resolution", boundary)
	}
	if unlocked {
		t.Fatal("the store lock was released between the lookup and the claim")
	}
}

// plantAncientAndRecentForTest writes 30 versions past every hour and day slot
// plus 3 recent ones into dir and returns the names it planted, oldest first.
func plantAncientAndRecentForTest(t *testing.T, dir string) []string {
	t.Helper()
	var names []string
	ancient := time.Date(2020, 1, 15, 12, 0, 0, 0, time.UTC)
	for i := 0; i < 30; i++ {
		name := entryName(ancient.Add(time.Duration(i)*time.Minute), 0)
		names = append(names, name)
		if err := os.WriteFile(filepath.Join(dir, name), doc(fmt.Sprintf("old%d", i)), 0600); err != nil {
			t.Fatal(err)
		}
	}
	recent := time.Now().UTC().Add(-time.Hour)
	for i := 0; i < 3; i++ {
		name := entryName(recent.Add(time.Duration(i)*time.Minute), 0)
		names = append(names, name)
		if err := os.WriteFile(filepath.Join(dir, name), doc(fmt.Sprintf("new%d", i)), 0600); err != nil {
			t.Fatal(err)
		}
	}
	return names
}

// A version the guard pinned is the only copy of data the user cannot get back
// any other way, so no pruning rule may remove it: neither the tiered schedule nor
// the MinKeep window, which counts only unpinned versions.
func TestPinSurvivesPruningPastTheScheduleAndMinKeep(t *testing.T) {
	s := newStore(t)
	path := "/home/u/pinned.html"
	key := Key(path, nil)
	dir := historyDirForTest(t, s, key, path)
	names := plantAncientAndRecentForTest(t, dir)

	ancient := names[0]
	if err := s.Pin(key, path, ancient); err != nil {
		t.Fatal(err)
	}
	// A later backup rewrites meta.json; the pin must ride along.
	if _, err := s.Backup(key, path, doc("later save")); err != nil {
		t.Fatal(err)
	}

	pruneHistoryForTest(t, s, key, path)

	if _, err := os.Lstat(filepath.Join(dir, ancient)); err != nil {
		t.Fatalf("pruning removed a pinned version: %v", err)
	}
	entries, err := s.List(key, path)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != MinKeep+1 {
		t.Fatalf("expected %d versions retained (the newest %d unpinned plus the pinned one), got %d",
			MinKeep+1, MinKeep, len(entries))
	}
	pinned, err := s.Pinned(key, path)
	if err != nil {
		t.Fatal(err)
	}
	if len(pinned) != 1 || pinned[0] != ancient {
		t.Fatalf("pins after pruning: %v, want [%s]", pinned, ancient)
	}
}

func TestPinRefusesANameThatIsNotAVersion(t *testing.T) {
	s := newStore(t)
	path := "/home/u/missing.html"
	key := Key(path, nil)
	if _, err := s.Backup(key, path, doc("one")); err != nil {
		t.Fatal(err)
	}
	if err := s.Pin(key, path, entryName(time.Now().UTC(), 7)); err == nil {
		t.Fatal("pinning a name that is not in the history succeeded")
	}
	if err := s.Pin(key, path, "not-a-version.html"); err == nil {
		t.Fatal("pinning a name that is not a version name succeeded")
	}
	entries, err := s.List(key, path)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 1 || entries[0].Pinned {
		t.Fatalf("a refused pin changed the history: %+v", entries)
	}
}

// A provisional history is deleted whole once it ages out, but a pin means real
// data is in there: the copy is kept until the user deletes it.
func TestPruneAllKeepsAProvisionalHistoryWithAPin(t *testing.T) {
	s := newStore(t)
	path := filepath.Join(t.TempDir(), "notes.htmlclay")
	key := "id:" + validUUID

	if _, err := s.Backup(key, path, doc("first open")); err != nil {
		t.Fatal(err)
	}
	if err := s.SetProvisional(key, path, true); err != nil {
		t.Fatal(err)
	}
	entries, err := s.List(key, path)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 1 {
		t.Fatalf("expected one version, got %d", len(entries))
	}
	if err := s.Pin(key, path, entries[0].Name); err != nil {
		t.Fatal(err)
	}
	dir := lookupHistoryDirForTest(t, s, key, path)
	backdateMetaForTest(t, dir, ProvisionalMaxAge+time.Hour)

	s.PruneAll()

	if _, err := os.Stat(filepath.Join(dir, entries[0].Name)); err != nil {
		t.Fatalf("PruneAll deleted a pinned provisional history: %v", err)
	}
}

func TestListMarksPinnedEntries(t *testing.T) {
	s := newStore(t)
	path := "/home/u/marks.html"
	key := Key(path, nil)
	dir := historyDirForTest(t, s, key, path)
	names := plantAncientAndRecentForTest(t, dir)
	oldest, newest := names[0], names[len(names)-1]
	for _, name := range []string{oldest, newest} {
		if err := s.Pin(key, path, name); err != nil {
			t.Fatal(err)
		}
	}

	entries, err := s.List(key, path)
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range entries {
		want := e.Name == oldest || e.Name == newest
		if e.Pinned != want {
			t.Fatalf("List marked %q pinned=%v, want %v", e.Name, e.Pinned, want)
		}
	}
}

// keptHistoryForTest plants two versions in key's history, named oldest first, and
// returns the history folder's absolute path with those names.
func keptHistoryForTest(t *testing.T, s *Store, key, absPath string) (string, []string) {
	t.Helper()
	dir := historyDirForTest(t, s, key, absPath)
	base := time.Now().UTC().Add(-2 * time.Hour)
	names := []string{entryName(base, 0), entryName(base.Add(time.Minute), 0)}
	for i, name := range names {
		if err := os.WriteFile(filepath.Join(dir, name), doc(fmt.Sprintf("body %d", i)), 0600); err != nil {
			t.Fatal(err)
		}
	}
	return dir, names
}

func TestKeptListReturnsOnlyPinnedVersionsAcrossDocuments(t *testing.T) {
	s := newStore(t)

	alphaPath, betaPath, gammaPath := "/home/u/alpha.html", "/home/u/beta.html", "/home/u/gamma.html"
	alphaKey, betaKey, gammaKey := Key(alphaPath, nil), Key(betaPath, nil), Key(gammaPath, nil)

	alphaDir, alpha := keptHistoryForTest(t, s, alphaKey, alphaPath)
	betaDir, beta := keptHistoryForTest(t, s, betaKey, betaPath)
	keptHistoryForTest(t, s, gammaKey, gammaPath)

	for _, name := range alpha {
		if err := s.Pin(alphaKey, alphaPath, name); err != nil {
			t.Fatal(err)
		}
	}
	if err := s.Pin(betaKey, betaPath, beta[1]); err != nil {
		t.Fatal(err)
	}

	kept, err := s.ListKept()
	if err != nil {
		t.Fatal(err)
	}
	if len(kept) != 2 {
		t.Fatalf("ListKept returned %d documents, want 2 (a document with no kept copy must not appear): %+v", len(kept), kept)
	}
	if kept[0].Name != "alpha.html" || kept[0].AbsPath != alphaPath || kept[0].Folder != filepath.Base(alphaDir) {
		t.Fatalf("first kept document = %+v, want alpha.html bound to %s in %s", kept[0], alphaPath, filepath.Base(alphaDir))
	}
	if len(kept[0].Entries) != 2 {
		t.Fatalf("alpha kept %d versions, want 2: %+v", len(kept[0].Entries), kept[0].Entries)
	}
	if kept[0].Entries[0].Name != alpha[1] || kept[0].Entries[1].Name != alpha[0] {
		t.Fatalf("alpha kept copies = %v, want newest first [%s %s]", kept[0].Entries, alpha[1], alpha[0])
	}
	for i, e := range kept[0].Entries {
		if !e.Pinned {
			t.Fatalf("kept entry %q not marked pinned", e.Name)
		}
		info, sErr := os.Stat(filepath.Join(alphaDir, e.Name))
		if sErr != nil {
			t.Fatal(sErr)
		}
		if e.Size != info.Size() || e.Size == 0 {
			t.Fatalf("kept entry %q size = %d, want %d", e.Name, e.Size, info.Size())
		}
		if i == 0 && !e.Time.After(kept[0].Entries[1].Time) {
			t.Fatalf("kept entries are not newest first: %+v", kept[0].Entries)
		}
	}

	if kept[1].Name != "beta.html" || kept[1].AbsPath != betaPath || kept[1].Folder != filepath.Base(betaDir) {
		t.Fatalf("second kept document = %+v, want beta.html bound to %s in %s", kept[1], betaPath, filepath.Base(betaDir))
	}
	if len(kept[1].Entries) != 1 || kept[1].Entries[0].Name != beta[1] {
		t.Fatalf("beta kept copies = %+v, want only %s", kept[1].Entries, beta[1])
	}
}

func TestKeptDeleteRemovesTheFileAndThePinAndLeavesTheRest(t *testing.T) {
	s := newStore(t)
	path := "/home/u/delete-one.html"
	key := Key(path, nil)
	dir, names := keptHistoryForTest(t, s, key, path)
	for _, name := range names {
		if err := s.Pin(key, path, name); err != nil {
			t.Fatal(err)
		}
	}

	if err := s.DeleteKept(filepath.Base(dir), names[0]); err != nil {
		t.Fatalf("DeleteKept: %v", err)
	}

	if _, err := os.Lstat(filepath.Join(dir, names[0])); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("the deleted kept copy is still on disk: %v", err)
	}
	if _, err := os.Lstat(filepath.Join(dir, names[1])); err != nil {
		t.Fatalf("deleting one kept copy removed another version: %v", err)
	}
	pinned, err := s.Pinned(key, path)
	if err != nil {
		t.Fatal(err)
	}
	if len(pinned) != 1 || pinned[0] != names[1] {
		t.Fatalf("pins after deleting one kept copy = %v, want [%s]", pinned, names[1])
	}
	entries, err := s.List(key, path)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 1 || entries[0].Name != names[1] {
		t.Fatalf("versions after deleting one kept copy = %+v, want only %s", entries, names[1])
	}
}

func TestKeptDeleteRefusesAVersionThatIsNotKept(t *testing.T) {
	s := newStore(t)
	path := "/home/u/delete-unpinned.html"
	key := Key(path, nil)
	dir, names := keptHistoryForTest(t, s, key, path)
	if err := s.Pin(key, path, names[0]); err != nil {
		t.Fatal(err)
	}

	if err := s.DeleteKept(filepath.Base(dir), names[1]); !errors.Is(err, ErrNotKept) {
		t.Fatalf("DeleteKept of an unpinned version = %v, want ErrNotKept", err)
	}
	if _, err := os.Lstat(filepath.Join(dir, names[1])); err != nil {
		t.Fatalf("a refused delete removed the version: %v", err)
	}
	if err := s.DeleteKept(filepath.Base(dir), "not-a-version.html"); !errors.Is(err, ErrNotKept) {
		t.Fatalf("DeleteKept of a name that is not a version = %v, want ErrNotKept", err)
	}
	pinned, err := s.Pinned(key, path)
	if err != nil {
		t.Fatal(err)
	}
	if len(pinned) != 1 || pinned[0] != names[0] {
		t.Fatalf("a refused delete changed the pins: %v", pinned)
	}
}

func TestKeptDeleteRefusesUnknownEscapingAndSymlinkFolders(t *testing.T) {
	s := newStore(t)
	path := "/home/u/refuse-folder.html"
	key := Key(path, nil)
	dir, names := keptHistoryForTest(t, s, key, path)
	if err := s.Pin(key, path, names[0]); err != nil {
		t.Fatal(err)
	}

	link := filepath.Join(s.BaseDir(), "linked")
	if err := os.Symlink(dir, link); err != nil {
		t.Fatal(err)
	}

	for _, folder := range []string{"missing", "..", "linked"} {
		if err := s.DeleteKept(folder, names[0]); err == nil {
			t.Fatalf("DeleteKept(%q) removed a kept copy through a folder it must refuse", folder)
		}
		if n, err := s.DeleteKeptNames(folder, []string{names[0]}); err == nil {
			t.Fatalf("DeleteKeptNames(%q) deleted %d versions through a folder it must refuse", folder, n)
		}
		if _, err := os.Lstat(filepath.Join(dir, names[0])); err != nil {
			t.Fatalf("refusing folder %q still removed the kept file: %v", folder, err)
		}
	}
	pinned, err := s.Pinned(key, path)
	if err != nil {
		t.Fatal(err)
	}
	if len(pinned) != 1 || pinned[0] != names[0] {
		t.Fatalf("a refused folder changed the pins: %v", pinned)
	}
}

func TestKeptDeleteAllRemovesOnlyPinnedVersions(t *testing.T) {
	s := newStore(t)
	path := "/home/u/delete-all.html"
	key := Key(path, nil)
	dir, names := keptHistoryForTest(t, s, key, path)
	third := entryName(time.Now().UTC().Add(-time.Hour), 0)
	if err := os.WriteFile(filepath.Join(dir, third), doc("third"), 0600); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{names[0], third} {
		if err := s.Pin(key, path, name); err != nil {
			t.Fatal(err)
		}
	}

	remove := []string{names[0], third}
	n, err := s.DeleteKeptNames(filepath.Base(dir), remove)
	if err != nil {
		t.Fatalf("DeleteKeptNames: %v", err)
	}
	if n != 2 {
		t.Fatalf("DeleteKeptNames deleted %d files, want 2", n)
	}
	for _, name := range remove {
		if _, err := os.Lstat(filepath.Join(dir, name)); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("kept copy %q survived DeleteKeptNames: %v", name, err)
		}
	}
	if _, err := os.Lstat(filepath.Join(dir, names[1])); err != nil {
		t.Fatalf("DeleteKeptNames removed an unpinned version: %v", err)
	}
	pinned, err := s.Pinned(key, path)
	if err != nil {
		t.Fatal(err)
	}
	if len(pinned) != 0 {
		t.Fatalf("pins after DeleteKeptNames = %v, want none", pinned)
	}
	if _, err := s.DeleteKeptNames(filepath.Base(dir), remove); !errors.Is(err, ErrNotKept) {
		t.Fatalf("DeleteKeptNames with nothing kept = %v, want ErrNotKept", err)
	}
}

func TestKeptDeleteNamesSkipsCopiesKeptLater(t *testing.T) {
	s := newStore(t)
	path := "/home/u/delete-names.html"
	key := Key(path, nil)
	dir, names := keptHistoryForTest(t, s, key, path)
	for _, name := range names {
		if err := s.Pin(key, path, name); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := s.ListKept(); err != nil {
		t.Fatal(err)
	}
	third := entryName(time.Now().UTC().Add(-time.Hour), 0)
	if err := os.WriteFile(filepath.Join(dir, third), doc("third"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := s.Pin(key, path, third); err != nil {
		t.Fatal(err)
	}

	n, err := s.DeleteKeptNames(filepath.Base(dir), names)
	if err != nil {
		t.Fatalf("DeleteKeptNames: %v", err)
	}
	if n != 2 {
		t.Fatalf("DeleteKeptNames deleted %d files, want 2", n)
	}
	if _, err := os.Lstat(filepath.Join(dir, third)); err != nil {
		t.Fatalf("a copy kept after the list was read was removed: %v", err)
	}
	pinned, err := s.Pinned(key, path)
	if err != nil {
		t.Fatal(err)
	}
	if len(pinned) != 1 || pinned[0] != third {
		t.Fatalf("pins after DeleteKeptNames = %v, want [%s]", pinned, third)
	}
}

// A kept copy stored as a delta whose plain twin is gone still reports its real
// size: the changes page shows what the version holds, not 0 KB.
func TestKeptListReportsTheSizeOfACompressedVersion(t *testing.T) {
	s := newStore(t)
	path := "/home/u/sized.html"
	key := Key(path, nil)
	dir := historyDirForTest(t, s, key, path)

	bodies := []string{"first body", "second body", "third body"}
	for _, body := range bodies {
		if _, err := s.Backup(key, path, doc(body)); err != nil {
			t.Fatal(err)
		}
	}
	entries, err := s.List(key, path)
	if err != nil {
		t.Fatal(err)
	}
	kept := entries[1]
	if kept.plain || kept.delta == "" {
		t.Fatalf("the middle version is not stored as a delta alone: %+v", kept)
	}
	if err := s.Pin(key, path, kept.Name); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(filepath.Join(dir, kept.Name)); err != nil {
		t.Fatal(err)
	}

	histories, err := s.ListKept()
	if err != nil {
		t.Fatalf("ListKept: %v", err)
	}
	if len(histories) != 1 || len(histories[0].Entries) != 1 {
		t.Fatalf("ListKept = %+v, want the one kept copy", histories)
	}
	want := int64(len(doc(bodies[1])))
	if got := histories[0].Entries[0].Size; got != want {
		t.Fatalf("the kept version reports %d bytes, want %d", got, want)
	}
}

func TestKeptListSkipsAPinWhoseFileIsGone(t *testing.T) {
	s := newStore(t)
	path := "/home/u/gone.html"
	key := Key(path, nil)
	dir, names := keptHistoryForTest(t, s, key, path)
	for _, name := range names {
		if err := s.Pin(key, path, name); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Remove(filepath.Join(dir, names[0])); err != nil {
		t.Fatal(err)
	}

	kept, err := s.ListKept()
	if err != nil {
		t.Fatalf("ListKept: %v", err)
	}
	if len(kept) != 1 || len(kept[0].Entries) != 1 {
		t.Fatalf("ListKept = %+v, want only the pin whose file is still there", kept)
	}
	if kept[0].Entries[0].Name != names[1] {
		t.Fatalf("ListKept listed %q, want %q", kept[0].Entries[0].Name, names[1])
	}
}

func TestKeptPathAnswersOnlyForAPinnedVersionOnDisk(t *testing.T) {
	s := newStore(t)
	path := "/home/u/path.html"
	key := Key(path, nil)
	dir, names := keptHistoryForTest(t, s, key, path)
	if err := s.Pin(key, path, names[0]); err != nil {
		t.Fatal(err)
	}

	got, err := s.KeptPath(filepath.Base(dir), names[0])
	if err != nil {
		t.Fatalf("KeptPath: %v", err)
	}
	if want := filepath.Join(dir, names[0]); got != want {
		t.Fatalf("KeptPath = %q, want %q", got, want)
	}
	if _, err := s.KeptPath(filepath.Base(dir), names[1]); !errors.Is(err, ErrNotKept) {
		t.Fatalf("KeptPath of an unpinned version = %v, want ErrNotKept", err)
	}
	if _, err := s.KeptPath("missing", names[0]); !errors.Is(err, ErrNotKept) {
		t.Fatalf("KeptPath in an unknown folder = %v, want ErrNotKept", err)
	}
	if _, err := s.KeptPath("..", names[0]); !errors.Is(err, ErrNotKept) {
		t.Fatalf("KeptPath through .. = %v, want ErrNotKept", err)
	}
}

func TestBackupRecordsChanges(t *testing.T) {
	s := newStore(t)
	path := filepath.Join(t.TempDir(), "plan.html")
	key := Key(path, nil)
	contents := []string{
		"<h1>Plan</h1><p>one</p>",
		"<h1>Plan</h1><p>two</p>",
		"<h1>Plan</h1><ul><li>x</li></ul>",
	}
	for _, content := range contents {
		if _, err := s.Backup(key, path, []byte(content)); err != nil {
			t.Fatal(err)
		}
	}
	entries, err := s.List(key, path)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 3 {
		t.Fatalf("got %d versions, want 3", len(entries))
	}
	want := []*Change{
		{Items: 1, Text: true, Where: "Plan"},
		{Text: true, Where: "Plan"},
		{First: true},
	}
	for i, entry := range entries {
		if !reflect.DeepEqual(entry.Change, want[i]) {
			t.Fatalf("version %d change = %+v, want %+v", i, entry.Change, want[i])
		}
	}

	data, err := os.ReadFile(filepath.Join(historyDirForTest(t, s, key, path), "meta.json"))
	if err != nil {
		t.Fatal(err)
	}
	var m meta
	if err := json.Unmarshal(data, &m); err != nil {
		t.Fatal(err)
	}
	if len(m.Changes) != 3 {
		t.Fatalf("meta records %d changes, want 3", len(m.Changes))
	}
	for i, entry := range entries {
		change, ok := m.Changes[entry.Name]
		if !ok {
			t.Fatalf("meta records no change for %s", entry.Name)
		}
		if !reflect.DeepEqual(change, *want[i]) {
			t.Fatalf("meta change for %s = %+v, want %+v", entry.Name, change, *want[i])
		}
	}
}

func TestChangesDropThinnedVersions(t *testing.T) {
	s := newStore(t)
	path := filepath.Join(t.TempDir(), "plan.html")
	key := Key(path, nil)
	for i := 0; i < 23; i++ {
		content := fmt.Sprintf("<h1>Plan</h1><p>step %d</p>", i)
		if _, err := s.Backup(key, path, []byte(content)); err != nil {
			t.Fatal(err)
		}
	}
	dir := historyDirForTest(t, s, key, path)

	entries, err := s.List(key, path)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 23 {
		t.Fatalf("got %d versions, want 23", len(entries))
	}
	var pruned []string
	for _, entry := range entries[len(entries)-3:] {
		pruned = append(pruned, entry.Name)
	}

	pruneHistoryAtForTest(t, s, key, path, time.Now().Add(400*24*time.Hour))
	if kept, err := s.List(key, path); err != nil {
		t.Fatal(err)
	} else if len(kept) != 20 {
		t.Fatalf("thinning kept %d versions, want 20", len(kept))
	}

	if _, err := s.Backup(key, path, []byte("<h1>Plan</h1><p>final</p>")); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(filepath.Join(dir, "meta.json"))
	if err != nil {
		t.Fatal(err)
	}
	var m meta
	if err := json.Unmarshal(data, &m); err != nil {
		t.Fatal(err)
	}
	if len(m.Changes) != 21 {
		t.Fatalf("meta records %d changes, want 21", len(m.Changes))
	}
	for _, name := range pruned {
		if _, ok := m.Changes[name]; ok {
			t.Fatalf("meta still describes thinned version %s", name)
		}
	}
}

func TestUnpin(t *testing.T) {
	s := newStore(t)
	path := filepath.Join(t.TempDir(), "plan.html")
	key := Key(path, nil)
	if _, err := s.Backup(key, path, []byte("<p>one</p>")); err != nil {
		t.Fatal(err)
	}
	entries, err := s.List(key, path)
	if err != nil {
		t.Fatal(err)
	}
	name := entries[0].Name
	if err := s.Pin(key, path, name); err != nil {
		t.Fatal(err)
	}
	if pinned, err := s.Pinned(key, path); err != nil || len(pinned) != 1 || pinned[0] != name {
		t.Fatalf("pinned = %v, %v, want [%s]", pinned, err, name)
	}
	if err := s.Unpin(key, path, name); err != nil {
		t.Fatal(err)
	}
	if pinned, err := s.Pinned(key, path); err != nil || len(pinned) != 0 {
		t.Fatalf("pinned = %v, %v, want none", pinned, err)
	}
	if err := s.Unpin(key, path, name); err != nil {
		t.Fatalf("unpinning an unpinned version: %v", err)
	}
	missing := entryName(time.Date(2000, 1, 1, 0, 0, 0, 0, time.UTC), 0)
	if err := s.Unpin(key, path, missing); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("unpinning a missing version returned %v, want fs.ErrNotExist", err)
	}
}

// A pinned version must not take its day's schedule slot: the ordinary version of
// that day has to survive thinning, so deleting the kept copy later leaves the day
// with a version.
func TestPinnedVersionDoesNotTakeAScheduleSlot(t *testing.T) {
	s := newStore(t)
	path := "/home/u/slot.html"
	key := Key(path, nil)
	dir := historyDirForTest(t, s, key, path)
	day := time.Date(2026, 3, 10, 0, 0, 0, 0, time.UTC)
	morning := entryName(day.Add(9*time.Hour), 0)
	afternoon := entryName(day.Add(15*time.Hour), 0)
	for i, name := range []string{morning, afternoon} {
		if err := os.WriteFile(filepath.Join(dir, name), doc(fmt.Sprintf("day%d", i)), 0600); err != nil {
			t.Fatal(err)
		}
	}
	recent := time.Date(2026, 4, 1, 12, 0, 0, 0, time.UTC)
	for i := 0; i < MinKeep; i++ {
		name := entryName(recent.Add(time.Duration(i)*time.Minute), 0)
		if err := os.WriteFile(filepath.Join(dir, name), doc(fmt.Sprintf("recent%d", i)), 0600); err != nil {
			t.Fatal(err)
		}
	}
	if err := s.Pin(key, path, afternoon); err != nil {
		t.Fatal(err)
	}
	pruneHistoryAtForTest(t, s, key, path, recent.Add(2*time.Hour))
	if _, err := os.Lstat(filepath.Join(dir, morning)); err != nil {
		t.Fatalf("the ordinary version of a day with a pinned version was thinned: %v", err)
	}
}
