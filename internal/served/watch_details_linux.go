package served

import (
	"io/fs"
	"syscall"
)

func watchDetails(info fs.FileInfo) (ctime int64, id uint64, remote bool) {
	stat, ok := info.Sys().(*syscall.Stat_t)
	if !ok {
		return 0, 0, false
	}
	return stat.Ctim.Nano(), stat.Ino, false
}
