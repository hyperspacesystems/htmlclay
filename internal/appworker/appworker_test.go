package appworker

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// fixture is a picked folder with a dot folder, an in-folder link to it, a
// link that leaves, and HTML Clay's config folder inside (the person picked
// their home folder).
func fixture(t *testing.T) (root, config string) {
	t.Helper()
	base, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	root = filepath.Join(base, "home")
	config = filepath.Join(root, "Library", "Application Support", "htmlclay")
	for _, d := range []string{"notes", ".git", "Library/Application Support/htmlclay/apps"} {
		os.MkdirAll(filepath.Join(root, d), 0o755)
	}
	os.WriteFile(filepath.Join(root, "notes", "a.txt"), []byte("hi"), 0o644)
	os.WriteFile(filepath.Join(root, ".hidden"), []byte("x"), 0o644)
	os.WriteFile(filepath.Join(root, ".git", "config"), []byte("cfg"), 0o644)
	os.WriteFile(filepath.Join(config, "apps", "grants.json"), []byte("{}"), 0o600)
	os.WriteFile(filepath.Join(base, "outside.txt"), []byte("out"), 0o644)
	os.Symlink(".git", filepath.Join(root, "git-link"))
	os.Symlink("../outside.txt", filepath.Join(root, "escape.txt"))
	return root, config
}

func runOps(t *testing.T, ops ...Op) []Result {
	t.Helper()
	var in bytes.Buffer
	for _, op := range ops {
		line, _ := json.Marshal(op)
		in.Write(append(line, '\n'))
	}
	var out bytes.Buffer
	if code := Run(&in, &out); code != 0 {
		t.Fatalf("Run = %d", code)
	}
	var results []Result
	for _, line := range strings.Split(strings.TrimSpace(out.String()), "\n") {
		var r Result
		if err := json.Unmarshal([]byte(line), &r); err != nil {
			t.Fatalf("bad result line %q", line)
		}
		results = append(results, r)
	}
	if len(results) != len(ops) {
		t.Fatalf("%d results for %d ops", len(results), len(ops))
	}
	return results
}

func fsOp(id, call, root, config, path string, data []byte) Op {
	return Op{ID: id, Op: "fs", FS: &FSOp{Call: call, Root: root, Path: path, Data: data, Deny: config}}
}

func TestWorkerReadsAndWritesInsideThePickedFolder(t *testing.T) {
	root, config := fixture(t)
	r := runOps(t,
		fsOp("1", "write", root, config, "notes/b.txt", []byte("new")),
		fsOp("2", "read", root, config, "notes/b.txt", nil),
		fsOp("3", "list", root, config, "", nil),
		fsOp("4", "stat", root, config, "notes/missing.txt", nil),
		fsOp("5", "mkdir", root, config, "drafts/2026", nil),
	)
	for _, x := range r {
		if x.Code != "" {
			t.Fatalf("op %s answered %q", x.ID, x.Code)
		}
	}
	var got []byte
	json.Unmarshal(r[1].Value, &got)
	if string(got) != "new" {
		t.Fatalf("read back %q", got)
	}
	var entries []Entry
	json.Unmarshal(r[2].Value, &entries)
	for _, e := range entries {
		if strings.HasPrefix(e.Name, ".") || e.Name == "git-link" || e.Name == "escape.txt" {
			t.Fatalf("list showed %q, a dot name or a link", e.Name)
		}
	}
	if string(r[3].Value) != "null" {
		t.Fatalf("stat of a missing file = %s, want null", r[3].Value)
	}
	if info, err := os.Stat(filepath.Join(root, "drafts", "2026")); err != nil || !info.IsDir() {
		t.Fatal("mkdir did not make the folders")
	}
	leftovers, _ := filepath.Glob(filepath.Join(root, "notes", ".clay-*"))
	if len(leftovers) != 0 {
		t.Fatalf("write left %v behind", leftovers)
	}
}

