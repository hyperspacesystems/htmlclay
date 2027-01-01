// Package appworker is the only code that touches files (and, from milestone 4,
// runs commands) for an installed app. It runs as `htmlclay-host --app-worker`,
// a child of the app's launcher, so macOS judges its file access as the app's.
// It holds no policy: the host decides, then sends one Op per line. The worker
// only refuses what no grant can allow: a reused op id, a path that leaves its
// folder, a link, a dot name, and Hyperclay Desktop's own config folder.
package appworker

import (
	"bufio"
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/panphora/htmlclay/internal/agyview"
	"github.com/panphora/htmlclay/internal/procsweep"
)

// Arg, as the first argument, starts the Hyperclay Desktop binary as an app worker.
const Arg = "--app-worker"

const (
	// MaxLine is the longest line the worker reads: a 16 MiB write as base64 plus room.
	MaxLine = 24 << 20
	// MaxFile is the largest file a read or a write moves.
	MaxFile = 16 << 20
	// MaxEntries is the most entries one list returns.
	MaxEntries = 5000
	// seenIDs is how many op ids the worker remembers to refuse a reuse.
	seenIDs = 4096
)

// MaxOutput is how much of each stream an exec's Done carries.
const MaxOutput = 4 << 20

// leaderGrace is how long a command's pipes may drain after its leader exits,
// so a child that kept stdout open cannot hold the result back.
const leaderGrace = 500 * time.Millisecond

// running is one command in progress.
type running struct {
	id    string
	cmd   *exec.Cmd
	pipe  *procsweep.Pipe
	out   *capture
	err   *capture
	end   string // set before the group dies by a kill, a timeout or stop-all
	owned bool   // stop-all sweeps and closes this run's pipe
	done  chan struct{}
	sys   runSys // the OS's own containment: a Job Object on Windows
}

// Trash moves a path to the person's Trash. main sets it (macfs.Trash on the
// Mac); remove answers unavailable while it is nil. Bookmark and ResolveBookmark
// make and follow file bookmarks on the Mac inside the app's worker so macOS
// judges the access as the app's own.
var (
	Trash           func(path string) error
	Bookmark        func(path string) ([]byte, error)
	ResolveBookmark func(data []byte) (path string, stale bool, err error)
)

type Op struct {
	ID   string  `json:"id"`
	Op   string  `json:"op"` // "exec" | "kill" | "stop-all" | "fs"
	Exec *ExecOp `json:"exec,omitempty"`
	Kill *KillOp `json:"kill,omitempty"`
	FS   *FSOp   `json:"fs,omitempty"`
}

// ExecOp starts one command. Env is the command's whole environment, so an
// empty one gives it nothing of the worker's.
type ExecOp struct {
	Argv      []string `json:"argv"`
	Dir       string   `json:"dir"`
	Env       []string `json:"env"`
	Stdin     string   `json:"stdin,omitempty"`
	TimeoutMs int      `json:"timeoutMs,omitempty"`
	Stream    bool     `json:"stream,omitempty"`
}

// KillOp stops one command (Run) or every command (stop-all), and names how
// they ended (End).
type KillOp struct {
	Run string `json:"run,omitempty"`
	End string `json:"end,omitempty"`
}

// ExecValue is one command's end: what each stream held, cut at MaxOutput.
type ExecValue struct {
	Stdout []byte `json:"stdout"`
	Stderr []byte `json:"stderr"`
}

type FSOp struct {
	Call string `json:"call"`           // "read" | "write" | "list" | "stat" | "mkdir" | "remove" | "copy-view" | "bookmark" | "resolve-bookmark"
	Root string `json:"root,omitempty"` // the real path of the picked folder; required in milestone 3
	Path string `json:"path"`           // relative to Root; "" is Root itself (list and stat only)
	Data []byte `json:"data,omitempty"`
	Deny string `json:"deny,omitempty"` // Hyperclay Desktop's config folder, refused by identity
	// Full makes Path one absolute path the person can reach, with no Root and
	// no dot-name or link rule: milestone 4's full access.
	Full bool `json:"full,omitempty"`
}

