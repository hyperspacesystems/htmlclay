package appworker

import (
	"bufio"
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/panphora/htmlclay/internal/procsweep"
)

// fixture is a picked folder with a dot folder, an in-folder link to it, a
// link that leaves, and Hyperclay Desktop's config folder inside (the person picked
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
	raw := runOpsRaw(t, ops...)
	results := make([]Result, 0, len(ops))
	used := make([]bool, len(raw))
	for _, op := range ops {
		for i, r := range raw {
			if !used[i] && r.ID == op.ID {
				used[i] = true
				results = append(results, r)
				break
			}
		}
	}
	return results
}

// runOpsRaw is runOps with the results in the order the worker wrote them.
func runOpsRaw(t *testing.T, ops ...Op) []Result {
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
		{"a command with no folder", Op{ID: "13", Op: "exec", Exec: &ExecOp{Argv: []string{"/bin/echo"}}}, CodeInvalid},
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

// stand runs a worker over pipes, so a test can send one op, read what it
// answers, and send the next.
type stand struct {
	t    *testing.T
	in   *io.PipeWriter
	out  chan Result
	exit chan int
	code *int
	m    string
}

// newStand starts a worker. m is the test marker the commands it starts carry,
// so a sweep on this shared Mac can tell them from anyone else's processes.
func newStand(t *testing.T) *stand {
	t.Helper()
	m := fmt.Sprintf("%d-%d", os.Getpid(), time.Now().UnixNano())
	t.Setenv(procsweep.TestMarkerEnv, m)
	inR, inW := io.Pipe()
	outR, outW := io.Pipe()
	s := &stand{t: t, in: inW, out: make(chan Result, 64), exit: make(chan int, 1), m: m}
	go func() { s.exit <- Run(inR, outW); outW.Close() }()
	go func() {
		r := bufio.NewReader(outR)
		for {
			line, err := r.ReadString('\n')
			if err != nil {
				close(s.out)
				return
			}
			var res Result
			if json.Unmarshal([]byte(line), &res) == nil {
				s.out <- res
			}
		}
	}()
	t.Cleanup(func() {
		inW.Close()
		s.awaitExit()
		// Every command the test started must be gone.
		out, _ := exec.Command("/usr/bin/pgrep", "-f", s.m).Output()
		for _, pid := range strings.Fields(string(out)) {
			if n, err := strconv.Atoi(pid); err == nil {
				testKillProcess(n)
			}
		}
		if pids := strings.TrimSpace(string(out)); pids != "" {
			t.Errorf("left running after the test: %s", pids)
		}
		if got := procsweep.Refused(); got != 0 {
			t.Errorf("a sweep left %d processes alone", got)
		}
	})
	return s
}

func (s *stand) awaitExit() int {
	s.t.Helper()
	if s.code != nil {
		return *s.code
	}
	select {
	case code := <-s.exit:
		s.code = &code
		return code
	case <-time.After(10 * time.Second):
		s.t.Fatal("the worker did not stop")
		return -1
	}
}

func (s *stand) send(op Op) {
	s.t.Helper()
	line, _ := json.Marshal(op)
	if _, err := s.in.Write(append(line, '\n')); err != nil {
		s.t.Fatalf("sending %s: %v", op.Op, err)
	}
}

func (s *stand) next() Result {
	s.t.Helper()
	select {
	case res, ok := <-s.out:
		if !ok {
			s.t.Fatal("the worker stopped answering")
		}
		return res
	case <-time.After(15 * time.Second):
		s.t.Fatal("the worker did not answer")
		return Result{}
	}
}

// done reads results until one is done, collecting the stream chunks.
func (s *stand) done(id string) (Result, string) {
	s.t.Helper()
	var last Result
	_, joined := s.chunks(id, &last)
	return last, joined
}

// chunks reads results until id's Done, and returns the stream chunks as the
// page got them. It fails on a chunk that ends inside a UTF-8 character.
func (s *stand) chunks(id string, done *Result) ([]string, string) {
	s.t.Helper()
	var chunks []string
	for {
		res := s.next()
		if res.ID != id {
			s.t.Fatalf("result for %q, want %q", res.ID, id)
		}
		if res.Stream != "" {
			if !utf8.Valid(res.Chunk) {
				s.t.Fatalf("a chunk ended inside a character: %q", res.Chunk)
			}
			chunks = append(chunks, string(res.Chunk))
			continue
		}
		if res.Done {
			*done = res
			return chunks, strings.Join(chunks, "")
		}
	}
}

func (s *stand) value(res Result) ExecValue {
	s.t.Helper()
	var v ExecValue
	if err := json.Unmarshal(res.Value, &v); err != nil {
		s.t.Fatalf("value %q: %v", res.Value, err)
	}
	return v
}

// sleepArgs runs a long sleep whose command line carries the test marker: macOS
// sleep rejects a duration with letters in it, so the marker rides in argv[0].
// sleepArgs is a long sleep whose command line carries the marker. bash, not
// sh: Linux's sh (dash) has no exec -a, so the sleep would fail at once.
func (s *stand) sleepArgs() []string {
	return []string{"/bin/bash", "-c", "exec -a sleep-" + s.m + " /bin/sleep 300"}
}

func (s *stand) sleepOp(id string) *ExecOp {
	return &ExecOp{Argv: s.sleepArgs(), Dir: os.TempDir(), Env: []string{"PATH=/bin:/usr/bin"}}
}

// TestExecRunsWithExactlyTheGivenEnvironment: a command gets the environment
// the host built and nothing of the worker's. Bug that fails it: passing
// e.Env straight to exec.Cmd, so an empty list gives the command the worker's
// own PATH and HOME.
func TestExecRunsWithExactlyTheGivenEnvironment(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("uses /usr/bin/env; Windows environment isolation is tested in appworker_windows_test.go")
	}
	s := newStand(t)
	dir := t.TempDir()
	for _, c := range []struct {
		id   string
		env  []string
		want string
	}{
		{"a", []string{"A=1"}, "A=1\n"},
		{"b", nil, ""},
	} {
		s.send(Op{ID: c.id, Op: "exec", Exec: &ExecOp{Argv: []string{"/usr/bin/env"}, Dir: dir, Env: c.env}})
		res, _ := s.done(c.id)
		if res.End != "exited" || res.Exit == nil || *res.Exit != 0 {
			t.Fatalf("env %v: %+v", c.env, res)
		}
		if got := string(s.value(res).Stdout); got != c.want {
			t.Fatalf("env %v: stdout %q, want %q", c.env, got, c.want)
		}
	}
}

