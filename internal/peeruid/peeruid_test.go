package peeruid

import (
	"bufio"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/netip"
	"os/exec"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// TestOwnedByCurrentAndForeignAccount guards that the real OS lookup says yes
// for this account's own IPv4, IPv6, and external-process loopback connections,
// and says no for the same live connection when want names another account.
// Bugs that fail it: ignoring want (always returning true), using LOCAL_PEERCRED
// on a macOS TCP socket (returns UID 0), matching the server socket instead of
// the client socket, or breaking the PID scan beyond getpid().
func TestOwnedByCurrentAndForeignAccount(t *testing.T) {
	self, err := Self()
	if err != nil {
		t.Fatalf("Self(): %v", err)
	}
	foreign := Account{UID: self.UID + 1}
	if runtime.GOOS == "windows" {
		foreign = Account{SID: self.SID + "-9999"}
	}

	checkPair := func(t *testing.T, network, listenAddr string) {
		t.Helper()
		ln, err := net.Listen(network, listenAddr)
		if err != nil {
			if network == "tcp6" {
				t.Skipf("IPv6 loopback unavailable: %v", err)
			}
			t.Fatalf("listen %s: %v", network, err)
		}
		defer ln.Close()

		accepted := make(chan net.Conn, 1)
		go func() {
			c, err := ln.Accept()
			if err == nil {
				accepted <- c
			}
		}()

		cli, err := net.DialTimeout(network, ln.Addr().String(), 2*time.Second)
		if err != nil {
			t.Fatalf("dial %s: %v", network, err)
		}
		defer cli.Close()

		srv := <-accepted
		defer srv.Close()

		local, okL := addrPort(srv.LocalAddr())
		remote, okR := addrPort(srv.RemoteAddr())
		if !okL || !okR {
			t.Fatalf("addrPort failed: local=%v remote=%v", srv.LocalAddr(), srv.RemoteAddr())
		}

		t0 := time.Now()
		ok, err := OwnedBy(local, remote, self)
		dur := time.Since(t0)
		if err != nil || !ok {
			t.Fatalf("%s OwnedBy(self=%+v) = %v, %v; want true, nil", network, self, ok, err)
		}
		t.Logf("%s OwnedBy(self) = true in %v", network, dur.Round(time.Microsecond))

		// Same open connection checked against a foreign account must answer no.
		ok, err = OwnedBy(local, remote, foreign)
		if err != nil || ok {
			t.Fatalf("%s OwnedBy(foreign=%+v) = %v, %v; want false, nil", network, foreign, ok, err)
		}

		// With the client's descriptor closed and the server's kept open, only
		// Hyperclay Desktop's own server socket is left, so a lookup that matched the
		// server end instead of the client end would wrongly answer yes. On the
		// Mac the closed descriptor leaves no process holding the client end.
		if runtime.GOOS == "darwin" {
			cli.Close()
			ok, err = OwnedBy(local, remote, self)
			if err != nil || ok {
				t.Fatalf("%s OwnedBy(self) after the client closed = %v, %v; want false, nil", network, ok, err)
			}
		}
	}

	t.Run("ipv4", func(t *testing.T) {
		checkPair(t, "tcp4", "127.0.0.1:0")
	})
	t.Run("ipv6", func(t *testing.T) {
		checkPair(t, "tcp6", "[::1]:0")
	})

	// External child process (curl) proves cross-process ownership lookup works
	// when the peer is not this Go process (exercises the full PROC_UID_ONLY
	// scan on macOS with a cold cache and /proc/net/tcp on Linux).
	t.Run("external_process_curl", func(t *testing.T) {
		curlPath, err := exec.LookPath("curl")
		if err != nil {
			t.Skip("curl not installed")
		}
		rawLn, err := net.Listen("tcp4", "127.0.0.1:0")
		if err != nil {
			t.Fatal(err)
		}
		defer rawLn.Close()

		clearCacheForTest()
		var lookupDur time.Duration
		wrapped := Listen(rawLn, self, func(local, remote netip.AddrPort, want Account) (bool, error) {
			t0 := time.Now()
			ok, err := OwnedBy(local, remote, want)
			lookupDur = time.Since(t0)
			return ok, err
		})
		srv := &http.Server{
			Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				_, _ = io.WriteString(w, "curl-ok")
			}),
		}
		defer srv.Close()
		go srv.Serve(wrapped)

		out, err := exec.Command(curlPath, "-fsS", "--max-time", "5", "http://"+rawLn.Addr().String()+"/").Output()
		if err != nil || string(out) != "curl-ok" {
			t.Fatalf("curl GET failed: err=%v out=%q", err, string(out))
		}
		t.Logf("external curl cold lookup took %v", lookupDur.Round(time.Microsecond))
	})

	// Worst-case miss scan under self: no socket exists for this fake port pair,
	// so the OS lookup scans everything and must cleanly report false, nil.
	t.Run("closed_or_missing_connection_refuses", func(t *testing.T) {
		clearCacheForTest()
		fakeLocal := netip.MustParseAddrPort("127.0.0.1:1")
		fakeRemote := netip.MustParseAddrPort("127.0.0.1:2")
		t0 := time.Now()
		ok, err := OwnedBy(fakeLocal, fakeRemote, self)
		missDur := time.Since(t0)
		if err != nil || ok {
			t.Fatalf("OwnedBy(missing) = %v, %v; want false, nil", ok, err)
		}
		t.Logf("full miss scan under self took %v", missDur.Round(time.Microsecond))
	})
}

