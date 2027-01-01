// Package syncdetect names the service that shares a folder with other
// computers or people: a sync client's folder or a git project with a remote.
// It reads folder names and git config only, never the network or a sync
// client's own database (design 2.10).
package syncdetect

import (
	"bufio"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"

	"github.com/panphora/htmlclay/internal/trust"
)

// LibraryCloudFolders are the folders inside ~/Library on a Mac that hold the
// person's own files: iCloud Drive, and the folders Dropbox, Google Drive,
// OneDrive and Box keep through File Provider.
var LibraryCloudFolders = []string{"Mobile Documents", "CloudStorage"}

const iCloudDrive = "com~apple~CloudDocs"

// oneDriveVariables are where OneDrive on Windows says its folder is, wherever
// it was moved.
var oneDriveVariables = []string{"OneDrive", "OneDriveConsumer", "OneDriveCommercial"}

// goos is runtime.GOOS, a variable so a test can check the Windows rule.
var goos = runtime.GOOS

// Detect names the service that shares dir, checking dir and each folder above
// it up to home, nearest first. A folder outside home is never shared.
func Detect(dir, home string) (service string, ok bool) {
	dir, home = filepath.Clean(dir), filepath.Clean(home)
	if !within(dir, home) {
		return "", false
	}
	for d := dir; ; d = filepath.Dir(d) {
		if service, ok := byName(d, home); ok {
			return service, true
		}
		// A git repository at home itself (dotfiles) shares only the files it
		// tracks, not every folder below it.
		if service, ok := byGit(d); ok && !samePath(d, home) {
			return service, true
		}
		if samePath(d, home) || filepath.Dir(d) == d {
			return "", false
		}
	}
}

// byName names a sync client's folder: a direct child of home in trust's sync
// root table (not "Sync") or with a OneDrive prefix, a folder a OneDrive
// variable names on Windows, and on a Mac a File Provider folder or iCloud
// Drive inside ~/Library.
func byName(d, home string) (string, bool) {
	name := filepath.Base(d)
	if samePath(filepath.Dir(d), home) {
		for _, root := range trust.SyncRootNames {
			if root != "Sync" && strings.EqualFold(name, root) {
				return root, true
			}
		}
		for _, prefix := range trust.SyncRootPrefixes {
			if strings.HasPrefix(strings.ToLower(name), prefix) {
				return name, true
			}
		}
		// Dropbox with a personal and a team account names its two folders
		// "Dropbox (Personal)" and "Dropbox (<Team>)".
		if strings.HasPrefix(name, "Dropbox (") && strings.HasSuffix(name, ")") {
			return name, true
		}
	}
	if goos == "windows" {
		for _, v := range oneDriveVariables {
			if p := os.Getenv(v); p != "" && samePath(filepath.Clean(p), d) {
				return "OneDrive", true
			}
		}
	}
	library := filepath.Join(home, "Library")
	if samePath(filepath.Dir(d), filepath.Join(library, "CloudStorage")) {
		provider, _, _ := strings.Cut(name, "-")
		if provider != "" {
			return provider, true
		}
	}
	if samePath(d, filepath.Join(library, "Mobile Documents", iCloudDrive)) {
		return "iCloud Drive", true
	}
	return "", false
}

// byGit names a git project with a remote: d holds .git (a folder, or a file
// naming a worktree's git folder) whose config has a [remote ...] section. The
// service is "git: " and the first remote's host.
func byGit(d string) (string, bool) {
	gitDir := filepath.Join(d, ".git")
	info, err := os.Lstat(gitDir)
	if err != nil {
		return "", false
	}
	if !info.IsDir() {
		gitDir = worktreeGitDir(d, gitDir)
		if gitDir == "" {
			return "", false
		}
	}
	host, ok := remoteHost(filepath.Join(gitDir, "config"))
	if !ok {
		return "", false
	}
	if host == "" {
		return "git", true
	}
	return "git: " + host, true
}

// worktreeGitDir follows a .git file's "gitdir:" line to the worktree's git
// folder and from there to the repository's own (its "commondir"), where the
// config lives.
func worktreeGitDir(d, file string) string {
	data, err := os.ReadFile(file)
	if err != nil {
		return ""
	}
	line, ok := strings.CutPrefix(strings.TrimSpace(string(data)), "gitdir:")
	if !ok {
		return ""
	}
	dir := strings.TrimSpace(line)
	if !filepath.IsAbs(dir) {
		dir = filepath.Join(d, dir)
	}
	if common, err := os.ReadFile(filepath.Join(dir, "commondir")); err == nil {
		c := strings.TrimSpace(string(common))
		if !filepath.IsAbs(c) {
			c = filepath.Join(dir, c)
		}
		return filepath.Clean(c)
	}
	return dir
}

// remoteHost reads a git config: ok when it has a [remote ...] section, with
// the host of the first remote's url ("" when it has none Hyperclay Desktop can read).
func remoteHost(config string) (host string, ok bool) {
	f, err := os.Open(config)
	if err != nil {
		return "", false
	}
	defer f.Close()
	inRemote := false
	scanner := bufio.NewScanner(f)
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if strings.HasPrefix(line, "[") {
			inRemote = strings.HasPrefix(line, "[remote ")
			if inRemote {
				ok = true
			}
			continue
		}
		if !inRemote || host != "" {
			continue
		}
		key, value, found := strings.Cut(line, "=")
		if found && strings.TrimSpace(key) == "url" {
			host = urlHost(strings.TrimSpace(value))
		}
	}
	return host, ok
}

// urlHost is the host of a git remote url: scheme form (https://host/path,
// ssh://user@host/path) or scp form (user@host:path).
func urlHost(raw string) string {
	if strings.Contains(raw, "://") {
		if u, err := url.Parse(raw); err == nil {
			return strings.ToLower(u.Hostname())
		}
		return ""
	}
	before, _, found := strings.Cut(raw, ":")
	if !found || strings.ContainsAny(before, `/\`) {
		return ""
	}
	if _, h, hasUser := strings.Cut(before, "@"); hasUser {
		before = h
	}
	return strings.ToLower(before)
}

// within uses samePath's case rule, so a home spelled /users/Ann still holds
// /Users/ann/Dropbox on a Mac.
func within(dir, home string) bool {
	if slices.Contains([]string{"darwin", "windows"}, goos) {
		dir, home = strings.ToLower(dir), strings.ToLower(home)
	}
	rel, err := filepath.Rel(home, dir)
	return err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)) && !filepath.IsAbs(rel)
}

// samePath compares two cleaned paths the way the file system names them:
// case-folded on Mac and Windows.
func samePath(a, b string) bool {
	if slices.Contains([]string{"darwin", "windows"}, goos) {
		return strings.EqualFold(a, b)
	}
	return a == b
}