// TestExecFindsTheCommandOnTheGivenPATH: the command the person approved is the
// one found on their own PATH, and a missing one is not_found. Bug that fails
// it: exec.Command for the path, which searches the worker's own PATH.
func TestExecFindsTheCommandOnTheGivenPATH(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("uses #!/bin/sh scripts; Windows PATH and PATHEXT are tested in appworker_windows_test.go")
	}
	s := newStand(t)
	dir := t.TempDir()
	bin := filepath.Join(dir, "bin")
	os.MkdirAll(bin, 0o755)
	os.WriteFile(filepath.Join(bin, "env"), []byte("#!/bin/sh\necho fake\n"), 0o755)
	s.send(Op{ID: "a", Op: "exec", Exec: &ExecOp{Argv: []string{"env"}, Dir: dir, Env: []string{"PATH=" + bin}}})
	if res, _ := s.done("a"); string(s.value(res).Stdout) != "fake\n" {
		t.Fatalf("stdout %q, want the script on PATH", s.value(res).Stdout)
	}
	s.send(Op{ID: "b", Op: "exec", Exec: &ExecOp{Argv: []string{"env"}, Dir: dir, Env: []string{"PATH=/nonexistent"}}})
	if res, _ := s.done("b"); res.Code != CodeNotFound {
		t.Fatalf("code %q, want %q", res.Code, CodeNotFound)
	}
	os.WriteFile(filepath.Join(dir, "run.sh"), []byte("#!/bin/sh\necho here\n"), 0o755)
	s.send(Op{ID: "c", Op: "exec", Exec: &ExecOp{Argv: []string{"./run.sh"}, Dir: dir, Env: []string{"PATH=/usr/bin:/bin"}}})
	if res, _ := s.done("c"); string(s.value(res).Stdout) != "here\n" {
		t.Fatalf("stdout %q, want the relative script to run", s.value(res).Stdout)
	}
}