type Result struct {
	ID     string          `json:"id"`
	PID    int             `json:"pid,omitempty"`
	Stream string          `json:"stream,omitempty"`
	Chunk  []byte          `json:"chunk,omitempty"`
	Done   bool            `json:"done,omitempty"`
	Exit   *int            `json:"exit,omitempty"`
	End    string          `json:"end,omitempty"`
	Value  json.RawMessage `json:"value,omitempty"`
	Code   string          `json:"code,omitempty"`
}

// Entry is one list or stat result, the page's Entry type.
type Entry struct {
	Name    string `json:"name"`
	Kind    string `json:"kind"` // "file" | "directory"
	Size    int64  `json:"size"`
	MtimeMs int64  `json:"mtimeMs"`
}

// Error codes the worker answers, from the bridge's one list.
const (
	CodeInvalid     = "invalid"
	CodeDenied      = "permission_denied"
	CodeTooLarge    = "too_large"
	CodeIO          = "io_error"
	CodeUnavailable = "unavailable"
	// CodeNotFound is a command the given PATH does not hold. It never reaches a
	// page: the host turns it into invalid with its own sentence.
	CodeNotFound = "not_found"
)

// Main is `htmlclay-host --app-worker`. It ignores SIGPIPE, so a launcher that
// died cannot kill the worker before it stops everything, and treats SIGTERM,
// SIGINT and SIGHUP like its input ending.
func Main() int {
	signal.Ignore(syscall.SIGPIPE)
	w := newWorker(os.Stdout, procsweep.ForWorker())
	sig := make(chan os.Signal, 1)
	signal.Notify(sig, syscall.SIGTERM, syscall.SIGINT, syscall.SIGHUP)
	go func() {
		<-sig
		w.cancel()
		w.shutdown()
		os.Exit(0)
	}()
	return w.serve(os.Stdin)
}

// Run serves ops from in until it closes, without signals or the coalition
// rule, for tests.
func Run(in io.Reader, out io.Writer) int {
	return newWorker(out, procsweep.Sweeper{Self: os.Getpid(), Launcher: os.Getppid()}).serve(in)
}

func newWorker(out io.Writer, sweep procsweep.Sweeper) *worker {
	ctx, cancel := context.WithCancel(context.Background())
	return &worker{out: out, seen: map[string]bool{}, runs: map[string]*running{}, leaders: map[int]bool{}, sweep: sweep, ctx: ctx, cancel: cancel}
}

// leader reports whether pid is a command whose exec.Cmd still waits for it.
func (w *worker) leader(pid int) bool {
	w.rmu.Lock()
	defer w.rmu.Unlock()
	return w.leaders[pid]
}

// serve reads one op per line. An exec or a copy-view starts and returns at
// once; every other op runs to its end before the next line is read, so a
// stop-all always ends before the next load's first command starts.
func (w *worker) serve(in io.Reader) int {
	r := bufio.NewReaderSize(in, 64<<10)
	for {
		line, err := readLine(r, MaxLine)
		if err != nil {
			if !errors.Is(err, io.EOF) {
				w.cancel()
			}
			w.shutdown()
			w.copies.Wait()
			if errors.Is(err, io.EOF) {
				return 0
			}
			return 1
		}
		var op Op
		if json.Unmarshal(line, &op) != nil || op.ID == "" || len(op.ID) > 64 {
			continue
		}
		if !w.remember(op.ID) {
			w.send(Result{ID: op.ID, Done: true, Code: CodeInvalid})
			continue
		}
		if op.Op == "exec" {
			w.exec(op)
			continue
		}
		if op.Op == "fs" && op.FS != nil && op.FS.Call == "copy-view" {
			w.copies.Add(1)
			go func() {
				defer w.copies.Done()
				w.send(w.do(op))
			}()
			continue
		}
		w.send(w.do(op))
	}
}

// shutdown stops every command once: the launcher closed the worker's input
// (the window closed, the app quit, or Hyperclay Desktop went away) or sent a signal.
// A copy-view still running ends early only after w.cancel, which a signal or
// broken input calls; at the input's end it finishes, so its answer is sent.
func (w *worker) shutdown() {
	w.once.Do(func() {
		w.rmu.Lock()
		w.stopped = true
		w.rmu.Unlock()
		w.stopAll("quit")
	})
}

