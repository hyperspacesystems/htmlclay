//go:build !darwin && !linux && !windows

package peeruid

import "net/netip"

// Self fails closed on platforms without a loopback peer-owner lookup.
func Self() (Account, error) {
	return Account{}, ErrUnsupported
}

// OwnedBy fails closed on platforms without a loopback peer-owner lookup.
func OwnedBy(local, remote netip.AddrPort, want Account) (bool, error) {
	return false, ErrUnsupported
}
