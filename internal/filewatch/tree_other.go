//go:build !linux && !windows && (!darwin || !cgo)

package filewatch

// WatchTree has no source of reports on this system yet.
func WatchTree(string, TreeOptions) (*Tree, error) { return nil, ErrNoReports }