// readLine reads one line of at most max bytes. A longer line is an error, so
// a page can never make the worker hold more than one line's worth of memory.
func readLine(r *bufio.Reader, max int) ([]byte, error) {
	var line []byte
	for {
		chunk, err := r.ReadSlice('\n')
		if len(line)+len(chunk) > max {
			return nil, fmt.Errorf("appworker: line over %d bytes", max)
		}
		line = append(line, chunk...)
		if err == nil {
			return bytes.TrimSuffix(line, []byte("\n")), nil
		}
		if !errors.Is(err, bufio.ErrBufferFull) {
			if len(line) > 0 && errors.Is(err, io.EOF) {
				return nil, io.ErrUnexpectedEOF
			}
			return nil, err
		}
	}
}

type worker struct {
	mu    sync.Mutex
	out   io.Writer
	seen  map[string]bool
	order []string
	rmu   sync.Mutex
	runs  map[string]*running
	// stopped is set once the worker may start no more commands.
	stopped bool
	sweep   procsweep.Sweeper
	// session is the session pipe Hyperclay Desktop made for this window process, or
	// nil: every command holds it too, so a sweep finds what a command left.
	session *procsweep.Pipe
	// leaders are the process IDs of commands whose exec.Cmd has not waited
	// yet; ReapOrphans must leave those zombies to it.
	leaders map[int]bool
	once    sync.Once
	// copies are copy-view ops still running; ctx ends them at shutdown.
	copies sync.WaitGroup
	ctx    context.Context
	cancel context.CancelFunc
}

func (w *worker) remember(id string) bool {
	if w.seen[id] {
		return false
	}
	w.seen[id] = true
	w.order = append(w.order, id)
	if len(w.order) > seenIDs {
		delete(w.seen, w.order[0])
		w.order = w.order[1:]
	}
	return true
}

