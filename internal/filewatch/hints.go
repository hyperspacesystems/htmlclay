package filewatch

// Hints names the folders a source of reports has seen something happen in, since they were last taken. A hint is a reason
// to look and nothing more: what changed, if anything, is decided by whoever looks.
type Hints struct {
	// Folders is keyed by path relative to the watched folder, with slashes, "" for the watched folder itself. True means
	// everything below it may have changed too.
	Folders map[string]bool
	// All means reports were lost: any folder may have changed.
	All bool
}
