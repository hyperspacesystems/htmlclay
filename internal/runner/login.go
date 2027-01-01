package runner

import (
	"os"
	"strings"
	"sync"
)

var loginPathCache struct {
	sync.Mutex
	resolved bool
	value    string
}

func loginPath() string {
	loginPathCache.Lock()
	defer loginPathCache.Unlock()
	if !loginPathCache.resolved {
		loginPathCache.value = resolveLoginPath()
		loginPathCache.resolved = true
	}
	return loginPathCache.value
}

func refreshLoginPath() string {
	loginPathCache.Lock()
	defer loginPathCache.Unlock()
	loginPathCache.value = resolveLoginPath()
	loginPathCache.resolved = true
	return loginPathCache.value
}

func withPath(env []string, path string) []string {
	if path == "" {
		return env
	}
	if env == nil {
		env = os.Environ()
	}
	out := append([]string(nil), env...)
	for i, entry := range out {
		key, _, found := strings.Cut(entry, "=")
		if found && strings.EqualFold(key, "PATH") {
			out[i] = "PATH=" + path
			return out
		}
	}
	return append(out, "PATH="+path)
}

// LoginEnv is this process's environment with PATH replaced by the one a login
// shell reports, resolved once and cached. Programs installed through a shell
// profile (Homebrew, npm -g, ~/.local/bin) are only on that PATH when Hyperclay Desktop
// was started from the Dock.
func LoginEnv() []string {
	return withPath(os.Environ(), loginPath())
}

// RefreshLoginEnv resolves the login PATH again, for a lookup that failed
// against the cached one because something was installed since.
func RefreshLoginEnv() []string {
	return withPath(os.Environ(), refreshLoginPath())
}

// SetLoginPathForTest replaces the login shell lookup and clears the cache,
// returning a function that puts the old lookup back. Only tests use it.
func SetLoginPathForTest(resolve func() string) (restore func()) {
	old := resolveLoginPath
	resolveLoginPath = resolve
	loginPathCache.Lock()
	loginPathCache.resolved = false
	loginPathCache.value = ""
	loginPathCache.Unlock()
	return func() {
		resolveLoginPath = old
		loginPathCache.Lock()
		loginPathCache.resolved = false
		loginPathCache.value = ""
		loginPathCache.Unlock()
	}
}

// WithLoginPath is env with PATH replaced by the cached login PATH.
func WithLoginPath(env []string) []string { return withPath(env, loginPath()) }

// WithFreshLoginPath is env with PATH replaced by a freshly resolved login PATH.
func WithFreshLoginPath(env []string) []string { return withPath(env, refreshLoginPath()) }
