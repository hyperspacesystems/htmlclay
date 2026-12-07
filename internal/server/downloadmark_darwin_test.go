//go:build darwin

package server

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/panphora/htmlclay/internal/platform"
	"golang.org/x/sys/unix"
)

func TestSaveKeepsTheDownloadMark(t *testing.T) {
	path := filepath.Join(t.TempDir(), "page.html")
	if err := os.WriteFile(path, []byte("<p>one</p>"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := unix.Setxattr(path, "com.apple.quarantine", []byte("0081;6720a3b1;Chrome;"), 0); err != nil {
		t.Skipf("cannot set quarantine here: %v", err)
	}
	if err := atomicWriteFile(path, []byte("<p>two</p>")); err != nil {
		t.Fatal(err)
	}
	if got, _ := os.ReadFile(path); string(got) != "<p>two</p>" {
		t.Fatalf("saved %q", got)
	}
	if !platform.Downloaded(path) {
		t.Fatal("a save erased the download mark")
	}
}

// TestUploadKeepsThePagesDownloadMark: a downloaded page's upload carries the
// page's quarantine, so an Office file it stores opens in Protected View when
// the person opens it later; a page that was not downloaded stores an unmarked
// file. Bug that fails it: the upload stored with no mark (macros run).
func TestUploadKeepsThePagesDownloadMark(t *testing.T) {
	srv, f, _ := setupHandlerTest(t)
	w := postUpload(t, srv, f.Token, "plain.docx", []byte("own"))
	plain := decodeUpload(t, w)
	if !plain.OK || len(plain.Uploads) != 1 {
		t.Fatalf("upload: %s", w.Body.String())
	}
	if platform.Downloaded(filepath.Join(srv.uploadsDir, assetsFolderName(f.AbsPath), plain.Uploads[0].Name)) {
		t.Fatal("a page that was not downloaded stored a marked upload")
	}

	if err := unix.Setxattr(f.AbsPath, "com.apple.quarantine", []byte("0081;6720a3b1;Chrome;"), 0); err != nil {
		t.Skipf("cannot set quarantine here: %v", err)
	}
	w = postUpload(t, srv, f.Token, "report.docx", []byte("macro"))
	marked := decodeUpload(t, w)
	if !marked.OK || len(marked.Uploads) != 1 {
		t.Fatalf("upload: %s", w.Body.String())
	}
	if !platform.Downloaded(filepath.Join(srv.uploadsDir, assetsFolderName(f.AbsPath), marked.Uploads[0].Name)) {
		t.Fatal("a downloaded page's upload lost the download mark")
	}
}
