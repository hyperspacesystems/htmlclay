//go:build !windows

package service

import "os/exec"

// beforeStart does nothing off Windows, where a child shares Hyperclay Desktop's terminal
// or has none.
func beforeStart(cmd *exec.Cmd) {}

// afterStart does nothing off Windows: the service holds no file descriptors of
// its own and end of stdin ends it when the app goes away.
func afterStart(cmd *exec.Cmd) (func(), error) {
	return nil, nil
}
