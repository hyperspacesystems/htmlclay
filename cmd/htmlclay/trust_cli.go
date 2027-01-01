package main

import (
	"fmt"
	"io"
	"os"
	"path/filepath"

	"github.com/panphora/htmlclay/internal/aitools"
	"github.com/panphora/htmlclay/internal/codeset"
	"github.com/panphora/htmlclay/internal/config"
	"github.com/panphora/htmlclay/internal/platform"
	"github.com/panphora/htmlclay/internal/tier"
)

// `hyperclay trust <file>`, `hyperclay untrust <file>`, `hyperclay
// developer-mode [on|off]` and `hyperclay programs [enable|disable]` write the
// trust store (internal/tier) directly.
// Each record is its own file written by a rename, so these need neither the
// running app nor its lock, and the app reads the answer on its next look.
const (
	trustExitOK     = 0
	trustExitUsage  = 1
	trustExitFailed = 2
)

// copy: Carbon, milestone 6, copy-carbon.md line 3
const programsRetiredCLIText = "Hyperclay Desktop no longer runs programs. Choose Install an app\u2026 in Hyperclay Desktop's menu bar panel to install an HTML file app instead."

// copy: Carbon, milestone 6, copy-carbon.md line 4
const developerModeOnAppsText = "Developer mode is on. Local HTML files you open that were not downloaded count as yours."

const trustUsage = `usage: hyperclay trust <file>
   or: hyperclay untrust <file>
   or: hyperclay developer-mode [on|off]

trust           Trust a file like one you made
untrust         Clear your saved choice for a file
developer-mode  Show or set developer mode`

var trustCommands = map[string]bool{"trust": true, "untrust": true, "developer-mode": true, "programs": true}

// trustDispatch runs the trust commands and reports whether it handled argv.
func trustDispatch(argv []string) (int, bool) {
	if len(argv) < 2 || !trustCommands[argv[1]] {
		return 0, false
	}
	dir, err := config.Dir()
	if err != nil {
		fmt.Fprintf(os.Stderr, "htmlclay %s: cannot resolve the config dir: %v\n", argv[1], err)
		return trustExitFailed, true
	}
	home, err := os.UserHomeDir()
	if err != nil {
		fmt.Fprintf(os.Stderr, "htmlclay %s: cannot resolve the home folder: %v\n", argv[1], err)
		return trustExitFailed, true
	}
	return runTrust(filepath.Join(dir, "trust"), home, argv[1:], os.Stdout, os.Stderr), true
}

func runTrust(storeDir, home string, args []string, stdout, stderr io.Writer) int {
	if len(args) == 0 || len(args) > 2 {
		fmt.Fprintln(stderr, trustUsage)
		return trustExitUsage
	}
	store, _, err := tier.Open(storeDir)
	if err != nil {
		fmt.Fprintf(stderr, "htmlclay %s: cannot open the trust record: %v\n", args[0], err)
		return trustExitFailed
	}
	switch args[0] {
	case "developer-mode":
		return switchCmd(args, []string{"on", "off"}, store.SetDeveloper, store.Developer, stdout, stderr)
	case "programs":
		fmt.Fprintln(stderr, programsRetiredCLIText)
		return trustExitFailed
	}
	if len(args) != 2 {
		fmt.Fprintln(stderr, trustUsage)
		return trustExitUsage
	}
	if args[0] == "untrust" {
		// Untrusting works on a document that moved, changed or is gone: it
		// takes back the decision the person remembers, not the file.
		path := closedPath(args[1])
		_, code, _, codeErr := trustTarget(args[1])
		if codeErr != nil {
			code = ""
		}
		if err := store.Forget(path, code); err != nil {
			fmt.Fprintf(stderr, "hyperclay untrust: %v\n", err)
			return trustExitFailed
		}
		if tools, err := aitools.OpenStore(filepath.Join(filepath.Dir(storeDir), "aitools")); err == nil {
			_ = tools.ForgetFolder(path)
		}
		fmt.Fprintf(stdout, "Cleared your saved choice for %s. Hyperclay Desktop will ask before it uses your files.\n", filepath.Base(path))
		return trustExitOK
	}
	path, code, parts, err := trustTarget(args[1])
	if err != nil {
		fmt.Fprintf(stderr, "htmlclay %s: %v\n", args[0], err)
		return trustExitFailed
	}
	seen, _ := store.Seen(path)
	if err := store.TrustPath(path, platform.Downloaded(path) || seen.Downloaded, tier.HowCommand); err == nil && parts > 0 {
		err = store.TrustCodeViaPath(code, path, tier.HowCommand)
	}
	if err != nil {
		fmt.Fprintf(stderr, "hyperclay trust: %v\n", err)
		return trustExitFailed
	}
	fmt.Fprintf(stdout, "Hyperclay Desktop now treats %s like a file you made. Any file with the same code runs without asking.\n", filepath.Base(path))
	return trustExitOK
}

// trustTarget resolves the file the person named and reads its code set.
func trustTarget(arg string) (path, code string, parts int, err error) {
	abs, err := filepath.Abs(arg)
	if err != nil {
		return "", "", 0, err
	}
	if path, err = resolveSymlinks(abs); err != nil {
		return "", "", 0, fmt.Errorf("cannot find %s", arg)
	}
	info, err := os.Stat(path)
	if err != nil || !info.Mode().IsRegular() {
		return "", "", 0, fmt.Errorf("%s is not a file", arg)
	}
	if info.Size() > codeset.MaxDocument {
		return "", "", 0, fmt.Errorf("%s is larger than Hyperclay Desktop opens", arg)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return "", "", 0, err
	}
	set, err := codeset.Of(data)
	if err != nil {
		return "", "", 0, fmt.Errorf("cannot read %s as HTML: %v", arg, err)
	}
	return path, set.Hash, set.Parts, nil
}

// switchCmd runs developer-mode: with on (words[0]) or off (words[1]) it sets
// the switch, and either way it says where things stand.
func switchCmd(args, words []string, set func(bool) error, get func() bool, stdout, stderr io.Writer) int {
	if len(args) == 2 && args[1] != words[0] && args[1] != words[1] {
		fmt.Fprintln(stderr, trustUsage)
		return trustExitUsage
	}
	if len(args) == 2 {
		if err := set(args[1] == words[0]); err != nil {
			fmt.Fprintf(stderr, "htmlclay %s: %v\n", args[0], err)
			return trustExitFailed
		}
	}
	if !get() {
		fmt.Fprint(stdout, "Developer mode is off.\n")
		return trustExitOK
	}
	fmt.Fprintln(stdout, developerModeOnAppsText)
	return trustExitOK
}
