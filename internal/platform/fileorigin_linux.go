//go:build linux

package platform

import (
	"os"
	"syscall"
	"time"
)

// createTime is unknown here: Linux keeps no birth time in the stat every
// filesystem answers, so the modification time is all there is.
func createTime(os.FileInfo) (time.Time, bool) { return time.Time{}, false }

func changeTime(info os.FileInfo) (time.Time, bool) {
	st, ok := info.Sys().(*syscall.Stat_t)
	if !ok {
		return time.Time{}, false
	}
	return time.Unix(st.Ctim.Unix()), true
}
