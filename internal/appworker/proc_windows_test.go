//go:build windows

package appworker

import "golang.org/x/sys/windows"

// stillActive is what GetExitCodeProcess answers for a process that still runs.
const stillActive = 259

// testProcessAlive reports whether pid still runs.
func testProcessAlive(pid int) bool {
	h, err := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION, false, uint32(pid))
	if err != nil {
		return false
	}
	defer windows.CloseHandle(h)
	var code uint32
	if err := windows.GetExitCodeProcess(h, &code); err != nil {
		return false
	}
	return code == stillActive
}

// testKillProcess ends pid so a failure cannot leave it running.
func testKillProcess(pid int) {
	h, err := windows.OpenProcess(windows.PROCESS_TERMINATE, false, uint32(pid))
	if err != nil {
		return
	}
	defer windows.CloseHandle(h)
	windows.TerminateProcess(h, 1)
}
