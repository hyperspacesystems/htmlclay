package main

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"testing"

	"github.com/panphora/htmlclay/internal/appcore"
	"github.com/panphora/htmlclay/internal/config"
)

// real is a path with symlinks resolved, as the host reports the folder's root.
func real(t *testing.T, path string) string {
	t.Helper()
	resolved, err := filepath.EvalSymlinks(path)
	if err != nil {
		t.Fatal(err)
	}
	return resolved
}

func writeTestProgram(t *testing.T, dir, name string, mode os.FileMode) string {
	t.Helper()
	if runtime.GOOS == "windows" {
		name += ".exe"
	}
	path := filepath.Join(dir, name)
	if err := os.WriteFile(path, []byte("#!/bin/sh\necho ok\n"), mode); err != nil {
		t.Fatal(err)
	}
	return path
}

// waitForSetupRequest waits for the question of one kind to reach the snapshot,
// the way the request window sees it.
func waitForSetupRequest(t *testing.T, a *app, kind string) appcore.Request {
	t.Helper()
	var found appcore.Request
	waitFor(t, "the "+kind+" question to reach the snapshot", func() bool {
		for _, r := range a.snapshot().Requests {
			if r.Kind == kind {
				found = r
				return true
			}
		}
		return false
	})
	return found
}

// answerSetup sends the answer the Mac app sends for one request, with the path
// a choose-file answer carries.
func answerSetup(t *testing.T, a *app, actionID string, request appcore.Request, answer, path string) error {
	t.Helper()
	args := map[string]any{"id": request.ID, "revision": request.Revision, "answer": answer}
	if path != "" {
		args["path"] = path
	}
	_, refusal := a.do(context.Background(), coreAction(t, actionID, "request.answer", args), ChannelShell)
	if refusal != nil {
		return fmt.Errorf("answer %s for %s was refused: %+v", answer, request.ID, refusal)
	}
	return nil
}

// m3ProgramDo sends one action the way a shell sends it and answers why nothing
// happened, or nil.
func m3ProgramDo(t *testing.T, a *app, ch Channel, typ string, args map[string]any) *appcore.Refusal {
	t.Helper()
	raw, err := json.Marshal(args)
	if err != nil {
		t.Fatal(err)
	}
	_, refusal := a.do(context.Background(), appcore.Action{Type: typ, Args: raw}, ch)
	return refusal
}

// blockConfigDir makes every Save fail, without changing anything in memory: the
// config directory's path becomes a regular file, so it cannot be created.
func blockConfigDir(t *testing.T, cfgBase string) {
	t.Helper()
	if err := os.RemoveAll(config.DirFrom(cfgBase)); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(config.DirFrom(cfgBase), []byte("blocks the config directory"), 0o600); err != nil {
		t.Fatal(err)
	}
}
