//go:build !linux

package platform

// WatchDownloads notes nothing here: macOS and Windows mark a download on the
// file itself.
func WatchDownloads(table, dir string) (stop func(), err error) { return func() {}, nil }
