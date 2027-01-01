//go:build linux

package appwindow

import (
	"os"

	"github.com/panphora/htmlclay/internal/procsweep"
	"golang.org/x/sys/unix"
)

// sessionPipe is the session pipe Hyperclay Desktop passed as fd 3, or nil. It must
// run before protocolFiles, which would otherwise reuse fd 3.
func sessionPipe() *procsweep.Pipe {
	p, ok := procsweep.Inherited(3, "session")
	if !ok {
		return nil
	}
	return p
}

// protocolFiles moves the protocol off fds 0 and 1, close-on-exec: a library
// that prints to standard output cannot corrupt it, and a WebKit helper that
// inherits fds 0 to 2 cannot hold Hyperclay Desktop's pipes open after the window is
// gone. fd 0 becomes /dev/null and fd 1 becomes standard error.
func protocolFiles() (in, out *os.File, err error) {
	inFD, err := unix.FcntlInt(0, unix.F_DUPFD_CLOEXEC, 3)
	if err != nil {
		return nil, nil, err
	}
	outFD, err := unix.FcntlInt(1, unix.F_DUPFD_CLOEXEC, 3)
	if err != nil {
		unix.Close(inFD)
		return nil, nil, err
	}
	if null, err := unix.Open("/dev/null", unix.O_RDONLY, 0); err == nil {
		unix.Dup3(null, 0, 0)
		unix.Close(null)
	}
	unix.Dup3(2, 1, 0)
	return os.NewFile(uintptr(inFD), "protocol-in"), os.NewFile(uintptr(outFD), "protocol-out"), nil
}
