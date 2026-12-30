package filewatch

import (
	"maps"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"
)

type treeLog struct {
	mu    sync.Mutex
	lines []string
}

func (l *treeLog) add(format string, _ ...any) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.lines = append(l.lines, format)
}

// hintsUntil collects hints until they are enough.
func hintsUntil(t *testing.T, tree *Tree, what string, enough func(Hints) bool) Hints {
	t.Helper()
	all := Hints{Folders: map[string]bool{}}
	for late := time.After(10 * time.Second); ; {
		select {
		case <-tree.Wake():
			hints := tree.Take()
			all.All = all.All || hints.All
			maps.Copy(all.Folders, hints.Folders)
		case <-late:
			t.Fatalf("%s: no such report in 10 s, only %+v", what, all)
		}
		if enough(all) {
			return all
		}
	}
}

func names(rel string) func(Hints) bool {
	return func(h Hints) bool { _, named := h.Folders[rel]; return named }
}

func everything(h Hints) bool { return h.All }

// settle waits until the reports about what the test did so far have come.
func settle(tree *Tree) {
	for {
		select {
		case <-tree.Wake():
			tree.Take()
		case <-time.After(300 * time.Millisecond):
			return
		}
	}
}

func put(t *testing.T, parts ...string) {
	t.Helper()
	path := filepath.Join(parts...)
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(time.Now().String()), 0o644); err != nil {
		t.Fatal(err)
	}
}

func move(t *testing.T, from, to string) {
	t.Helper()
	if err := os.Rename(from, to); err != nil {
		t.Fatal(err)
	}
}
