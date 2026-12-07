//go:build !darwin

package pageopen

// isPackage is false off the Mac: a folder there never launches anything.
func isPackage(string) bool { return false }
