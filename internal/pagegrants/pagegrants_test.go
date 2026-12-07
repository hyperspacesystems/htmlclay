package pagegrants

import (
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

// TestAnswersSurviveAReopenAndKeepUnknownKeys keeps a later version's keys.
// Bug: the store dropping what a later version wrote.
func TestAnswersSurviveAReopenAndKeepUnknownKeys(t *testing.T) {
	dir := t.TempDir()
	s := Open(dir)
	if err := s.Err(); err != nil {
		t.Fatalf("Open: %v", err)
	}
	allow := Row{Path: filepath.Join(dir, "site", "a.html"), Name: "a.html", Answer: AnswerAllow, Owner: "yours", At: "2026-01-01T00:00:00Z", Mark: "m1", Typed: true}
	never := Row{Path: filepath.Join(dir, "site", "b.html"), Name: "b.html", Answer: AnswerNever, Owner: "elsewhere", At: "2026-01-02T00:00:00Z"}
	for _, r := range []Row{allow, never} {
		if err := s.Put(r); err != nil {
			t.Fatalf("Put: %v", err)
		}
	}
	path := filepath.Join(dir, "pages", "grants.json")
	if runtime.GOOS != "windows" {
		if fi, err := os.Stat(path); err != nil || fi.Mode().Perm() != 0o600 {
			t.Fatalf("grants.json mode is %v (%v), want 0600", fi.Mode(), err)
		}
	}
	s = Open(dir)
	for _, want := range []Row{allow, never} {
		got, ok := s.Get(want.Path)
		if !ok {
			t.Fatalf("no row for %s after a reopen", want.Path)
		}
		if got.ID != IDFor(want.Path) || got.Path != want.Path || got.Name != want.Name || got.Answer != want.Answer ||
			got.Owner != want.Owner || got.At != want.At || got.Mark != want.Mark || got.Typed != want.Typed {
			t.Fatalf("row for %s came back as %+v, want %+v", want.Path, got, want)
		}
	}

	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var raw map[string]any
	if err := json.Unmarshal(data, &raw); err != nil {
		t.Fatal(err)
	}
	raw["keptTop"] = "top"
	pages := raw["pages"].([]any)
	pages[0].(map[string]any)["keptRow"] = "row"
	later := filepath.Join(dir, "site", "later.html")
	raw["pages"] = append(pages, map[string]any{"id": IDFor(later), "path": later, "answer": "laterAnswer"})
	data, err = json.Marshal(raw)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, data, 0o600); err != nil {
		t.Fatal(err)
	}

	s = Open(dir)
	if err := s.Err(); err != nil {
		t.Fatalf("Open after a hand edit: %v", err)
	}
	if err := s.Put(Row{Path: filepath.Join(dir, "site", "c.html"), Name: "c.html", Answer: AnswerAllow, At: "2026-01-03T00:00:00Z"}); err != nil {
		t.Fatalf("Put: %v", err)
	}
	out, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	for _, key := range []string{`"keptTop"`, `"keptRow"`, `"laterAnswer"`} {
		if !strings.Contains(string(out), key) {
			t.Fatalf("the file lost %s: %s", key, out)
		}
	}
}

// TestAFileItCannotReadIsNeverOverwritten refuses rather than clobbering.
// Bug: writing over a newer file.
func TestAFileItCannotReadIsNeverOverwritten(t *testing.T) {
	for name, body := range map[string]string{
		"newer": `{"version":2,"minReader":2,"pages":[]}`,
		"bad":   `not json`,
	} {
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			path := filepath.Join(dir, "pages", "grants.json")
			if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
				t.Fatal(err)
			}
			s := Open(dir)
			if s.Err() == nil {
				t.Fatal("Open read a file it should refuse")
			}
			if err := s.Put(Row{Path: filepath.Join(dir, "a.html"), Name: "a.html", Answer: AnswerAllow, At: "x"}); err == nil {
				t.Fatal("Put wrote over a file it should refuse")
			}
			after, err := os.ReadFile(path)
			if err != nil {
				t.Fatal(err)
			}
			if string(after) != body {
				t.Fatalf("the file changed: %q, want %q", after, body)
			}
		})
	}
}

