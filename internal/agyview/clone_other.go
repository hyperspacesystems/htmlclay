//go:build !darwin

package agyview

import "errors"

func cloneFile(src, dst string) error { return errors.ErrUnsupported }
