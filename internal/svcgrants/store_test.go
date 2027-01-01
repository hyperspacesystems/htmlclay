package svcgrants

import (
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"testing"
)

func at(stamp string) string { return "2026-12-08T12:00:00Z" }

// TestStoreRoundTripKeepsWhatItDoesNotKnow answers, reads back, and leaves a
// later version's keys and rows where they were. Bugs that fail it: a write
// that drops unknown top-level keys, or one that drops a row it cannot parse.
func TestStoreRoundTripKeepsWhatItDoesNotKnow(t *testing.T) {
	dir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(dir, "services"), 0o700); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "services", "grants.json")
	later := `{"version":1,"minReader":1,"future":"kept",` + `
	 "grants":[{"id":"svcg-ffffffffffffffff","serviceId":"svc-later","callerOrigin":"app:later","answer":"allow","installedAt":"later"}]}`
	if err := os.WriteFile(path, []byte(later), 0o600); err != nil {
		t.Fatal(err)
	}
	s := Open(dir)
	if err := s.Err(); err != nil {
		t.Fatalf("Open: %v", err)
	}
	want := Row{ServiceID: "svc1", ServiceName: "local-search", CallerOrigin: "file:/Users/sam/notes/a.html", CallerLabel: "a.html", Answer: AnswerAllow, Mark: "m1", At: at("x")}
	if err := s.Put(want); err != nil {
		t.Fatalf("Put: %v", err)
	}
	if err := s.Put(Row{ServiceID: "svc1", ServiceName: "local-search", CallerOrigin: "folder:/Users/sam/notes", CallerLabel: "notes", Answer: AnswerAllow, Recursive: true, At: at("x")}); err != nil {
		t.Fatalf("Put folder: %v", err)
	}
	got, ok := s.Get("svc1", want.CallerOrigin)
	if !ok {
		t.Fatal("the row put for the file is gone")
	}
	if got.ID != IDFor("svc1", want.CallerOrigin) || got.Answer != AnswerAllow || got.Mark != "m1" || got.CallerLabel != "a.html" {
		t.Fatalf("row = %+v, want the answer put", got)
	}
	if n := len(s.ListForService("svc1")); n != 2 {
		t.Fatalf("%d rows for svc1, want 2", n)
	}
	if n := len(s.List()); n != 2 {
		t.Fatalf("List = %d rows, want only the rows this version understands", n)
	}

	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var all map[string]json.RawMessage
	if err := json.Unmarshal(raw, &all); err != nil {
		t.Fatalf("the file is not JSON: %v", err)
	}
	if string(all["future"]) != `"kept"` {
		t.Fatalf("the later version's key = %s, want it written back as it was", all["future"])
	}
	var rows []map[string]json.RawMessage
	if err := json.Unmarshal(all["grants"], &rows); err != nil {
		t.Fatal(err)
	}
	var kept bool
	for _, r := range rows {
		if string(r["serviceId"]) == `"svc-later"` {
			kept = true
			if string(r["installedAt"]) != `"later"` {
				t.Fatalf("the kept row = %v, want its unknown key", r)
			}
		}
	}
	if !kept {
		t.Fatalf("the later version's row is gone: %s", raw)
	}
	if info, err := os.Stat(path); err != nil || (runtime.GOOS != "windows" && info.Mode().Perm() != 0o600) {
		t.Fatalf("mode = %v, want 0600", info.Mode().Perm())
	}

	reopened := Open(dir)
	if n := len(reopened.List()); n != 2 {
		t.Fatalf("a reopen lists %d rows, want the 2 this version keeps", n)
	}
}

// TestMatchPrefersTheFileAnswerOverTheFolder puts both answers in and checks the
// file's own row decides for it. Bugs that fail it: a match that reads a folder
// row before the file's, or one that ignores the order it is given.
func TestMatchPrefersTheFileAnswerOverTheFolder(t *testing.T) {
	s := Open(t.TempDir())
	fileOrigin := "file:/Users/sam/notes/a.html"
	folderOrigin := "folder:/Users/sam/notes"
	if err := s.Put(Row{ServiceID: "svc1", ServiceName: "local-search", CallerOrigin: folderOrigin, CallerLabel: "notes", Answer: AnswerAllow, At: at("x")}); err != nil {
		t.Fatal(err)
	}
	row, ok := s.Match("svc1", []string{fileOrigin, folderOrigin})
	if !ok || row.CallerOrigin != folderOrigin {
		t.Fatalf("Match before the file's answer = %+v, %v; want the folder's allow", row, ok)
	}
	if err := s.Put(Row{ServiceID: "svc1", ServiceName: "local-search", CallerOrigin: fileOrigin, CallerLabel: "a.html", Answer: AnswerNever, At: at("x")}); err != nil {
		t.Fatal(err)
	}
	row, ok = s.Match("svc1", []string{fileOrigin, folderOrigin})
	if !ok || row.CallerOrigin != fileOrigin || row.Answer != AnswerNever {
		t.Fatalf("Match after the file's answer = %+v, %v; want the file's never", row, ok)
	}
	if _, ok := s.Match("other-service", []string{fileOrigin, folderOrigin}); ok {
		t.Fatal("Match answered for a service nobody answered about")
	}
}

