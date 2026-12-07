package peeruid

import (
	"bufio"
	"encoding/binary"
	"errors"
	"io"
	"net/netip"
	"strconv"
	"strings"
)

// parseProcNetTCP scans Linux /proc/net/tcp or /proc/net/tcp6 text for the
// client's socket row (whose local_address is our remote and whose rem_address
// is our local) and reports whether a live row was found and whether its uid
// column equals wantUID.
//
// Each 32-bit word of an address in /proc/net/tcp{,6} is formatted by the
// kernel in host byte order (%08X), so endian must match the host that wrote
// the file (binary.NativeEndian at runtime; binary.LittleEndian for little-endian
// test fixtures). Ports are plain big-endian hex (%04X).
//
// Rows in TIME_WAIT (06), LISTEN (0A), or NEW_SYN_RECV (0C) are skipped because
// kernel-owned timewait/request sockets report uid 0 with no user process.
func parseProcNetTCP(r io.Reader, local, remote netip.AddrPort, wantUID uint32, endian binary.ByteOrder) (found bool, owned bool, err error) {
	if !local.IsValid() || !remote.IsValid() || local.Port() == 0 || remote.Port() == 0 {
		return false, false, errors.New("peeruid: invalid connection address")
	}
	wantClientLocal := normalizeAddrPort(remote)
	wantClientRemote := normalizeAddrPort(local)

	br := bufio.NewReader(r)
	for {
		line, readErr := br.ReadString('\n')
		if len(line) > 0 {
			fields := strings.Fields(line)
			// Data rows begin with "<index>:" and carry at least 8 columns:
			// sl local_address rem_address st tx:rx tr:tm retrnsmt uid ...
			if len(fields) >= 8 && strings.HasSuffix(fields[0], ":") {
				state := strings.ToUpper(fields[3])
				if state != "06" && state != "0A" && state != "0C" {
					rowLocal, okL := parseProcNetAddrPort(fields[1], endian)
					rowRemote, okR := parseProcNetAddrPort(fields[2], endian)
					if okL && okR && rowLocal == wantClientLocal && rowRemote == wantClientRemote {
						uid, parseErr := strconv.ParseUint(fields[7], 10, 32)
						if parseErr != nil {
							return false, false, parseErr
						}
						return true, uint32(uid) == wantUID, nil
					}
				}
			}
		}
		if readErr != nil {
			if errors.Is(readErr, io.EOF) {
				return false, false, nil
			}
			return false, false, readErr
		}
	}
}

func parseProcNetAddrPort(s string, endian binary.ByteOrder) (netip.AddrPort, bool) {
	hexIP, hexPort, ok := strings.Cut(s, ":")
	if !ok || len(hexPort) == 0 || len(hexPort) > 4 {
		return netip.AddrPort{}, false
	}
	port64, err := strconv.ParseUint(hexPort, 16, 16)
	if err != nil || port64 == 0 {
		return netip.AddrPort{}, false
	}
	switch len(hexIP) {
	case 8:
		word, err := strconv.ParseUint(hexIP, 16, 32)
		if err != nil {
			return netip.AddrPort{}, false
		}
		var b [4]byte
		endian.PutUint32(b[:], uint32(word))
		return netip.AddrPortFrom(netip.AddrFrom4(b), uint16(port64)), true
	case 32:
		var b [16]byte
		for i := 0; i < 4; i++ {
			word, err := strconv.ParseUint(hexIP[i*8:(i+1)*8], 16, 32)
			if err != nil {
				return netip.AddrPort{}, false
			}
			endian.PutUint32(b[i*4:(i+1)*4], uint32(word))
		}
		return netip.AddrPortFrom(netip.AddrFrom16(b).Unmap(), uint16(port64)), true
	default:
		return netip.AddrPort{}, false
	}
}
