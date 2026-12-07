package peeruid

import (
	"encoding/binary"
	"net/netip"
	"strings"
	"testing"
)

// TestParseProcNetTCPIPv4 guards that Linux /proc/net/tcp parsing matches the
// client row (row.local == our remote, row.remote == our local), decodes
// little-endian 32-bit IPv4 hex words and big-endian hex ports, rejects rows
// owned by another UID even when the server row belongs to wantUID, and ignores
// LISTEN / TIME_WAIT / NEW_SYN_RECV entries.
// Bugs that fail it: matching row.local == local instead of remote (reads the
// host's own UID and admits every user), swapping IP byte order, or accepting
// TIME_WAIT rows (uid=0).
func TestParseProcNetTCPIPv4(t *testing.T) {
	// Server on 127.0.0.1:1212 (0100007F:04BC), client on 127.0.0.1:50000 (0100007F:C350).
	local := netip.MustParseAddrPort("127.0.0.1:1212")
	remote := netip.MustParseAddrPort("127.0.0.1:50000")

	t.Run("foreign_client_beside_own_server_row_answers_no", func(t *testing.T) {
		fixture := strings.Join([]string{
			"  sl  local_address rem_address   st tx_queue rx_queue tr tm->when retrnsmt   uid  timeout inode",
			"   0: 0100007F:04BC 00000000:0000 0A 00000000:00000000 00:00000000 00000000  1000        0 10001 1 0000000000000000 100 0 0 10 0",
			"   1: 0100007F:04BC 0100007F:C350 01 00000000:00000000 00:00000000 00000000  1000        0 10002 1 0000000000000000 20 4 30 10 -1",
			"   2: 0100007F:C350 0100007F:04BC 01 00000000:00000000 00:00000000 00000000  1001        0 10003 1 0000000000000000 20 4 30 10 -1",
		}, "\n") + "\n"

		found, owned, err := parseProcNetTCP(strings.NewReader(fixture), local, remote, 1000, binary.LittleEndian)
		if err != nil || !found || owned {
			t.Fatalf("foreign client with want=1000: got found=%v owned=%v err=%v; want true, false, nil", found, owned, err)
		}

		// Asking for the foreign client's own UID (1001) answers yes.
		found, owned, err = parseProcNetTCP(strings.NewReader(fixture), local, remote, 1001, binary.LittleEndian)
		if err != nil || !found || !owned {
			t.Fatalf("client with want=1001: got found=%v owned=%v err=%v; want true, true, nil", found, owned, err)
		}
	})

	t.Run("same_account_client_answers_yes", func(t *testing.T) {
		fixture := strings.Join([]string{
			"  sl  local_address rem_address   st tx_queue rx_queue tr tm->when retrnsmt   uid  timeout inode",
			"   0: 0100007F:04BC 0100007F:C350 01 00000000:00000000 00:00000000 00000000  1000        0 10002 1 0000000000000000 20 4 30 10 -1",
			"   1: 0100007F:C350 0100007F:04BC 04 00000000:00000000 00:00000000 00000000  1000        0     0 1 0000000000000000 20 4 30 10 -1",
		}, "\n") + "\n"

		// Note: row 1 is FIN_WAIT_1 (04) with inode=0 after close(), still keeping sk_uid=1000.
		found, owned, err := parseProcNetTCP(strings.NewReader(fixture), local, remote, 1000, binary.LittleEndian)
		if err != nil || !found || !owned {
			t.Fatalf("same-account FIN_WAIT_1 client: got found=%v owned=%v err=%v; want true, true, nil", found, owned, err)
		}
	})

	t.Run("time_wait_and_missing_row_do_not_match", func(t *testing.T) {
		fixture := strings.Join([]string{
			"  sl  local_address rem_address   st tx_queue rx_queue tr tm->when retrnsmt   uid  timeout inode",
			"   0: 0100007F:C350 0100007F:04BC 06 00000000:00000000 03:00001770 00000000     0        0 0 2 0000000000000000",
			"   1: 0100007F:C350 0100007F:04BC 0C 00000000:00000000 00:00000000 00000000     0        0 0 2 0000000000000000",
		}, "\n") + "\n"

		found, owned, err := parseProcNetTCP(strings.NewReader(fixture), local, remote, 0, binary.LittleEndian)
		if err != nil || found || owned {
			t.Fatalf("TIME_WAIT/NEW_SYN_RECV with want=0: got found=%v owned=%v err=%v; want false, false, nil", found, owned, err)
		}
	})
}

