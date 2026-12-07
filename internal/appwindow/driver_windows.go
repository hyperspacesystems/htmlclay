//go:build windows

package appwindow

import (
	"fmt"
	"os"

	"github.com/panphora/htmlclay/internal/appwindow/wv2win"
)

func newDriver(id string) (Driver, int) {
	d, err := wv2win.New(id)
	if err != nil {
		fmt.Fprintf(os.Stderr, "app window: %v\n", err)
		return nil, ExitNoWebView
	}
	return d, 0
}
