//go:build linux

package platform

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/panphora/htmlclay/packaging"
)

func TestSetHTMLOpenWithRewritesTheDesktopFile(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("XDG_DATA_HOME", dir)
	path := filepath.Join(dir, "applications", desktopID)
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	original := "[Desktop Entry]\nName=Hyperclay Desktop\nMimeType=application/x-htmlclay;text/html;\nExec=htmlclay %U\n"
	if err := os.WriteFile(path, []byte(original), 0o644); err != nil {
		t.Fatal(err)
	}

	if err := setHTMLOpenWith("", false); err != nil {
		t.Fatalf("setHTMLOpenWith(false): %v", err)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	want := strings.Replace(original, "MimeType=application/x-htmlclay;text/html;", "MimeType=application/x-htmlclay;", 1)
	if string(data) != want {
		t.Fatalf("desktop file after off:\n%s\nwant:\n%s", data, want)
	}

	if err := setHTMLOpenWith("", true); err != nil {
		t.Fatalf("setHTMLOpenWith(true): %v", err)
	}
	data, err = os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if string(data) != original {
		t.Fatalf("desktop file after on:\n%s\nwant:\n%s", data, original)
	}
}

func TestAnUpdatedCopyShowsTheNewName(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("XDG_DATA_HOME", dir)
	entry := filepath.Join(dir, "applications", desktopID)
	mime := filepath.Join(dir, "mime", "packages", "htmlclay-mime.xml")
	files := map[string][2]string{
		entry: {
			"[Desktop Entry]\nName=" + oldAppName + "\nMimeType=application/x-htmlclay;\nExec=\"/home/a/.local/bin/htmlclay\" %f\n",
			"[Desktop Entry]\nName=Hyperclay Desktop\nMimeType=application/x-htmlclay;\nExec=\"/home/a/.local/bin/htmlclay\" %f\n",
		},
		mime: {
			"<mime-info><comment>" + oldAppName + " File</comment>\n    " + oldGlob + "\n</mime-info>\n",
			"<mime-info><comment>Hyperclay Desktop File</comment>\n    " + newGlob + "\n    " + oldGlob + "\n</mime-info>\n",
		},
		filepath.Join(dir, "htmlclay", "release", "uninstall.sh"): {
			"rm -f \"$BIN_DIR/htmlclay\"\n",
			string(packaging.Uninstall),
		},
	}
	for path, text := range files {
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(text[0]), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	if err := registerFileTypes("", FileTypeOptions{}); err != nil {
		t.Fatal(err)
	}
	for path, text := range files {
		if got, _ := os.ReadFile(path); string(got) != text[1] {
			t.Fatalf("%s:\n%s\nwant:\n%s", path, got, text[1])
		}
	}

	if err := registerFileTypes("", FileTypeOptions{}); err != nil {
		t.Fatal(err)
	}
	if got, _ := os.ReadFile(mime); string(got) != files[mime][1] {
		t.Fatalf("a second start changed the file type again:\n%s", got)
	}

	own := "[Desktop Entry]\nName=My editor\n"
	if err := os.WriteFile(entry, []byte(own), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(mime); err != nil {
		t.Fatal(err)
	}
	if err := registerFileTypes("", FileTypeOptions{}); err != nil {
		t.Fatal(err)
	}
	if got, _ := os.ReadFile(entry); string(got) != own {
		t.Fatalf("a name the person chose was replaced: %s", got)
	}
}
