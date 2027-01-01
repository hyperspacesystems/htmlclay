// Package appwindow is an installed app's window process on Windows and
// Linux: the page, the bridge's checks, the smaller powers and the app's
// worker, talking protocol 3 with Hyperclay Desktop over the process's standard
// input and output. Its rules are the Mac launcher's (macos/Sources/
// HTMLFileApp), call for call; a Driver only draws, loads and reports.
package appwindow

import (
	"bufio"
	"errors"
	"fmt"
	"os"
	"runtime"
	"strings"

	"github.com/panphora/htmlclay/internal/htmlfileapps"
	"github.com/panphora/htmlclay/internal/procsweep"
)

const (
	// Arg starts a window process: hyperclay --app-window <install id>.
	Arg = "--app-window"
	// ForwardArg is what a desktop launcher runs: hyperclay --app <install id>.
	ForwardArg = "--app"
	// ExitNoWebView and ExitNoDisplay end a window process that cannot show a
	// window at all, so Hyperclay Desktop can say why.
	ExitNoWebView = 3
	ExitNoDisplay = 4

	userAgentName    = "HTMLClayApp"
	userAgentVersion = "2"
	// testPickEnv answers every file panel with its path, for the Linux box's
	// end-to-end test, which cannot click a panel.
	testPickEnv = "HTMLCLAY_TEST_PICK_PATH"
)

var errBadSecret = errors.New("no secret from Hyperclay Desktop")

// Main runs the window of the installed app id and returns the exit code.
func Main(id string) int {
	runtime.LockOSThread()
	token := takeActivationToken()
	session := sessionPipe()
	in, out, err := protocolFiles()
	if err != nil {
		fmt.Fprintf(os.Stderr, "app window: %v\n", err)
		return 1
	}
	reader := bufio.NewReaderSize(in, 64<<10)
	secret, err := readSecret(reader)
	if err != nil || !htmlfileapps.ValidID(id) {
		fmt.Fprintln(os.Stderr, "app window: Hyperclay Desktop did not start this window")
		return 1
	}
	if err := procsweep.BecomeSubreaper(); err != nil {
		fmt.Fprintf(os.Stderr, "app window: %v\n", err)
	}
	home, _ := os.UserHomeDir()
	d, code := newDriver(id)
	if d == nil {
		return code
	}
	w := newWindow(id, home, d, &link{r: reader, out: out}, session)
	w.token = token
	return w.run(secret)
}

// readSecret reads the first line Hyperclay Desktop wrote: 64 lowercase hex characters.
func readSecret(r *bufio.Reader) (string, error) {
	line, err := r.ReadSlice('\n')
	if err != nil {
		return "", errBadSecret
	}
	s := strings.TrimSpace(string(line))
	if len(s) != 64 || strings.Trim(s, "0123456789abcdef") != "" {
		return "", errBadSecret
	}
	return s, nil
}

// takeActivationToken is the desktop's token for bringing this window
// forward, which Hyperclay Desktop passed in the environment. It is removed from the
// environment so no helper process inherits it.
func takeActivationToken() string {
	token := os.Getenv("XDG_ACTIVATION_TOKEN")
	if token == "" {
		token = os.Getenv("DESKTOP_STARTUP_ID")
	}
	os.Unsetenv("XDG_ACTIVATION_TOKEN")
	os.Unsetenv("DESKTOP_STARTUP_ID")
	return token
}
