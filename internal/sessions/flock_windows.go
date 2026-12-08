//go:build windows

package sessions

import (
	"errors"

	"golang.org/x/sys/windows"
)

func isPresenceLocked(path string) bool {
	name, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return false
	}
	h, err := windows.CreateFile(name, windows.GENERIC_READ,
		windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE, nil,
		windows.OPEN_EXISTING, windows.FILE_ATTRIBUTE_NORMAL, 0)
	if err != nil {
		return false
	}
	defer windows.CloseHandle(h)
	var ol windows.Overlapped
	err = windows.LockFileEx(h, windows.LOCKFILE_FAIL_IMMEDIATELY, 0, 1, 0, &ol)
	if errors.Is(err, windows.ERROR_LOCK_VIOLATION) {
		return true
	}
	if err != nil {
		return false
	}
	_ = windows.UnlockFileEx(h, 0, 1, 0, &ol)
	return false
}