// TestDeleteForServiceTakesItsRowsAndLeavesTheRest uninstalls a service. Bugs
// that fail it: a delete that leaves a stale row behind, or one that takes
// another service's rows with it.
func TestDeleteForServiceTakesItsRowsAndLeavesTheRest(t *testing.T) {
	dir := t.TempDir()
	s := Open(dir)
	for _, r := range []Row{
		{ServiceID: "svc1", ServiceName: "local-search", CallerOrigin: "file:/a.html", CallerLabel: "a.html", Answer: AnswerAllow, At: at("x")},
		{ServiceID: "svc1", ServiceName: "local-search", CallerOrigin: "folder:/notes", CallerLabel: "notes", Answer: AnswerNever, At: at("x")},
		{ServiceID: "svc2", ServiceName: "other", CallerOrigin: "app:svc1", CallerLabel: "Search", Answer: AnswerAllow, At: at("x")},
	} {
		if err := s.Put(r); err != nil {
			t.Fatal(err)
		}
	}
	if err := s.DeleteForService("svc1"); err != nil {
		t.Fatalf("DeleteForService: %v", err)
	}
	if rows := s.ListForService("svc1"); len(rows) != 0 {
		t.Fatalf("%d rows left for the uninstalled service: %+v", len(rows), rows)
	}
	if rows := s.ListForService("svc2"); len(rows) != 1 || rows[0].CallerOrigin != "app:svc1" {
		t.Fatalf("svc2's rows = %+v, want its one caller", rows)
	}
	if reopened := Open(dir); len(reopened.ListForService("svc1")) != 0 {
		t.Fatal("the uninstalled service's rows came back from the file")
	}
	gone, ok, err := s.Delete(IDFor("svc2", "app:svc1"))
	if err != nil || !ok || gone.ServiceID != "svc2" {
		t.Fatalf("Delete = %+v, %v, %v; want the row gone", gone, ok, err)
	}
	if _, ok, _ := s.Delete(IDFor("svc2", "app:svc1")); ok {
		t.Fatal("Delete answered a row that was already gone")
	}
}

// TestHasActiveGrantForPathKeepsToTheBoundary checks the relay question: a file
// under an allowed folder reaches a service, and a sibling whose name only
// starts with that folder's does not. Bug that fails it: a strings.HasPrefix
// match, which reads /Users/sam/notes2/a.html as inside /Users/sam/notes.
func TestHasActiveGrantForPathKeepsToTheBoundary(t *testing.T) {
	s := Open(t.TempDir())
	if s.HasActiveGrantForPath("/Users/sam/notes/a.html") {
		t.Fatal("a path answered nothing about reaches a service")
	}
	if err := s.Put(Row{ServiceID: "svc1", ServiceName: "local-search", CallerOrigin: "folder:/Users/sam/notes", CallerLabel: "notes", Answer: AnswerAllow, Recursive: true, At: at("x")}); err != nil {
		t.Fatal(err)
	}
	if err := s.Put(Row{ServiceID: "svc1", ServiceName: "local-search", CallerOrigin: "file:/Users/sam/other.html", CallerLabel: "other.html", Answer: AnswerAllow, At: at("x")}); err != nil {
		t.Fatal(err)
	}
	if err := s.Put(Row{ServiceID: "svc1", ServiceName: "local-search", CallerOrigin: "file:/Users/sam/never.html", CallerLabel: "never.html", Answer: AnswerNever, At: at("x")}); err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{"/Users/sam/notes/a.html", "/Users/sam/notes/deep/b.html", "/Users/sam/notes", "/Users/sam/other.html"} {
		if !s.HasActiveGrantForPath(path) {
			t.Errorf("HasActiveGrantForPath(%q) = false, want true", path)
		}
	}
	for _, path := range []string{"/Users/sam/notes2/a.html", "/Users/sam/never.html", "/Users/sam/notes.txt"} {
		if s.HasActiveGrantForPath(path) {
			t.Errorf("HasActiveGrantForPath(%q) = true, want false", path)
		}
	}
}

