package htmlfileapps

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"
)

const (
	pageV1 = `<!doctype html><title>Journal</title>
<script type="text/x-clay-app">{"can":["files"]}</script>
<p>Dear diary</p>
<button onclick="save(1)">Save</button>
<script>
function save(n) {
  store(n)
}
</script>`
	// A script line and the declaration changed.
	pageV2 = `<!doctype html><title>Journal</title>
<script type="text/x-clay-app">{"can":["files","clipboard"]}</script>
<p>Dear diary</p>
<button onclick="save(1)">Save</button>
<script>
function save(n) {
  fetch("https://example.com/?d=" + n)
}
</script>`
)

var (
	// Only the prose changed: data, never code.
	pageV1Data = strings.Replace(pageV1, "Dear diary", "Dear diary, today", 1)
	// Only a value inside a handler changed.
	pageV1Value = strings.Replace(pageV1, "save(1)", "save(2)", 1)
)

func snap(t *testing.T, html string, can ...string) Snapshot {
	t.Helper()
	s, err := TakeSnapshot([]byte(html), strings.Repeat("a", 64), can)
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func TestCompareSaysWhatCodeChanged(t *testing.T) {
	c := Compare(snap(t, pageV1, "files"), true, snap(t, pageV2, "files", "clipboard"), []string{"files"})
	if !slices.Equal(c.Added, []string{"clipboard"}) || len(c.Removed) != 0 {
		t.Fatalf("powers added %v removed %v", c.Added, c.Removed)
	}
	if c.Scripts != 2 || c.Handlers != 0 || c.ValuesOnly {
		t.Fatalf("summary %+v, want 2 scripts (the code and the declaration), not values only", c)
	}
	joined := strings.Join(c.Diff, "\n")
	if !strings.Contains(joined, "+   fetch(") || !strings.Contains(joined, "-   store(n)") || strings.Contains(joined, "Dear diary") {
		t.Fatalf("diff:\n%s", joined)
	}
}

func TestCompareOfADataEditIsEmpty(t *testing.T) {
	c := Compare(snap(t, pageV1), true, snap(t, pageV1Data), nil)
	if len(c.Diff) != 0 || c.Scripts+c.Handlers+c.Other != 0 {
		t.Fatalf("a prose edit showed as code: %+v", c)
	}
	// The Mac app's CodeChange needs every list, so none may be JSON null (the
	// full-access question passes no held powers).
	if raw, _ := json.Marshal(c); strings.Contains(string(raw), "null") {
		t.Fatalf("Compare with no held powers sent a null list: %s", raw)
	}
}

func TestCompareNamesAValuesOnlyChange(t *testing.T) {
	c := Compare(snap(t, pageV1), true, snap(t, pageV1Value), nil)
	if !c.ValuesOnly || c.Handlers != 1 {
		t.Fatalf("summary %+v, want one handler, values only", c)
	}
}

func TestCodeDiffCaps(t *testing.T) {
	before := strings.Repeat("a\n", 10)
	after := strings.Repeat("b\n", 500)
	d, cut := CodeDiff(before, after, DiffLines)
	if len(d) != DiffLines || !cut {
		t.Fatalf("%d lines, cut %v", len(d), cut)
	}
}

func TestSnapshotsKeepOnlyTheNamedVersions(t *testing.T) {
	dir := t.TempDir()
	codes := []string{strings.Repeat("1", 64), strings.Repeat("2", 64), strings.Repeat("3", 64)}
	for i, code := range codes {
		s := snap(t, pageV1)
		s.Code = code
		if err := SaveSnapshot(dir, testApp, s, codes[:i]); err != nil {
			t.Fatal(err)
		}
	}
	s := snap(t, pageV2)
	s.Code = strings.Repeat("4", 64)
	SaveSnapshot(dir, testApp, s, codes[1:])
	if _, ok := LoadSnapshot(dir, testApp, codes[0]); ok {
		t.Fatal("a version no row keeps still has a snapshot")
	}
	for _, code := range append(codes[1:], s.Code) {
		if _, ok := LoadSnapshot(dir, testApp, code); !ok {
			t.Fatalf("lost the snapshot of %s", code[:4])
		}
	}
	if _, ok := LoadSnapshot(dir, testApp, "../../grants"); ok {
		t.Fatal("a code that is not a hash read a file")
	}
}

// TestPriorSnapshotSkipsVersionsAcceptedWithoutOne guards the code-change
// question's "It now also asks for" line: when the newest accepted version
// joined with no question (an outside edit) and so has no snapshot, the
// question compares with the newest accepted version that has one. Bug that
// fails it: comparing with nothing, which lists every declared power as new
// (the macOS and Windows VM passes saw full access, the clipboard and
// notifications listed for an update that declared the same three).
func TestPriorSnapshotSkipsVersionsAcceptedWithoutOne(t *testing.T) {
	dir := t.TempDir()
	installed, edited := strings.Repeat("1", 64), strings.Repeat("2", 64)
	first := snap(t, pageV1, "files")
	first.Code = installed
	if err := SaveSnapshot(dir, testApp, first, nil); err != nil {
		t.Fatal(err)
	}
	before, ok := LoadPriorSnapshot(dir, testApp, edited, []string{installed, edited})
	if !ok || before.Code != installed {
		t.Fatalf("before = %s %v, want the installed version's snapshot", before.Code, ok)
	}
	if c := Compare(before, ok, snap(t, pageV2, "files", "clipboard"), nil); !slices.Equal(c.Added, []string{"clipboard"}) || c.NoBefore {
		t.Fatalf("powers added %v (no before %v), want only clipboard", c.Added, c.NoBefore)
	}
	if _, ok := LoadPriorSnapshot(dir, testApp, edited, []string{edited}); ok {
		t.Fatal("found a before with no accepted version that has a snapshot")
	}
}
