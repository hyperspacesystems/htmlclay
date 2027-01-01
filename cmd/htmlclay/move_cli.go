package main

import (
	"bufio"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/panphora/htmlclay/internal/appcore"
	"github.com/panphora/htmlclay/internal/config"
	"github.com/panphora/htmlclay/internal/localimport"
	"github.com/panphora/htmlclay/internal/platform"
)

// `hyperclay move status|start|quit-local` moves folders from Hyperclay Local,
// as Settings' move offer does. status reads Hyperclay Local's settings and the
// move receipt itself and writes nothing, so it answers whether or not Hyperclay Desktop
// runs. start prints the same lines, asks, and only on yes asks the running app
// to move; quit-local asks the running app to quit Hyperclay Local.
const moveUsage = "usage: hyperclay move status | start [--folder <path>] | quit-local"

func moveDispatch(argv []string) (int, bool) {
	if len(argv) < 2 || argv[1] != "move" {
		return 0, false
	}
	dir, err := config.Dir()
	if err != nil {
		fmt.Fprintf(os.Stderr, "hyperclay move: cannot resolve the config dir: %v\n", err)
		return serveExitUsage, true
	}
	return runMove(platform.NewSingleInstance(dir), dir, localUserData(), argv[2:], os.Stdin, os.Stdout, os.Stderr), true
}

func runMove(si platform.SingleInstance, configDir, userData string, args []string, stdin io.Reader, stdout, stderr io.Writer) int {
	switch {
	case len(args) == 1 && args[0] == "status":
		_, code := moveStatus(configDir, userData, "", stdout, stderr)
		return code
	case len(args) == 1 && args[0] == "quit-local":
		return sendInstanceFrame(si, "move-quit-local", "move", stdout, stderr)
	case len(args) >= 1 && args[0] == "start" && (len(args) == 1 || (len(args) == 3 && args[1] == "--folder")):
		folder := ""
		if len(args) == 3 {
			abs, err := filepath.Abs(args[2])
			if err != nil {
				fmt.Fprintf(stderr, "hyperclay move start: %v\n", err)
				return serveExitUsage
			}
			folder = abs
		}
		moving, code := moveStatus(configDir, userData, folder, stdout, stderr)
		if code != serveExitOK {
			return code
		}
		if moving == 0 {
			return serveExitRefused
		}
		fmt.Fprint(stdout, appcore.TextMoveAsk)
		line, _ := bufio.NewReader(stdin).ReadString('\n')
		answer := strings.ToLower(strings.TrimSpace(line))
		if answer != "y" && answer != "yes" {
			fmt.Fprintln(stdout)
			return serveExitRefused
		}
		frame := "move-start"
		if folder != "" {
			frame += " " + base64.RawURLEncoding.EncodeToString([]byte(folder))
		}
		return sendInstanceFrame(si, frame, "move", stdout, stderr)
	}
	fmt.Fprintln(stderr, moveUsage)
	return serveExitUsage
}

