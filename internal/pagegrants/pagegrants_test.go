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

// TestNoteRunMarksOutsideEditsAndNoticesNewProgramsOnce tells Hyperclay Desktop's own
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
		{"node", "c2", true, false, "Hyperclay Desktop wrote the change"},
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

// TestRebindFollowsHTMLClaysOwnRename keeps the answer with a page Hyperclay Desktop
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
	if _, err := s.Rebind(filepath.Join(site, "a.html"), filepath.Join(site, "renamed.html")); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Rebind(filepath.Join(site, "tools"), filepath.Join(site, "kit")); err != nil {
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

// TestRebindMovesEveryAnswerOfAPageAndAFolder moves the answers about one
// command with the page, and a folder's answer with the folder. Bug: only the
// any-command answer following a rename, so an allowed tool asks again, or two
// answers of one page landing on one id.
func TestRebindMovesEveryAnswerOfAPageAndAFolder(t *testing.T) {
	dir := t.TempDir()
	s := Open(dir)
	site := filepath.Join(dir, "site")
	page, moved := filepath.Join(site, "a.html"), filepath.Join(site, "b.html")
	search, build := []string{filepath.Join(dir, "bin", "search"), "todo"}, []string{filepath.Join(dir, "bin", "build")}
	for _, r := range []Row{
		{Path: page, Answer: AnswerNever},
		{Path: page, Answer: AnswerAllowCommand, Command: search, Dir: site},
		{Path: page, Answer: AnswerNeverCommand, Command: build, Dir: dir},
		{Path: moved, Answer: AnswerAllowCommand, Command: build, Dir: dir},
		{Path: site, Answer: AnswerAllowCommand, Command: search, Dir: site, Folder: true, Tree: true},
	} {
		if err := s.Put(r); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := s.Rebind(page, moved); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Rebind(site, filepath.Join(dir, "kit")); err != nil {
		t.Fatal(err)
	}
	s = Open(dir)
	kit := filepath.Join(dir, "kit")
	page = filepath.Join(kit, "b.html")
	want := map[string]string{
		IDFor(page):                     AnswerNever,
		IDForCommand(page, search, kit): AnswerAllowCommand,
		IDForCommand(page, build, dir):  AnswerNeverCommand,
		IDForCommand(kit, search, kit):  AnswerAllowCommand,
	}
	if n := len(s.Rows()); n != len(want) {
		t.Fatalf("%d rows after the renames, want %d: %+v", n, len(want), s.Rows())
	}
	for id, answer := range want {
		if got, ok := s.ByID(id); !ok || got.Answer != answer {
			t.Fatalf("row %s after the renames is %+v, want %s: %+v", id, got, answer, s.Rows())
		}
	}
}

// TestAnAllowForOneCommandIsNeverReadAsAnyCommand refuses a row that carries a
// command under the any-command answer, and one whose id is not its own. Bug:
// reading either as any command, which hands the page the whole computer.
func TestAnAllowForOneCommandIsNeverReadAsAnyCommand(t *testing.T) {
	dir := t.TempDir()
	page := filepath.Join(dir, "a.html")
	tool := filepath.Join(dir, "bin", "search")
	line, _ := json.Marshal([]string{tool})
	in := `,"dir":` + quoted(dir)
	rows := []string{
		`{"id":"` + IDForCommand(page, []string{tool}, dir) + `","path":` + quoted(page) + `,"answer":"allow","command":` + string(line) + in + `}`,
		`{"id":"` + IDForCommand(page, []string{tool}, "") + `","path":` + quoted(page) + `,"answer":"allow-command","command":` + string(line) + `}`,
		`{"id":"` + IDFor(page) + `","path":` + quoted(page) + `,"answer":"allow-command","command":` + string(line) + in + `}`,
		`{"id":"` + IDFor(page) + `","path":` + quoted(page) + `,"answer":"allow-command"}`,
	}
	path := filepath.Join(dir, "pages", "grants.json")
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(`{"version":1,"minReader":1,"pages":[`+strings.Join(rows, ",")+`]}`), 0o600); err != nil {
		t.Fatal(err)
	}
	s := Open(dir)
	if err := s.Err(); err != nil {
		t.Fatal(err)
	}
	for _, command := range [][]string{nil, {tool}} {
		if row, ok := s.Decide(Query{Path: page, Command: command, Dir: dir, Folders: true}); ok {
			t.Fatalf("a malformed row answered %v: %+v", command, row)
		}
	}
}

func quoted(s string) string {
	b, _ := json.Marshal(s)
	return string(b)
}

// TestDecide is the precedence of the answers one run can meet. Each case names
// the bug that fails it.
func TestDecide(t *testing.T) {
	root := filepath.Join(t.TempDir(), "site")
	sub := filepath.Join(root, "sub")
	page, deep := filepath.Join(root, "a.html"), filepath.Join(sub, "b.html")
	search := []string{filepath.Join(root, "bin", "search"), "todo"}
	other := []string{search[0], "done"}
	folder := func(path, answer string, tree bool) Row {
		return Row{Path: path, Answer: answer, Command: search, Dir: root, Folder: true, Tree: tree}
	}
	file := func(answer string, command []string) Row {
		r := Row{Path: page, Answer: answer, Command: command}
		if command != nil {
			r.Dir = root
		}
		return r
	}
	for _, c := range []struct {
		name, bug string
		rows      []Row
		q         Query
		want      string
	}{
		{"exact command", "an allowed command asking again", []Row{file(AnswerAllowCommand, search)}, Query{Path: page, Command: search}, AnswerAllowCommand},
		{"other arguments", "matching on the program alone", []Row{file(AnswerAllowCommand, search)}, Query{Path: page, Command: other}, ""},
		{"no exact command", "a run with its own env passing as the allowed command", []Row{file(AnswerAllowCommand, search)}, Query{Path: page}, ""},
		{"never, with its own env", "a page adding an environment variable to get past Never", []Row{file(AnswerAllow, nil), file(AnswerNeverCommand, search)}, Query{Path: page, Command: search, AnyOnly: true}, AnswerNeverCommand},
		{"allowed, with its own env", "a run with its own env passing as the allowed command", []Row{file(AnswerAllowCommand, search)}, Query{Path: page, Command: search, AnyOnly: true}, ""},
		{"started in another folder", "a folder's `make` running another folder's Makefile", []Row{folder(root, AnswerAllowCommand, true)}, Query{Path: deep, Command: search, Dir: sub, Anchor: root}, ""},
		{"any command", "the older answer no longer counting", []Row{file(AnswerAllow, nil)}, Query{Path: page, Command: search}, AnswerAllow},
		{"never beats the folder", "a folder's Allow overriding the file's Never", []Row{folder(root, AnswerAllowCommand, true), file(AnswerNeverCommand, search)}, Query{Path: page, Command: search, Folders: true}, AnswerNeverCommand},
		{"never for any command beats the folder", "Never reaching only the exact command", []Row{folder(root, AnswerAllowCommand, true), file(AnswerNever, nil)}, Query{Path: page, Command: search, Folders: true}, AnswerNever},
		{"never beats allow in one place", "the order rows were stored in deciding", []Row{file(AnswerAllow, nil), file(AnswerNeverCommand, search)}, Query{Path: page, Command: search}, AnswerNeverCommand},
		{"direct folder", "a folder answer not reaching its own files", []Row{folder(root, AnswerAllowCommand, false)}, Query{Path: page, Command: search, Folders: true}, AnswerAllowCommand},
		{"direct folder stops there", "a direct answer reaching a subfolder", []Row{folder(root, AnswerAllowCommand, false)}, Query{Path: deep, Command: search, Folders: true}, ""},
		{"whole tree", "a tree answer stopping at its own files", []Row{folder(root, AnswerAllowCommand, true)}, Query{Path: deep, Command: search, Folders: true}, AnswerAllowCommand},
		{"file from elsewhere", "a downloaded file using the folder's answer", []Row{folder(root, AnswerAllowCommand, true)}, Query{Path: page, Command: search}, ""},
		{"trusted folder", "the trusted folder's answer not covering a page deep in it", []Row{folder(root, AnswerAllowCommand, true)}, Query{Path: deep, Command: search, Anchor: root}, AnswerAllowCommand},
		{"trusted folder, any command", "the older whole-folder answer no longer counting", []Row{{Path: root, Answer: AnswerAllow}}, Query{Path: deep, Command: search, Anchor: root}, AnswerAllow},
		{"trusted folder, one file's allow", "one page's Allow counting where every page can act as it", []Row{file(AnswerAllowCommand, search), file(AnswerAllow, nil)}, Query{Path: page, Command: search, Anchor: root}, ""},
		{"trusted folder, narrower allow", "a subfolder's Allow counting at the shared address", []Row{folder(sub, AnswerAllowCommand, true)}, Query{Path: deep, Command: search, Anchor: root}, ""},
		{"trusted folder, one file's never", "the folder's Allow overriding the file's Never", []Row{{Path: root, Answer: AnswerAllow}, file(AnswerNever, nil)}, Query{Path: page, Command: search, Anchor: root}, AnswerNever},
		{"older folder answer outside a trusted folder", "a trusted folder's answer outliving the trust", []Row{{Path: root, Answer: AnswerAllow}}, Query{Path: page, Command: search, Folders: true}, ""},
	} {
		t.Run(c.name, func(t *testing.T) {
			s := Open(t.TempDir())
			for _, r := range c.rows {
				if err := s.Put(r); err != nil {
					t.Fatal(err)
				}
			}
			if c.q.Command != nil && c.q.Dir == "" {
				c.q.Dir = root
			}
			if got, _ := s.Decide(c.q); got.Answer != c.want {
				t.Fatalf("answered %q, want %q (bug: %s)", got.Answer, c.want, c.bug)
			}
		})
	}
}

// TestLetterCaseNamesTheSameFile asks for a page, its folder and a program in
// other letter case on a disk that ignores it. Bug that fails it: /A.HTML
// running the folder's command though a.html is set to Never.
func TestLetterCaseNamesTheSameFile(t *testing.T) {
	if runtime.GOOS != "darwin" && runtime.GOOS != "windows" {
		t.Skip("letter case names different files here")
	}
	root := filepath.Join(t.TempDir(), "site")
	page := filepath.Join(root, "a.html")
	search := []string{filepath.Join(root, "bin", "search"), "todo"}
	s := Open(t.TempDir())
	for _, r := range []Row{
		{Path: page, Answer: AnswerNeverCommand, Command: search, Dir: root},
		{Path: root, Answer: AnswerAllowCommand, Command: search, Dir: root, Folder: true, Tree: true},
	} {
		if err := s.Put(r); err != nil {
			t.Fatal(err)
		}
	}
	upper := []string{strings.ToUpper(search[0]), "todo"}
	q := Query{Path: filepath.Join(root, "A.HTML"), Command: upper, Dir: strings.ToUpper(root), Folders: true}
	if got, _ := s.Decide(q); got.Answer != AnswerNeverCommand {
		t.Fatalf("A.HTML is answered %q, want the Never of a.html", got.Answer)
	}
	if !s.MayRun(strings.ToUpper(filepath.Join(root, "b.html")), true) {
		t.Fatal("a page in the folder, in other letter case, is said to have no Allow")
	}
}

// TestRebindJoinsAnswersThatBecomeOne renames a page over another, and a folder
// so that two answers become one. Bug that fails it: an answer Settings no
// longer lists still counting, or an Allow coming back over a Never.
func TestRebindJoinsAnswersThatBecomeOne(t *testing.T) {
	dir := t.TempDir()
	s := Open(dir)
	site, kit := filepath.Join(dir, "site"), filepath.Join(dir, "kit")
	page, over := filepath.Join(site, "a.html"), filepath.Join(site, "b.html")
	build := []string{filepath.Join(dir, "bin", "build")}
	put := func(r Row) {
		t.Helper()
		if err := s.Put(r); err != nil {
			t.Fatal(err)
		}
	}
	put(Row{Path: page, Answer: AnswerAllowCommand, Command: build, Dir: site})
	put(Row{Path: over, Answer: AnswerAllow})
	ids, err := s.Rebind(page, over)
	if err != nil {
		t.Fatal(err)
	}
	if id, ok := ids[IDFor(over)]; !ok || id != "" {
		t.Fatalf("the replaced page's answer is mapped to %q (%v), want it named as gone", id, ok)
	}
	put(Row{Path: over, Answer: AnswerNeverCommand, Command: build, Dir: kit})
	if _, err := s.Rebind(site, kit); err != nil {
		t.Fatal(err)
	}
	if rows := s.Rows(); len(rows) != 1 || rows[0].Answer != AnswerNeverCommand {
		t.Fatalf("answers after the folder's rename: %+v, want the one Never", rows)
	}
}
