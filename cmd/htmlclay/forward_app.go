package main

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"time"

	"github.com/panphora/htmlclay/internal/config"
	"github.com/panphora/htmlclay/internal/htmlfileapps"
	"github.com/panphora/htmlclay/internal/platform"
	"github.com/panphora/htmlclay/internal/update"
)

// How long hyperclay --app keeps asking: every 250 ms for 20 seconds, enough
// for Hyperclay Desktop to start from nothing. Tests shorten them.
var (
	forwardRetry = 250 * time.Millisecond
	forwardWait  = 20 * time.Second
)

func forwardAppDispatch(args []string) int {
	dir, err := config.Dir()
	if err != nil {
		fmt.Fprintf(os.Stderr, "hyperclay --app: cannot resolve the config dir: %v\n", err)
		return 1
	}
	return runForwardApp(args, platform.NewSingleInstance(dir), startHostForApp, os.Getenv, os.Stderr)
}

// startDetached starts a program that outlives this one. Tests replace it.
var startDetached = update.StartDetached

// startHostForApp starts Hyperclay Desktop quietly, as login does, so only the app's
// window comes forward. From an AppImage it starts the AppImage file, because
// the binary running now sits in a mount that goes away when this forwarder
// exits.
func startHostForApp() error {
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	if real, err := filepath.EvalSymlinks(exe); err == nil {
		exe = real
	}
	_, err = startDetached(htmlfileapps.HostProgram(exe), "--autostart")
	return err
}

// runForwardApp is hyperclay --app <install id>: it asks the running Hyperclay Desktop
// to open the app, passing the desktop's activation token, and starts Hyperclay
// Desktop once when nothing answers.
func runForwardApp(args []string, si platform.SingleInstance, start func() error, getenv func(string) string, stderr io.Writer) int {
	if len(args) != 1 || !htmlfileapps.ValidID(args[0]) {
		fmt.Fprintln(stderr, "usage: hyperclay --app <install id>")
		return 2
	}
	frame := "open-app " + args[0]
	token := getenv("XDG_ACTIVATION_TOKEN")
	if token == "" {
		token = getenv("DESKTOP_STARTUP_ID")
	}
	if validActivationToken(token) {
		frame += " " + token
	}
	started := false
	deadline := time.Now().Add(forwardWait)
	for {
		allowAnyForeground()
		answer, err := si.SendCommand(frame)
		switch {
		case err == nil && answer == "ok":
			return 0
		case err == nil && answer == platform.CommandStarting:
		case err == nil:
			fmt.Fprintf(stderr, "hyperclay --app: %s\n", answer)
			return 1
		case errors.Is(err, platform.ErrNoAnswer):
			fmt.Fprintln(stderr, "hyperclay --app: the running Hyperclay Desktop cannot open apps; update it")
			return 1
		case !started:
			started = true
			if err := start(); err != nil {
				fmt.Fprintf(stderr, "hyperclay --app: could not start Hyperclay Desktop: %v\n", err)
				return 1
			}
		}
		if time.Now().After(deadline) {
			fmt.Fprintln(stderr, "hyperclay --app: Hyperclay Desktop did not start in time")
			return 1
		}
		time.Sleep(forwardRetry)
	}
}