func (w *worker) send(r Result) {
	data, err := json.Marshal(r)
	if err != nil {
		return
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	w.out.Write(append(data, '\n'))
}

func (w *worker) do(op Op) Result {
	switch op.Op {
	case "fs":
		if op.FS == nil {
			return Result{ID: op.ID, Done: true, Code: CodeInvalid}
		}
		value, code := doFS(w.ctx, *op.FS)
		return Result{ID: op.ID, Done: true, Value: value, Code: code}
	case "kill":
		return w.kill(op)
	case "stop-all":
		w.stopAll(endOf(op.Kill))
		return Result{ID: op.ID, Done: true}
	}
	return Result{ID: op.ID, Done: true, Code: CodeInvalid}
}

// endOf names how a stop-all's commands ended.
func endOf(k *KillOp) string {
	if k == nil {
		return "stopped"
	}
	switch k.End {
	case "stopped", "revoked", "reload", "code-change", "quit":
		return k.End
	}
	return "stopped"
}

func doFS(ctx context.Context, f FSOp) (json.RawMessage, string) {
	switch f.Call {
	case "copy-view":
		return copyView(ctx, f)
	case "bookmark":
		return makeBookmark(f)
	case "resolve-bookmark":
		return followBookmark(f)
	}
	if f.Full {
		return doFullFS(f)
	}
	if f.Root == "" || !filepath.IsAbs(f.Root) || f.Deny == "" {
		return nil, CodeInvalid
	}
	rel := f.Path
	if rel == "" {
		if f.Call != "list" && f.Call != "stat" {
			return nil, CodeInvalid
		}
		rel = "."
	} else if !safeRel(rel) {
		return nil, CodeDenied
	}
	deny, err := os.Stat(f.Deny)
	if err != nil {
		return nil, CodeDenied
	}
	if aboveOrAt(f.Root, deny) {
		return nil, CodeDenied
	}
	root, err := os.OpenRoot(f.Root)
	if err != nil {
		return nil, CodeIO
	}
	defer root.Close()
	if code := checkPath(root, rel, deny); code != "" {
		return nil, code
	}
	switch f.Call {
	case "read":
		return read(root, rel)
	case "write":
		return write(root, rel, f.Data)
	case "list":
		return list(root, rel, "")
	case "stat":
		return stat(root, rel)
	case "mkdir":
		return mkdir(root, rel, deny)
	case "remove":
		if Trash == nil {
			return nil, CodeUnavailable
		}
		if _, err := root.Lstat(rel); err != nil {
			return nil, ioCode(err)
		}
		if err := Trash(filepath.Join(f.Root, filepath.FromSlash(rel))); err != nil {
			return nil, CodeIO
		}
		return nil, ""
	}
	return nil, CodeInvalid
}

// safeRel is htmlfileapps.SafeRel, repeated so the worker trusts nothing the host sent.
func safeRel(rel string) bool {
	if len(rel) > 1024 || filepath.IsAbs(rel) || strings.ContainsRune(rel, 0) || strings.Contains(rel, "\\") {
		return false
	}
	for _, c := range strings.Split(rel, "/") {
		if c == "" || strings.HasPrefix(c, ".") {
			return false
		}
	}
	return true
}

// aboveOrAt reports whether path or a folder above it is deny.
func aboveOrAt(path string, deny fs.FileInfo) bool {
	for p := filepath.Clean(path); ; p = filepath.Dir(p) {
		if info, err := os.Stat(p); err == nil && os.SameFile(info, deny) {
			return true
		}
		if filepath.Dir(p) == p {
			return false
		}
	}
}

// checkPath walks rel inside root one component at a time. It refuses a link
// anywhere (os.Root lets a link that stays inside the folder through, which
// would reach a dot folder: spike 3) and the config folder by identity (macOS
// names ignore case, so a name check alone misses "library/application support").
// A missing component ends the walk: what follows does not exist yet.
func checkPath(root *os.Root, rel string, deny fs.FileInfo) string {
	if rel == "." {
		return ""
	}
	parts := strings.Split(rel, "/")
	for i := range parts {
		p := strings.Join(parts[:i+1], "/")
		info, err := root.Lstat(p)
		if errors.Is(err, fs.ErrNotExist) {
			return ""
		}
		if err != nil {
			return CodeIO
		}
		if info.Mode()&fs.ModeSymlink != 0 || os.SameFile(info, deny) {
			return CodeDenied
		}
	}
	return ""
}

func read(root *os.Root, rel string) (json.RawMessage, string) {
	f, err := root.Open(rel)
	if err != nil {
		return nil, ioCode(err)
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return nil, CodeIO
	}
	if !info.Mode().IsRegular() {
		return nil, CodeInvalid
	}
	if info.Size() > MaxFile {
		return nil, CodeTooLarge
	}
	data, err := io.ReadAll(io.LimitReader(f, MaxFile+1))
	if err != nil {
		return nil, CodeIO
	}
	if len(data) > MaxFile {
		return nil, CodeTooLarge
	}
	value, _ := json.Marshal(data)
	return value, ""
}

// write replaces the file whole: a temporary file beside it, then a rename, so
// a crash never leaves half a file. An existing file keeps its permissions.
func write(root *os.Root, rel string, data []byte) (json.RawMessage, string) {
	if len(data) > MaxFile {
		return nil, CodeTooLarge
	}
	mode := fs.FileMode(0o644)
	if info, err := root.Lstat(rel); err == nil {
		if !info.Mode().IsRegular() {
			return nil, CodeInvalid
		}
		mode = info.Mode().Perm()
	}
	suffix := make([]byte, 8)
	rand.Read(suffix)
	tmp := filepath.ToSlash(filepath.Join(filepath.Dir(rel), ".clay-"+hex.EncodeToString(suffix)+".tmp"))
	if err := root.WriteFile(tmp, data, mode); err != nil {
		return nil, ioCode(err)
	}
	if err := root.Rename(tmp, rel); err != nil {
		root.Remove(tmp)
		return nil, ioCode(err)
	}
	return nil, ""
}

// list lists one folder. In a picked folder (full empty) it skips dot names
// and links. Under full access, full is the folder's real path: dot names are
// listed, and a link is listed with its target's kind, or skipped when broken.
func list(root *os.Root, rel, full string) (json.RawMessage, string) {
	dir, err := root.Open(rel)
	if err != nil {
		return nil, ioCode(err)
	}
	defer dir.Close()
	names, err := dir.ReadDir(-1)
	if err != nil {
		return nil, CodeIO
	}
	out := []Entry{}
	for _, d := range names {
		link := d.Type()&fs.ModeSymlink != 0
		if full == "" && (strings.HasPrefix(d.Name(), ".") || link) {
			continue
		}
		info, err := d.Info()
		if full != "" && link {
			info, err = os.Stat(filepath.Join(full, d.Name()))
		}
		if err != nil {
			continue
		}
		if e, ok := entry(info); ok {
			out = append(out, e)
		}
		if len(out) == MaxEntries {
			break
		}
	}
	value, _ := json.Marshal(out)
	return value, ""
}

func stat(root *os.Root, rel string) (json.RawMessage, string) {
	info, err := root.Lstat(rel)
	if errors.Is(err, fs.ErrNotExist) {
		return json.RawMessage("null"), ""
	}
	if err != nil {
		return nil, CodeIO
	}
	e, ok := entry(info)
	if !ok {
		return json.RawMessage("null"), ""
	}
	if rel == "." {
		e.Name = ""
	}
	value, _ := json.Marshal(e)
	return value, ""
}

func entry(info fs.FileInfo) (Entry, bool) {
	kind := ""
	switch {
	case info.IsDir():
		kind = "directory"
	case info.Mode().IsRegular():
		kind = "file"
	default:
		return Entry{}, false
	}
	return Entry{Name: info.Name(), Kind: kind, Size: info.Size(), MtimeMs: info.ModTime().UnixMilli()}, true
}

// mkdir makes rel and any missing folders above it, checking each new folder
// the same way as checkPath.
func mkdir(root *os.Root, rel string, deny fs.FileInfo) (json.RawMessage, string) {
	parts := strings.Split(rel, "/")
	for i := range parts {
		p := strings.Join(parts[:i+1], "/")
		if err := root.Mkdir(p, 0o755); err != nil && !errors.Is(err, fs.ErrExist) {
			return nil, ioCode(err)
		}
		info, err := root.Lstat(p)
		if err != nil {
			return nil, CodeIO
		}
		if !info.IsDir() || info.Mode()&fs.ModeSymlink != 0 || os.SameFile(info, deny) {
			return nil, CodeDenied
		}
	}
	return nil, ""
}

// copyView makes Gemini (agy)'s copy of a folder without its dot entries in
// the app's own process, so macOS judges every read of the folder as the app's
// (m7b plan, D24). Root is the folder and Path the copy's absolute path in the
// ask's scratch folder.
func copyView(ctx context.Context, f FSOp) (json.RawMessage, string) {
	if !filepath.IsAbs(f.Root) || !filepath.IsAbs(f.Path) || f.Deny == "" {
		return nil, CodeInvalid
	}
	deny, err := os.Stat(f.Deny)
	if err != nil {
		return nil, CodeDenied
	}
	root := resolveExisting(f.Root)
	if aboveOrAt(root, deny) || holds(root, f.Deny) {
		return nil, CodeDenied
	}
	if err := agyview.Build(ctx, root, f.Path); err != nil {
		if errors.Is(err, context.Canceled) {
			return nil, CodeIO
		}
		if errors.Is(err, agyview.ErrTooBig) {
			return nil, CodeTooLarge
		}
		return nil, ioCode(err)
	}
	return nil, ""
}

// makeBookmark makes a Mac file bookmark inside the app's own worker, so macOS
// judges the access as the app's rather than Hyperclay Desktop's.
func makeBookmark(f FSOp) (json.RawMessage, string) {
	if f.Path == "" || !filepath.IsAbs(f.Path) || f.Deny == "" {
		return nil, CodeInvalid
	}
	if Bookmark == nil {
		return nil, CodeUnavailable
	}
	deny, err := os.Stat(f.Deny)
	if err != nil {
		return nil, CodeDenied
	}
	real := resolveExisting(f.Path)
	if aboveOrAt(real, deny) {
		return nil, CodeDenied
	}
	data, err := Bookmark(real)
	if err != nil {
		return nil, ioCode(err)
	}
	value, _ := json.Marshal(data)
	return value, ""
}

// followBookmark resolves a Mac file bookmark inside the app's own worker, so
// macOS judges the access as the app's rather than Hyperclay Desktop's.
func followBookmark(f FSOp) (json.RawMessage, string) {
	if len(f.Data) == 0 || f.Deny == "" {
		return nil, CodeInvalid
	}
	if ResolveBookmark == nil {
		return nil, CodeUnavailable
	}
	deny, err := os.Stat(f.Deny)
	if err != nil {
		return nil, CodeDenied
	}
	path, _, err := ResolveBookmark(f.Data)
	if err != nil || !filepath.IsAbs(path) {
		return nil, CodeIO
	}
	if aboveOrAt(resolveExisting(path), deny) {
		return nil, CodeDenied
	}
	value, _ := json.Marshal(path)
	return value, ""
}

func ioCode(err error) string {
	if errors.Is(err, fs.ErrPermission) {
		return CodeDenied
	}
	return CodeIO
}

// doFullFS is one full-access file operation on any absolute path the person
// can reach. Dot names and links are fine. Hyperclay Desktop's config folder is refused
// after links are resolved, so no link reaches it, and so is moving to the
// Trash a folder that holds it. A command can still reach it; the warning says so.
func doFullFS(f FSOp) (json.RawMessage, string) {
	if f.Deny == "" || !filepath.IsAbs(f.Path) || f.Path != filepath.Clean(f.Path) || strings.ContainsRune(f.Path, 0) {
		return nil, CodeInvalid
	}
	deny, err := os.Stat(f.Deny)
	if err != nil {
		return nil, CodeDenied
	}
	real := resolveExisting(f.Path)
	if f.Call == "remove" {
		// A link is moved to the Trash itself, never what it points to.
		real = filepath.Join(resolveExisting(filepath.Dir(f.Path)), filepath.Base(f.Path))
	}
	if aboveOrAt(real, deny) {
		return nil, CodeDenied
	}
	switch f.Call {
	case "mkdir":
		if err := os.MkdirAll(real, 0o755); err != nil {
			return nil, ioCode(err)
		}
		return nil, ""
	case "remove":
		if Trash == nil {
			return nil, CodeUnavailable
		}
		info, err := os.Lstat(real)
		if err != nil {
			return nil, ioCode(err)
		}
		if info.Mode()&fs.ModeSymlink == 0 && holds(real, f.Deny) {
			return nil, CodeDenied
		}
		if err := Trash(real); err != nil {
			return nil, CodeIO
		}
		return nil, ""
	}
	dir, rel := filepath.Dir(real), filepath.Base(real)
	if f.Call == "list" || filepath.Dir(real) == real {
		dir, rel = real, "."
	}
	root, err := os.OpenRoot(dir)
	if f.Call == "stat" && errors.Is(err, fs.ErrNotExist) {
		return json.RawMessage("null"), ""
	}
	if err != nil {
		return nil, ioCode(err)
	}
	defer root.Close()
	switch f.Call {
	case "read":
		return read(root, rel)
	case "write":
		return write(root, rel, f.Data)
	case "list":
		return list(root, rel, real)
	case "stat":
		// A link answers with its target's kind under its own name.
		value, code := stat(root, rel)
		var e Entry
		if code == "" && filepath.Dir(f.Path) != f.Path && json.Unmarshal(value, &e) == nil && e.Name != "" {
			e.Name = filepath.Base(f.Path)
			value, _ = json.Marshal(e)
		}
		return value, code
	}
	return nil, CodeInvalid
}

// resolveExisting resolves links in the longest part of path that exists and
// adds the rest, so a file not yet written is judged by the real folder it
// would land in.
func resolveExisting(path string) string {
	rest := ""
	for p := path; ; p = filepath.Dir(p) {
		if real, err := filepath.EvalSymlinks(p); err == nil {
			return filepath.Join(real, rest)
		}
		if filepath.Dir(p) == p {
			return path
		}
		rest = filepath.Join(filepath.Base(p), rest)
	}
}

// holds reports whether folder is the config folder or a folder above it,
// compared by identity, because macOS names ignore case.
func holds(folder, deny string) bool {
	target, err := os.Stat(folder)
	if err != nil {
		return false
	}
	realDeny, err := filepath.EvalSymlinks(deny)
	if err != nil {
		return true
	}
	for p := realDeny; ; p = filepath.Dir(p) {
		if info, err := os.Stat(p); err == nil && os.SameFile(info, target) {
			return true
		}
		if filepath.Dir(p) == p {
			return false
		}
	}
}
