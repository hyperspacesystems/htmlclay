package htmlfileapps

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"os"
	"path/filepath"
	"sync"
)

// windowSecretMu makes the secret once when two launches ask for it at once.
var windowSecretMu sync.Mutex

// WindowSecret is the 32 random bytes every window key comes from, kept in
// <configDir>/apps/window-secret with mode 0600 and made on first use. A new
// one is made only when the file is missing or not 32 bytes: a secret that
// cannot be read now is an error, never a new secret that would make every
// open window's key stale.
func WindowSecret(configDir string) ([]byte, error) {
	windowSecretMu.Lock()
	defer windowSecretMu.Unlock()
	path := filepath.Join(Dir(configDir), "window-secret")
	secret, err := os.ReadFile(path)
	if err == nil && len(secret) == 32 {
		return secret, nil
	}
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return nil, err
	}
	secret = make([]byte, 32)
	if _, err := rand.Read(secret); err != nil {
		return nil, err
	}
	if err := writeFileAtomic(path, secret, 0o600); err != nil {
		return nil, err
	}
	return secret, nil
}

// WindowKey is the clay-window cookie an app's window carries: the first 32
// hex characters of HMAC-SHA256 over "clay-window:" and the app id. A page
// cannot work it out, and it stays the same across Hyperclay Desktop restarts, so an
// open window still reloads its app.
func WindowKey(secret []byte, appID string) string {
	mac := hmac.New(sha256.New, secret)
	mac.Write([]byte("clay-window:" + appID))
	return hex.EncodeToString(mac.Sum(nil))[:32]
}
