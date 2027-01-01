package main

import (
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/panphora/htmlclay/internal/config"
	"github.com/panphora/htmlclay/internal/htmlfileapps"
	"github.com/panphora/htmlclay/internal/platform"
	"github.com/panphora/htmlclay/internal/sessionbind"
	"github.com/panphora/htmlclay/internal/sessions"
	"github.com/panphora/htmlclay/internal/tier"
)

const sessionUsage = `usage: hyperclay session bind <file> --kind <claude|agy> --session <uuid> [--cwd <dir>] [--name <label>] [--on-notify <command>]
   or: hyperclay session unbind <file>

bind    Link an HTML file to the agent session working on it
unbind  Clear the link an HTML file has`

// sessionDispatch runs the session commands and reports whether it handled
// argv.
func sessionDispatch(argv []string) (int, bool) {
	if len(argv) < 2 || argv[1] != "session" {
		return 0, false
	}
	dir, err := config.Dir()
	if err != nil {
		fmt.Fprintf(os.Stderr, "hyperclay session: cannot resolve the config dir: %v\n", err)
		return trustExitFailed, true
	}
	return runSession(dir, argv[2:], os.Stdout, os.Stderr), true
}

func runSession(configDir string, args []string, stdout, stderr io.Writer) int {
	if len(args) == 0 {
		fmt.Fprintln(stderr, sessionUsage)
		return trustExitUsage
	}
	switch args[0] {
	case "bind":
		return runSessionBind(configDir, args[1:], stdout, stderr)
	case "unbind":
		return runSessionUnbind(configDir, args[1:], stdout, stderr)
	}
	fmt.Fprintln(stderr, sessionUsage)
	return trustExitUsage
}

func runSessionBind(configDir string, args []string, stdout, stderr io.Writer) int {
	flags := flag.NewFlagSet("session bind", flag.ContinueOnError)
	flags.SetOutput(stderr)
	kind := flags.String("kind", "", "")
	session := flags.String("session", "", "")
	cwd := flags.String("cwd", "", "")
	name := flags.String("name", "", "")
	onNotify := flags.String("on-notify", "", "")
	// The file may come before or after the flags; the flag package stops at the
	// first argument that is not one.
	file := ""
	if len(args) > 0 && !strings.HasPrefix(args[0], "-") {
		file, args = args[0], args[1:]
	}
	if err := flags.Parse(args); err != nil {
		return trustExitUsage
	}
	if file == "" && flags.NArg() == 1 {
		file = flags.Arg(0)
	}
	if file == "" || flags.NArg() > 1 || *kind == "" || *session == "" {
		fmt.Fprintln(stderr, sessionUsage)
		return trustExitUsage
	}
	if !sessions.ValidKind(sessions.Kind(*kind)) {
		fmt.Fprintf(stderr, "hyperclay session bind: %q is not an agent program. Use claude or agy.\n", *kind)
		return trustExitFailed
	}
	if !sessions.ValidUUID(*session) {
		fmt.Fprintf(stderr, "hyperclay session bind: %q is not a session id.\n", *session)
		return trustExitFailed
	}
	if !sessionbind.ValidOnNotify(*onNotify) {
		fmt.Fprintf(stderr, "hyperclay session bind: %q is not a command Hyperclay Desktop runs.\n", *onNotify)
		return trustExitFailed
	}
	path, _, _, err := trustTarget(file)
	if err != nil {
		fmt.Fprintf(stderr, "hyperclay session bind: %v\n", err)
		return trustExitFailed
	}
	if sessionbind.HasControlChars(path) {
		fmt.Fprintf(stderr, "hyperclay session bind: %q is not a valid file path.\n", path)
		return trustExitFailed
	}
	if sharedFolderOn(configDir, path) {
		fmt.Fprintf(stderr, "hyperclay session bind: Hyperclay Desktop will not link %s because its folder is shared.\n", filepath.Base(path))
		return trustExitFailed
	}
	if installedAppAt(configDir, path) {
		fmt.Fprintf(stderr, "hyperclay session bind: Hyperclay Desktop will not link %s because it is an installed app.\n", filepath.Base(path))
		return trustExitFailed
	}
	store, _, err := tier.Open(filepath.Join(configDir, "trust"))
	if err != nil {
		fmt.Fprintf(stderr, "hyperclay session bind: cannot open the trust record: %v\n", err)
		return trustExitFailed
	}
	owner, mark, err := decideDocumentOwner(store, path)
	if err != nil {
		fmt.Fprintf(stderr, "hyperclay session bind: %v\n", err)
		return trustExitFailed
	}
	if owner != htmlfileapps.OwnerYours {
		fmt.Fprintf(stderr, "hyperclay session bind: Hyperclay Desktop only links a file you made, and %s is a download.\n", filepath.Base(path))
		return trustExitFailed
	}
	// Record path-only trust (matching recordMadeDocument) — never TrustCodeViaPath,
	// so boilerplate script hashes in generated forms never become trusted globally
	// across future downloads or shared folders.
	if _, alreadyTrusted := store.PathTrust(path); !alreadyTrusted {
		marked := platform.FileDownloadMark(path)
		if seen, ok := store.Seen(path); ok && seen.Downloaded {
			marked = true
		}
		if _, err := store.NoteSeen(path, marked); err != nil {
			fmt.Fprintf(stderr, "hyperclay session bind: %v\n", err)
			return trustExitFailed
		}
		if err := store.TrustPath(path, marked, tier.HowCommand); err != nil {
			fmt.Fprintf(stderr, "hyperclay session bind: %v\n", err)
			return trustExitFailed
		}
	}
	binding, err := sessionbind.Open(configDir).Put(sessionbind.Binding{
		Path:     path,
		Kind:     *kind,
		Session:  *session,
		Cwd:      *cwd,
		Name:     *name,
		OnNotify: *onNotify,
		Source:   "cli",
		Mark:     mark,
	})
	if err != nil {
		fmt.Fprintf(stderr, "hyperclay session bind: %v\n", err)
		return trustExitFailed
	}
	fmt.Fprintf(stdout, "%s -> %s:%s\n", binding.Path, binding.Kind, binding.Session)
	return trustExitOK
}

func sharedFolderOn(configDir, path string) bool {
	data, err := os.ReadFile(filepath.Join(configDir, "config.json"))
	if err != nil {
		return false
	}
	var cfg config.Config
	if json.Unmarshal(data, &cfg) != nil {
		return false
	}
	return cfg.SharedOn(path, platform.DirIdentity)
}

func installedAppAt(configDir, path string) bool {
	store, err := htmlfileapps.OpenStore(configDir)
	if err != nil {
		return false
	}
	want := canonicalPath(path)
	for _, rec := range store.List() {
		if canonicalPath(rec.DocumentPath) == want {
			return true
		}
	}
	return false
}

func runSessionUnbind(configDir string, args []string, stdout, stderr io.Writer) int {
	if len(args) != 1 {
		fmt.Fprintln(stderr, sessionUsage)
		return trustExitUsage
	}
	path := closedPath(args[0])
	if resolved, _, _, err := trustTarget(args[0]); err == nil {
		path = resolved
	}
	removed, err := sessionbind.Open(configDir).DeletePath(path)
	if err != nil {
		fmt.Fprintf(stderr, "hyperclay session unbind: %v\n", err)
		return trustExitFailed
	}
	if !removed {
		fmt.Fprintf(stdout, "%s had no agent session linked to it.\n", filepath.Base(path))
		return trustExitOK
	}
	fmt.Fprintf(stdout, "Cleared the agent session link for %s.\n", filepath.Base(path))
	return trustExitOK
}
