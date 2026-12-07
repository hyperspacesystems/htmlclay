//go:build !darwin

package main

import "errors"

// startDocApps does nothing until Windows and Linux get document apps.
func (a *app) startDocApps() {}

func (a *app) serveDocApps() {}

func openLauncher(string) error { return errors.New("apps made from HTML files run only on a Mac for now") }

func registerLauncher(string) error { return nil }
