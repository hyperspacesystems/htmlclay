package main

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
)

// TestCanonicalPathFollowsWhatEvalSymlinksCannot guards a path EvalSymlinks
// cannot resolve, as a Windows junction: the open file still says where it
// really lives, so a Send cannot reach a file outside the synced folder. Bug it
// catches: falling back to the unresolved path, which accepts such a Send.
func TestCanonicalPathFollowsWhatEvalSymlinksCannot(t *testing.T) {
	root, err := resolveSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	outside, err := resolveSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	sync := filepath.Join(root, "sync")
	if err := os.Mkdir(sync, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(outside, "b.html"), []byte("<html></html>"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(sync, "link")); err != nil {
		t.Skipf("symlink: %v", err)
	}
	evalSymlinks = func(string) (string, error) { return "", errors.New("no") }
	t.Cleanup(func() { evalSymlinks = resolveSymlinks })

	want := filepath.Join(outside, "b.html")
	if got := canonicalPath(filepath.Join(sync, "link", "b.html")); got != want {
		t.Fatalf("canonicalPath = %q, want %q", got, want)
	}
	if path, ok := remoteSendPath(sync, "link/b.html"); ok {
		t.Fatalf("remoteSendPath = %q, want refused", path)
	}
}
