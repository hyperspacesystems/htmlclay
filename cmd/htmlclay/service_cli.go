package main

import (
	"encoding/base64"
	"fmt"
	"io"
	"os"
	"path/filepath"

	"github.com/panphora/htmlclay/internal/appcore"
	"github.com/panphora/htmlclay/internal/config"
	"github.com/panphora/htmlclay/internal/platform"
)

// `hyperclay service install <file>` reports a background service an earlier Hyperclay
// Desktop installed, so a setup script that runs again still succeeds. A new one is
// refused, with what to use instead.
//
// Exit codes are serve's: 0 installed, 1 bad arguments, 2 Hyperclay Desktop is not
// running, 3 refused, 4 Hyperclay Desktop predates the command, 5 failed.

const serviceInstallUsage = "usage: hyperclay service install <file>"

const (
	textServiceInstalled = "%s is installed as the background service %q."
	textNotAService      = "%s is not a background service. Its <script type=\"text/x-clay-app\"> declaration needs \"window\": \"none\" and a \"provides\" block."
)

// serviceDispatch runs `hyperclay service ...` and reports whether it handled
// argv. Like serveDispatch it runs before flag.Parse and the lock.
func serviceDispatch(argv []string) (int, bool) {
	if len(argv) < 2 || argv[1] != "service" {
		return 0, false
	}
	dir, err := config.Dir()
	if err != nil {
		fmt.Fprintf(os.Stderr, "hyperclay service: cannot resolve the config dir: %v\n", err)
		return serveExitUsage, true
	}
	return runService(platform.NewSingleInstance(dir), argv[2:], os.Stdout, os.Stderr), true
}

func runService(si platform.SingleInstance, args []string, stdout, stderr io.Writer) int {
	if len(args) != 2 || args[0] != "install" || args[1] == "" {
		fmt.Fprintln(stderr, serviceInstallUsage)
		return serveExitUsage
	}
	abs, err := filepath.Abs(args[1])
	if err != nil {
		fmt.Fprintf(stderr, "hyperclay service install: cannot resolve %s: %v\n", args[1], err)
		return serveExitUsage
	}
	key := base64.RawURLEncoding.EncodeToString([]byte(abs))
	const command = "service install"
	answer, code, ok := instanceAnswer(si, "service-install "+key, command, stdout, stderr)
	if !ok {
		return code
	}
	return servePrintAnswer(answer, stdout, stderr)
}

// handleServiceInstallCommand answers `service-install <base64url path>`.
func (a *app) handleServiceInstallCommand(fields []string) string {
	path, answer := decodeServicePath(fields)
	if answer != "" {
		return answer
	}
	if a.htmlFileApps == nil {
		return "refused unavailable " + textAppGone
	}
	abs := canonicalPath(path)
	if rec, ok := a.findHTMLFileApp(abs, true); ok && rec.Windowless {
		return "done " + oneLine(fmt.Sprintf(textServiceInstalled, rec.Name, rec.ServiceName))
	}
	code := appcore.RefuseServicesRetired
	switch {
	case filepath.IsAbs(path) && !fileExists(abs):
		code = appcore.RefuseFileMissing
	case !filepath.IsAbs(path) || !isHTMLFile(abs):
		code = appcore.RefuseAppNotHTML
	case !declaresService(abs):
		return "refused not-service " + oneLine(fmt.Sprintf(textNotAService, filepath.Base(abs)))
	}
	answer = "refused " + code + " " + oneLine(appcore.RefusalMessage(&appcore.Refusal{Code: code}))
	a.rt.logger.Printf("service install %s: %s", path, answer)
	return answer
}

func decodeServicePath(fields []string) (string, string) {
	if len(fields) != 1 {
		return "", "refused unknown command"
	}
	raw, err := base64.RawURLEncoding.DecodeString(fields[0])
	if err != nil {
		return "", "refused bad path"
	}
	return string(raw), ""
}