// moveStatus prints each of Hyperclay Local's folders (only the one at only,
// when given) and what a move would do, and answers how many would move. It
// says there is nothing to move only when Hyperclay Local has no settings or no
// folders here, and fails when it cannot read the settings it has.
func moveStatus(configDir, userData, only string, stdout, stderr io.Writer) (int, int) {
	if userData == "" {
		fmt.Fprintln(stdout, appcore.TextMoveNothing)
		return 0, serveExitOK
	}
	settings, err := localimport.ReadSettings(userData)
	switch {
	case errors.Is(err, localimport.ErrOldSettings):
		fmt.Fprintln(stdout, appcore.TextMoveOldSettings)
		return 0, serveExitOK
	case errors.Is(err, localimport.ErrNotFound) || (err == nil && len(settings.Roots) == 0):
		fmt.Fprintln(stdout, appcore.TextMoveNothing)
		return 0, serveExitOK
	case err != nil:
		fmt.Fprintf(stderr, "hyperclay move: reading Hyperclay Local's settings: %v\n", err)
		return 0, serveExitFailed
	}
	receipt, err := localimport.LoadReceipt(filepath.Join(configDir, "local-import.json"), userData)
	if err != nil {
		fmt.Fprintf(stderr, "hyperclay move: reading the move receipt: %v\n", err)
		return 0, serveExitFailed
	}
	var lines []string
	moving, synced := 0, false
	for _, root := range settings.Roots {
		if only != "" && !sameMovePath(root.Path, only) {
			continue
		}
		state := appcore.TextMoveWillMove
		switch entry := receipt.Root(root.ID); {
		case entry != nil && entry.State == localimport.StateDone:
			state = appcore.TextMoveMoved
		case entry != nil && entry.Skip != "":
			state = fmt.Sprintf(appcore.TextMoveStayed, entry.Skip)
			moving++
		default:
			moving++
		}
		note := ""
		if settings.SessionFor(root.ID) != nil {
			note, synced = appcore.TextMoveSynced, true
		}
		lines = append(lines, fmt.Sprintf("  %s (%s, port %d%s): %s", filepath.Base(root.Path), root.Path, root.Port, note, state))
	}
	if len(lines) == 0 {
		fmt.Fprintf(stderr, appcore.TextMoveNoSuchFolder+"\n", only)
		return 0, serveExitUsage
	}
	fmt.Fprintln(stdout, appcore.TextMoveHeader)
	for _, line := range lines {
		fmt.Fprintln(stdout, line)
	}
	if moving == 0 {
		fmt.Fprintln(stdout, appcore.TextMoveNothingLeft)
		return 0, serveExitOK
	}
	if _, running := localimport.RunningPID(userData, localProcessAlive); running {
		fmt.Fprintln(stdout, appcore.TextMoveLocalOpen)
	}
	if synced {
		if record, err := config.LoadSync(configDir); err != nil || record.Account == nil || record.KeyRefused != nil {
			fmt.Fprintln(stdout, appcore.TextMoveNeedsKey)
		}
	}
	fmt.Fprintln(stdout, appcore.TextMoveWhatChanges)
	return moving, serveExitOK
}

// sameMovePath reports whether two paths name one folder once links are followed.
func sameMovePath(a, b string) bool {
	clean := func(p string) string {
		p = filepath.Clean(p)
		if resolved, err := filepath.EvalSymlinks(p); err == nil {
			return resolved
		}
		return p
	}
	return clean(a) == clean(b)
}

// handleMoveCommand answers the move frames. A start frame names one folder by
// its base64 path, or none for every folder offered.
func (a *app) handleMoveCommand(verb string, fields []string) string {
	var refusal *appcore.Refusal
	var done string
	switch {
	case verb == "move-quit-local" && len(fields) == 0:
		refusal, done = a.trayDo("move.quitLocal", map[string]any{}), appcore.TextMoveLocalQuit
	case verb == "move-start" && len(fields) <= 1:
		args := map[string]any{}
		if len(fields) == 1 {
			raw, err := base64.RawURLEncoding.DecodeString(fields[0])
			if err != nil || !filepath.IsAbs(string(raw)) {
				return "refused unknown command"
			}
			id := ""
			if settings, err := localimport.ReadSettings(localUserData()); err == nil {
				for _, root := range settings.Roots {
					if sameMovePath(root.Path, string(raw)) {
						id = root.ID
						break
					}
				}
			}
			if id == "" {
				return "refused " + appcore.RefuseNoSuchFolder + " " + oneLine(fmt.Sprintf(appcore.TextMoveNoSuchFolder, string(raw)))
			}
			args["folderIDs"] = []string{id}
		}
		refusal, done = a.trayDo("move.start", args), appcore.TextMoveStarted
	default:
		return "refused unknown command"
	}
	answer := commandAnswer(done, refusal)
	a.rt.logger.Printf("%s: %s", verb, answer)
	return answer
}

// commandAnswer is the answer line for a command frame: done with its sentence,
// or the refusal's code and sentence.
func commandAnswer(done string, refusal *appcore.Refusal) string {
	if refusal == nil {
		return "done " + oneLine(done)
	}
	if refusal.Code == appcore.RefuseFailed {
		return "failed " + oneLine(appcore.RefusalMessage(refusal))
	}
	return "refused " + refusal.Code + " " + oneLine(appcore.RefusalMessage(refusal))
}
