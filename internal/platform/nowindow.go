package platform

import "os/exec"

// NoConsoleWindow keeps a console program Hyperclay Desktop runs, such as cmd, from
// opening a terminal window of its own on Windows. Elsewhere it does nothing.
func NoConsoleWindow(cmd *exec.Cmd) { noConsoleWindow(cmd) }
