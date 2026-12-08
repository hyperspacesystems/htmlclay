//go:build !windows

package sessions

import (
	"context"
	"net"
	"os"
	"time"
)

func probeSocket(ctx context.Context, socketPath string, timeout time.Duration) bool {
	fi, err := os.Stat(socketPath)
	if err != nil || fi.Mode()&os.ModeSocket == 0 {
		return false
	}
	conn, err := (&net.Dialer{Timeout: timeout}).DialContext(ctx, "unix", socketPath)
	if err != nil {
		return false
	}
	conn.Close()
	return true
}
