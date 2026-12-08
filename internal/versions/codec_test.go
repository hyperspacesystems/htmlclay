package versions

import (
	"bytes"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// codecStore is a store whose clock advances a minute per version, so every save
// gets a name a test can predict and the listing order is the save order.
func codecStore(t *testing.T) (*Store, time.Time) {
	t.Helper()
	s := newStore(t)
	base := time.Date(2026, 12, 7, 10, 0, 0, 0, time.UTC)
	tick := 0
	s.now = func() time.Time {
		tick++
		return base.Add(time.Duration(tick) * time.Minute)
	}
	return s, base
}

// codecBody is a document that grows by one block per save, so consecutive
// versions share almost everything and a delta against the group is small.
func codecBody(i int) []byte {
	var b strings.Builder
	b.WriteString("<!DOCTYPE html>\n<html><body><ul>\n")
	for j := 0; j <= i; j++ {
		fmt.Fprintf(&b, "<li>row %d of the fixture, unchanged</li>\n", j)
	}
	b.WriteString("</ul></body></html>")
	return []byte(b.String())
}

func readHistoryFile(t *testing.T, dir, name string) []byte {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(dir, name))
	if err != nil {
		t.Fatal(err)
	}
	return data
}

// TestCodecLongHistoryReadsBackEveryVersion is the invariant every other rule is
// written against: whatever mix of keyframes and deltas a long history ends up
// with, every version comes back byte for byte.
func TestCodecLongHistoryReadsBackEveryVersion(t *testing.T) {
	s, base := codecStore(t)
	path := "/home/u/long.html"
	key := Key(path, nil)

	const saves = 300
	for i := 0; i < saves; i++ {
		if _, err := s.Backup(key, path, codecBody(i)); err != nil {
			t.Fatalf("save %d: %v", i, err)
		}
	}

	entries, err := s.List(key, path)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != saves {
		t.Fatalf("history holds %d versions, want %d", len(entries), saves)
	}
	deltas := 0
	for i, e := range entries {
		want := entryName(base.Add(time.Duration(saves-i)*time.Minute), 0)
		if e.Name != want {
			t.Fatalf("entry %d is %s, want %s", i, e.Name, want)
		}
		if !e.plain && e.delta != "" && e.deltaBytes > 0 {
			deltas++
		}
		if e.Size != int64(len(codecBody(saves-1-i))) {
			t.Fatalf("version %s reports size %d, want %d", e.Name, e.Size, len(codecBody(saves-1-i)))
		}
		got, err := s.Read(key, path, e.Name)
		if err != nil {
			t.Fatalf("reading %s: %v", e.Name, err)
		}
		if want := codecBody(saves - 1 - i); !bytes.Equal(got, want) {
			t.Fatalf("version %s read back %d bytes, want %d", e.Name, len(got), len(want))
		}
	}
	if deltas == 0 {
		t.Fatal("no version was stored as a delta against a keyframe")
	}
}

// TestCodecGroupBudgetStartsANewKeyframeExactlyWhenFull pins the one rule that
// decides a group's size: a version joins the group while the deltas together stay
// inside the keyframe they are read against, and starts a new group the moment one
// more would pass it. Too eager and every save writes a keyframe; too lax and a
// group costs more to store than the plain versions it replaced.
func TestCodecGroupBudgetStartsANewKeyframeExactlyWhenFull(t *testing.T) {
	s, _ := codecStore(t)
	path := "/home/u/budget.html"
	key := Key(path, nil)
	dir := historyDirForTest(t, s, key, path)

	var group string
	var groupSize, spent int64
	groups := 0
	for i := 0; i < 40; i++ {
		content := codecBody(i * 40)
		if _, err := s.Backup(key, path, content); err != nil {
			t.Fatalf("save %d: %v", i, err)
		}
		entries, err := s.List(key, path)
		if err != nil {
			t.Fatal(err)
		}
		newest := entries[0]
		if newest.delta == "" {
			t.Fatalf("save %d was stored as a plain file", i)
		}

		var total int64
		for _, e := range entries {
			if e.keyframe == newest.keyframe {
				total += e.deltaBytes
			}
		}
		size := int64(len(readHistoryFile(t, dir, newest.keyframe)))

		if newest.keyframe == group {
			if total != spent+newest.deltaBytes {
				t.Fatalf("save %d: group delta total %d, want %d", i, total, spent+newest.deltaBytes)
			}
			spent = total
			continue
		}

		groups++
		if group != "" {
			base, err := decodeFrame(nil, readHistoryFile(t, dir, group))
			if err != nil {
				t.Fatalf("save %d: decoding the previous keyframe: %v", i, err)
			}
			frame, err := encodeDelta(base, content)
			if err != nil {
				t.Fatal(err)
			}
			if spent+int64(len(frame)) <= groupSize {
				t.Fatalf("save %d started a new group with %d of %d delta bytes spent and a %d byte delta",
					i, spent, groupSize, len(frame))
			}
		}
		if !bytes.Equal(readHistoryFile(t, dir, newest.keyframe), mustEncodeKeyframe(t, content)) {
			t.Fatalf("save %d: the new keyframe does not hold that version's bytes", i)
		}
		if newest.deltaBytes != 0 {
			t.Fatalf("save %d started a group with a %d byte delta, want an empty one", i, newest.deltaBytes)
		}
		if total > size {
			t.Fatalf("save %d: group holds %d delta bytes against a %d byte keyframe", i, total, size)
		}
		group, groupSize, spent = newest.keyframe, size, 0
	}
	if groups < 2 {
		t.Fatalf("the fixture never started a second group (%d groups)", groups)
	}
}

