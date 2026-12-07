//go:build !darwin

package main

import "errors"

// startDocApps does nothing until Windows and Linux get document apps.
func (a *app) startDocApps() {}

func (a *app) serveDocApps() {}

var errDocAppsMacOnly = errors.New("apps made from HTML files run only on a Mac for now")

func openLauncher(string) error { return errDocAppsMacOnly }

var (
	appsForBundleID = func(string) []string { return nil }
	trashPath       = func(string) error { return errors.New("apps made from HTML files run only on a Mac for now") }
	bookmarkFor     = func(string) ([]byte, error) { return nil, errDocAppsMacOnly }
	resolveBookmark = func([]byte) (string, bool, error) { return "", false, errDocAppsMacOnly }
)

func registerLauncher(string) error { return nil }
