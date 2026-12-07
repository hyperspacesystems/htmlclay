//go:build linux

package platform

func markDigest(path string) (string, error) {
	mark, err := readXattr(path, downloadMarkAttr)
	if err != nil {
		return "", err
	}
	if d := originDigest(string(mark)); d != "" {
		return d, nil
	}
	return seenMark(path)
}

func localSaveMark(string) bool { return false }