// TestListenClosesRefusedAndErroredConnections guards that Listen closes
// connections at accept whenever ownedBy returns false or an error (even if
// ok is true alongside a non-nil error), never invokes the HTTP handler for
// refused connections, and never returns a refusal error from Accept so
// http.Server keeps serving later accepted connections.
// Bugs that fail it: only logging instead of closing, returning an error from
// Accept on refusal (stopping http.Server), or allowing when ok && err != nil.
func TestListenClosesRefusedAndErroredConnections(t *testing.T) {
	rawLn, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer rawLn.Close()

	var mode atomic.Int32 // 0=allow, 1=deny, 2=err-false, 3=err-true
	var hits atomic.Int32
	wrapped := Listen(rawLn, Account{UID: 501, SID: "S-1-5-21-1"}, func(local, remote netip.AddrPort, want Account) (bool, error) {
		switch mode.Load() {
		case 1:
			return false, nil
		case 2:
			return false, errors.New("lookup failed")
		case 3:
			return true, errors.New("lookup failed despite true")
		default:
			return true, nil
		}
	})

	srv := &http.Server{
		Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			hits.Add(1)
			_, _ = io.WriteString(w, "served")
		}),
	}
	defer srv.Close()
	go srv.Serve(wrapped)

	client := &http.Client{
		Timeout:   2 * time.Second,
		Transport: &http.Transport{DisableKeepAlives: true},
	}
	url := "http://" + rawLn.Addr().String() + "/"

	for _, tc := range []struct {
		name string
		mode int32
	}{
		{"stub_says_no", 1},
		{"stub_errors_false", 2},
		{"stub_errors_true", 3},
	} {
		mode.Store(tc.mode)
		resp, err := client.Get(url)
		if err == nil {
			body, _ := io.ReadAll(resp.Body)
			resp.Body.Close()
			t.Fatalf("%s: expected connection error, got status=%d body=%q", tc.name, resp.StatusCode, string(body))
		}
		if got := hits.Load(); got != 0 {
			t.Fatalf("%s: handler was reached %d times on refused connection", tc.name, got)
		}
	}

	// Server must still be alive after refusals and errors.
	mode.Store(0)
	resp, err := client.Get(url)
	if err != nil {
		t.Fatalf("allowed request after refusals failed: %v", err)
	}
	body, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK || string(body) != "served" {
		t.Fatalf("allowed request = %d %q, want 200 served", resp.StatusCode, string(body))
	}
	if got := hits.Load(); got != 1 {
		t.Fatalf("handler hits = %d, want 1", got)
	}
}

