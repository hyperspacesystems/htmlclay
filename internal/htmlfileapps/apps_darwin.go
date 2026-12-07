//go:build darwin

package htmlfileapps

// AppsFolder is where launchers go on this OS.
func AppsFolder(home string) string { return MacAppsFolder(home) }
