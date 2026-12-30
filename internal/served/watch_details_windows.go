package served

import (
	"io/fs"
	"syscall"

	"golang.org/x/sys/windows"
)

// watchDetails on Windows has no change time, because a folder listing does not carry one. The creation time tells a folder
// from another one that took its name.
func watchDetails(info fs.FileInfo) (ctime int64, id uint64, remote bool) {
	data, ok := info.Sys().(*syscall.Win32FileAttributeData)
	if !ok {
		return 0, 0, false
	}
	const away = windows.FILE_ATTRIBUTE_OFFLINE | windows.FILE_ATTRIBUTE_RECALL_ON_OPEN | windows.FILE_ATTRIBUTE_RECALL_ON_DATA_ACCESS
	return 0, uint64(data.CreationTime.Nanoseconds()), data.FileAttributes&away != 0
}
