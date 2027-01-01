package pageopen

import (
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"testing"
)

func TestLexicalAcceptsHomeRelativeAndPageRelativePaths(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Unix paths")
	}
	home := t.TempDir()
	pageDir := filepath.Join(home, "site")
	cases := []struct{ raw, want string }{
		{"~", home},
		{"~/Documents/a.pdf", filepath.Join(home, "Documents", "a.pdf")},
		{"notes/a.pdf", filepath.Join(pageDir, "notes", "a.pdf")},
		{filepath.Join(home, "x", "y"), filepath.Join(home, "x", "y")},
	}
	for _, c := range cases {
		got, err := Lexical(home, pageDir, c.raw)
		if err != nil {
			t.Errorf("Lexical(%q): %v", c.raw, err)
			continue
		}
		if got != c.want {
			t.Errorf("Lexical(%q) = %q, want %q", c.raw, got, c.want)
		}
	}
}

func TestLexicalRefusesOutsideHomeAndHiddenFolders(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Unix paths")
	}
	home := t.TempDir()
	pageDir := filepath.Join(home, "site")
	outside := []string{"/etc/hosts", "../../../etc/passwd"}
	for _, raw := range outside {
		if _, err := Lexical(home, pageDir, raw); !errors.Is(err, ErrOutside) {
			t.Errorf("Lexical(%q) = %v, want ErrOutside", raw, err)
		}
	}
	hidden := []string{"~/.ssh/id_rsa", "~/a/.git/config", "~/a/b/../.hidden/x.pdf"}
	for _, raw := range hidden {
		if _, err := Lexical(home, pageDir, raw); !errors.Is(err, ErrHidden) {
			t.Errorf("Lexical(%q) = %v, want ErrHidden", raw, err)
		}
	}
	bad := []string{"", "a\x00b"}
	for _, raw := range bad {
		if _, err := Lexical(home, pageDir, raw); !errors.Is(err, ErrPath) {
			t.Errorf("Lexical(%q) = %v, want ErrPath", raw, err)
		}
	}
}

func TestCheckKindAllowsOnlyDocuments(t *testing.T) {
	ok := []string{"a.PDF", "b.docx", "c.mp4", "a.rtf", "a.odt"}
	for _, p := range ok {
		if err := CheckKind(Document, p); err != nil {
			t.Errorf("CheckKind(document, %q) = %v, want nil", p, err)
		}
	}
	refused := []string{"a.html", "a.htmlclay", "a.svg", "a.command", "a.sh", "a.app", "a.zip", "a.dmg", "a.webloc", "a.docm", "a.doc", "a.xls", "a.ppt", "noext"}
	for _, p := range refused {
		if err := CheckKind(Document, p); !errors.Is(err, ErrNotDocument) {
			t.Errorf("CheckKind(document, %q) = %v, want ErrNotDocument", p, err)
		}
	}
	if err := CheckKind(Folder, "noext"); err != nil {
		t.Errorf("CheckKind(folder, noext) = %v, want nil", err)
	}
	if err := CheckKind(Reveal, "noext"); err != nil {
		t.Errorf("CheckKind(reveal, noext) = %v, want nil", err)
	}
}

