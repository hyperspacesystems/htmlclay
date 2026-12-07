package docapps

import (
	"bytes"
	"image/png"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// Records survive a reopen, and a record whose launcher was thrown away no longer
// counts as installed, whether it is gone or still sits in the Trash. Bugs that
// fail it: Put not writing the file, ForDocument trusting the record without
// looking at the launcher, or launcherPresent no longer refusing /.Trash/ paths.
func TestStoreRoundTripAndThrownAwayLauncher(t *testing.T) {
	config := t.TempDir()
	launcher := filepath.Join(t.TempDir(), "Notes.app")
	if err := os.MkdirAll(launcher, 0o755); err != nil {
		t.Fatal(err)
	}
	s, err := OpenStore(config)
	if err != nil {
		t.Fatal(err)
	}
	r := Record{ID: NewID(), Name: "Notes", DocumentPath: "/Users/x/notes.htmlclay", LauncherPath: launcher, InstalledAt: time.Now().UTC()}
	if err := s.Put(r); err != nil {
		t.Fatal(err)
	}
	again, err := OpenStore(config)
	if err != nil {
		t.Fatal(err)
	}
	got, ok := again.ForDocument("/Users/x/notes.htmlclay")
	if !ok || got.ID != r.ID {
		t.Fatalf("ForDocument after reopen = %+v, %v", got, ok)
	}
	info, err := os.Stat(filepath.Join(Dir(config), "installed.json"))
	if err != nil || info.Mode().Perm() != 0o600 {
		t.Fatalf("installed.json mode: %v %v", info, err)
	}
	if err := os.RemoveAll(launcher); err != nil {
		t.Fatal(err)
	}
	if _, ok := again.ForDocument("/Users/x/notes.htmlclay"); ok {
		t.Fatal("a record whose launcher is gone still counts as installed")
	}
	if _, ok := again.Get(r.ID); !ok {
		t.Fatal("Get must still find the record by id")
	}
	trashed := filepath.Join(t.TempDir(), ".Trash", "Notes.app")
	if err := os.MkdirAll(trashed, 0o755); err != nil {
		t.Fatal(err)
	}
	inTrash := Record{ID: NewID(), Name: "Notes", DocumentPath: "/Users/x/trashed.htmlclay", LauncherPath: trashed, InstalledAt: time.Now().UTC()}
	if err := again.Put(inTrash); err != nil {
		t.Fatal(err)
	}
	if _, ok := again.ForDocument("/Users/x/trashed.htmlclay"); ok {
		t.Fatal("a launcher sitting in the Trash still counts as installed")
	}
}

// A file from a newer HTML Clay is refused rather than rewritten.
// Bug that fails it: dropping the version check, which would silently drop fields.
func TestOpenStoreRefusesAnotherVersion(t *testing.T) {
	config := t.TempDir()
	if err := os.MkdirAll(Dir(config), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(Dir(config), "installed.json"), []byte(`{"version":2,"apps":[]}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := OpenStore(config); err == nil {
		t.Fatal("version 2 was accepted")
	}
}

func TestSafeName(t *testing.T) {
	cases := map[string]string{
		"Focus Timer":                    "Focus Timer",
		"../../etc/passwd":               "-..-etc-passwd",
		"  .hidden  ":                    "hidden",
		"a\x00b\tc":                      "abc",
		"":                               "fallback",
		"Q3: plan / budget":              "Q3- plan - budget",
		strings.Repeat("a", 70):          strings.Repeat("a", 64),
		strings.Repeat("a", 63) + " bcd": strings.Repeat("a", 63),
	}
	for in, want := range cases {
		if got := SafeName(in, "fallback"); got != want {
			t.Errorf("SafeName(%q) = %q, want %q", in, got, want)
		}
	}
	// An untitled document's file name is cleaned the same way, so it never makes a hidden or nameless app.
	for _, c := range []struct{ fallback, want string }{
		{".notes", "notes"},
		{"Q3: plan", "Q3- plan"},
		{"..", "Untitled"},
	} {
		if got := SafeName("", c.fallback); got != c.want {
			t.Errorf("SafeName(\"\", %q) = %q, want %q", c.fallback, got, c.want)
		}
	}
}

// The icon is an ICNS container with three PNG sizes macOS reads.
// Bug that fails it: a wrong chunk length, which Finder shows as a blank icon.
func TestICNSHoldsThreePNGs(t *testing.T) {
	img, err := Monogram("Focus Timer")
	if err != nil {
		t.Fatal(err)
	}
	data, err := ICNS(img)
	if err != nil {
		t.Fatal(err)
	}
	if string(data[:4]) != "icns" || int(be32(data[4:8])) != len(data) {
		t.Fatalf("bad header or total length")
	}
	sizes := []int{}
	for at := 8; at < len(data); {
		kind, n := string(data[at:at+4]), int(be32(data[at+4:at+8]))
		cfg, err := png.DecodeConfig(bytes.NewReader(data[at+8 : at+n]))
		if err != nil {
			t.Fatalf("%s: %v", kind, err)
		}
		sizes = append(sizes, cfg.Width)
		at += n
	}
	if len(sizes) != 3 || sizes[0] != 256 || sizes[1] != 512 || sizes[2] != 1024 {
		t.Fatalf("sizes %v", sizes)
	}
}

func be32(b []byte) uint32 {
	return uint32(b[0])<<24 | uint32(b[1])<<16 | uint32(b[2])<<8 | uint32(b[3])
}
