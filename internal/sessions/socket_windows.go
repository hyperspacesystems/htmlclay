//go:build windows

package sessions

import (
	"context"
	"os"
	"time"
)

func probeSocket(ctx context.Context, socketPath string, timeout time.Duration) bool {
	_, err := os.Stat(socketPath)
	return err == nil
}
