//go:build darwin || linux

package htmlfileapps

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"testing"
	"time"

	"github.com/panphora/htmlclay/internal/codeset"
	"github.com/panphora/htmlclay/internal/tier"
	"golang.org/x/sys/unix"
)

// markDownloaded gives path the download mark a browser leaves on it.
func markDownloaded(t *testing.T, path string) {
	t.Helper()
	name, value := "user.xdg.origin.url", "https://example.com/timer.html"
	if runtime.GOOS == "darwin" {
		name, value = "com.apple.quarantine", "0081;6720a3b1;Safari;4E1B5C2A-0000-0000-0000-000000000001"
	}
	if err := unix.Setxattr(path, name, []byte(value), 0); err != nil {
		t.Skipf("cannot mark a download here: %v", err)
	}
}

// A file with a download mark is from elsewhere and its mark is recorded; a
// file the person made is yours with no mark; a file that carried a mark when
// Hyperclay Desktop first saw it stays from elsewhere after the mark is gone; on the
// Mac, a file a sandboxed app saved (quarantine flags 0082) is yours even when
// Hyperclay Desktop 2.0's first sight called it downloaded; a file that cannot be read
// is not decided. Bugs that fail it: deciding from the first sight alone, or
// from the mark alone.
func TestDecideOwnerReadsTheMark(t *testing.T) {
	dir := t.TempDir()
	mine, downloaded := filepath.Join(dir, "mine.html"), filepath.Join(dir, "downloaded.html")
	for _, p := range []string{mine, downloaded} {
		if err := os.WriteFile(p, []byte("<p>x</p>"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	markDownloaded(t, downloaded)
	if owner, mark, err := DecideOwner(mine, tier.SeenRecord{}); err != nil || owner != OwnerYours || mark != "" {
		t.Fatalf("a file made here: %q, %q, %v", owner, mark, err)
	}
	owner, mark, err := DecideOwner(downloaded, tier.SeenRecord{})
	if err != nil || owner != OwnerElsewhere || mark == "" {
		t.Fatalf("a downloaded file: %q, %q, %v", owner, mark, err)
	}
	if owner, mark, err := DecideOwner(mine, tier.SeenRecord{Path: mine, Downloaded: true}); err != nil || owner != OwnerElsewhere || mark != "" {
		t.Fatalf("a file first seen with a mark that is gone now: %q, %q, %v", owner, mark, err)
	}
	if runtime.GOOS == "darwin" {
		saved := filepath.Join(dir, "saved.html")
		if err := os.WriteFile(saved, []byte("<p>x</p>"), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := unix.Setxattr(saved, "com.apple.quarantine", []byte("0082;6720a3b1;TextEdit;"), 0); err != nil {
			t.Fatal(err)
		}
		if owner, mark, err := DecideOwner(saved, tier.SeenRecord{Path: saved, Downloaded: true}); err != nil || owner != OwnerYours || mark != "" {
			t.Fatalf("a TextEdit save Hyperclay Desktop 2.0 first saw as downloaded: %q, %q, %v", owner, mark, err)
		}
	}
	if _, _, err := DecideOwner(filepath.Join(dir, "gone.html"), tier.SeenRecord{}); err == nil {
		t.Fatal("a missing file was decided")
	}
}

// The first start of version 2 turns every version 1 row into a version 2
// record: a marked file is from elsewhere with its mark, a file first seen
// downloaded is from elsewhere, a file the person made is yours, a marked file
// version 1 called Mine was claimed, and a missing file is yours only when
// version 1 called it Mine, with nothing accepted. A file moved since version
// 1 recorded it is found by its bookmark, unless the bookmark finds a file in
// the Trash or one with another documentid. Each accepts its current code.
// installed.json is never written. A later start keeps installed-v2.json's
// records and adds only the rows an older Hyperclay Desktop installed after a
// downgrade whose launchers are still there. Bugs that fail it: migrating
// every row as yours, dropping a version 1 claim, ignoring version 1's
// bookmark, writing the migration over installed.json, migrating again at
// every start, or losing the apps installed on the older build.
func TestStoreMigrateV1Rows(t *testing.T) {
	config, docs := t.TempDir(), t.TempDir()
	files := map[string]string{}
	for _, name := range []string{"mine", "marked", "claimed", "seen", "moved"} {
		files[name] = filepath.Join(docs, name+".html")
		if err := os.WriteFile(files[name], []byte("<script>let "+name+" = 1</script>"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	markDownloaded(t, files["marked"])
	markDownloaded(t, files["claimed"])
	files["gone"] = filepath.Join(docs, "gone.html")
	files["goneMine"] = filepath.Join(docs, "goneMine.html")
	files["trashed"] = filepath.Join(docs, "trashed.html")
	files["otherID"] = filepath.Join(docs, "otherID.html")
	bookmarked := map[string]string{"moved": files["moved"], "trashed": filepath.Join(docs, ".Trash", "trashed.html"), "otherID": filepath.Join(docs, "other.html")}
	for name, target := range bookmarked {
		if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(target, []byte(`<html documentid="`+name+`"><script>let moved = 1</script></html>`), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(bookmarked["otherID"], []byte(`<html documentid="someone-else"></html>`), 0o644); err != nil {
		t.Fatal(err)
	}
	saved := resolveBookmark
	resolveBookmark = func(data []byte) (string, bool, error) { return bookmarked[string(data)], false, nil }
	t.Cleanup(func() { resolveBookmark = saved })
	ids := map[string]string{}
	var rows []recordV1
	for _, name := range []string{"mine", "marked", "claimed", "seen", "gone", "goneMine", "moved", "trashed", "otherID"} {
		ids[name] = NewID()
		origin := OriginUnknown
		if name == "claimed" || name == "mine" || name == "goneMine" {
			origin = OriginMine
		}
		row := recordV1{ID: ids[name], Name: name, DocumentPath: files[name], LauncherPath: "/x/" + name + ".app",
			InstalledAt: time.Date(2026, 11, 1, 0, 0, 0, 0, time.UTC), Origin: origin}
		if _, ok := bookmarked[name]; ok {
			row.DocumentPath, row.DocumentID, row.Bookmark = filepath.Join(docs, "before-"+name+".html"), name, []byte(name)
			if name != "moved" {
				files[name] = row.DocumentPath
			}
		}
		rows = append(rows, row)
	}
	rows = append(rows, recordV1{ID: "not an id", Name: "bad"})
	v1, err := json.MarshalIndent(storeFileV1{Version: 1, Apps: rows}, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(Dir(config), 0o700); err != nil {
		t.Fatal(err)
	}
	v1Path := filepath.Join(Dir(config), "installed.json")
	if err := os.WriteFile(v1Path, v1, 0o600); err != nil {
		t.Fatal(err)
	}
	seen := func(path string) (tier.SeenRecord, bool) {
		return tier.SeenRecord{Path: path, Downloaded: path == files["seen"]}, true
	}
	s, err := OpenStoreSeen(config, seen)
	if err != nil {
		t.Fatal(err)
	}
	if got := len(s.List()); got != 9 {
		t.Fatalf("migrated %d records, want 9", got)
	}
	accepted := func(name string) []string {
		data, err := os.ReadFile(files[name])
		if err != nil {
			return nil
		}
		set, err := codeset.Of(data)
		if err != nil {
			t.Fatal(err)
		}
		return []string{set.HashV2}
	}
	for name, want := range map[string]struct {
		owner   Owner
		claimed bool
		marked  bool
	}{
		"mine":     {OwnerYours, false, false},
		"marked":   {OwnerElsewhere, false, true},
		"claimed":  {OwnerYours, true, true},
		"seen":     {OwnerElsewhere, false, false},
		"gone":     {OwnerElsewhere, false, false},
		"goneMine": {OwnerYours, false, false},
		"moved":    {OwnerYours, false, false},
		"trashed":  {OwnerElsewhere, false, false},
		"otherID":  {OwnerElsewhere, false, false},
	} {
		r, ok := s.Get(ids[name])
		if !ok || r.Owner != want.owner || r.Claimed != want.claimed || (r.Mark != "") != want.marked || !reflect.DeepEqual(r.Code.Accepted, accepted(name)) ||
			r.DocumentPath != files[name] || r.LauncherPath != "/x/"+name+".app" {
			t.Errorf("%s migrated to %+v, want owner %s, claimed %v, marked %v, accepted %v", name, r, want.owner, want.claimed, want.marked, accepted(name))
		}
	}
	if after, _ := os.ReadFile(v1Path); !bytes.Equal(after, v1) {
		t.Fatal("the migration changed installed.json")
	}
	if _, err := s.Update(ids["mine"], func(r *Record) { r.Name = "Mine 2" }); err != nil {
		t.Fatal(err)
	}
	later := filepath.Join(docs, "later.html")
	if err := os.WriteFile(later, []byte("<script>let later = 1</script>"), 0o644); err != nil {
		t.Fatal(err)
	}
	launcher := filepath.Join(docs, "Later.app")
	if err := os.MkdirAll(launcher, 0o755); err != nil {
		t.Fatal(err)
	}
	downgrade := []recordV1{
		{ID: ids["mine"], Name: "mine", DocumentPath: files["mine"], LauncherPath: "/x/mine.app"},
		{ID: NewID(), Name: "later", DocumentPath: later, LauncherPath: launcher},
		{ID: NewID(), Name: "thrown away", DocumentPath: later, LauncherPath: filepath.Join(docs, "Gone.app")},
	}
	v1Again, err := json.Marshal(storeFileV1{Version: 1, Apps: downgrade})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(v1Path, v1Again, 0o600); err != nil {
		t.Fatal(err)
	}
	again, err := OpenStoreSeen(config, seen)
	if err != nil {
		t.Fatal(err)
	}
	if r, ok := again.Get(ids["mine"]); !ok || r.Name != "Mine 2" || len(again.List()) != 10 {
		t.Fatalf("a start after a downgrade read %d records and %+v, want installed-v2.json's 9 and the app installed on the older build", len(again.List()), r)
	}
	if r, ok := again.Get(downgrade[1].ID); !ok || r.Owner != OwnerYours || r.LauncherPath != launcher || !reflect.DeepEqual(r.Code.Accepted, []string{hashV2Of(t, later)}) {
		t.Fatalf("the app installed on the older build came back as %+v, %v", r, ok)
	}
	if reopened, err := OpenStoreSeen(config, seen); err != nil || len(reopened.List()) != 10 {
		t.Fatalf("a later start read %d records, %v, want the same 10", len(reopened.List()), err)
	}
}

func hashV2Of(t *testing.T, path string) string {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	set, err := codeset.Of(data)
	if err != nil {
		t.Fatal(err)
	}
	return set.HashV2
}
