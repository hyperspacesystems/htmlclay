//go:build linux

package peeruid

import (
	"encoding/binary"
	"errors"
	"net/netip"
	"os"
)

// Self returns the Account of this process.
func Self() (Account, error) {
	return Account{UID: uint32(os.Geteuid())}, nil
}

// OwnedBy reports whether a process running as want.UID holds the client end of
// the loopback TCP connection (local is the server's endpoint, remote is the
// client's endpoint) by reading /proc/net/tcp and /proc/net/tcp6.
func OwnedBy(local, remote netip.AddrPort, want Account) (bool, error) {
	if !local.IsValid() || !remote.IsValid() || local.Port() == 0 || remote.Port() == 0 {
		return false, errors.New("peeruid: invalid connection address")
	}
	local = normalizeAddrPort(local)
	remote = normalizeAddrPort(remote)
	if local.Addr().Is4() != remote.Addr().Is4() {
		return false, errors.New("peeruid: mismatched address families")
	}

	if remote.Addr().Is4() {
		found, owned, err := ownedInProcFile("/proc/net/tcp", local, remote, want.UID)
		if err != nil {
			return false, err
		}
		if found {
			return owned, nil
		}
		// A dual-stack IPv6 client connected to ::ffff:127.0.0.1 appears in
		// /proc/net/tcp6 rather than /proc/net/tcp. Ignore missing tcp6 on
		// IPv4-only kernels.
		found, owned, err = ownedInProcFile("/proc/net/tcp6", local, remote, want.UID)
		if err != nil {
			if errors.Is(err, os.ErrNotExist) {
				return false, nil
			}
			return false, err
		}
		return found && owned, nil
	}

	found, owned, err := ownedInProcFile("/proc/net/tcp6", local, remote, want.UID)
	if err != nil {
		return false, err
	}
	return found && owned, nil
}

func ownedInProcFile(path string, local, remote netip.AddrPort, wantUID uint32) (found bool, owned bool, err error) {
	f, err := os.Open(path)
	if err != nil {
		return false, false, err
	}
	defer f.Close()
	return parseProcNetTCP(f, local, remote, wantUID, binary.NativeEndian)
}
