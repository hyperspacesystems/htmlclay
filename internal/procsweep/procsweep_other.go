//go:build !darwin

package procsweep

import "os"

// Nothing outside macOS can look a process up yet, so only process groups stop
// commands there (milestones 8a and 8b give Windows and Linux their own lookups).

func responsibilityAvailable() bool    { return false }
func responsibleFor(pid int) int       { return 0 }
func coalitionOf(pid int) uint64       { return 0 }
func parentOf(pid int) int             { return 0 }
func holdsPipe(pid int, h uint64) bool { return false }
func killPID(pid int) bool             { return false }
func pipeHandleOf(f *os.File) uint64   { return 0 }
func allPIDs() []int                   { return nil }
func pidPath(pid int) string           { return "" }
func commandLine(pid int) string       { return "" }
func Alive(pid int) bool               { return false }