// TestNoteRunMarksOutsideEditsAndNoticesNewProgramsOnce tells HTML Clay's own
// writes from outside ones, and notices each new program once.
// Bug: an own write counted as an outside edit, or the notice repeating.
func TestNoteRunMarksOutsideEditsAndNoticesNewProgramsOnce(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "a.html")
	s := Open(dir)
	if err := s.Put(Row{Path: p, Name: "a.html", Answer: AnswerAllow, At: "x"}); err != nil {
		t.Fatal(err)
	}
	cases := []struct {
		program, code string
		ownWrite      bool
		want          bool
		why           string
	}{
		{"npm", "c1", false, false, "first sight of the code"},
		{"node", "c2", true, false, "HTML Clay wrote the change"},
		{"git", "c3", false, true, "outside edit, new program"},
		{"git", "c3", false, false, "ran before"},
		{"make", "c3", false, true, "still edited, new program"},
	}
	for _, c := range cases {
		got, err := s.NoteRun(p, c.program, c.code, c.ownWrite)
		if err != nil {
			t.Fatalf("NoteRun(%s): %v", c.program, err)
		}
		if got != c.want {
			t.Fatalf("NoteRun(%s, %s, ownWrite=%v) = %v, want %v (%s)", c.program, c.code, c.ownWrite, got, c.want, c.why)
		}
	}
	before, err := os.ReadFile(filepath.Join(dir, "pages", "grants.json"))
	if err != nil {
		t.Fatal(err)
	}
	missing := filepath.Join(dir, "none.html")
	if notice, err := s.NoteRun(missing, "npm", "c1", false); notice || err != nil {
		t.Fatalf("NoteRun for a page with no row = %v, %v, want false, nil", notice, err)
	}
	after, err := os.ReadFile(filepath.Join(dir, "pages", "grants.json"))
	if err != nil {
		t.Fatal(err)
	}
	if string(before) != string(after) {
		t.Fatal("NoteRun for a page with no row wrote the file")
	}
}

// TestDeleteRemovesOnlyThatPage leaves other pages alone.
func TestDeleteRemovesOnlyThatPage(t *testing.T) {
	dir := t.TempDir()
	a, b := filepath.Join(dir, "a.html"), filepath.Join(dir, "b.html")
	s := Open(dir)
	for _, p := range []string{a, b} {
		if err := s.Put(Row{Path: p, Name: filepath.Base(p), Answer: AnswerAllow, At: "x"}); err != nil {
			t.Fatal(err)
		}
	}
	gone, ok, err := s.Delete(IDFor(a))
	if err != nil || !ok || gone.Path != a {
		t.Fatalf("Delete(a) = %+v, %v, %v", gone, ok, err)
	}
	if _, ok := s.Get(a); ok {
		t.Fatal("a's row survived Delete")
	}
	if _, ok := s.Get(b); !ok {
		t.Fatal("b's row went with a's")
	}
	if _, ok, err := s.Delete(IDFor(a)); ok || err != nil {
		t.Fatalf("a second Delete of a's id = %v, %v, want false, nil", ok, err)
	}
}

// TestRebindFollowsHTMLClaysOwnRename keeps the answer with a page HTML Clay
// renames, and with the pages of a folder it renames. Bug: a renamed page
// asking again while Settings lists a file that is gone.
func TestRebindFollowsHTMLClaysOwnRename(t *testing.T) {
	dir := t.TempDir()
	s := Open(dir)
	site := filepath.Join(dir, "site")
	for _, name := range []string{"a.html", filepath.Join("tools", "b.html"), "toolsx.html"} {
		if err := s.Put(Row{Path: filepath.Join(site, name), Name: filepath.Base(name), Answer: AnswerAllow}); err != nil {
			t.Fatal(err)
		}
	}
	if err := s.Rebind(filepath.Join(site, "a.html"), filepath.Join(site, "renamed.html")); err != nil {
		t.Fatal(err)
	}
	if err := s.Rebind(filepath.Join(site, "tools"), filepath.Join(site, "kit")); err != nil {
		t.Fatal(err)
	}
	s = Open(dir)
	for _, want := range []string{"renamed.html", filepath.Join("kit", "b.html"), "toolsx.html"} {
		got, ok := s.Get(filepath.Join(site, want))
		if !ok || got.ID != IDFor(got.Path) || got.Name != filepath.Base(want) {
			t.Fatalf("no row for %s after the renames: %+v", want, s.Rows())
		}
	}
	if n := len(s.Rows()); n != 3 {
		t.Fatalf("%d rows after the renames, want 3: %+v", n, s.Rows())
	}
}
