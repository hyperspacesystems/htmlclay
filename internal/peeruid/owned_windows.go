//go:build windows

package peeruid

import (
	"errors"
	"net/netip"
	"unsafe"

	"golang.org/x/sys/windows"
)

const tcpTableOwnerPIDConnections = 4

var (
	modIPHlpAPI             = windows.NewLazySystemDLL("iphlpapi.dll")
	procGetExtendedTcpTable = modIPHlpAPI.NewProc("GetExtendedTcpTable")
)

// Self returns the Account of this process, populated with its token user SID.
func Self() (Account, error) {
	user, err := windows.GetCurrentProcessToken().GetTokenUser()
	if err != nil {
		return Account{}, err
	}
	return Account{SID: user.User.Sid.String()}, nil
}

// OwnedBy reports whether a process whose token user SID equals want.SID holds
// the client end of the loopback TCP connection (local is the server's endpoint,
// remote is the client's endpoint). Uses GetExtendedTcpTable + OpenProcess with
// PROCESS_QUERY_LIMITED_INFORMATION + OpenProcessToken(TOKEN_QUERY).
func OwnedBy(local, remote netip.AddrPort, want Account) (bool, error) {
	if want.SID == "" {
		return false, errEmptySID
	}
	if !local.IsValid() || !remote.IsValid() || local.Port() == 0 || remote.Port() == 0 {
		return false, errors.New("peeruid: invalid connection address")
	}
	local = normalizeAddrPort(local)
	remote = normalizeAddrPort(remote)
	if local.Addr().Is4() != remote.Addr().Is4() {
		return false, errors.New("peeruid: mismatched address families")
	}

	if remote.Addr().Is4() {
		table4, err := getExtendedTCPTable(windows.AF_INET)
		if err != nil {
			return false, err
		}
		pid, found, err := findOwnerPIDv4(table4, local, remote)
		if err != nil {
			return false, err
		}
		if found {
			return pidMatchesSID(pid, want.SID, pidUserSID)
		}
		// Dual-stack IPv6 clients connected to ::ffff:127.0.0.1 appear in the
		// IPv6 table. If IPv6 is unavailable, treat as not found.
		table6, err := getExtendedTCPTable(windows.AF_INET6)
		if err != nil {
			return false, nil
		}
		return ownedByWindows(nil, table6, local, remote, want, pidUserSID)
	}

	table6, err := getExtendedTCPTable(windows.AF_INET6)
	if err != nil {
		return false, err
	}
	return ownedByWindows(nil, table6, local, remote, want, pidUserSID)
}

func getExtendedTCPTable(af uint32) ([]byte, error) {
	var size uint32 = 4096
	for attempt := 0; attempt < 4; attempt++ {
		buf := make([]byte, size)
		r1, _, _ := procGetExtendedTcpTable.Call(
			uintptr(unsafe.Pointer(&buf[0])),
			uintptr(unsafe.Pointer(&size)),
			0, // bOrder = FALSE
			uintptr(af),
			uintptr(tcpTableOwnerPIDConnections),
			0, // Reserved
		)
		if r1 == 0 {
			return buf[:size], nil
		}
		if windows.Errno(r1) == windows.ERROR_INSUFFICIENT_BUFFER {
			// Add headroom so new connections between calls fit on the next try.
			size += 4096
			continue
		}
		return nil, windows.Errno(r1)
	}
	return nil, windows.ERROR_INSUFFICIENT_BUFFER
}

func pidUserSID(pid uint32) (string, error) {
	h, err := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION, false, pid)
	if err != nil {
		return "", err
	}
	defer windows.CloseHandle(h)

	var tok windows.Token
	if err := windows.OpenProcessToken(h, windows.TOKEN_QUERY, &tok); err != nil {
		return "", err
	}
	defer tok.Close()

	user, err := tok.GetTokenUser()
	if err != nil {
		return "", err
	}
	return user.User.Sid.String(), nil
}
