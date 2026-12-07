//go:build windows

package platform

import "os"

const zoneStream = ":Zone.Identifier"

// carrySeen has no Downloads table to carry here: the Zone.Identifier stream
// is the whole mark.
func carrySeen(from, to string, move bool) {}

// CarryAppDownloadMark is a no-op on Windows, where Zone.Identifier travels on
// the file's own stream rather than an inode table.
func CarryAppDownloadMark(path, recordMark string) bool { return false }

// keepDownloadMark copies the Zone.Identifier stream. A file with no stream,
// or on a drive with no streams at all (FAT32), has no mark to keep.
func keepDownloadMark(from, to string) error {
	mark, err := os.ReadFile(from + zoneStream)
	if err != nil {
		return nil
	}
	return os.WriteFile(to+zoneStream, mark, 0o644)
}
