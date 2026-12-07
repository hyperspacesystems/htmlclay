package browser

// revealCommandLine is the Windows command line that opens Explorer with path
// selected. Explorer reads /select, only when the quotes wrap the path alone:
// Go's own argument quoting wraps "/select,<path>" whole when the path holds a
// space, and Explorer then opens Documents with nothing selected. A Windows
// path never holds a quote mark, so wrapping it is safe.
func revealCommandLine(path string) string {
	return `explorer /select,"` + path + `"`
}
