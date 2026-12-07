package config

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/panphora/htmlclay/internal/platform"
)

func TestSharedFolderFollowsTheFolderAndSaves(t *testing.T) {
	base := t.TempDir()
	cfg, _, err := LoadFrom(base, platform.DirIdentity)
	if err != nil {
		t.Fatal(err)
	}
	root := t.TempDir()
	team := filepath.Join(root, "Team")
	inner := filepath.Join(team, "inner")
	if err := os.MkdirAll(inner, 0o755); err != nil {
		t.Fatal(err)
	}
	app := filepath.Join(inner, "app.html")
	if cfg.SharedOn(app, platform.DirIdentity) {
		t.Fatal("shared with no switch")
	}
	if err := cfg.SetShared(team, "Dropbox", true, platform.DirIdentity); err != nil {
		t.Fatal(err)
	}
	if !cfg.SharedOn(app, platform.DirIdentity) {
		t.Fatal("a file inside a folder with the switch on is not shared")
	}
	if err := cfg.SetShared(inner, "Dropbox", false, platform.DirIdentity); err != nil {
		t.Fatal(err)
	}
	if cfg.SharedOn(app, platform.DirIdentity) {
		t.Fatal("the nearer folder's off did not win")
	}
	if err := cfg.SetShared(inner, "Dropbox", true, platform.DirIdentity); err != nil {
		t.Fatal(err)
	}

	renamed := filepath.Join(root, "Team renamed")
	if err := os.Rename(team, renamed); err != nil {
		t.Fatal(err)
	}
	moved := filepath.Join(renamed, "inner", "app.html")
	if !cfg.SharedOn(moved, platform.DirIdentity) {
		t.Fatal("the switch did not follow the renamed folder")
	}
	if err := cfg.Save(); err != nil {
		t.Fatal(err)
	}
	again, _, err := LoadFrom(base, platform.DirIdentity)
	if err != nil {
		t.Fatal(err)
	}
	f, ok := again.SharedFolderFor(filepath.Join(renamed, "inner"), platform.DirIdentity)
	if !ok || !f.On || f.Service != "Dropbox" || f.Path != filepath.Join(renamed, "inner") {
		t.Fatalf("after reload: %+v, %v", f, ok)
	}

}
