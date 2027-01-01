//go:build !windows && !linux

package platform

import "errors"

func readFileTypes() FileTypeState {
	return FileTypeState{Default: "unknown"}
}

func makeDefault(string) error { return errors.ErrUnsupported }

func stopOpening() error { return errors.ErrUnsupported }

func setHTMLOpenWith(_ string, _ bool) error { return errors.ErrUnsupported }

func registerFileTypes(_ string, _ FileTypeOptions) error { return nil }