// The worker is the last check before the disk: everything here must be
// refused even if the host let it through.
func TestWorkerRefusesWhatNoGrantCanAllow(t *testing.T) {
	root, config := fixture(t)
	cases := []struct {
		name string
		op   Op
		want string
	}{
		{"dot folder", fsOp("1", "read", root, config, ".git/config", nil), CodeDenied},
		{"link to a dot folder inside", fsOp("2", "read", root, config, "git-link/config", nil), CodeDenied},
		{"link that leaves", fsOp("3", "read", root, config, "escape.txt", nil), CodeDenied},
		{"dot dot", fsOp("4", "read", root, config, "../outside.txt", nil), CodeDenied},
		{"absolute", fsOp("5", "read", root, config, "/etc/hosts", nil), CodeDenied},
		{"config folder", fsOp("6", "read", root, config, "Library/Application Support/htmlclay/apps/grants.json", nil), CodeDenied},
		{"config folder as the root", fsOp("8", "list", config, config, "", nil), CodeDenied},
		{"a folder inside the config folder as the root", fsOp("9", "list", filepath.Join(config, "apps"), config, "", nil), CodeDenied},
		{"no deny folder", fsOp("10", "read", root, "", "notes/a.txt", nil), CodeInvalid},
		{"relative root", fsOp("11", "read", "home", config, "notes/a.txt", nil), CodeInvalid},
		{"write to the root itself", fsOp("12", "write", root, config, "", []byte("x")), CodeInvalid},
		{"a command in milestone 3", Op{ID: "13", Op: "exec", Exec: &ExecOp{Argv: []string{"/bin/echo"}}}, CodeUnavailable},
		{"remove with no Trash", fsOp("14", "remove", root, config, "notes/a.txt", nil), CodeUnavailable},
	}
	// On a disk that ignores case, as a Mac's does, another spelling names the
	// same folder. A case-sensitive disk (the Linux test box) has no such path.
	if _, err := os.Stat(strings.ToUpper(root)); err == nil {
		cases = append(cases, struct {
			name string
			op   Op
			want string
		}{"config folder in another case", fsOp("7", "write", root, config, "library/application support/HTMLCLAY/apps/grants.json", []byte("{}")), CodeDenied})
	}
	var ops []Op
	for _, c := range cases {
		ops = append(ops, c.op)
	}
	results := runOps(t, ops...)
	for i, c := range cases {
		if results[i].Code != c.want {
			t.Errorf("%s: code %q, want %q", c.name, results[i].Code, c.want)
		}
	}
	if data, _ := os.ReadFile(filepath.Join(config, "apps", "grants.json")); string(data) != "{}" {
		t.Fatal("the grants file changed")
	}
	if _, err := os.Stat(filepath.Join(root, "notes", "a.txt")); err != nil {
		t.Fatal("remove deleted the file with no Trash")
	}
}

func TestWorkerRefusesAReusedOpID(t *testing.T) {
	root, config := fixture(t)
	r := runOps(t,
		fsOp("same", "stat", root, config, "notes/a.txt", nil),
		fsOp("same", "write", root, config, "notes/a.txt", []byte("replayed")),
	)
	if r[0].Code != "" || r[1].Code != CodeInvalid {
		t.Fatalf("codes %q, %q; want a replayed id refused", r[0].Code, r[1].Code)
	}
	if data, _ := os.ReadFile(filepath.Join(root, "notes", "a.txt")); string(data) != "hi" {
		t.Fatal("a replayed op wrote")
	}
}

func TestWorkerRemoveGoesToTheTrash(t *testing.T) {
	root, config := fixture(t)
	var trashed []string
	Trash = func(p string) error { trashed = append(trashed, p); return nil }
	t.Cleanup(func() { Trash = nil })
	r := runOps(t,
		fsOp("1", "remove", root, config, "notes/a.txt", nil),
		fsOp("2", "remove", root, config, "git-link", nil),
	)
	if r[0].Code != "" || len(trashed) != 1 || trashed[0] != filepath.Join(root, "notes", "a.txt") {
		t.Fatalf("remove = %q, trashed %v", r[0].Code, trashed)
	}
	if r[1].Code != CodeDenied {
		t.Fatalf("removing a link answered %q", r[1].Code)
	}
}

func TestWorkerStopsOnALineOverTheLimit(t *testing.T) {
	in := strings.NewReader(`{"id":"1","op":"fs","fs":{"data":"` + strings.Repeat("A", MaxLine) + `"}}` + "\n")
	var out bytes.Buffer
	if code := Run(in, &out); code != 1 || out.Len() != 0 {
		t.Fatalf("Run = %d with %d bytes out; want 1 and nothing", code, out.Len())
	}
}
