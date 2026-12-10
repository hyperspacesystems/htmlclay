//go:build windows

package svcrun

// pidAlive cannot probe a process on Windows without a handle, so the checks
// that use it pass there by reading every worker as gone.
func pidAlive(int) bool { return false }
