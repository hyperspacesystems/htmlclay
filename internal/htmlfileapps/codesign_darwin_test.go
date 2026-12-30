//go:build darwin && cgo

package htmlfileapps

import (
	"bufio"
	"errors"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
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

// TeamID reads the team out of a signature: none for code signed ad hoc or by
// Apple, and the identity's team for code a team signed (checked when
// HTMLFILEAPP_TEST_SIGN_IDENTITY names a Developer ID on this Mac). Bugs that
// fail it: reading the identifier, or an error for code with no team, which
// would turn HTML file apps off in an unsigned build.
func TestTeamIDOfSignedCode(t *testing.T) {
	adhoc := filepath.Join(t.TempDir(), "adhoc")
	if err := copyFile("/usr/bin/true", adhoc, 0o755); err != nil {
		t.Fatal(err)
	}
	if out, err := exec.Command("/usr/bin/codesign", "--force", "--sign", "-", "--identifier", "com.htmlclay.framework.app-host", adhoc).CombinedOutput(); err != nil {
		t.Fatalf("codesign: %v %s", err, out)
	}
	for _, path := range []string{adhoc, "/usr/bin/true"} {
		if team, err := TeamID(path); err != nil || team != "" {
			t.Fatalf("TeamID(%s) = %q, %v, want no team", path, team, err)
		}
	}
	if _, err := TeamID(filepath.Join(t.TempDir(), "missing")); err == nil {
		t.Fatal("TeamID of a missing file did not fail")
	}
	identity := os.Getenv("HTMLFILEAPP_TEST_SIGN_IDENTITY")
	m := regexp.MustCompile(`\(([A-Z0-9]{10})\)$`).FindStringSubmatch(identity)
	if m == nil {
		return
	}
	signed := filepath.Join(t.TempDir(), "signed")
	if err := copyFile("/usr/bin/true", signed, 0o755); err != nil {
		t.Fatal(err)
	}
	if out, err := exec.Command("/usr/bin/codesign", "--force", "--sign", identity, "--timestamp=none", "--identifier", "com.htmlclay.framework.app-host", signed).CombinedOutput(); err != nil {
		t.Fatalf("codesign: %v %s", err, out)
	}
	if team, err := TeamID(signed); err != nil || team != m[1] {
		t.Fatalf("TeamID = %q, %v, want %s", team, err, m[1])
	}
}
