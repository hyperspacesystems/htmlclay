package htmlfileapps

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
)

// The launch message carries whose app it is, its address, its reach and its
// window key under the names the window side reads, and leaves out each one
// it does not have, so an older window that knows none of them reads the same
// message. The window key is the same across restarts for one app, differs
// between apps, and its secret file is private. Launches that ask for the
// secret at once on a first start all get the one stored, and a secret that
// cannot be read is an error, never replaced. Bugs that fail it: renaming a
// key, a key without omitempty, a key that changes every launch (an open
// window could not reload), a secret file others can read, two first launches
// each making a secret (a window keeps a key no stored secret gives), or a
// read error making a new secret.
func TestLaunchFieldsAndWindowKey(t *testing.T) {
	full, err := json.Marshal(Launch{Type: "launch", Owner: string(OwnerElsewhere), Address: "htmlclay-fig", Reach: []string{"https://api.example.com"}, WindowKey: "k"})
	if err != nil {
		t.Fatal(err)
	}
	if want := `{"type":"launch","owner":"elsewhere","address":"htmlclay-fig","reach":["https://api.example.com"],"windowKey":"k"}`; string(full) != want {
		t.Fatalf("launch = %s, want %s", full, want)
	}
	bare, err := json.Marshal(Launch{Type: "launch"})
	if err != nil {
		t.Fatal(err)
	}
	if string(bare) != `{"type":"launch"}` {
		t.Fatalf("a launch with none of them = %s", bare)
	}
	if moved, _ := json.Marshal(Moved("/new.html", "/x/new.html")); string(moved) != `{"type":"moved","path":"/new.html","file":"/x/new.html"}` {
		t.Fatalf("moved frame = %s", moved)
	}
	if movedNoFile, _ := json.Marshal(Moved("/new.html", "")); string(movedNoFile) != `{"type":"moved","path":"/new.html"}` {
		t.Fatalf("moved frame without file = %s", movedNoFile)
	}

	config := t.TempDir()
	secret, err := WindowSecret(config)
	if err != nil || len(secret) != 32 {
		t.Fatalf("WindowSecret = %d bytes, %v", len(secret), err)
	}
	info, err := os.Stat(filepath.Join(Dir(config), "window-secret"))
	if err != nil || !privateMode(info) {
		t.Fatalf("window-secret: %v, %v", info, err)
	}
	again, err := WindowSecret(config)
	if err != nil || !bytes.Equal(again, secret) {
		t.Fatal("a second start made a new secret")
	}
	key := WindowKey(secret, "0123456789abcdef")
	if len(key) != 32 || strings.Trim(key, "0123456789abcdef") != "" {
		t.Fatalf("WindowKey = %q, want 32 hex characters", key)
	}
	if WindowKey(again, "0123456789abcdef") != key || WindowKey(secret, "fedcba9876543210") == key {
		t.Fatal("the key is not one per app and secret")
	}

	for round := range 20 {
		config := t.TempDir()
		got := make([][]byte, 4)
		var wg sync.WaitGroup
		for i := range got {
			wg.Add(1)
			go func() {
				defer wg.Done()
				got[i], _ = WindowSecret(config)
			}()
		}
		wg.Wait()
		stored, _ := os.ReadFile(filepath.Join(Dir(config), "window-secret"))
		for i := range got {
			if !bytes.Equal(got[i], stored) {
				t.Fatalf("round %d: a launch at first start got a secret that is not the stored one", round)
			}
		}
	}

	file := filepath.Join(Dir(config), "window-secret")
	if runtime.GOOS == "windows" {
		return
	}
	if err := os.Chmod(file, 0o000); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.Chmod(file, 0o600) })
	if _, err := WindowSecret(config); err == nil {
		t.Fatal("a secret that cannot be read gave a secret")
	}
	if err := os.Chmod(file, 0o600); err != nil {
		t.Fatal(err)
	}
	if kept, _ := os.ReadFile(file); !bytes.Equal(kept, secret) {
		t.Fatal("a secret that could not be read was replaced")
	}
}