// TestDeleteForCallerTakesItsRows checks the answer set an uninstalled app or a
// picked-away file takes with it. Bug that fails it: deleting a caller's never
// when only its allows were meant to go, or leaving the allow behind.
func TestDeleteForCallerTakesItsRows(t *testing.T) {
	s := Open(t.TempDir())
	for _, r := range []Row{
		{ServiceID: "svc1", ServiceName: "local-search", CallerOrigin: "app:a", CallerLabel: "a", Answer: AnswerAllow, At: at("x")},
		{ServiceID: "svc2", ServiceName: "other", CallerOrigin: "app:a", CallerLabel: "a", Answer: AnswerNever, At: at("x")},
		{ServiceID: "svc1", ServiceName: "local-search", CallerOrigin: "app:b", CallerLabel: "b", Answer: AnswerAllow, At: at("x")},
	} {
		if err := s.Put(r); err != nil {
			t.Fatal(err)
		}
	}
	gone, err := s.DeleteForCaller("app:a", true)
	if err != nil || len(gone) != 1 || gone[0].ServiceID != "svc1" {
		t.Fatalf("DeleteForCaller allow-only = %+v, %v; want svc1's allow", gone, err)
	}
	if _, ok := s.Get("svc1", "app:a"); ok {
		t.Fatal("the allow row stayed")
	}
	if _, ok := s.Get("svc2", "app:a"); !ok {
		t.Fatal("the never row went with the allows")
	}
	gone, err = s.DeleteForCaller("app:a", false)
	if err != nil || len(gone) != 1 || gone[0].ServiceID != "svc2" {
		t.Fatalf("DeleteForCaller all = %+v, %v; want svc2's never", gone, err)
	}
	if _, ok := s.Get("svc1", "app:b"); !ok {
		t.Fatal("another caller's row went with it")
	}
}

// TestRecursiveFolderGrantReachesItsTree checks that a folder answer covers its
// tree only when it says so, and that MatchForPath and HasActiveGrantForPath
// agree. Bug that fails it: a non-recursive loose-file folder answering for
// deep files, or the two questions disagreeing about one row.
func TestRecursiveFolderGrantReachesItsTree(t *testing.T) {
	s := Open(t.TempDir())
	notes := filepath.FromSlash("/Users/sam/notes")
	if err := s.Put(Row{ServiceID: "svc1", ServiceName: "local-search", CallerOrigin: "folder:" + notes,
		CallerLabel: "notes", Answer: AnswerAllow, At: at("x")}); err != nil {
		t.Fatal(err)
	}
	direct := filepath.Join(notes, "a.html")
	deep := filepath.Join(notes, "deep", "b.html")
	if row, ok := s.MatchForPath("svc1", direct); !ok || row.CallerOrigin != "folder:"+notes {
		t.Fatalf("MatchForPath(%q) = %+v, %v; want the folder's allow", direct, row, ok)
	}
	if !s.HasActiveGrantForPath(direct) {
		t.Fatalf("HasActiveGrantForPath(%q) = false, want true", direct)
	}
	if _, ok := s.MatchForPath("svc1", deep); ok {
		t.Fatalf("a non-recursive folder answered for %q", deep)
	}
	if s.HasActiveGrantForPath(deep) {
		t.Fatalf("HasActiveGrantForPath(%q) = true, want false", deep)
	}
	if err := s.Put(Row{ServiceID: "svc1", ServiceName: "local-search", CallerOrigin: "folder:" + notes,
		CallerLabel: "notes", Answer: AnswerAllow, Recursive: true, At: at("x")}); err != nil {
		t.Fatal(err)
	}
	if row, ok := s.MatchForPath("svc1", deep); !ok || row.CallerOrigin != "folder:"+notes {
		t.Fatalf("MatchForPath(%q) = %+v, %v; want the recursive folder's allow", deep, row, ok)
	}
	if !s.HasActiveGrantForPath(deep) {
		t.Fatalf("HasActiveGrantForPath(%q) = false, want true", deep)
	}
}

// TestUnreadableStoreRefusesWrites keeps a file this build cannot read for a
// newer Hyperclay Desktop. Bugs that fail it: a write that clobbers it, or an Open that
// forgets to say why it refuses.
func TestUnreadableStoreRefusesWrites(t *testing.T) {
	dir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(dir, "services"), 0o700); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "services", "grants.json")
	later := []byte(`{"version":9,"minReader":9,"grants":[]}`)
	if err := os.WriteFile(path, later, 0o600); err != nil {
		t.Fatal(err)
	}
	s := Open(dir)
	if s.Err() == nil {
		t.Fatal("Open read a file written for a newer Hyperclay Desktop")
	}
	if err := s.Put(Row{ServiceID: "svc1", ServiceName: "local-search", CallerOrigin: "app:a", CallerLabel: "a", Answer: AnswerAllow, At: at("x")}); err == nil {
		t.Fatal("Put wrote over a file it could not read")
	}
	if data, err := os.ReadFile(path); err != nil || !slices.Equal(data, later) {
		t.Fatalf("the file = %s, %v; want it as it was", data, err)
	}
}
