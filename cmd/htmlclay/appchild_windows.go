//go:build windows

package main

import (
	"os/exec"

	"github.com/panphora/htmlclay/internal/procsweep"
)

func newAppSession() (*procsweep.Pipe, error) { return nil, nil }

func appChildAttr(cmd *exec.Cmd, _ *procsweep.Pipe) {}
