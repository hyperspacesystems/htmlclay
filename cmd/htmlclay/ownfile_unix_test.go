//go:build !windows

package main

import (
	"errors"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/panphora/htmlclay/internal/platform"
)

func lockedOwnNameApp(t *testing.T) (a *app, exe, lock string) {
	t.Helper()
	a, exe = ownNameApp(t, "linux", "htmlclay")
	// A short folder keeps the lock's socket path under the Unix limit.
	lock, err := os.MkdirTemp("/tmp", "hc")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(lock) })
	a.rt.si = platform.NewSingleInstance(lock)
	if primary, err := a.rt.si.TryLock(); err != nil || !primary {
		t.Fatalf("TryLock = %v, %v", primary, err)
	}
	t.Cleanup(func() { a.rt.si.Unlock() })
	oldExec, oldArgs := execProgram, os.Args
	os.Args = []string{exe, "--autostart"}
	t.Cleanup(func() { execProgram, os.Args = oldExec, oldArgs })
	return a, exe, lock
}

func TestTheProgramBecomesItselfUnderTheNewName(t *testing.T) {
	a, exe, _ := lockedOwnNameApp(t)
	target := filepath.Join(filepath.Dir(exe), "hyperclay")
	var ran []string
	execProgram = func(path string, argv, _ []string) error {
		if path != target {
			t.Errorf("ran %s, want %s", path, target)
		}
		ran = argv
		return nil
	}
	if !a.takeNewName() {
		t.Fatal("the program kept its old name")
	}
	if want := []string{target, "--autostart"}; !slices.Equal(ran, want) {
		t.Fatalf("started with %q, want %q", ran, want)
	}
	for _, path := range []string{exe, target} {
		if got, err := os.ReadFile(path); err != nil || string(got) != "new version" {
			t.Fatalf("%s gives %q, %v", path, got, err)
		}
	}
}

func TestAStartThatFailsGetsTheOldNameBack(t *testing.T) {
	a, exe, lock := lockedOwnNameApp(t)
	execProgram = func(string, []string, []string) error { return errors.New("no") }
	if a.takeNewName() {
		t.Fatal("takeNewName reported a start that failed")
	}
	if info, err := os.Lstat(exe); err != nil || !info.Mode().IsRegular() {
		t.Fatalf("the old name is %v, %v; want the program", info, err)
	}
	if _, err := os.Lstat(filepath.Join(filepath.Dir(exe), "hyperclay")); !os.IsNotExist(err) {
		t.Fatalf("something is left at the new name: %v", err)
	}
	if primary, err := platform.NewSingleInstance(lock).TryLock(); err == nil && primary {
		t.Fatal("the running app gave its lock away")
	}
}

func TestTheUpdatersLeftoversGoOnlyAfterTheRename(t *testing.T) {
	a, exe := ownNameApp(t, "linux", "hyperclay")
	left := filepath.Join(filepath.Dir(exe), ".htmlclay.prev")
	if err := os.WriteFile(left, nil, 0o755); err != nil {
		t.Fatal(err)
	}
	a.settleNewName()
	if _, err := os.Stat(left); err != nil {
		t.Fatal("removed a file beside a program that was never renamed")
	}
	if err := os.Symlink("hyperclay", filepath.Join(filepath.Dir(exe), "htmlclay")); err != nil {
		t.Fatal(err)
	}
	a.settleNewName()
	if _, err := os.Stat(left); !os.IsNotExist(err) {
		t.Fatalf("the updater's old copy is still there: %v", err)
	}
}
