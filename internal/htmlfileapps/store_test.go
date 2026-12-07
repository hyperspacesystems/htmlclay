package htmlfileapps

import (
	"bytes"
	"image/png"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

// Records survive a reopen. On the Mac a record whose launcher was thrown away no
// longer counts as installed, whether it is gone or still sits in the Trash; on
// Windows and Linux the record is the app and still counts. Bugs that fail it:
// Put not writing the file, ForDocument trusting the record without looking at
// the launcher on the Mac, LauncherPresent no longer refusing /.Trash/ paths, or
// Windows and Linux losing an app whose shortcut is gone.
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
	info, err := os.Stat(filepath.Join(Dir(config), "installed-v2.json"))
	if err != nil || info.Mode().Perm() != 0o600 {
		t.Fatalf("installed-v2.json mode: %v %v", info, err)
	}
	if err := os.RemoveAll(launcher); err != nil {
		t.Fatal(err)
	}
	mac := runtime.GOOS == "darwin"
	if _, ok := again.ForDocument("/Users/x/notes.htmlclay"); ok == mac {
		t.Fatalf("a record whose launcher is gone counts as installed = %v on %s", ok, runtime.GOOS)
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
	if _, ok := again.ForDocument("/Users/x/trashed.htmlclay"); ok == mac {
		t.Fatalf("a launcher sitting in the Trash counts as installed = %v on %s", ok, runtime.GOOS)
	}
}

// A file written for a newer reader is refused rather than rewritten.
// Bug that fails it: dropping the minReader check, which would misread fields
// whose meaning changed.
func TestOpenStoreRefusesAnotherVersion(t *testing.T) {
	config := t.TempDir()
	if err := os.MkdirAll(Dir(config), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(Dir(config), "installed-v2.json"), []byte(`{"version":3,"minReader":3,"apps":[]}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := OpenStore(config); err == nil {
		t.Fatal("a file for readers of version 3 was accepted")
	}
}

// SafeName strips bidi overrides, isolates, directional marks, zero-width
// characters and line separators as well as ASCII control characters so a
// <title> cannot disguise an app's name in launchers or trust questions.
// Bug that fails it: cleanName checking only unicode.IsControl(r).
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
		"Safe\u202Elive\u200DApp\u202C":  "SafeliveApp",
		"\uFEFF\u2066Invoice\u2069\u200B\u200F\u2028Tool": "InvoiceTool",
		"\u202E\u200D\u200B\uFEFF":                        "fallback",
		"Soft\u00ADHyphen\u2061App":                       "SoftHyphenApp",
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
		{"\u202E.secret\u200D", "secret"},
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

// An app list reads back sorted, an update is written, a missing id is ErrNoApp
// and names compare ignoring case. Bugs that fail it: Update not writing the
// file, List not sorting, or NameTaken counting the record being renamed.
func TestStoreListUpdateAndNameTaken(t *testing.T) {
	config := t.TempDir()
	s, err := OpenStore(config)
	if err != nil {
		t.Fatal(err)
	}
	ids := map[string]string{}
	for _, name := range []string{"b", "A", "c"} {
		id := NewID()
		ids[name] = id
		launcher := filepath.Join(t.TempDir(), name+".app")
		if err := os.MkdirAll(launcher, 0o755); err != nil {
			t.Fatal(err)
		}
		r := Record{ID: id, Name: name, DocumentPath: "/Users/x/" + name + ".htmlclay", LauncherPath: launcher, InstalledAt: time.Now().UTC()}
		if err := s.Put(r); err != nil {
			t.Fatal(err)
		}
	}
	var names []string
	for _, r := range s.List() {
		names = append(names, r.Name)
	}
	if strings.Join(names, ",") != "A,b,c" {
		t.Fatalf("List = %v", names)
	}
	if !s.NameTaken("B", ids["A"]) {
		t.Fatal("NameTaken should be case-insensitive")
	}
	if s.NameTaken("B", ids["b"]) {
		t.Fatal("NameTaken should exclude the record being renamed")
	}
	if _, err := s.Update(ids["b"], func(r *Record) { r.Name = "B2" }); err != nil {
		t.Fatal(err)
	}
	again, err := OpenStore(config)
	if err != nil {
		t.Fatal(err)
	}
	got, ok := again.Get(ids["b"])
	if !ok || got.Name != "B2" {
		t.Fatalf("after reopen = %+v, %v", got, ok)
	}
	if _, err := s.Update("0000000000000000", func(r *Record) {}); err != ErrNoApp {
		t.Fatalf("Update unknown = %v", err)
	}
}

// Only a launcher's own bundle ID names launcher data folders. Bugs that fail
// it: AppDataPaths without the prefix check, which could delete a shared folder
// such as ~/Library/WebKit.
func TestAppDataPathsOnlyForLauncherIDs(t *testing.T) {
	home := t.TempDir()
	for _, id := range []string{"", "com.apple.Safari", BundleIDPrefix + "zz"} {
		if got := AppDataPaths(home, id); got != nil {
			t.Fatalf("AppDataPaths(%q) = %v", id, got)
		}
	}
	paths := AppDataPaths(home, BundleIDPrefix+"0123456789abcdef")
	if len(paths) != 6 {
		t.Fatalf("paths = %v", paths)
	}
	lib := filepath.Join(home, "Library")
	for _, p := range paths {
		if !strings.HasPrefix(p, lib+string(filepath.Separator)) {
			t.Fatalf("%s not under %s", p, lib)
		}
	}
}

// InstallIDOf reads the id back out of a launcher's Info.plist. Bugs that fail
// it: reading the wrong key, or the plist writing a different spelling.
func TestInstallIDOf(t *testing.T) {
	bundle := filepath.Join(t.TempDir(), "Notes.app")
	contents := filepath.Join(bundle, "Contents")
	if err := os.MkdirAll(contents, 0o755); err != nil {
		t.Fatal(err)
	}
	id := "0123456789abcdef"
	info := LauncherInfo{ID: id, Name: "Notes", HostBundleID: "com.htmlclay.dev", HostAppPath: "/Applications/HTML Clay.app", SocketPath: "/tmp/s.sock", OwnerUID: "501"}
	if err := os.WriteFile(filepath.Join(contents, "Info.plist"), InfoPlist(info), 0o644); err != nil {
		t.Fatal(err)
	}
	if got := InstallIDOf(bundle); got != id {
		t.Fatalf("InstallIDOf = %q", got)
	}
	if got := InstallIDOf(filepath.Join(t.TempDir(), "Gone.app")); got != "" {
		t.Fatalf("InstallIDOf missing = %q", got)
	}
}

// Store.ForDocument matches case-variant spellings of the same file on
// case-insensitive volumes (macOS APFS / Windows NTFS) so a mixed-case URL
// cannot bypass app lookup. Bug that fails it: comparing r.DocumentPath == absPath.
func TestStoreForDocumentCaseVariant(t *testing.T) {
	dir := t.TempDir()
	lower := filepath.Join(dir, "planner.htmlclay")
	upper := filepath.Join(dir, "PLANNER.htmlclay")
	if err := os.WriteFile(lower, []byte("<html></html>"), 0o644); err != nil {
		t.Fatal(err)
	}
	fi1, err1 := os.Stat(lower)
	fi2, err2 := os.Stat(upper)
	if err1 != nil || err2 != nil || !os.SameFile(fi1, fi2) {
		t.Skip("filesystem is case-sensitive")
	}
	launcher := filepath.Join(t.TempDir(), "Planner.app")
	if err := os.MkdirAll(launcher, 0o755); err != nil {
		t.Fatal(err)
	}
	s, err := OpenStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	rec := Record{ID: NewID(), Name: "Planner", DocumentPath: lower, LauncherPath: launcher, InstalledAt: time.Now().UTC()}
	if err := s.Put(rec); err != nil {
		t.Fatal(err)
	}
	got, ok := s.ForDocument(upper)
	if !ok || got.ID != rec.ID {
		t.Fatalf("ForDocument(%q) = (%+v, %v), want %s", upper, got, ok, rec.ID)
	}
}
