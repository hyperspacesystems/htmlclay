//go:build darwin

package platform

import (
	"os"
	"path/filepath"
	"testing"

	"golang.org/x/sys/unix"
)

// On a real file the Mac reads the quarantine record's flags: a browser's
// download counts and keeps its digest through a save that copies the mark,
// Preview's own save (0082) counts for neither MarkDigest nor Downloaded, and a
// file with no record has no digest. Bugs that fail it: Downloaded or
// MarkDigest testing only that the attribute exists.
func TestMarkDigestReadsTheDownloadFlag(t *testing.T) {
	dir := t.TempDir()
	download, preview, plain, copied := filepath.Join(dir, "download.html"), filepath.Join(dir, "preview.html"), filepath.Join(dir, "plain.html"), filepath.Join(dir, "copied.html")
	for _, p := range []string{download, preview, plain, copied} {
		if err := os.WriteFile(p, []byte("<p>x</p>"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	if err := unix.Setxattr(download, downloadMarkAttr, []byte("0081;6720a3b1;Safari;4E1B5C2A-0000-0000-0000-000000000001"), 0); err != nil {
		t.Skipf("cannot set quarantine here: %v", err)
	}
	if err := unix.Setxattr(preview, downloadMarkAttr, []byte("0082;6720a3b1;Preview;"), 0); err != nil {
		t.Fatal(err)
	}
	mark, err := MarkDigest(download)
	if err != nil || mark == "" || !Downloaded(download) {
		t.Fatalf("a browser download: MarkDigest = %q, %v; Downloaded = %v", mark, err, Downloaded(download))
	}
	if got, err := MarkDigest(preview); err != nil || got != "" || Downloaded(preview) {
		t.Fatalf("Preview's own save: MarkDigest = %q, %v; Downloaded = %v, want neither", got, err, Downloaded(preview))
	}
	if got, err := MarkDigest(plain); err != nil || got != "" {
		t.Fatalf("a file with no record: MarkDigest = %q, %v", got, err)
	}
	if err := KeepDownloadMark(download, copied); err != nil {
		t.Fatal(err)
	}
	if got, _ := MarkDigest(copied); got != mark {
		t.Fatalf("a save that keeps the mark changed the digest: %q, want %q", got, mark)
	}
}