func mustEncodeKeyframe(t *testing.T, content []byte) []byte {
	t.Helper()
	packed, err := encodeKeyframe(content)
	if err != nil {
		t.Fatal(err)
	}
	return packed
}

// TestCodecEmptyDeltaReadsAsItsKeyframe covers the first version of every group and
// every version over the delta limit: it stores no delta at all, so its bytes are
// its keyframe's bytes and nothing else. Reading it must also hand back a copy, so
// a caller cannot edit the cache the next version is encoded against.
func TestCodecEmptyDeltaReadsAsItsKeyframe(t *testing.T) {
	s, _ := codecStore(t)
	path := "/home/u/empty-delta.html"
	key := Key(path, nil)
	dir := historyDirForTest(t, s, key, path)
	content := codecBody(3)

	if _, err := s.Backup(key, path, content); err != nil {
		t.Fatal(err)
	}
	entries, err := s.List(key, path)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 1 {
		t.Fatalf("history holds %d versions, want 1", len(entries))
	}
	first := entries[0]
	if first.keyframe != keyframeName(first.Name) || first.deltaBytes != 0 {
		t.Fatalf("first version is keyframe %q with a %d byte delta, want its own empty delta",
			first.keyframe, first.deltaBytes)
	}
	if n := len(readHistoryFile(t, dir, first.delta)); n != 0 {
		t.Fatalf("the empty delta holds %d bytes", n)
	}

	got, err := s.Read(key, path, first.Name)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(got, content) {
		t.Fatal("the empty delta did not read as its keyframe")
	}
	for i := range got {
		got[i] = '!'
	}
	again, err := s.Read(key, path, first.Name)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(again, content) {
		t.Fatal("editing the bytes a read returned changed the keyframe cache")
	}
}

// TestCodecAnOversizeVersionIsAKeyframeAndNeverADictionary covers the size ceiling:
// a version past the delta limit is still compressed, but it can never be the
// dictionary a later version is encoded against, because that would make every
// later read depend on a frame too big to decode cheaply.
func TestCodecAnOversizeVersionIsAKeyframeAndNeverADictionary(t *testing.T) {
	s, _ := codecStore(t)
	path := "/home/u/big.html"
	key := Key(path, nil)

	if _, err := s.Backup(key, path, codecBody(10)); err != nil {
		t.Fatal(err)
	}
	huge := make([]byte, maxDeltaInput+1<<10)
	for i := range huge {
		huge[i] = byte('a' + i%26)
	}
	if _, err := s.Backup(key, path, huge); err != nil {
		t.Fatal(err)
	}

	entries, err := s.List(key, path)
	if err != nil {
		t.Fatal(err)
	}
	big := entries[0]
	if big.delta == "" {
		t.Fatal("the oversize version was not compressed at all")
	}
	if big.keyframe != keyframeName(big.Name) || big.deltaBytes != 0 {
		t.Fatalf("the oversize version is keyframe %q with a %d byte delta, want its own empty delta",
			big.keyframe, big.deltaBytes)
	}
	if decoded, err := decodeFrame(nil, readHistoryFile(t, historyDirForTest(t, s, key, path), big.keyframe)); err != nil || len(decoded) != len(huge) {
		t.Fatalf("the oversize version's keyframe decodes to %d bytes (err=%v), want %d", len(decoded), err, len(huge))
	}

	if _, err := s.Backup(key, path, codecBody(11)); err != nil {
		t.Fatal(err)
	}
	entries, err = s.List(key, path)
	if err != nil {
		t.Fatal(err)
	}
	next := entries[0]
	if next.keyframe == big.keyframe {
		t.Fatal("a version over 8 MiB was used as the dictionary for a later version")
	}
	if next.keyframe != keyframeName(next.Name) {
		t.Fatalf("the version after an oversize one joined group %q, want a group of its own", next.keyframe)
	}
	got, err := s.Read(key, path, big.Name)
	if err != nil {
		t.Fatalf("reading the oversize version: %v", err)
	}
	if !bytes.Equal(got, huge) {
		t.Fatal("the oversize version did not read back")
	}
}

