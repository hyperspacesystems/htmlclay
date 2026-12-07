//go:build windows

package main

// runFakeAppChild: no test starts a window process on Windows yet.
func runFakeAppChild() int { return 2 }
