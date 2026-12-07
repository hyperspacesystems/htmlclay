//go:build darwin

package peeruid

/*
#include <errno.h>
#include <libproc.h>
#include <netinet/in.h>
#include <stdlib.h>
#include <string.h>
#include <sys/proc_info.h>
#include <sys/socket.h>
#include <unistd.h>

static const uint8_t v4mapped_prefix[12] = {0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0xff, 0xff};

static int addr_matches_v4_or_mapped(const struct in_sockinfo *in, const uint8_t *client_ip, const uint8_t *server_ip) {
	if (in->insi_vflag & INI_IPV4) {
		if (memcmp(&in->insi_laddr.ina_46.i46a_addr4, client_ip, 4) == 0 &&
			memcmp(&in->insi_faddr.ina_46.i46a_addr4, server_ip, 4) == 0) {
			return 1;
		}
	}
	if (in->insi_vflag & INI_IPV6) {
		const uint8_t *la = (const uint8_t *)&in->insi_laddr.ina_6;
		const uint8_t *fa = (const uint8_t *)&in->insi_faddr.ina_6;
		if (memcmp(la, v4mapped_prefix, 12) == 0 && memcmp(la + 12, client_ip, 4) == 0 &&
			memcmp(fa, v4mapped_prefix, 12) == 0 && memcmp(fa + 12, server_ip, 4) == 0) {
			return 1;
		}
	}
	return 0;
}

static int pid_matches_uid(pid_t pid, uid_t want_uid) {
	struct proc_bsdinfo bsd;
	int n = proc_pidinfo(pid, PROC_PIDTBSDINFO, 0, &bsd, (int)sizeof(bsd));
	if (n != (int)sizeof(bsd)) {
		return 0;
	}
	return bsd.pbi_uid == want_uid;
}

static int pid_owns_tcp_endpoint(pid_t pid, int is_v6, const uint8_t *client_ip, const uint8_t *server_ip, uint16_t want_lport, uint16_t want_fport) {
	int bytes = proc_pidinfo(pid, PROC_PIDLISTFDS, 0, NULL, 0);
	if (bytes <= 0) {
		return 0;
	}
	int cap = bytes + (int)(32 * sizeof(struct proc_fdinfo));
	struct proc_fdinfo *fds = (struct proc_fdinfo *)malloc((size_t)cap);
	if (!fds) {
		return 0;
	}
	bytes = proc_pidinfo(pid, PROC_PIDLISTFDS, 0, fds, cap);
	if (bytes >= cap) {
		int bigger = cap * 2;
		struct proc_fdinfo *fds2 = (struct proc_fdinfo *)realloc(fds, (size_t)bigger);
		if (fds2) {
			fds = fds2;
			cap = bigger;
			bytes = proc_pidinfo(pid, PROC_PIDLISTFDS, 0, fds, cap);
		}
	}
	if (bytes <= 0) {
		free(fds);
		return 0;
	}
	int count = bytes / (int)sizeof(struct proc_fdinfo);
	for (int i = 0; i < count; i++) {
		if (fds[i].proc_fdtype != PROX_FDTYPE_SOCKET) {
			continue;
		}
		struct socket_fdinfo si;
		int n = proc_pidfdinfo(pid, fds[i].proc_fd, PROC_PIDFDSOCKETINFO, &si, (int)sizeof(si));
		if (n != (int)sizeof(si)) {
			continue;
		}
		if (si.psi.soi_kind != SOCKINFO_TCP) {
			continue;
		}
		int st = si.psi.soi_proto.pri_tcp.tcpsi_state;
		if (st == TSI_S_LISTEN || st == TSI_S_CLOSED) {
			continue;
		}
		const struct in_sockinfo *in = &si.psi.soi_proto.pri_tcp.tcpsi_ini;
		// in_sockinfo stores ports in network byte order in the low 16 bits.
		if ((uint16_t)in->insi_lport != want_lport || (uint16_t)in->insi_fport != want_fport) {
			continue;
		}
		if (!is_v6) {
			if (addr_matches_v4_or_mapped(in, client_ip, server_ip)) {
				free(fds);
				return 1;
			}
		} else if (in->insi_vflag & INI_IPV6) {
			if (memcmp(&in->insi_laddr.ina_6, client_ip, 16) == 0 &&
				memcmp(&in->insi_faddr.ina_6, server_ip, 16) == 0) {
				free(fds);
				return 1;
			}
		}
	}
	free(fds);
	return 0;
}

static int pid_in_list(pid_t pid, const pid_t *list, int n) {
	for (int i = 0; i < n; i++) {
		if (list[i] == pid) {
			return 1;
		}
	}
	return 0;
}

// Returns 1 if a process of owner_uid owns the client TCP endpoint
// (client_ip:client_port -> server_ip:server_port), 0 if none does, or -1 on
// error (setting *out_errno).
static int darwin_tcp_owned_by_uid(
	uid_t owner_uid,
	const pid_t *hints,
	int hint_count,
	pid_t *matched_pid,
	int is_v6,
	const uint8_t *client_ip,
	const uint8_t *server_ip,
	uint16_t client_port,
	uint16_t server_port,
	int *out_errno
) {
	*matched_pid = 0;
	*out_errno = 0;
	uint16_t want_lport = htons(client_port);
	uint16_t want_fport = htons(server_port);

	pid_t self = getpid();
	int self_matches = (owner_uid == geteuid());

	// Fast path: check cached recent client PIDs (verifying each PID's UID to
	// guard against PID reuse) and self when owner_uid matches this process.
	for (int i = 0; i < hint_count; i++) {
		pid_t h = hints[i];
		if (h <= 0) {
			continue;
		}
		if (h == self) {
			if (!self_matches) {
				continue;
			}
		} else if (!pid_matches_uid(h, owner_uid)) {
			continue;
		}
		if (pid_owns_tcp_endpoint(h, is_v6, client_ip, server_ip, want_lport, want_fport)) {
			*matched_pid = h;
			return 1;
		}
	}
	if (self_matches && !pid_in_list(self, hints, hint_count)) {
		if (pid_owns_tcp_endpoint(self, is_v6, client_ip, server_ip, want_lport, want_fport)) {
			*matched_pid = self;
			return 1;
		}
	}

	errno = 0;
	int bytes = proc_listpids(PROC_UID_ONLY, owner_uid, NULL, 0);
	if (bytes < 0) {
		*out_errno = errno ? errno : EIO;
		return -1;
	}
	if (bytes == 0) {
		return 0;
	}
	int cap = bytes + (int)(32 * sizeof(pid_t));
	pid_t *pids = (pid_t *)malloc((size_t)cap);
	if (!pids) {
		*out_errno = ENOMEM;
		return -1;
	}
	errno = 0;
	bytes = proc_listpids(PROC_UID_ONLY, owner_uid, pids, cap);
	if (bytes >= cap) {
		int bigger = cap * 2;
		pid_t *pids2 = (pid_t *)realloc(pids, (size_t)bigger);
		if (pids2) {
			pids = pids2;
			cap = bigger;
			errno = 0;
			bytes = proc_listpids(PROC_UID_ONLY, owner_uid, pids, cap);
		}
	}
	if (bytes < 0) {
		*out_errno = errno ? errno : EIO;
		free(pids);
		return -1;
	}
	int count = bytes / (int)sizeof(pid_t);
	for (int i = 0; i < count; i++) {
		pid_t pid = pids[i];
		if (pid <= 0 || pid_in_list(pid, hints, hint_count) || (self_matches && pid == self)) {
			continue;
		}
		if (pid_owns_tcp_endpoint(pid, is_v6, client_ip, server_ip, want_lport, want_fport)) {
			*matched_pid = pid;
			free(pids);
			return 1;
		}
	}
	free(pids);
	return 0;
}
*/
import "C"

