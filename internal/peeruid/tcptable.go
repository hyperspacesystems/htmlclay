package peeruid

import (
	"encoding/binary"
	"errors"
	"net/netip"
	"strings"
)

const (
	mibTCPStateListen   = 2
	mibTCPStateTimeWait = 11

	// Win32 tcpmib.h struct sizes (4-byte aligned, no padding).
	mibTCPRowOwnerPIDSize  = 24
	mibTCP6RowOwnerPIDSize = 56
)

var (
	errEmptySID     = errors.New("peeruid: empty target SID")
	errMalformedMIB = errors.New("peeruid: malformed Windows TCP table")
	errNilSIDLookup = errors.New("peeruid: nil process SID lookup")
)

// findOwnerPIDv4 parses a raw Windows MIB_TCPTABLE_OWNER_PID buffer for the
// client's socket row (row local == remote, row remote == local) and returns
// its dwOwningPid.
func findOwnerPIDv4(buf []byte, local, remote netip.AddrPort) (pid uint32, found bool, err error) {
	if len(buf) < 4 {
		return 0, false, errMalformedMIB
	}
	count := uint64(binary.LittleEndian.Uint32(buf[0:4]))
	if uint64(len(buf)-4) < count*mibTCPRowOwnerPIDSize {
		return 0, false, errMalformedMIB
	}
	wantClientLocal := normalizeAddrPort(remote)
	wantClientRemote := normalizeAddrPort(local)
	if !wantClientLocal.Addr().Is4() || !wantClientRemote.Addr().Is4() {
		return 0, false, nil
	}
	wantL4 := wantClientLocal.Addr().As4()
	wantR4 := wantClientRemote.Addr().As4()

	for i := uint64(0); i < count; i++ {
		row := buf[4+i*mibTCPRowOwnerPIDSize : 4+(i+1)*mibTCPRowOwnerPIDSize]
		state := binary.LittleEndian.Uint32(row[0:4])
		if state == mibTCPStateListen || state == mibTCPStateTimeWait {
			continue
		}
		rowLP := binary.BigEndian.Uint16(row[8:10])
		rowRP := binary.BigEndian.Uint16(row[16:18])
		if rowLP != wantClientLocal.Port() || rowRP != wantClientRemote.Port() {
			continue
		}
		var laddr, raddr [4]byte
		copy(laddr[:], row[4:8])
		copy(raddr[:], row[12:16])
		if laddr != wantL4 || raddr != wantR4 {
			continue
		}
		owningPID := binary.LittleEndian.Uint32(row[20:24])
		if owningPID == 0 {
			continue
		}
		return owningPID, true, nil
	}
	return 0, false, nil
}

// findOwnerPIDv6 parses a raw Windows MIB_TCP6TABLE_OWNER_PID buffer for the
// client's socket row (row local == remote, row remote == local) and returns
// its dwOwningPid. IPv4-mapped IPv6 addresses (::ffff:127.0.0.1) are unmapped
// before comparison so dual-stack IPv6 clients connecting to IPv4 loopback match.
func findOwnerPIDv6(buf []byte, local, remote netip.AddrPort) (pid uint32, found bool, err error) {
	if len(buf) < 4 {
		return 0, false, errMalformedMIB
	}
	count := uint64(binary.LittleEndian.Uint32(buf[0:4]))
	if uint64(len(buf)-4) < count*mibTCP6RowOwnerPIDSize {
		return 0, false, errMalformedMIB
	}
	wantClientLocal := normalizeAddrPort(remote)
	wantClientRemote := normalizeAddrPort(local)

	for i := uint64(0); i < count; i++ {
		row := buf[4+i*mibTCP6RowOwnerPIDSize : 4+(i+1)*mibTCP6RowOwnerPIDSize]
		state := binary.LittleEndian.Uint32(row[48:52])
		if state == mibTCPStateListen || state == mibTCPStateTimeWait {
			continue
		}
		rowLP := binary.BigEndian.Uint16(row[20:22])
		rowRP := binary.BigEndian.Uint16(row[44:46])
		if rowLP != wantClientLocal.Port() || rowRP != wantClientRemote.Port() {
			continue
		}
		var laddr, raddr [16]byte
		copy(laddr[:], row[0:16])
		copy(raddr[:], row[24:40])
		la := netip.AddrFrom16(laddr).Unmap()
		ra := netip.AddrFrom16(raddr).Unmap()
		if la != wantClientLocal.Addr() || ra != wantClientRemote.Addr() {
			continue
		}
		owningPID := binary.LittleEndian.Uint32(row[52:56])
		if owningPID == 0 {
			continue
		}
		return owningPID, true, nil
	}
	return 0, false, nil
}

// ownedByWindows implements the Windows ownership decision over raw
// GetExtendedTcpTable buffers and an injectable process-SID reader so the logic
// can be tested on any OS.
func ownedByWindows(
	table4, table6 []byte,
	local, remote netip.AddrPort,
	want Account,
	sidOfPID func(pid uint32) (string, error),
) (bool, error) {
	if want.SID == "" {
		return false, errEmptySID
	}
	if sidOfPID == nil {
		return false, errNilSIDLookup
	}
	if !local.IsValid() || !remote.IsValid() || local.Port() == 0 || remote.Port() == 0 {
		return false, errors.New("peeruid: invalid connection address")
	}
	local = normalizeAddrPort(local)
	remote = normalizeAddrPort(remote)
	if local.Addr().Is4() != remote.Addr().Is4() {
		return false, errors.New("peeruid: mismatched address families")
	}

	var (
		pid   uint32
		found bool
		err   error
	)
	if remote.Addr().Is4() {
		if table4 != nil {
			pid, found, err = findOwnerPIDv4(table4, local, remote)
			if err != nil {
				return false, err
			}
		}
		if !found && table6 != nil {
			pid, found, err = findOwnerPIDv6(table6, local, remote)
			if err != nil {
				return false, err
			}
		}
	} else if table6 != nil {
		pid, found, err = findOwnerPIDv6(table6, local, remote)
		if err != nil {
			return false, err
		}
	}
	if !found {
		return false, nil
	}
	return pidMatchesSID(pid, want.SID, sidOfPID)
}

func pidMatchesSID(pid uint32, wantSID string, sidOfPID func(pid uint32) (string, error)) (bool, error) {
	if wantSID == "" {
		return false, errEmptySID
	}
	if sidOfPID == nil {
		return false, errNilSIDLookup
	}
	gotSID, err := sidOfPID(pid)
	if err != nil {
		return false, err
	}
	return gotSID != "" && strings.EqualFold(gotSID, wantSID), nil
}
