//go:build !darwin

package main

import "errors"

// startHTMLFileApps does nothing until Windows and Linux get document apps.
func (a *app) startHTMLFileApps() {}

func (a *app) serveHTMLFileApps() {}

var errHTMLFileAppsMacOnly = errors.New("apps made from HTML files run only on a Mac for now")

func openLauncher(string) error { return errHTMLFileAppsMacOnly }

var (
	appsForBundleID = func(string) []string { return nil }
	trashPath       = func(string) error { return errors.New("apps made from HTML files run only on a Mac for now") }
	bookmarkFor     = func(string) ([]byte, error) { return nil, errHTMLFileAppsMacOnly }
	resolveBookmark = func([]byte) (string, bool, error) { return "", false, errHTMLFileAppsMacOnly }
)

func registerLauncher(string) error { return nil }

// workerPath is empty off macOS: app windows open only on a Mac for now.
var workerPath = func() (string, error) { return "", errHTMLFileAppsMacOnly }

// workerBinary is the worker path a launch names, or empty.
func workerBinary() string { return "" }
