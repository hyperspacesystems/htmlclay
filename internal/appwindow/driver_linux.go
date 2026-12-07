//go:build linux

package appwindow

import (
	"errors"
	"fmt"
	"os"
	"runtime"

	"github.com/panphora/htmlclay/internal/appwindow/gtkwin"
)

// GTK and WebKit stay on the thread that started them, and parts of GLib
// expect the process's first thread, so the window process pins the main
// goroutine to it before main runs. Main's own LockOSThread then keeps it.
func init() {
	if len(os.Args) > 1 && os.Args[1] == Arg {
		runtime.LockOSThread()
	}
}

func newDriver(id string) (Driver, int) {
	d, err := gtkwin.New(id)
	if err == nil {
		return d, 0
	}
	fmt.Fprintf(os.Stderr, "app window: %v\n", err)
	if errors.Is(err, gtkwin.ErrNoDisplay) {
		return nil, ExitNoDisplay
	}
	return nil, ExitNoWebView
}