// TestExecStreamsWholeCharacters: a UTF-8 character split across two writes
// reaches the page whole, in no chunk that ends inside it. Bug that fails it:
// wholeRunes returning the whole buffer every time.
func TestExecStreamsWholeCharacters(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("uses /bin/sh printf; wholeRunes is pure Go tested on Unix")
	}
	s := newStand(t)
	s.send(Op{ID: "a", Op: "exec", Exec: &ExecOp{
		Argv: []string{"/bin/sh", "-c", `printf '\342\202'; sleep 0.2; printf '\254\n'`},
		Dir:  os.TempDir(), Env: []string{"PATH=/usr/bin:/bin"}, Stream: true}})
	var done Result
	_, chunks := s.chunks("a", &done)
	res := done
	if chunks != "€\n" {
		t.Fatalf("chunks joined to %q, want the euro sign and a newline", chunks)
	}
	if got := string(s.value(res).Stdout); got != "€\n" {
		t.Fatalf("stdout %q", got)
	}
}

// TestKillStopsTheCommandAndItsEscapedChild: a kill stops the command's group
// and everything that left it. Bug that fails it: wait closing the sentinel
// pipe before it sweeps, so a child in its own group survives.
func TestKillStopsTheCommandAndItsEscapedChild(t *testing.T) {
	if runtime.GOOS != "darwin" {
		t.Skip("only macOS finds a child that left its group; Windows and Linux get their lookups in milestones 8a and 8b")
	}
	s := newStand(t)
	s.send(Op{ID: "a", Op: "exec", Exec: &ExecOp{
		Argv: []string{"/bin/bash", "-c", `set -m; /bin/bash -c 'exec -a sleep-` + s.m + ` /bin/sleep 300' & echo $!; wait`},
		Dir:  os.TempDir(), Env: []string{"PATH=/usr/bin:/bin"}, Stream: true}})
	var child int
	for {
		res := s.next()
		if res.Stream != "" {
			if child, _ = strconv.Atoi(strings.TrimSpace(string(res.Chunk))); child > 1 {
				break
			}
		}
	}
	s.send(Op{ID: "b", Op: "kill", Kill: &KillOp{Run: "a", End: "stopped"}})
	res, _ := s.done("a")
	if res.End != "stopped" || res.Exit != nil {
		t.Fatalf("the command ended %+v, want stopped with no exit code", res)
	}
	if done := s.next(); done.ID != "b" || !done.Done {
		t.Fatalf("the kill answered %+v", done)
	}
	deadline := time.Now().Add(2 * time.Second)
	for testProcessAlive(child) {
		if time.Now().After(deadline) {
			t.Fatalf("the escaped child %d survived the kill", child)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// TestTimeoutEndsWithTimeout: a command over its timeout ends with timeout and
// nothing of it is left. Bug that fails it: the timer only signalling the group
// without naming the end.
func TestTimeoutEndsWithTimeout(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("uses /bin/bash; Windows timeouts are tested in appworker_windows_test.go")
	}
	s := newStand(t)
	s.send(Op{ID: "a", Op: "exec", Exec: &ExecOp{Argv: s.sleepArgs(), Dir: os.TempDir(),
		Env: []string{"PATH=/usr/bin:/bin"}, TimeoutMs: 200}})
	if res, _ := s.done("a"); res.End != "timeout" {
		t.Fatalf("end %q, want timeout", res.End)
	}
}

// TestStopAllEndsEveryCommandWithItsEnd: a stop-all ends every command with the
// end it names and answers after their Dones, and the next exec still runs.
// Guards one page load's lifetime and the order ops are handled in. Bug that
// fails it: serve running stop-all on a goroutine, so the next exec starts
// before the sweep.
func TestStopAllEndsEveryCommandWithItsEnd(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("uses /bin/bash; Windows stop-all is tested in appworker_windows_test.go")
	}
	s := newStand(t)
	s.send(Op{ID: "a", Op: "exec", Exec: s.sleepOp("a")})
	s.send(Op{ID: "b", Op: "exec", Exec: s.sleepOp("b")})
	started := map[string]bool{}
	for len(started) < 2 {
		if res := s.next(); res.PID > 1 {
			started[res.ID] = true
		}
	}
	s.send(Op{ID: "s", Op: "stop-all", Kill: &KillOp{End: "reload"}})
	ends := map[string]string{}
	for {
		res := s.next()
		if res.ID == "s" {
			break
		}
		ends[res.ID] = res.End
	}
	if len(ends) != 2 || ends["a"] != "reload" || ends["b"] != "reload" {
		t.Fatalf("the commands ended %v, want both reload", ends)
	}
	s.send(Op{ID: "c", Op: "exec", Exec: &ExecOp{Argv: []string{"/bin/echo", "after"},
		Dir: os.TempDir(), Env: []string{"PATH=/usr/bin:/bin"}}})
	if res, _ := s.done("c"); string(s.value(res).Stdout) != "after\n" {
		t.Fatalf("the exec after the stop-all printed %q", s.value(res).Stdout)
	}
}

// TestInputEndStopsEverything: the window closing, the app quitting or the
// launcher dying stops the commands it started. Bug that fails it: serve
// returning on end of input without shutting down.
func TestInputEndStopsEverything(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Windows runs the worker in process (StartLocal), with no input stream to end")
	}
	s := newStand(t)
	s.send(Op{ID: "a", Op: "exec", Exec: s.sleepOp("a")})
	first := s.next()
	if first.PID <= 1 {
		t.Fatalf("the command's pid is %d", first.PID)
	}
	s.in.Close()
	if code := s.awaitExit(); code != 0 {
		t.Fatalf("Run = %d", code)
	}
	deadline := time.Now().Add(2 * time.Second)
	for testProcessAlive(first.PID) {
		if time.Now().After(deadline) {
			t.Fatalf("%d survived the end of input", first.PID)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// TestFullFileOpsFollowLinksButNeverReachTheConfigFolder: full access reaches
// any path the person can reach, and still refuses Hyperclay Desktop's own config
// folder even through a link. Bug that fails it: doFullFS checking the path it
// was given rather than the path with its links resolved.
func TestFullFileOpsFollowLinksButNeverReachTheConfigFolder(t *testing.T) {
	base, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	home := filepath.Join(base, "home")
	cfg := filepath.Join(home, "cfg")
	os.MkdirAll(cfg, 0o755)
	os.WriteFile(filepath.Join(cfg, "grants.json"), []byte("{}"), 0o600)
	os.WriteFile(filepath.Join(home, ".rc"), []byte("dot"), 0o644)
	os.Symlink(cfg, filepath.Join(home, "link"))
	sub := filepath.Join(cfg, "apps")
	os.MkdirAll(sub, 0o755)
	os.WriteFile(filepath.Join(sub, "grants.json"), []byte("{}"), 0o600)
	os.Symlink(sub, filepath.Join(home, "link-sub"))
	op := func(id, call, path string, data []byte) Op {
		return Op{ID: id, Op: "fs", FS: &FSOp{Call: call, Path: path, Deny: cfg, Full: true, Data: data}}
	}
	cases := []struct {
		name string
		op   Op
		want string
	}{
		{"a dot name", op("a", "read", filepath.Join(home, ".rc"), nil), ""},
		{"a link into the config folder", op("b", "read", filepath.Join(home, "link", "grants.json"), nil), CodeDenied},
		{"writing through that link", op("c", "write", filepath.Join(home, "link", "x"), []byte("x")), CodeDenied},
		{"a link to a folder inside the config folder", op("g", "read", filepath.Join(home, "link-sub", "grants.json"), nil), CodeDenied},
		{"trashing the folder that holds it", op("d", "remove", home, nil), CodeDenied},
		{"a new folder tree", op("e", "mkdir", filepath.Join(home, "a", "b", "c"), nil), ""},
		{"listing the home folder", op("f", "list", home, nil), ""},
	}
	old := Trash
	Trash = func(p string) error { return os.RemoveAll(p) }
	t.Cleanup(func() { Trash = old })
	for _, c := range cases {
		s := newStand(t)
		s.send(c.op)
		if res := s.next(); res.Code != c.want {
			t.Errorf("%s: code %q, want %q", c.name, res.Code, c.want)
		}
		s.in.Close()
		s.awaitExit()
	}
	if _, err := os.Stat(filepath.Join(home, "a", "b", "c")); err != nil {
		t.Fatal("mkdir made no folder tree")
	}
	if _, err := os.Stat(filepath.Join(home, "link", "x")); err == nil {
		t.Fatal("a write through the link reached the config folder")
	}
}

// TestFullFileOpsListDotNamesTrashLinksAndStatMissingFolders: full access
// lists dot names and links (a link with its target's kind, a broken one
// skipped), moves a link itself to the Trash and never what it points to, and
// answers null for a file whose folder does not exist yet. Bugs that fail it:
// full access reusing the picked folder list (no dot names, no links); remove
// resolving the link before trashing; stat turning a missing folder into
// io_error.
func TestFullFileOpsListDotNamesTrashLinksAndStatMissingFolders(t *testing.T) {
	base, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	home := filepath.Join(base, "home")
	cfg := filepath.Join(base, "cfg")
	release := filepath.Join(home, "release-42")
	os.MkdirAll(cfg, 0o755)
	os.MkdirAll(release, 0o755)
	os.WriteFile(filepath.Join(release, "app.js"), []byte("x"), 0o644)
	os.WriteFile(filepath.Join(home, ".zshrc"), []byte("dot"), 0o644)
	os.Symlink(release, filepath.Join(home, "current"))
	os.Symlink(filepath.Join(home, "gone"), filepath.Join(home, "broken"))
	op := func(id, call, path string) Op {
		return Op{ID: id, Op: "fs", FS: &FSOp{Call: call, Path: path, Deny: cfg, Full: true}}
	}
	var trashed []string
	old := Trash
	Trash = func(p string) error { trashed = append(trashed, p); return os.Remove(p) }
	t.Cleanup(func() { Trash = old })
	do := func(o Op) Result {
		s := newStand(t)
		s.send(o)
		res := s.next()
		s.in.Close()
		s.awaitExit()
		return res
	}

	res := do(op("l", "list", home))
	var entries []Entry
	if res.Code != "" || json.Unmarshal(res.Value, &entries) != nil {
		t.Fatalf("list: code %q, value %s", res.Code, res.Value)
	}
	kinds := map[string]string{}
	for _, e := range entries {
		kinds[e.Name] = e.Kind
	}
	if kinds[".zshrc"] != "file" || kinds["current"] != "directory" || kinds["release-42"] != "directory" {
		t.Errorf("list home = %v, want .zshrc as a file and the link current as a directory", kinds)
	}
	if _, ok := kinds["broken"]; ok {
		t.Errorf("list home listed the broken link: %v", kinds)
	}

	if res := do(op("r", "remove", filepath.Join(home, "current"))); res.Code != "" {
		t.Fatalf("remove the link: code %q", res.Code)
	}
	if len(trashed) != 1 || trashed[0] != filepath.Join(home, "current") {
		t.Errorf("trashed %v, want only the link %s", trashed, filepath.Join(home, "current"))
	}
	if _, err := os.Stat(filepath.Join(release, "app.js")); err != nil {
		t.Error("removing the link moved the folder it points to")
	}

	os.Symlink(release, filepath.Join(home, "latest"))
	res = do(op("n", "stat", filepath.Join(home, "latest")))
	var linked Entry
	if res.Code != "" || json.Unmarshal(res.Value, &linked) != nil || linked.Name != "latest" || linked.Kind != "directory" {
		t.Errorf("stat of a link: code %q, value %s, want the name latest and its target's kind", res.Code, res.Value)
	}

	res = do(op("s", "stat", filepath.Join(home, "new", "settings.json")))
	if res.Code != "" || string(res.Value) != "null" {
		t.Errorf("stat under a missing folder: code %q, value %s, want null", res.Code, res.Value)
	}
}

// TestACopyViewNeverHoldsUpOtherOps: a long copy-view does not hold up the
// app's other operations, because it starts and the next op is read at once.
// Bug that fails it: the copy-view branch missing from serve, so the copy's
// result is always written first.
func TestACopyViewNeverHoldsUpOtherOps(t *testing.T) {
	root, config := fixture(t)
	many := filepath.Join(root, "many")
	if err := os.MkdirAll(many, 0o700); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 3000; i++ {
		if err := os.WriteFile(filepath.Join(many, fmt.Sprintf("f%04d.txt", i)), []byte("x"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	other := filepath.Join(filepath.Dir(root), "other-config")
	if err := os.MkdirAll(other, 0o755); err != nil {
		t.Fatal(err)
	}
	ops := []Op{
		{ID: "copy", Op: "fs", FS: &FSOp{Call: "copy-view", Root: many, Path: filepath.Join(t.TempDir(), "view"), Deny: other}},
		fsOp("stat", "stat", root, config, "many/f0000.txt", nil),
	}
	r := runOpsRaw(t, ops...)
	if r[0].ID != "stat" {
		t.Fatalf("the first result was %q, want the stat before the copy ends", r[0].ID)
	}
	for _, res := range r {
		if !res.Done || res.Code != "" {
			t.Fatalf("result %q = %+v, want it done with no code", res.ID, res)
		}
	}
}

// TestCopyViewLeavesOutDotEntries: the worker makes agy's copy of a folder
// without its dot entries, in the app's own process, and refuses the config
// folder. Guards: the worker's copy keeps the parent's rule. Bug that fails it:
// copy-view placed after the Root checks that refuse an absolute path, or
// missing the deny check.
func TestCopyViewLeavesOutDotEntries(t *testing.T) {
	root, config := fixture(t)
	os.WriteFile(filepath.Join(root, ".env"), []byte("SECRET"), 0o600)
	if err := os.MkdirAll(filepath.Join(root, "a"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "a", "b.txt"), []byte("B"), 0o644); err != nil {
		t.Fatal(err)
	}
	other := filepath.Join(filepath.Dir(root), "other-config")
	if err := os.MkdirAll(other, 0o755); err != nil {
		t.Fatal(err)
	}
	view := filepath.Join(t.TempDir(), "view", "home")
	ops := []Op{
		{ID: "1", Op: "fs", FS: &FSOp{Call: "copy-view", Root: root, Path: view, Deny: other}},
		{ID: "2", Op: "fs", FS: &FSOp{Call: "copy-view", Root: root, Path: filepath.Join(t.TempDir(), "view"), Deny: root}},
		{ID: "3", Op: "fs", FS: &FSOp{Call: "copy-view", Root: root, Path: "relative", Deny: config}},
		{ID: "4", Op: "fs", FS: &FSOp{Call: "copy-view", Root: root, Path: filepath.Join(t.TempDir(), "view4"), Deny: config}},
	}
	r := runOps(t, ops...)
	if r[0].Code != "" || !r[0].Done {
		t.Fatalf("copy-view = %+v, want it made", r[0])
	}
	var got []string
	err := filepath.WalkDir(view, func(p string, d os.DirEntry, err error) error {
		if err != nil || p == view {
			return err
		}
		rel, err := filepath.Rel(view, p)
		if err != nil {
			return err
		}
		got = append(got, filepath.ToSlash(rel))
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"Library", "Library/Application Support", "Library/Application Support/htmlclay", "Library/Application Support/htmlclay/apps", "Library/Application Support/htmlclay/apps/grants.json", "a", "a/b.txt", "escape.txt", "git-link", "notes", "notes/a.txt"}
	if strings.Join(got, " ") != strings.Join(want, " ") {
		t.Fatalf("view holds %v, want %v", got, want)
	}
	if r[1].Code != CodeDenied {
		t.Fatalf("the config folder itself = %+v, want permission_denied", r[1])
	}
	if r[2].Code != CodeInvalid {
		t.Fatalf("a relative view = %+v, want invalid", r[2])
	}
	if r[3].Code != CodeDenied {
		t.Fatalf("a folder holding the config folder = %+v, want permission_denied", r[3])
	}
}
