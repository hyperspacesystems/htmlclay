//go:build !darwin && !linux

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

const descendantsAvailable = false

// BecomeSubreaper makes orphaned descendants of this process its own children
// again, so a sweep can find a command that double-forked. Linux only;
// elsewhere it does nothing.
func BecomeSubreaper() error { return nil }

// ReapOrphans waits for every zombie this process adopted as a subreaper,
// except those skip claims (a run leader whose exec.Cmd waits for it). It
// returns how many it reaped.
func ReapOrphans(skip func(pid int) bool) int { return 0 }

func helperRoot(pid, self int) bool { return false }
func closeOnExec(fd uintptr)        {}
