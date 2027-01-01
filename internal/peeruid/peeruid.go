// Package peeruid verifies that a loopback TCP connection's peer belongs to the
// same local OS user account as Hyperclay Desktop, closing foreign-account connections
// at accept before any HTTP bytes are read or written.
package peeruid

import (
	"errors"
	"net"
	"net/netip"
	"sync"
	"time"
)

// Account identifies a local OS user account. Unix systems use UID; Windows uses
// SID (the canonical string form of the process token's user SID).
type Account struct {
	UID uint32
	SID string // SID on Windows only
}

// ErrUnsupported is returned on platforms without a loopback peer-owner lookup,
// or when a build lacks the required support. Callers treat any error as refusal.
var ErrUnsupported = errors.New("peeruid: loopback peer lookup is not supported on this platform")

// Compile-time check that every build target defines OwnedBy and Self with the
// exact design signatures. On darwin with CGO_ENABLED=0, owned_darwin.go is
// excluded and this fails the build instead of compiling a silent bypass.
var (
	_ func(local, remote netip.AddrPort, want Account) (bool, error) = OwnedBy
	_ func() (Account, error)                                        = Self
)

var (
	errNotTCP   = errors.New("peeruid: connection address is not TCP")
	errNoLookup = errors.New("peeruid: nil lookup function")
)

// Listen closes a connection at accept unless ownedBy says it is self's.
// Refused connections never return an error from Accept, so the caller's accept
// loop (such as http.Server.Serve) keeps serving subsequent connections.
func Listen(ln net.Listener, self Account, ownedBy func(local, remote netip.AddrPort, want Account) (bool, error)) net.Listener {
	return ListenLogged(ln, self, ownedBy, nil)
}

// ListenLogged is Listen with an optional rate-limited log sink for refused
// connections. logf may be nil.
func ListenLogged(ln net.Listener, self Account, ownedBy func(local, remote netip.AddrPort, want Account) (bool, error), logf func(format string, args ...any)) net.Listener {
	return listenWithClock(ln, self, ownedBy, logf, time.Now)
}

func listenWithClock(ln net.Listener, self Account, ownedBy func(local, remote netip.AddrPort, want Account) (bool, error), logf func(format string, args ...any), now func() time.Time) net.Listener {
	return &listener{
		Listener: ln,
		self:     self,
		ownedBy:  ownedBy,
		refusals: newRefusalLogger(logf, now),
	}
}

type listener struct {
	net.Listener
	self     Account
	ownedBy  func(local, remote netip.AddrPort, want Account) (bool, error)
	refusals *refusalLogger
}

func (l *listener) Accept() (net.Conn, error) {
	for {
		conn, err := l.Listener.Accept()
		if err != nil {
			return nil, err
		}
		local, okL := addrPort(conn.LocalAddr())
		remote, okR := addrPort(conn.RemoteAddr())
		if !okL || !okR {
			_ = conn.Close()
			l.refusals.log(local, remote, errNotTCP)
			continue
		}
		if l.ownedBy == nil {
			_ = conn.Close()
			l.refusals.log(local, remote, errNoLookup)
			continue
		}
		ok, lookupErr := l.ownedBy(local, remote, l.self)
		if lookupErr != nil || !ok {
			_ = conn.Close()
			l.refusals.log(local, remote, lookupErr)
			continue
		}
		return conn, nil
	}
}

func addrPort(a net.Addr) (netip.AddrPort, bool) {
	if a == nil {
		return netip.AddrPort{}, false
	}
	var ap netip.AddrPort
	if ta, ok := a.(*net.TCPAddr); ok {
		ap = ta.AddrPort()
	} else {
		var err error
		ap, err = netip.ParseAddrPort(a.String())
		if err != nil {
			return netip.AddrPort{}, false
		}
	}
	if !ap.IsValid() || ap.Port() == 0 {
		return netip.AddrPort{}, false
	}
	return normalizeAddrPort(ap), true
}

func normalizeAddrPort(ap netip.AddrPort) netip.AddrPort {
	return netip.AddrPortFrom(ap.Addr().Unmap().WithZone(""), ap.Port())
}

const (
	refusalLogBurst    = 5
	refusalLogInterval = 10 * time.Second
)

// refusalLogger logs the first refusalLogBurst refusals immediately, then at
// most one summary line per refusalLogInterval so a connection flood from
// another account cannot fill the log file.
type refusalLogger struct {
	logf func(format string, args ...any)
	now  func() time.Time

	mu         sync.Mutex
	burstUsed  int
	lastLogged time.Time
	suppressed int
}

func newRefusalLogger(logf func(format string, args ...any), now func() time.Time) *refusalLogger {
	if logf == nil {
		return nil
	}
	if now == nil {
		now = time.Now
	}
	return &refusalLogger{logf: logf, now: now}
}

func (r *refusalLogger) log(local, remote netip.AddrPort, err error) {
	if r == nil {
		return
	}
	r.mu.Lock()
	now := r.now()
	emit := false
	suppressed := 0
	if r.burstUsed < refusalLogBurst {
		r.burstUsed++
		r.lastLogged = now
		emit = true
	} else if now.Sub(r.lastLogged) >= refusalLogInterval {
		suppressed = r.suppressed
		r.suppressed = 0
		r.lastLogged = now
		emit = true
	} else {
		r.suppressed++
	}
	r.mu.Unlock()

	if !emit {
		return
	}
	switch {
	case err != nil && suppressed > 0:
		r.logf("Refused loopback connection from %s to %s (%v; +%d suppressed)", remote, local, err, suppressed)
	case err != nil:
		r.logf("Refused loopback connection from %s to %s (%v)", remote, local, err)
	case suppressed > 0:
		r.logf("Refused loopback connection from %s to %s: peer is not this account (+%d suppressed)", remote, local, suppressed)
	default:
		r.logf("Refused loopback connection from %s to %s: peer is not this account", remote, local)
	}
}
