//go:build !windows

package runner

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

func setLoginPathResolver(t *testing.T, resolve func() string) {
	t.Helper()
	restore := SetLoginPathForTest(resolve)
	t.Cleanup(restore)
}

func TestLoginPathIsCached(t *testing.T) {
	calls := 0
	setLoginPathResolver(t, func() string {
		calls++
		return "/first"
	})
	if loginPath() != "/first" || loginPath() != "/first" {
		t.Fatal("cached login path changed")
	}
	if calls != 1 {
		t.Fatalf("resolver calls = %d, want 1", calls)
	}
}

func TestResolveLoginPathUsesTheLoginShell(t *testing.T) {
	root := t.TempDir()
	argsPath := filepath.Join(root, "args")
	shell := filepath.Join(root, "shell")
	body := "#!/bin/sh\nprintf '%s\\n' \"$@\" > '" + argsPath + "'\nprintf '/from-login-shell'\n"
	if err := os.WriteFile(shell, []byte(body), 0755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("SHELL", shell)

	start := time.Now()
	got := resolveLoginPath()
	elapsed := time.Since(start)

	// The argv is asserted first and unconditionally. This file is written by the
	// fake shell, so it exists only if the login shell really ran, and it records
	// exactly what it was asked for.
	args, err := os.ReadFile(argsPath)
	if err != nil {
		t.Fatalf("the login shell was never run: %v", err)
	}
	if string(args) != "-l\n-c\nprintf %s \"$PATH\"\n" {
		t.Fatalf("login shell arguments = %q", args)
	}
	// Only the returned value is timing dependent. resolveLoginPath gives the
	// shell loginPathBudget and then falls back to the inherited PATH, and on a
	// loaded machine spawning this freshly written script has taken longer than
	// that on its own, which says nothing about the code under test. Observed
	// once at exactly 3.01s during a full-suite run beside two other builds.
	if got == "" && elapsed >= loginPathBudget {
		t.Skipf("the fake login shell took %s, past the %s resolveLoginPath allows", elapsed, loginPathBudget)
	}
	if got != "/from-login-shell" {
		t.Fatalf("resolved PATH = %q", got)
	}
}

// A login profile that backgrounds anything inheriting stdout keeps that pipe
// open after the shell itself is killed, and Output() reads to EOF. Without
// WaitDelay this call does not return until the descendant exits, however long
// that is, while holding the lock every helper spawn waits on.
func TestResolveLoginPathReturnsWhileADescendantHoldsStdout(t *testing.T) {
	root := t.TempDir()
	shell := filepath.Join(root, "shell")
	body := "#!/bin/sh\nsleep 20 &\nsleep 20\n"
	if err := os.WriteFile(shell, []byte(body), 0755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("SHELL", shell)

	done := make(chan string, 1)
	go func() { done <- resolveLoginPath() }()
	select {
	case got := <-done:
		if got != "" {
			t.Fatalf("a shell that printed no PATH resolved to %q", got)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("resolveLoginPath never returned: the descendant's stdout pipe was never closed")
	}
}
