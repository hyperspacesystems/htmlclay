//go:build !darwin || !cgo

package macfs

import "errors"

var errUnsupported = errors.New("macfs: only on a Mac")

func Bookmark(string) ([]byte, error)              { return nil, errUnsupported }
func ResolveBookmark([]byte) (string, bool, error) { return "", false, errUnsupported }
func AppsForBundleID(string) []string              { return nil }
func Trash(string) error                           { return errUnsupported }
