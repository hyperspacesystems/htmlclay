//go:build darwin

package agyview

import "golang.org/x/sys/unix"

// cloneFile makes dst an APFS clone of src: no data is copied and no space is
// used. It fails on a volume that cannot clone.
func cloneFile(src, dst string) error {
	return unix.Clonefile(src, dst, unix.CLONE_NOFOLLOW)
}
