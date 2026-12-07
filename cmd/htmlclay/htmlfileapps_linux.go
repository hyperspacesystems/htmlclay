//go:build linux

package main

import (
	"github.com/panphora/htmlclay/internal/appwindow/gtkwin"
	"github.com/panphora/htmlclay/internal/xdgtrash"
)

// On Linux an uninstalled launcher and a file an app removes go to the
// FreeDesktop Trash, and an app window needs WebKitGTK.
func init() {
	trashPath = xdgtrash.Trash
	workerTrash = xdgtrash.Trash
	appWindowsCanOpen = gtkwin.Present
}
