//go:build !darwin

package aitools

import "errors"

func cloneFile(src, dst string) error { return errors.ErrUnsupported }
