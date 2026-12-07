package aitools

import (
	"errors"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"
)

func TestAgyViewLeavesOutDotEntries(t *testing.T) {
	root := realTemp(t)
	folder := filepath.Join(root, "folder")
	view := filepath.Join(root, "view", "folder")
	outside := realTemp(t)
	write := func(path, body string) {
		t.Helper()
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(body+"\n"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	write(filepath.Join(folder, "inside.txt"), "IN")
	write(filepath.Join(folder, "a", "b.txt"), "B")
	write(filepath.Join(folder, ".env"), "SECRET")
	write(filepath.Join(folder, ".Hidden", "x.txt"), "SECRET")
	write(filepath.Join(folder, "sub", ".git", "config"), "SECRET")
	write(filepath.Join(folder, "sub", "plain.txt"), "PLAIN")
	write(filepath.Join(folder, ".cache", "t.txt"), "SECRET")
	write(filepath.Join(outside, "o.txt"), "OUT")
	if err := os.Symlink(".cache", filepath.Join(folder, "shown")); err != nil {
		t.Skip("no symlinks here")
	}
	if err := os.Symlink(filepath.Join(outside, "o.txt"), filepath.Join(folder, "out")); err != nil {
		t.Skip("no symlinks here")
	}
	if err := buildAgyView(folder, view); err != nil {
		t.Fatal(err)
	}
	var got []string
	err := filepath.WalkDir(view, func(p string, d os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if p == view {
			return nil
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
	sort.Strings(got)
	want := []string{"a", "a/b.txt", "inside.txt", "out", "shown", "sub", "sub/plain.txt"}
	if strings.Join(got, " ") != strings.Join(want, " ") {
		t.Fatalf("view holds %v, want %v", got, want)
	}
	if b, err := os.ReadFile(filepath.Join(view, "a", "b.txt")); err != nil || strings.TrimSpace(string(b)) != "B" {
		t.Fatalf("a/b.txt = %q, %v", b, err)
	}
	if target, err := os.Readlink(filepath.Join(view, "shown")); err != nil || target != ".cache" {
		t.Fatalf("shown -> %q, %v", target, err)
	}
	if _, err := os.Stat(filepath.Join(view, "shown")); err == nil {
		t.Fatal("shown points at a dot folder")
	}
}

func TestAgyViewRefusesAFolderPastItsLimit(t *testing.T) {
	root := realTemp(t)
	folder := filepath.Join(root, "folder")
	if err := os.MkdirAll(folder, 0o700); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"a.txt", "b.txt", "c.txt"} {
		if err := os.WriteFile(filepath.Join(folder, name), []byte("x\n"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	old := agyViewMaxFiles
	t.Cleanup(func() { agyViewMaxFiles = old })
	agyViewMaxFiles = 2
	if err := buildAgyView(folder, filepath.Join(root, "view")); !errors.Is(err, errViewTooBig) {
		t.Fatalf("err = %v, want errViewTooBig", err)
	}

	dots := realTemp(t)
	dotFolder := filepath.Join(dots, "folder")
	for _, name := range []string{".a", ".b", ".c", "x"} {
		if err := os.MkdirAll(dotFolder, 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dotFolder, name), []byte("x\n"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	agyViewMaxFiles = 1
	if err := buildAgyView(dotFolder, filepath.Join(dots, "view")); err != nil {
		t.Fatalf("dot files counted against the limit: %v", err)
	}
}
