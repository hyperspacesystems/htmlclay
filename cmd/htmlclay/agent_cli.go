package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/panphora/htmlclay/internal/agentturns"
	"github.com/panphora/htmlclay/internal/config"
)

const agentUsage = `usage: hyperclay agent status <turnId> <text>
   or: hyperclay agent done <turnId> [--note <text>]

status  Say what the turn is doing now
done    Say the turn is finished`

const (
	agentExitOK     = 0
	agentExitUsage  = 1
	agentExitFailed = 2
)

// agentCallTimeout bounds one report. The app answers at once; a host that does
// not is not worth waiting on.
const agentCallTimeout = 10 * time.Second

// agentDispatch runs the agent commands and reports whether it handled argv.
// Like the session commands it is a client of a running app, so it runs before
// the single-instance lock.
func agentDispatch(argv []string) (int, bool) {
	if len(argv) < 2 || argv[1] != "agent" {
		return 0, false
	}
	dir, err := config.Dir()
	if err != nil {
		fmt.Fprintf(os.Stderr, "hyperclay agent: cannot resolve the config dir: %v\n", err)
		return agentExitFailed, true
	}
	return runAgent(dir, argv[2:], os.Stdout, os.Stderr), true
}

// runAgent posts one report to the running app's agent lane.
func runAgent(configDir string, args []string, stdout, stderr io.Writer) int {
	if len(args) < 2 {
		fmt.Fprintln(stderr, agentUsage)
		return agentExitUsage
	}
	which := args[0]
	turnID := args[1]
	if which != "status" && which != "done" {
		fmt.Fprintln(stderr, agentUsage)
		return agentExitUsage
	}
	if !agentturns.ValidTurnID(turnID) {
		fmt.Fprintf(stderr, "hyperclay agent %s: %q is not a turn id.\n", which, turnID)
		return agentExitUsage
	}
	body := map[string]string{}
	rest := args[2:]
	switch which {
	case "status":
		text := strings.TrimSpace(strings.Join(rest, " "))
		if text == "" {
			fmt.Fprintln(stderr, agentUsage)
			return agentExitUsage
		}
		body["text"] = clampAgentText(text, 200)
	case "done":
		note := ""
		if len(rest) > 0 {
			if inline, ok := strings.CutPrefix(rest[0], "--note="); ok {
				parts := append([]string{inline}, rest[1:]...)
				note = strings.TrimSpace(strings.Join(parts, " "))
			} else if rest[0] == "--note" && len(rest) >= 2 {
				note = strings.TrimSpace(strings.Join(rest[1:], " "))
			} else {
				fmt.Fprintln(stderr, agentUsage)
				return agentExitUsage
			}
		}
		body["note"] = clampAgentText(note, 200)
	}
	payload, err := json.Marshal(body)
	if err != nil {
		fmt.Fprintf(stderr, "hyperclay agent %s: %v\n", which, err)
		return agentExitFailed
	}
	port, token, err := agentTarget(configDir)
	if err != nil {
		fmt.Fprintf(stderr, "hyperclay agent %s: %v\n", which, err)
		return agentExitFailed
	}
	address := fmt.Sprintf("http://127.0.0.1:%d/_/agent/v1/turns/%s/%s", port, turnID, which)
	req, err := http.NewRequest(http.MethodPost, address, bytes.NewReader(payload))
	if err != nil {
		fmt.Fprintf(stderr, "hyperclay agent %s: %v\n", which, err)
		return agentExitFailed
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+token)
	client := &http.Client{Timeout: agentCallTimeout}
	resp, err := client.Do(req)
	if err != nil {
		fmt.Fprintf(stderr, "hyperclay agent %s: Hyperclay Desktop is not running: %v\n", which, err)
		return agentExitFailed
	}
	defer resp.Body.Close()
	answer, _ := io.ReadAll(io.LimitReader(resp.Body, 8<<10))
	if resp.StatusCode == http.StatusNotFound {
		fmt.Fprintf(stderr, "hyperclay agent %s: no turn is running under %s.\n", which, turnID)
		return agentExitFailed
	}
	if resp.StatusCode != http.StatusOK {
		fmt.Fprintf(stderr, "hyperclay agent %s: Hyperclay Desktop refused the report (%d).\n", which, resp.StatusCode)
		return agentExitFailed
	}
	fmt.Fprintf(stdout, "ok %s\n", turnID)
	_ = answer
	return agentExitOK
}

// agentTarget answers the port the app serves on and the token its lane takes.
func agentTarget(configDir string) (int, string, error) {
	data, err := os.ReadFile(filepath.Join(configDir, "config.json"))
	if err != nil {
		return 0, "", fmt.Errorf("cannot read the settings: %w", err)
	}
	var cfg config.Config
	if err := json.Unmarshal(data, &cfg); err != nil {
		return 0, "", fmt.Errorf("cannot read the settings: %w", err)
	}
	port := cfg.Port()
	if port == 0 {
		return 0, "", fmt.Errorf("Hyperclay Desktop has not chosen a port yet")
	}
	raw, err := os.ReadFile(filepath.Join(configDir, agentTokenName))
	if err != nil {
		return 0, "", fmt.Errorf("cannot read the agent token: %w", err)
	}
	token := strings.TrimSpace(string(raw))
	if token == "" {
		return 0, "", fmt.Errorf("the agent token is empty")
	}
	return port, token, nil
}

func clampAgentText(text string, n int) string {
	runes := []rune(text)
	if len(runes) <= n {
		return text
	}
	return string(runes[:n])
}
