//go:build darwin

package served

import (
	"bytes"
	"mime/multipart"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/panphora/htmlclay/internal/platform"
	"golang.org/x/sys/unix"
)

func TestServedSaveKeepsTheDownloadMark(t *testing.T) {
	path := filepath.Join(t.TempDir(), "page.html")
	if err := os.WriteFile(path, []byte("<p>one</p>"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := unix.Setxattr(path, "com.apple.quarantine", []byte("0081;6720a3b1;Chrome;"), 0); err != nil {
		t.Skipf("cannot set quarantine here: %v", err)
	}
	if err := atomicWriteFile(path, []byte("<p>two</p>"), nil, true); err != nil {
		t.Fatal(err)
	}
	if !platform.Downloaded(path) {
		t.Fatal("a served save erased the download mark")
	}
}

// TestServedUploadKeepsThePagesDownloadMark: a downloaded page's upload in a
// served folder carries the page's quarantine, so an Office file it stores
// opens in Protected View later. Bug that fails it: the upload stored unmarked.
func TestServedUploadKeepsThePagesDownloadMark(t *testing.T) {
	s := guardV2NoService(t)
	s.put(t, guardV2Doc("List", "note", "a"))
	if err := unix.Setxattr(s.docPath(), "com.apple.quarantine", []byte("0081;6720a3b1;Chrome;"), 0); err != nil {
		t.Skipf("cannot set quarantine here: %v", err)
	}
	var body bytes.Buffer
	mw := multipart.NewWriter(&body)
	part, err := mw.CreateFormFile("file", "report.docx")
	if err != nil {
		t.Fatal(err)
	}
	_, _ = part.Write([]byte("macro"))
	_ = mw.Close()
	answer := s.send(t, true, "POST", "/_/upload", mw.FormDataContentType(), body.String(), nil)
	if answer.status != 200 {
		t.Fatalf("upload answered %s", answer)
	}
	var stored []string
	_ = filepath.WalkDir(s.dir, func(path string, d os.DirEntry, err error) error {
		if err == nil && !d.IsDir() && strings.HasPrefix(d.Name(), "report-") && strings.HasSuffix(d.Name(), ".docx") {
			stored = append(stored, path)
		}
		return nil
	})
	if len(stored) != 1 {
		t.Fatalf("stored uploads = %v, want one", stored)
	}
	if !platform.Downloaded(stored[0]) {
		t.Fatal("a downloaded page's upload lost the download mark")
	}
}
