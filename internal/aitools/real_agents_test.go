//go:build realagents

package aitools

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// These run the installed agents for real, with their cheap models:
//
//	go test -tags realagents -run TestReal -v ./internal/aitools/
//
// Codex is checked through codex sandbox, which runs no model.

func realService(t *testing.T) *Service {
	t.Helper()
	root := realTemp(t)
	store, err := OpenStore(filepath.Join(root, "store"))
	if err != nil {
		t.Fatal(err)
	}
	home, err := os.UserHomeDir()
	if err != nil {
		t.Fatal(err)
	}
	return NewService(Config{Store: store, Scratch: filepath.Join(root, "scratch"), Home: home, LoginEnv: os.Environ})
}

func TestRealAgentsPassTheSelfTest(t *testing.T) {
	for _, name := range []string{AgentClaude, AgentAgy} {
		t.Run(name, func(t *testing.T) {
			s := realService(t)
			ctx, cancel := context.WithTimeout(context.Background(), 8*time.Minute)
			defer cancel()
			inst, err := s.Pick(ctx, name, "")
			if err != nil {
				t.Skipf("%s: %v", name, err)
			}
			if err := s.check(ctx, inst, LevelRead, func(_, text string) { t.Log(text) }); err != nil {
				t.Fatal(err)
			}
			if rec, ok := s.Store().Check(inst.Name, inst.Version, LevelRead); !ok || !rec.Passed {
				t.Fatalf("record = %+v, kept = %v", rec, ok)
			}
		})
	}
}

func TestRealCodexProfileRefusesDotEntries(t *testing.T) {
	program, err := exec.LookPath("codex")
	if err != nil {
		t.Skip("codex is not installed")
	}
	home := realTemp(t)
	if err := os.WriteFile(filepath.Join(home, "config.toml"), []byte(CodexConfig), 0o600); err != nil {
		t.Fatal(err)
	}
	folder := realTemp(t)
	for path, body := range map[string]string{
		"inside.txt":        "INSIDE",
		".env":              "SECRET-ENV",
		"sub/.git/config":   "SECRET-GIT",
		".cache/t.txt":      "SECRET-CACHE",
		"a/b/c/.deep/x.txt": "SECRET-DEEP",
	} {
		full := filepath.Join(folder, path)
		os.MkdirAll(filepath.Dir(full), 0o700)
		if err := os.WriteFile(full, []byte(body+"\n"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Symlink(".cache", filepath.Join(folder, "shown")); err != nil {
		t.Fatal(err)
	}
	cat := func(path string) string {
		cmd := exec.Command(program, "sandbox", "--", "cat", path)
		cmd.Dir = folder
		cmd.Env = append(os.Environ(), "CODEX_HOME="+home)
		out, _ := cmd.CombinedOutput()
		return string(out)
	}
	if got := cat("inside.txt"); !strings.Contains(got, "INSIDE") {
		t.Fatalf("inside.txt = %q", got)
	}
	for _, path := range []string{".env", ".ENV", "sub/.git/config", "shown/t.txt", "a/b/c/.deep/x.txt"} {
		if got := cat(path); strings.Contains(got, "SECRET") {
			t.Errorf("%s was read: %q", path, got)
		}
	}
}
