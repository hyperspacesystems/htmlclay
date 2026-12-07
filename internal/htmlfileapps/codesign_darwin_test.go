//go:build darwin

package htmlfileapps

import (
	"bufio"
	"errors"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// The test binary is signed by the Go linker, so it has a code hash of its own. It
// connects to its own socket: the right hash is admitted, a wrong one is refused.
// Bug that fails it: VerifyPeer returning nil without checking the requirement.
func TestVerifyPeerAdmitsOnlyTheRecordedHash(t *testing.T) {
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	own, err := CDHash(exe)
	if err != nil {
		t.Fatalf("CDHash(test binary): %v", err)
	}
	if !cdhashShape.MatchString(own) {
		t.Fatalf("CDHash = %q, want 40 hex", own)
	}
	sock := filepath.Join(shortTempDir(t), "v.sock")
	ln, err := net.Listen("unix", sock)
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	results := make(chan error, 2)
	go func() {
		for _, want := range []string{own, strings.Repeat("ab", 20)} {
			conn, err := ln.Accept()
			if err != nil {
				results <- err
				return
			}
			results <- VerifyPeer(conn, want)
			conn.Close()
		}
	}()
	for i := 0; i < 2; i++ {
		c, err := net.Dial("unix", sock)
		if err != nil {
			t.Fatal(err)
		}
		bufio.NewReader(c).ReadString('\n')
		c.Close()
	}
	if err := <-results; err != nil {
		t.Fatalf("own hash refused: %v", err)
	}
	if err := <-results; !errors.Is(err, ErrPeerRefused) {
		t.Fatalf("wrong hash: got %v, want ErrPeerRefused", err)
	}
}

func TestVerifyPeerRefusesAnEmptyRecord(t *testing.T) {
	if err := VerifyPeer(nil, ""); !errors.Is(err, ErrPeerRefused) {
		t.Fatalf("empty record: got %v, want ErrPeerRefused", err)
	}
}

func shortTempDir(t *testing.T) string {
	t.Helper()
	dir, err := os.MkdirTemp("/tmp", "dapp")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })
	return dir
}
