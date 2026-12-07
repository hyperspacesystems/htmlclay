//go:build windows

package platform

import "os"

func markDigest(path string) (string, error) {
	stream, err := os.ReadFile(path + zoneStream)
	if err != nil {
		_, statErr := os.Stat(path)
		return "", statErr
	}
	return zoneDigest(string(stream)), nil
}

func fileMarkDigest(path string) (string, error) { return markDigest(path) }

func localSaveMark(string) bool { return false }
