//go:build !linux

package appwindow

import (
	"os"

	"github.com/panphora/htmlclay/internal/procsweep"
)

func sessionPipe() *procsweep.Pipe { return nil }

func protocolFiles() (in, out *os.File, err error) {
	out = os.Stdout
	if null, openErr := os.OpenFile(os.DevNull, os.O_WRONLY, 0); openErr == nil {
		os.Stdout = null
	}
	return os.Stdin, out, nil
}
