//go:build !linux

package appwindow

import (
	"os"

	"github.com/panphora/htmlclay/internal/procsweep"
)

func sessionPipe() *procsweep.Pipe { return nil }

func protocolFiles() (in, out *os.File, err error) { return os.Stdin, os.Stdout, nil }
