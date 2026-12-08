//go:build !darwin && !linux && !windows

package sessions

func pidMatches(pid int, procStart int64) bool { return false }
