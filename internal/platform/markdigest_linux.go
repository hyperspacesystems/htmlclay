//go:build linux

package platform

func markDigest(path string) (string, error) {
	if d, err := fileMarkDigest(path); err != nil || d != "" {
		return d, err
	}
	return seenMark(path)
}

func fileMarkDigest(path string) (string, error) {
	mark, err := readXattr(path, downloadMarkAttr)
	if err != nil {
		return "", err
	}
	return originDigest(string(mark)), nil
}

func localSaveMark(string) bool { return false }
