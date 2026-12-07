//go:build darwin

package platform

func markDigest(path string) (string, error) {
	mark, err := readXattr(path, downloadMarkAttr)
	if err != nil || mark == nil {
		return "", err
	}
	return quarantineDigest(string(mark)), nil
}

func fileMarkDigest(path string) (string, error) { return markDigest(path) }

func localSaveMark(path string) bool {
	mark, err := readXattr(path, downloadMarkAttr)
	return err == nil && mark != nil && quarantineLocalSave(string(mark))
}