// TestListenNilLookupFailsClosed guards that a nil lookup function refuses
// every connection instead of panicking or allowing traffic through.
func TestListenNilLookupFailsClosed(t *testing.T) {
	rawLn, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer rawLn.Close()

	wrapped := Listen(rawLn, Account{UID: 501}, nil)
	done := make(chan struct{})
	go func() {
		defer close(done)
		_, _ = wrapped.Accept()
	}()

	conn, err := net.DialTimeout("tcp4", rawLn.Addr().String(), 2*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	_ = conn.SetReadDeadline(time.Now().Add(2 * time.Second))
	buf := make([]byte, 1)
	if n, err := conn.Read(buf); err == nil || n != 0 {
		t.Fatalf("expected immediate EOF/close on nil lookup, got n=%d err=%v", n, err)
	}
	rawLn.Close()
	<-done
}

// afterBurstRefusals is how many refusals the test sends inside one
// refusalLogInterval: the refusalLogBurst ones it logs and the ones its cap
// swallows. The refusal after them is where the clock is read past the interval,
// which keeps the summary line's count fixed instead of racing the dials.
const afterBurstRefusals = 12

// TestListenLoggedRateLimitsRefusals guards that a connection flood from
// another account cannot spam the log file, while still logging the initial
// burst and a periodic summary with the suppressed count.
// Bug that fails it: logging unconditionally on every refused connection.
func TestListenLoggedRateLimitsRefusals(t *testing.T) {
	rawLn, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer rawLn.Close()

	// The clock is the test's, and it advances on a counted read of it rather than
	// on a step the test takes between dials: the logger reads the clock once per
	// refusal, at the top of the log call that counts it, so the refusal whose log
	// call advances it is fixed by count. Advancing between dials instead raced the
	// accept goroutine, which closes a refused connection before it logs it: the
	// dial that followed could be logged before the one before it was counted.
	var clockMu sync.Mutex
	curTime := time.Date(2026, 12, 3, 10, 0, 0, 0, time.UTC)
	refusals := 0
	now := func() time.Time {
		clockMu.Lock()
		defer clockMu.Unlock()
		refusals++
		if refusals == afterBurstRefusals+1 {
			curTime = curTime.Add(refusalLogInterval + time.Second)
		}
		return curTime
	}

	var logMu sync.Mutex
	var lines []string
	logf := func(format string, args ...any) {
		logMu.Lock()
		lines = append(lines, fmt.Sprintf(format, args...))
		logMu.Unlock()
	}

	refusedCount := atomic.Int32{}
	wrapped := listenWithClock(rawLn, Account{UID: 501}, func(netip.AddrPort, netip.AddrPort, Account) (bool, error) {
		refusedCount.Add(1)
		return false, nil
	}, logf, now)

	done := make(chan struct{})
	go func() {
		defer close(done)
		_, _ = wrapped.Accept()
	}()

	dialAndWaitClose := func() {
		c, err := net.DialTimeout("tcp4", rawLn.Addr().String(), 2*time.Second)
		if err != nil {
			t.Fatal(err)
		}
		_ = c.SetReadDeadline(time.Now().Add(2 * time.Second))
		_, _ = bufio.NewReader(c).ReadByte()
		c.Close()
	}

	// 12 rapid refusals within the same second should emit only refusalLogBurst (5) lines.
	for i := 0; i < afterBurstRefusals; i++ {
		dialAndWaitClose()
	}

	logMu.Lock()
	afterBurst := len(lines)
	logMu.Unlock()
	if afterBurst != refusalLogBurst {
		t.Fatalf("after 12 rapid refusals: logged %d lines, want %d", afterBurst, refusalLogBurst)
	}

	// One more refusal, whose own clock read passed refusalLogInterval ago -> 1
	// summary line with +7 suppressed: the seven the burst cap swallowed.
	dialAndWaitClose()

	// The accept goroutine logs a refusal after it closes the connection, so the
	// summary line may still be to come. One more refusal is the barrier that
	// proves it was written: the accept goroutine cannot check this connection
	// before it logged the one before it, and this refusal adds no line of its own.
	dialAndWaitClose()

	logMu.Lock()
	defer logMu.Unlock()
	if len(lines) != refusalLogBurst+1 {
		t.Fatalf("after interval: logged %d lines, want %d: %v", len(lines), refusalLogBurst+1, lines)
	}
	if !strings.Contains(lines[len(lines)-1], "+7 suppressed") {
		t.Fatalf("summary line = %q, want it to report +7 suppressed", lines[len(lines)-1])
	}

	rawLn.Close()
	<-done
}
