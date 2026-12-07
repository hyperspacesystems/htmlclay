package peeruid

import (
	"encoding/binary"
	"errors"
	"net/netip"
	"testing"
)

type testMIBv4Row struct {
	state     uint32
	localIP   [4]byte
	localPort uint16
	remIP     [4]byte
	remPort   uint16
	pid       uint32
}

func encodeMIBv4(rows []testMIBv4Row) []byte {
	buf := make([]byte, 4+len(rows)*mibTCPRowOwnerPIDSize)
	binary.LittleEndian.PutUint32(buf[0:4], uint32(len(rows)))
	for i, r := range rows {
		off := 4 + i*mibTCPRowOwnerPIDSize
		binary.LittleEndian.PutUint32(buf[off:off+4], r.state)
		copy(buf[off+4:off+8], r.localIP[:])
		// Win32 stores network-byte-order port in the low 16 bits of dwLocalPort.
		binary.BigEndian.PutUint16(buf[off+8:off+10], r.localPort)
		copy(buf[off+12:off+16], r.remIP[:])
		binary.BigEndian.PutUint16(buf[off+16:off+18], r.remPort)
		binary.LittleEndian.PutUint32(buf[off+20:off+24], r.pid)
	}
	return buf
}

type testMIBv6Row struct {
	localIP   [16]byte
	localPort uint16
	remIP     [16]byte
	remPort   uint16
	state     uint32
	pid       uint32
}

func encodeMIBv6(rows []testMIBv6Row) []byte {
	buf := make([]byte, 4+len(rows)*mibTCP6RowOwnerPIDSize)
	binary.LittleEndian.PutUint32(buf[0:4], uint32(len(rows)))
	for i, r := range rows {
		off := 4 + i*mibTCP6RowOwnerPIDSize
		copy(buf[off:off+16], r.localIP[:])
		binary.BigEndian.PutUint16(buf[off+20:off+22], r.localPort)
		copy(buf[off+24:off+40], r.remIP[:])
		binary.BigEndian.PutUint16(buf[off+44:off+46], r.remPort)
		binary.LittleEndian.PutUint32(buf[off+48:off+52], r.state)
		binary.LittleEndian.PutUint32(buf[off+52:off+56], r.pid)
	}
	return buf
}

// TestOwnedByWindowsIPv4AndForeignSID guards MIB_TCPTABLE_OWNER_PID parsing
// and process-SID verification: matching the client row (not the server row),
// refusing a row owned by another SID, refusing on ERROR_ACCESS_DENIED from
// OpenProcess/OpenProcessToken, skipping LISTEN/TIME_WAIT/PID 0, and rejecting
// empty SIDs or truncated tables.
// Bugs that fail it: reading the server row instead of the client row, treating
// access denied as allow, swapping port byte order, or ignoring want.SID.
func TestOwnedByWindowsIPv4AndForeignSID(t *testing.T) {
	const (
		selfSID  = "S-1-5-21-3623811015-3361044348-30300820-1001"
		otherSID = "S-1-5-21-3623811015-3361044348-30300820-1002"
	)
	lo4 := [4]byte{127, 0, 0, 1}
	local := netip.MustParseAddrPort("127.0.0.1:1212")
	remote := netip.MustParseAddrPort("127.0.0.1:50000")

	sids := map[uint32]string{
		100: selfSID,
		200: otherSID,
	}
	lookup := func(pid uint32) (string, error) {
		if pid == 300 {
			return "", errors.New("access is denied")
		}
		if s, ok := sids[pid]; ok {
			return s, nil
		}
		return "", errors.New("no such process")
	}

	t.Run("foreign_client_beside_own_server_row_answers_no", func(t *testing.T) {
		table4 := encodeMIBv4([]testMIBv4Row{
			{state: mibTCPStateListen, localIP: lo4, localPort: 1212, remIP: [4]byte{}, remPort: 0, pid: 100},
			{state: 5, localIP: lo4, localPort: 1212, remIP: lo4, remPort: 50000, pid: 100}, // server row (self)
			{state: 5, localIP: lo4, localPort: 50000, remIP: lo4, remPort: 1212, pid: 200}, // client row (foreign)
		})
		ok, err := ownedByWindows(table4, nil, local, remote, Account{SID: selfSID}, lookup)
		if err != nil || ok {
			t.Fatalf("foreign SID client: got %v, %v; want false, nil", ok, err)
		}
		ok, err = ownedByWindows(table4, nil, local, remote, Account{SID: otherSID}, lookup)
		if err != nil || !ok {
			t.Fatalf("matching foreign SID want: got %v, %v; want true, nil", ok, err)
		}
	})

	t.Run("same_account_client_answers_yes", func(t *testing.T) {
		table4 := encodeMIBv4([]testMIBv4Row{
			{state: 5, localIP: lo4, localPort: 1212, remIP: lo4, remPort: 50000, pid: 100},
			{state: 5, localIP: lo4, localPort: 50000, remIP: lo4, remPort: 1212, pid: 100},
		})
		ok, err := ownedByWindows(table4, nil, local, remote, Account{SID: selfSID}, lookup)
		if err != nil || !ok {
			t.Fatalf("same-SID client: got %v, %v; want true, nil", ok, err)
		}
	})

	t.Run("access_denied_refuses_never_allows", func(t *testing.T) {
		table4 := encodeMIBv4([]testMIBv4Row{
			{state: 5, localIP: lo4, localPort: 50000, remIP: lo4, remPort: 1212, pid: 300},
		})
		ok, err := ownedByWindows(table4, nil, local, remote, Account{SID: selfSID}, lookup)
		if err == nil || ok {
			t.Fatalf("access-denied peer: got %v, %v; want false, non-nil error", ok, err)
		}
	})

	t.Run("time_wait_listen_and_pid0_ignored", func(t *testing.T) {
		table4 := encodeMIBv4([]testMIBv4Row{
			{state: mibTCPStateTimeWait, localIP: lo4, localPort: 50000, remIP: lo4, remPort: 1212, pid: 100},
			{state: mibTCPStateListen, localIP: lo4, localPort: 50000, remIP: lo4, remPort: 1212, pid: 100},
			{state: 5, localIP: lo4, localPort: 50000, remIP: lo4, remPort: 1212, pid: 0},
		})
		ok, err := ownedByWindows(table4, nil, local, remote, Account{SID: selfSID}, lookup)
		if err != nil || ok {
			t.Fatalf("TIME_WAIT/LISTEN/PID0: got %v, %v; want false, nil", ok, err)
		}
	})

	t.Run("empty_sid_and_truncated_buffer_refuse", func(t *testing.T) {
		table4 := encodeMIBv4([]testMIBv4Row{
			{state: 5, localIP: lo4, localPort: 50000, remIP: lo4, remPort: 1212, pid: 100},
		})
		if ok, err := ownedByWindows(table4, nil, local, remote, Account{}, lookup); err == nil || ok {
			t.Fatalf("empty SID: got %v, %v; want false, error", ok, err)
		}
		if ok, err := ownedByWindows(table4[:10], nil, local, remote, Account{SID: selfSID}, lookup); err == nil || ok {
			t.Fatalf("truncated table: got %v, %v; want false, error", ok, err)
		}
	})
}