func TestRealRefusesLinksIntoHiddenFoldersExecutablesAndNonFiles(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Unix paths and permissions")
	}
	home := t.TempDir()
	doc := filepath.Join(home, "doc.pdf")
	if err := os.WriteFile(doc, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	run := filepath.Join(home, "run.pdf")
	if err := os.WriteFile(run, []byte("x"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(home, ".ssh"), 0o755); err != nil {
		t.Fatal(err)
	}
	key := filepath.Join(home, ".ssh", "key.pdf")
	if err := os.WriteFile(key, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(home, "link.pdf")
	if err := os.Symlink(key, link); err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(home, "dir")
	if err := os.Mkdir(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	realHome, err := filepath.EvalSymlinks(home)
	if err != nil {
		t.Fatal(err)
	}
	got, err := Real(home, doc, Document)
	if err != nil {
		t.Fatalf("Real(doc.pdf): %v", err)
	}
	if want := filepath.Join(realHome, "doc.pdf"); got != want {
		t.Errorf("Real(doc.pdf) = %q, want %q", got, want)
	}
	if _, err := Real(home, run, Document); err == nil {
		t.Error("an executable document must be refused")
	}
	if _, err := Real(home, link, Document); !errors.Is(err, ErrHidden) {
		t.Errorf("a link into a hidden folder = %v, want ErrHidden", err)
	}
	if _, err := Real(home, dir, Document); err == nil {
		t.Error("a folder named as a document must be refused")
	}
	if _, err := Real(home, doc, Folder); err == nil {
		t.Error("a file named as a folder must be refused")
	}
	if _, err := Real(home, filepath.Join(home, "missing.pdf"), Document); err == nil {
		t.Error("a missing file must be refused")
	}
}

func TestRealRefusesHTMLClaysOwnFolders(t *testing.T) {
	home := t.TempDir()
	cfg := filepath.Join(home, "cfg")
	if err := os.MkdirAll(cfg, 0o755); err != nil {
		t.Fatal(err)
	}
	grants := filepath.Join(cfg, "grants.json")
	if err := os.WriteFile(grants, []byte("{}"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := Real(home, grants, Document, cfg); err == nil {
		t.Error("a file inside Hyperclay Desktop's own folder must be refused")
	}
	if _, err := os.Stat(filepath.Join(home, "CFG")); err == nil {
		if _, err := Real(home, filepath.Join(home, "CFG", "grants.json"), Document, cfg); err == nil {
			t.Error("a file inside Hyperclay Desktop's own folder spelled in another case must be refused")
		}
	} else {
		t.Log("this disk is case-sensitive; the other-case check is skipped")
	}
	if _, err := Real(home, grants, Document); err != nil {
		t.Errorf("Real(grants.json) without deny = %v, want nil", err)
	}
	sibling := filepath.Join(home, "cfgx")
	if err := os.MkdirAll(sibling, 0o755); err != nil {
		t.Fatal(err)
	}
	siblingDoc := filepath.Join(sibling, "a.pdf")
	if err := os.WriteFile(siblingDoc, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := Real(home, siblingDoc, Document, cfg); err != nil {
		t.Errorf("a sibling whose name starts the same = %v, want nil", err)
	}
}

func TestRealRefusesMacPackages(t *testing.T) {
	if runtime.GOOS != "darwin" {
		t.Skip("Mac packages")
	}
	home := t.TempDir()
	app := filepath.Join(home, "Tool.app")
	if err := os.MkdirAll(app, 0o755); err != nil {
		t.Fatal(err)
	}
	bundle := filepath.Join(home, "Plain", "Contents")
	if err := os.MkdirAll(bundle, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(bundle, "Info.plist"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	plain := filepath.Join(home, "Plain2")
	if err := os.MkdirAll(plain, 0o755); err != nil {
		t.Fatal(err)
	}
	if _, err := Real(home, app, Folder); err == nil {
		t.Error("an app bundle must be refused as a folder")
	}
	if _, err := Real(home, filepath.Join(home, "Plain"), Folder); err == nil {
		t.Error("a folder holding Contents/Info.plist must be refused as a folder")
	}
	if _, err := Real(home, plain, Folder); err != nil {
		t.Errorf("a plain folder = %v, want nil", err)
	}
}

func TestRealRefusesDocumentsAPageUploaded(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Unix permissions")
	}
	home := t.TempDir()
	library := filepath.Join(home, "htmlclay", "uploads", "assets-x")
	if err := os.MkdirAll(library, 0o755); err != nil {
		t.Fatal(err)
	}
	libraryDoc := filepath.Join(library, "report.docx")
	if err := os.WriteFile(libraryDoc, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	served := filepath.Join(home, "Site", "uploads", "assets-page")
	if err := os.MkdirAll(served, 0o755); err != nil {
		t.Fatal(err)
	}
	servedDoc := filepath.Join(served, "invoice.pdf")
	if err := os.WriteFile(servedDoc, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	plain := filepath.Join(home, "Docs", "assets-x")
	if err := os.MkdirAll(plain, 0o755); err != nil {
		t.Fatal(err)
	}
	plainDoc := filepath.Join(plain, "plain.pdf")
	if err := os.WriteFile(plainDoc, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	for _, p := range []string{libraryDoc, servedDoc} {
		if _, err := Real(home, p, Document); err == nil {
			t.Errorf("Real(document, %q) = nil, want refusal", p)
		}
	}
	if _, err := Real(home, plainDoc, Document); err != nil {
		t.Errorf("Real(document, %q) = %v, want nil", plainDoc, err)
	}
	if _, err := Real(home, libraryDoc, Reveal); err != nil {
		t.Errorf("Real(reveal, %q) = %v, want nil", libraryDoc, err)
	}
}
