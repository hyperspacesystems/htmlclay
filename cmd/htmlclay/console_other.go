//go:build !windows

package main

func releaseOwnConsole() {}

// allowAnyForeground lets the next window another process opens take the
// foreground. Only Windows asks for that permission.
func allowAnyForeground() {}