// TestParseProcNetTCPIPv6AndMapped guards IPv6 (4x32-bit host-order hex words)
// and IPv4-mapped IPv6 (::ffff:127.0.0.1) decoding in /proc/net/tcp6.
// Bugs that fail it: decoding IPv6 as 16 raw hex bytes instead of four 32-bit
// host-order words, or failing to unmap ::ffff:127.0.0.1.
func TestParseProcNetTCPIPv6AndMapped(t *testing.T) {
	t.Run("ipv6_loopback", func(t *testing.T) {
		local := netip.MustParseAddrPort("[::1]:1212")
		remote := netip.MustParseAddrPort("[::1]:50000")
		// ::1 in little-endian 4x32-bit hex words is 00000000000000000000000001000000.
		fixture := strings.Join([]string{
			"  sl  local_address                         remote_address                        st tx_queue rx_queue tr tm->when retrnsmt   uid  timeout inode",
			"   0: 00000000000000000000000001000000:04BC 00000000000000000000000001000000:C350 01 00000000:00000000 00:00000000 00000000  1000        0 20001 1 0000000000000000",
			"   1: 00000000000000000000000001000000:C350 00000000000000000000000001000000:04BC 01 00000000:00000000 00:00000000 00000000  1002        0 20002 1 0000000000000000",
		}, "\n") + "\n"

		found, owned, err := parseProcNetTCP(strings.NewReader(fixture), local, remote, 1000, binary.LittleEndian)
		if err != nil || !found || owned {
			t.Fatalf("IPv6 foreign client: got found=%v owned=%v err=%v; want true, false, nil", found, owned, err)
		}
		found, owned, err = parseProcNetTCP(strings.NewReader(fixture), local, remote, 1002, binary.LittleEndian)
		if err != nil || !found || !owned {
			t.Fatalf("IPv6 matching client: got found=%v owned=%v err=%v; want true, true, nil", found, owned, err)
		}
	})

	t.Run("ipv4_mapped_in_tcp6", func(t *testing.T) {
		local := netip.MustParseAddrPort("127.0.0.1:1212")
		remote := netip.MustParseAddrPort("127.0.0.1:50000")
		// ::ffff:127.0.0.1 in little-endian 4x32-bit hex words is 0000000000000000FFFF00000100007F.
		fixture := strings.Join([]string{
			"  sl  local_address                         remote_address                        st tx_queue rx_queue tr tm->when retrnsmt   uid  timeout inode",
			"   0: 0000000000000000FFFF00000100007F:C350 0000000000000000FFFF00000100007F:04BC 01 00000000:00000000 00:00000000 00000000  1000        0 30001 1 0000000000000000",
		}, "\n") + "\n"

		found, owned, err := parseProcNetTCP(strings.NewReader(fixture), local, remote, 1000, binary.LittleEndian)
		if err != nil || !found || !owned {
			t.Fatalf("IPv4-mapped same UID: got found=%v owned=%v err=%v; want true, true, nil", found, owned, err)
		}
		found, owned, err = parseProcNetTCP(strings.NewReader(fixture), local, remote, 1001, binary.LittleEndian)
		if err != nil || !found || owned {
			t.Fatalf("IPv4-mapped foreign UID: got found=%v owned=%v err=%v; want true, false, nil", found, owned, err)
		}
	})
}
