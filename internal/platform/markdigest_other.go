//go:build !darwin && !linux && !windows

package platform

func markDigest(path string) (string, error)     { return "", nil }
func fileMarkDigest(path string) (string, error) { return "", nil }

func localSaveMark(string) bool { return false }
