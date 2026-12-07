// Package appworker is the only code that touches files (and, from milestone 4,
// runs commands) for an installed app. It runs as `htmlclay-host --app-worker`,
// a child of the app's launcher, so macOS judges its file access as the app's.
// It holds no policy: the host decides, then sends one Op per line. The worker
// only refuses what no grant can allow: a reused op id, a path that leaves its
// folder, a link, a dot name, and HTML Clay's own config folder.
package appworker

import (
	"bufio"
	"bytes"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"sync"
)

// Arg, as the first argument, starts the HTML Clay binary as an app worker.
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

// Trash moves a path to the person's Trash. main sets it (macfs.Trash on the
// Mac); remove answers unavailable while it is nil.
var Trash func(path string) error

type Op struct {
	ID   string  `json:"id"`
	Op   string  `json:"op"` // "exec" | "kill" | "stop-all" | "fs"
	Exec *ExecOp `json:"exec,omitempty"`
	FS   *FSOp   `json:"fs,omitempty"`
}

// ExecOp is milestone 4's; milestone 3 answers it unavailable.
type ExecOp struct {
	Argv      []string `json:"argv"`
	Dir       string   `json:"dir"`
	Env       []string `json:"env"`
	Stdin     string   `json:"stdin,omitempty"`
	TimeoutMs int      `json:"timeoutMs,omitempty"`
}

type FSOp struct {
	Call string `json:"call"`           // "read" | "write" | "list" | "stat" | "mkdir" | "remove"
	Root string `json:"root,omitempty"` // the real path of the picked folder; required in milestone 3
	Path string `json:"path"`           // relative to Root; "" is Root itself (list and stat only)
	Data []byte `json:"data,omitempty"`
	Deny string `json:"deny,omitempty"` // HTML Clay's config folder, refused by identity
}

type Result struct {
	ID     string          `json:"id"`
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
)

// Run serves ops from in until it closes and returns the exit status.
func Run(in io.Reader, out io.Writer) int {
	w := &worker{out: out, seen: map[string]bool{}}
	r := bufio.NewReaderSize(in, 64<<10)
	for {
		line, err := readLine(r, MaxLine)
		if errors.Is(err, io.EOF) {
			return 0
		}
		if err != nil {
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
		w.send(w.do(op))
	}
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
		value, code := doFS(*op.FS)
		return Result{ID: op.ID, Done: true, Value: value, Code: code}
	case "exec", "kill", "stop-all":
		return Result{ID: op.ID, Done: true, Code: CodeUnavailable}
	}
	return Result{ID: op.ID, Done: true, Code: CodeInvalid}
}

func doFS(f FSOp) (json.RawMessage, string) {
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
		return list(root, rel)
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

// safeRel is docapps.SafeRel, repeated so the worker trusts nothing the host sent.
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

func list(root *os.Root, rel string) (json.RawMessage, string) {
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
		if strings.HasPrefix(d.Name(), ".") || d.Type()&fs.ModeSymlink != 0 {
			continue
		}
		info, err := d.Info()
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

func ioCode(err error) string {
	if errors.Is(err, fs.ErrPermission) {
		return CodeDenied
	}
	return CodeIO
}
