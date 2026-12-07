//go:build darwin || linux

package platform

import (
	"errors"

	"golang.org/x/sys/unix"
)

// downloaded is a download mark MarkDigest counts: on the Mac a quarantine
// record whose flags say downloaded (Preview and other sandboxed apps mark
// their own saves 0082), on Linux an internet origin or a first sight in the
// Downloads folder.
func downloaded(path string) bool {
	mark, err := markDigest(path)
	return err == nil && mark != ""
}

func keepDownloadMark(from, to string) error {
	mark, err := readXattr(from, downloadMarkAttr)
	if err != nil || mark == nil {
		return err
	}
	return unix.Setxattr(to, downloadMarkAttr, mark, 0)
}

// readXattr returns the attribute's bytes, or nil when the file has none or
// its file system keeps no attributes.
func readXattr(path, name string) ([]byte, error) {
	for {
		size, err := unix.Getxattr(path, name, nil)
		if errors.Is(err, noXattr) || errors.Is(err, unix.ENOTSUP) {
			return nil, nil
		}
		if err != nil {
			return nil, err
		}
		buf := make([]byte, size)
		n, err := unix.Getxattr(path, name, buf)
		if errors.Is(err, unix.ERANGE) {
			continue
		}
		if err != nil {
			return nil, err
		}
		return buf[:n], nil
	}
}
