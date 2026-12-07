package syncdetect

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func write(t *testing.T, path, data string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(data), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestDetectNamesTheServiceThatSharesAFolder(t *testing.T) {
	home := t.TempDir()
	remote := "[core]\n\tbare = false\n[remote \"origin\"]\n\turl = git@github.com:someone/notes.git\n"
	write(t, filepath.Join(home, "code", "notes", ".git", "config"), remote)
	write(t, filepath.Join(home, "code", "local-only", ".git", "config"), "[core]\n\tbare = false\n")
	write(t, filepath.Join(home, "code", "https-remote", ".git", "config"), "[remote \"upstream\"]\n\turl = https://GitLab.com/a/b.git\n")
	write(t, filepath.Join(home, "repos", "main", ".git", "config"), remote)
	write(t, filepath.Join(home, "repos", "main", ".git", "worktrees", "wt", "commondir"), "../..\n")
	write(t, filepath.Join(home, "scratch", "wt", ".git"), "gitdir: "+filepath.Join(home, "repos", "main", ".git", "worktrees", "wt")+"\n")
	write(t, filepath.Join(home, "Dropbox", "code", "dev", ".git", "config"), "[core]\n")

	cases := []struct {
		dir     string
		service string
	}{
		{"Dropbox/apps", "Dropbox"},
		{"Google Drive/My Drive/apps", "Google Drive"},
		{"OneDrive/Documents", "OneDrive"},
		{"OneDrive - Contoso/team", "OneDrive - Contoso"},
		{"Box/shared", "Box"},
		{"Nextcloud", "Nextcloud"},
		{"Library/Mobile Documents/com~apple~CloudDocs/apps", "iCloud Drive"},
		{"Library/CloudStorage/GoogleDrive-a@b.c/My Drive", "GoogleDrive"},
		{"Library/CloudStorage/Dropbox/apps", "Dropbox"},
		{"code/notes/pages", "git: github.com"},
		{"code/https-remote", "git: gitlab.com"},
		{"scratch/wt/pages", "git: github.com"},
		{"Dropbox/code/dev", "Dropbox"},
		{"Dropbox (Acme)/apps", "Dropbox (Acme)"},
		{"Dropbox (Personal)", "Dropbox (Personal)"},
		{"code/local-only/pages", ""},
		{"Sync/apps", ""},
		{"Documents/apps", ""},
		{"Library/Mobile Documents/other", ""},
		{"Projects/Dropbox/apps", ""},
	}
	for _, c := range cases {
		dir := filepath.Join(home, filepath.FromSlash(c.dir))
		service, ok := Detect(dir, home)
		if service != c.service || ok != (c.service != "") {
			t.Errorf("Detect(%s) = %q, %v; want %q", c.dir, service, ok, c.service)
		}
	}
	if service, ok := Detect(filepath.Dir(home), home); ok {
		t.Errorf("a folder above home is shared by %q", service)
	}
}

// TestDetectIgnoresAGitRepositoryAtHome: dotfiles kept as a repository at home
// share the files git tracks, not every folder below home. The bug that fails
// it: byGit run on home itself, naming "git: github.com" for every folder.
func TestDetectIgnoresAGitRepositoryAtHome(t *testing.T) {
	home := t.TempDir()
	write(t, filepath.Join(home, ".git", "config"), "[remote \"origin\"]\n\turl = git@github.com:someone/dotfiles.git\n")
	for _, dir := range []string{"Documents/apps", "notes"} {
		if service, ok := Detect(filepath.Join(home, filepath.FromSlash(dir)), home); ok {
			t.Errorf("Detect(%s) = %q under a dotfiles repository at home, want none", dir, service)
		}
	}
	if service, _ := Detect(filepath.Join(home, "Dropbox", "apps"), home); service != "Dropbox" {
		t.Errorf("Detect(Dropbox/apps) = %q under a dotfiles repository at home, want Dropbox", service)
	}
}

// TestDetectFoldsCaseWhereTheFileSystemDoes finds a Dropbox folder when the
// home path is spelled in another case, as a Mac or Windows path can be.
// Bug: the home check compared case, so the folder read as not shared.
func TestDetectFoldsCaseWhereTheFileSystemDoes(t *testing.T) {
	home := filepath.Join(t.TempDir(), "Ann")
	dir := filepath.Join(home, "Dropbox", "apps")
	write(t, filepath.Join(dir, "a.html"), "")
	otherCase := strings.ToUpper(home)
	old := goos
	t.Cleanup(func() { goos = old })
	goos = "linux"
	if _, ok := Detect(dir, otherCase); ok {
		t.Fatal("linux folded case")
	}
	for _, g := range []string{"darwin", "windows"} {
		goos = g
		if service, ok := Detect(dir, otherCase); !ok || service != "Dropbox" {
			t.Fatalf("%s: Detect with home in another case = %q, %v; want Dropbox", g, service, ok)
		}
	}
}

func TestDetectFollowsAMovedOneDriveOnWindows(t *testing.T) {
	home := t.TempDir()
	moved := filepath.Join(home, "Work", "Contoso files")
	t.Setenv("OneDriveCommercial", moved)
	dir := filepath.Join(moved, "apps")
	old := goos
	t.Cleanup(func() { goos = old })
	goos = "linux"
	if _, ok := Detect(dir, home); ok {
		t.Fatal("the Windows variable counted on linux")
	}
	goos = "windows"
	if service, ok := Detect(dir, home); !ok || service != "OneDrive" {
		t.Fatalf("Detect(moved OneDrive) = %q, %v; want OneDrive", service, ok)
	}
}
