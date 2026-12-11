package main

import (
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"time"

	"github.com/panphora/htmlclay/internal/appcore"
	"github.com/panphora/htmlclay/internal/config"
	"github.com/panphora/htmlclay/internal/platform"
	"github.com/panphora/htmlclay/internal/server"
)

// `htmlclay service install <file>` asks the running app to install a
// background service. The app asks the person the same install question
// Install as service… asks, so a program can offer a service but never install
// one by itself. The question waits for the person far longer than the socket
// waits for an answer, so the app answers "asking" at once and the command asks
// again with service-install-status until the person has answered.
//
// Exit codes are serve's: 0 installed, 1 bad arguments, 2 HTML Clay is not
// running, 3 refused or not installed, 4 HTML Clay predates the command,
// 5 failed or still unanswered.

const serviceInstallUsage = "usage: htmlclay service install <file>"

const (
	textServiceAsking    = "HTML Clay is asking whether to install %s as a background service. Answer the question in HTML Clay."
	textServiceInstalled = "Installed %s as the background service %q."
	textNotAService      = "%s is not a background service. Its <script type=\"text/x-clay-app\"> declaration needs \"window\": \"none\" and a \"provides\" block."
	textServiceNotAsked  = "HTML Clay is not installing this HTML file. Run htmlclay service install again."
	textServiceUnlisted  = "The install finished, but HTML Clay does not list the service."
	textServiceNoAnswer  = "Still no answer. The install question is open in HTML Clay."
)

// Tests shorten these.
var (
	serviceInstallPoll = 500 * time.Millisecond
	serviceInstallWait = 10 * time.Minute
)

// installOutcome is how one install app.install started ended: done is false
// while its question is open.
type installOutcome struct {
	done bool
	err  error
}

func (d *htmlFileAppsHost) startInstall(absPath string) {
	d.installsMu.Lock()
	defer d.installsMu.Unlock()
	if d.installs == nil {
		d.installs = map[string]installOutcome{}
	}
	d.installs[absPath] = installOutcome{}
}

func (d *htmlFileAppsHost) finishInstall(absPath string, err error) {
	d.installsMu.Lock()
	defer d.installsMu.Unlock()
	if d.installs == nil {
		d.installs = map[string]installOutcome{}
	}
	d.installs[absPath] = installOutcome{done: true, err: err}
}

func (d *htmlFileAppsHost) installOutcome(absPath string) (installOutcome, bool) {
	d.installsMu.Lock()
	defer d.installsMu.Unlock()
	o, ok := d.installs[absPath]
	return o, ok
}

// serviceDispatch runs `htmlclay service ...` and reports whether it handled
// argv. Like serveDispatch it runs before flag.Parse and the lock.
func serviceDispatch(argv []string) (int, bool) {
	if len(argv) < 2 || argv[1] != "service" {
		return 0, false
	}
	dir, err := config.Dir()
	if err != nil {
		fmt.Fprintf(os.Stderr, "htmlclay service: cannot resolve the config dir: %v\n", err)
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
		fmt.Fprintf(stderr, "htmlclay service install: cannot resolve %s: %v\n", args[1], err)
		return serveExitUsage
	}
	key := base64.RawURLEncoding.EncodeToString([]byte(abs))
	const command = "service install"
	answer, code, ok := instanceAnswer(si, "service-install "+key, command, stdout, stderr)
	if !ok {
		return code
	}
	if answer != "asking" {
		return servePrintAnswer(answer, stdout, stderr)
	}
	fmt.Fprintln(stdout, fmt.Sprintf(textServiceAsking, filepath.Base(abs)))
	for deadline := time.Now().Add(serviceInstallWait); time.Now().Before(deadline); {
		time.Sleep(serviceInstallPoll)
		answer, code, ok = instanceAnswer(si, "service-install-status "+key, command, stdout, stderr)
		if !ok {
			return code
		}
		if answer != "asking" {
			return servePrintAnswer(answer, stdout, stderr)
		}
	}
	fmt.Fprintln(stderr, textServiceNoAnswer)
	return serveExitFailed
}

// handleServiceInstallCommand answers `service-install <base64url path>`: a
// file that is not a background service is refused before any question, and a
// service gets the install question app.install asks.
func (a *app) handleServiceInstallCommand(fields []string) string {
	path, answer := decodeServicePath(fields)
	if answer != "" {
		return answer
	}
	if a.htmlFileApps == nil {
		return "refused unavailable " + textAppGone
	}
	if abs := canonicalPath(path); filepath.IsAbs(path) && fileExists(abs) && isHTMLFile(abs) {
		facts, err := a.readInstallFacts(abs)
		if err != nil {
			return "failed " + oneLine(err.Error())
		}
		if !facts.service {
			return "refused not-service " + oneLine(fmt.Sprintf(textNotAService, filepath.Base(abs)))
		}
	}
	if refusal := a.trayDo("app.install", map[string]any{"path": path}); refusal != nil {
		answer := "refused " + refusal.Code + " " + oneLine(appcore.RefusalMessage(refusal))
		a.rt.logger.Printf("service install %s: %s", path, answer)
		return answer
	}
	return "asking"
}

// handleServiceInstallStatus answers `service-install-status <base64url path>`
// with "asking" while the question is open, then how the install ended.
func (a *app) handleServiceInstallStatus(fields []string) string {
	path, answer := decodeServicePath(fields)
	if answer != "" {
		return answer
	}
	if a.htmlFileApps == nil {
		return "refused unavailable " + textAppGone
	}
	abs := canonicalPath(path)
	outcome, ok := a.htmlFileApps.installOutcome(abs)
	switch {
	case !ok:
		return "refused not-asked " + textServiceNotAsked
	case !outcome.done:
		return "asking"
	case outcome.err == nil:
		if rec, ok := a.findHTMLFileApp(abs, true); ok && rec.Windowless {
			return "done " + oneLine(fmt.Sprintf(textServiceInstalled, rec.Name, rec.ServiceName))
		}
		return "failed " + textServiceUnlisted
	}
	var refusal server.ActionRefusal
	if errors.As(outcome.err, &refusal) {
		return "refused not-installed " + oneLine(refusal.Message)
	}
	return "failed " + oneLine(outcome.err.Error())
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