// TestOwnedByWindowsIPv6AndMapped guards MIB_TCP6TABLE_OWNER_PID parsing for
// [::1] and dual-stack IPv4-mapped ::ffff:127.0.0.1 entries.
// Bugs that fail it: wrong field offsets for MIB_TCP6ROW_OWNER_PID (state at 48,
// owning PID at 52), or failing to fall back to table6 for IPv4-mapped peers.
func TestOwnedByWindowsIPv6AndMapped(t *testing.T) {
	const (
		selfSID  = "S-1-5-21-3623811015-3361044348-30300820-1001"
		otherSID = "S-1-5-21-3623811015-3361044348-30300820-1002"
	)
	lookup := func(pid uint32) (string, error) {
		switch pid {
		case 100:
			return selfSID, nil
		case 200:
			return otherSID, nil
		default:
			return "", errors.New("unknown pid")
		}
	}

	t.Run("ipv6_loopback", func(t *testing.T) {
		lo6 := netip.MustParseAddr("::1").As16()
		local := netip.MustParseAddrPort("[::1]:1212")
		remote := netip.MustParseAddrPort("[::1]:50000")
		table6 := encodeMIBv6([]testMIBv6Row{
			{localIP: lo6, localPort: 1212, remIP: lo6, remPort: 50000, state: 5, pid: 100},
			{localIP: lo6, localPort: 50000, remIP: lo6, remPort: 1212, state: 5, pid: 200},
		})
		ok, err := ownedByWindows(nil, table6, local, remote, Account{SID: selfSID}, lookup)
		if err != nil || ok {
			t.Fatalf("IPv6 foreign SID: got %v, %v; want false, nil", ok, err)
		}
		ok, err = ownedByWindows(nil, table6, local, remote, Account{SID: otherSID}, lookup)
		if err != nil || !ok {
			t.Fatalf("IPv6 matching SID: got %v, %v; want true, nil", ok, err)
		}
	})

	t.Run("ipv4_mapped_in_table6", func(t *testing.T) {
		mapped := netip.MustParseAddr("::ffff:127.0.0.1").As16()
		local := netip.MustParseAddrPort("127.0.0.1:1212")
		remote := netip.MustParseAddrPort("127.0.0.1:50000")
		empty4 := encodeMIBv4(nil)
		table6 := encodeMIBv6([]testMIBv6Row{
			{localIP: mapped, localPort: 50000, remIP: mapped, remPort: 1212, state: 5, pid: 100},
		})
		ok, err := ownedByWindows(empty4, table6, local, remote, Account{SID: selfSID}, lookup)
		if err != nil || !ok {
			t.Fatalf("IPv4-mapped same SID: got %v, %v; want true, nil", ok, err)
		}
		ok, err = ownedByWindows(empty4, table6, local, remote, Account{SID: otherSID}, lookup)
		if err != nil || ok {
			t.Fatalf("IPv4-mapped foreign SID: got %v, %v; want false, nil", ok, err)
		}
	})
}
