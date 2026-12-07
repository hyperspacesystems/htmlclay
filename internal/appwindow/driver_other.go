//go:build !linux && !windows

package appwindow

import (
	"fmt"
	"os"
)

func newDriver(id string) (Driver, int) {
	fmt.Fprintln(os.Stderr, "app window: this build has no web view for this OS")
	return nil, ExitNoWebView
}