import (
	"errors"
	"net/netip"
	"os"
	"sync"
	"syscall"
	"unsafe"
)

const pidCacheSize = 8

type pidMRU struct {
	mu   sync.Mutex
	pids [pidCacheSize]C.pid_t
	n    int
}

func (c *pidMRU) snapshot(dst *[pidCacheSize]C.pid_t) int {
	c.mu.Lock()
	n := c.n
	copy(dst[:n], c.pids[:n])
	c.mu.Unlock()
	return n
}

func (c *pidMRU) remember(pid C.pid_t) {
	if pid <= 0 {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	for i := 0; i < c.n; i++ {
		if c.pids[i] == pid {
			if i == 0 {
				return
			}
			copy(c.pids[1:i+1], c.pids[0:i])
			c.pids[0] = pid
			return
		}
	}
	if c.n < pidCacheSize {
		copy(c.pids[1:c.n+1], c.pids[0:c.n])
		c.n++
	} else {
		copy(c.pids[1:], c.pids[:pidCacheSize-1])
	}
	c.pids[0] = pid
}

func (c *pidMRU) clear() {
	c.mu.Lock()
	c.n = 0
	c.pids = [pidCacheSize]C.pid_t{}
	c.mu.Unlock()
}

var recentClientPIDs pidMRU

// Self returns the Account of this process.
func Self() (Account, error) {
	return Account{UID: uint32(os.Geteuid())}, nil
}

// OwnedBy reports whether a process running as want.UID holds the client end of
// the loopback TCP connection (local is the server's endpoint, remote is the
// client's endpoint). Uses macOS libproc (PROC_UID_ONLY + PROC_PIDFDSOCKETINFO);
// never uses LOCAL_PEERCRED on TCP sockets.
func OwnedBy(local, remote netip.AddrPort, want Account) (bool, error) {
	if !local.IsValid() || !remote.IsValid() || local.Port() == 0 || remote.Port() == 0 {
		return false, errors.New("peeruid: invalid connection address")
	}
	local = normalizeAddrPort(local)
	remote = normalizeAddrPort(remote)
	if local.Addr().Is4() != remote.Addr().Is4() {
		return false, errors.New("peeruid: mismatched address families")
	}

	var hints [pidCacheSize]C.pid_t
	hintCount := recentClientPIDs.snapshot(&hints)
	var hintsPtr *C.pid_t
	if hintCount > 0 {
		hintsPtr = &hints[0]
	}

	var matched C.pid_t
	var cerr C.int
	var rc C.int

	if remote.Addr().Is4() {
		cip := remote.Addr().As4()
		sip := local.Addr().As4()
		rc = C.darwin_tcp_owned_by_uid(
			C.uid_t(want.UID),
			hintsPtr,
			C.int(hintCount),
			&matched,
			0,
			(*C.uint8_t)(unsafe.Pointer(&cip[0])),
			(*C.uint8_t)(unsafe.Pointer(&sip[0])),
			C.uint16_t(remote.Port()),
			C.uint16_t(local.Port()),
			&cerr,
		)
	} else {
		cip := remote.Addr().As16()
		sip := local.Addr().As16()
		rc = C.darwin_tcp_owned_by_uid(
			C.uid_t(want.UID),
			hintsPtr,
			C.int(hintCount),
			&matched,
			1,
			(*C.uint8_t)(unsafe.Pointer(&cip[0])),
			(*C.uint8_t)(unsafe.Pointer(&sip[0])),
			C.uint16_t(remote.Port()),
			C.uint16_t(local.Port()),
			&cerr,
		)
	}

	if rc < 0 {
		return false, syscall.Errno(cerr)
	}
	if rc == 1 {
		if want.UID == uint32(os.Geteuid()) {
			recentClientPIDs.remember(matched)
		}
		return true, nil
	}
	return false, nil
}