// TestCodecAnUnwritableKeyframeFallsBackToAPlainFile covers the write path's one
// escape hatch: if the compressed copy cannot be written, the version is stored as
// a plain, self-contained file and the save still succeeds. A damaged keyframe must
// never be able to block the safety copy a restore takes before it overwrites a
// document, and the failure must leave no delta behind naming the keyframe that was
// never written.
func TestCodecAnUnwritableKeyframeFallsBackToAPlainFile(t *testing.T) {
	s, base := codecStore(t)
	path := "/home/u/fallback.html"
	key := Key(path, nil)
	dir := historyDirForTest(t, s, key, path)

	// A kept copy is stored on its own, so the history has no group to join and the
	// next save has to write a keyframe.
	if _, err := s.Keep(key, path, codecBody(0)); err != nil {
		t.Fatal(err)
	}
	second := entryName(base.Add(2*time.Minute), 0)
	if err := os.WriteFile(filepath.Join(dir, keyframeName(second)), []byte("not a zstd frame"), 0600); err != nil {
		t.Fatal(err)
	}
	content := codecBody(40)
	if _, err := s.Backup(key, path, content); err != nil {
		t.Fatalf("a save that could not write a keyframe failed: %v", err)
	}

	if _, err := os.Stat(filepath.Join(dir, second)); err != nil {
		t.Fatalf("the fallback wrote no plain file: %v", err)
	}
	// The keyframe was never written, so no delta may name it: a delta written
	// before its keyframe would leave a version that cannot be read once its plain
	// file is the next save's to drop.
	if fileExists(t, dir, deltaName(second, keyframeName(second))) {
		t.Fatalf("a delta was written for a version whose keyframe failed: %s", deltaName(second, keyframeName(second)))
	}
	got, err := s.Read(key, path, second)
	if err != nil {
		t.Fatalf("reading the version the fallback wrote: %v", err)
	}
	if !bytes.Equal(got, content) {
		t.Fatal("the fallback version did not read back")
	}
	assertNoDanglingDelta(t, dir)
}

// assertNoDanglingDelta checks the invariant every write order is chosen to keep:
// no stored delta names a keyframe that is not there.
func assertNoDanglingDelta(t *testing.T, dir string) {
	t.Helper()
	dirents, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	present := make(map[string]bool, len(dirents))
	for _, d := range dirents {
		present[d.Name()] = true
	}
	for _, d := range dirents {
		m := deltaRe.FindStringSubmatch(d.Name())
		if m == nil {
			continue
		}
		if keyframe := m[2] + keyframeSuffix; !present[keyframe] {
			t.Fatalf("delta %s names a missing keyframe %s", d.Name(), keyframe)
		}
	}
}

// TestCodecADamagedKeyframeDoesNotStopTheNextSave covers the read side of the same
// rule: a keyframe that can no longer be decoded makes the next save start a fresh
// group instead of failing, and the damaged version's group is left alone.
func TestCodecADamagedKeyframeDoesNotStopTheNextSave(t *testing.T) {
	s, _ := codecStore(t)
	path := "/home/u/damaged.html"
	key := Key(path, nil)
	dir := historyDirForTest(t, s, key, path)

	if _, err := s.Backup(key, path, codecBody(2)); err != nil {
		t.Fatal(err)
	}
	entries, err := s.List(key, path)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, entries[0].keyframe), []byte("not a zstd frame"), 0600); err != nil {
		t.Fatal(err)
	}

	content := codecBody(30)
	if _, err := s.Backup(key, path, content); err != nil {
		t.Fatalf("a save after a damaged keyframe failed: %v", err)
	}
	entries, err = s.List(key, path)
	if err != nil {
		t.Fatal(err)
	}
	newest := entries[0]
	if newest.keyframe != keyframeName(newest.Name) {
		t.Fatalf("the save after a damaged keyframe joined group %q", newest.keyframe)
	}
	got, err := s.Read(key, path, newest.Name)
	if err != nil {
		t.Fatalf("reading the version saved after a damaged keyframe: %v", err)
	}
	if !bytes.Equal(got, content) {
		t.Fatal("the version saved after a damaged keyframe did not read back")
	}
}

// TestCodecLargeDeltaRoundTrips reads back the worst case the encoder settings are
// sized for: two versions near the 8 MiB delta limit, whose window is the largest
// the store ever asks a decoder to allocate. If that window outgrew the decoder's
// memory limit, every big document would fail to restore.
func TestCodecLargeDeltaRoundTrips(t *testing.T) {
	base := make([]byte, maxDeltaInput-1024)
	for i := range base {
		base[i] = byte('a' + i%26)
	}
	content := bytes.Clone(base)
	copy(content[len(content)/2:], []byte("<p>an edit in the middle</p>"))

	frame, err := encodeDelta(base, content)
	if err != nil {
		t.Fatal(err)
	}
	got, err := decodeFrame(base, frame)
	if err != nil {
		t.Fatalf("decoding a %d byte delta against a %d byte keyframe: %v", len(frame), len(base), err)
	}
	if !bytes.Equal(got, content) {
		t.Fatal("a large delta did not read back")
	}
}
