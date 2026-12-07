package main

import (
	"bufio"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/netip"
	"os/exec"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/panphora/htmlclay/internal/peeruid"
)

// TestHostServesOwnClientOverIPv4IPv6AndConnectTunnel guards that the real
// host (adoptPort wrapping b.v4 and b.v6 with the real peeruid.OwnedBy, while
// leaving b.tunnel unwrapped) serves this account's own client over IPv4, IPv6,
// an external curl subprocess, and the HTTP CONNECT tunnel.
// Bugs that fail it: self-lookup returning false for IPv4/IPv6/external
// processes, or breaking b.tunnel handoff when b.v4/b.v6 are wrapped.
func TestHostServesOwnClientOverIPv4IPv6AndConnectTunnel(t *testing.T) {
	home, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	page := filepath.Join(home, "app", "index.html")
	writeTestFile(t, page, "<!doctype html><html><body>PEERUID_HOST_OK</body></html>")

	a := newTestApp(t, home)
	s, rel := a.openForTest(t, page)

	client := &http.Client{
		Timeout:   5 * time.Second,
		Transport: &http.Transport{DisableKeepAlives: true},
	}

	// 1. Own client over IPv4.
	req4, err := http.NewRequest(http.MethodGet, fmt.Sprintf("http://127.0.0.1:%d/%s", a.rt.port, rel), nil)
	if err != nil {
		t.Fatal(err)
	}
	req4.Host = s.host
	resp4, err := client.Do(req4)
	if err != nil {
		t.Fatalf("IPv4 GET failed: %v", err)
	}
	body4, _ := io.ReadAll(resp4.Body)
	resp4.Body.Close()
	if resp4.StatusCode != http.StatusOK || !strings.Contains(string(body4), "PEERUID_HOST_OK") {
		t.Fatalf("IPv4 GET = %d %q, want 200 with PEERUID_HOST_OK", resp4.StatusCode, string(body4))
	}

	// 2. Own client over IPv6 (when ::1 is bound).
	if a.rt.bound != nil && a.rt.bound.v6 != nil {
		req6, err := http.NewRequest(http.MethodGet, fmt.Sprintf("http://[::1]:%d/%s", a.rt.port, rel), nil)
		if err != nil {
			t.Fatal(err)
		}
		req6.Host = s.host
		resp6, err := client.Do(req6)
		if err != nil {
			t.Fatalf("IPv6 GET failed: %v", err)
		}
		body6, _ := io.ReadAll(resp6.Body)
		resp6.Body.Close()
		if resp6.StatusCode != http.StatusOK || !strings.Contains(string(body6), "PEERUID_HOST_OK") {
			t.Fatalf("IPv6 GET = %d %q, want 200 with PEERUID_HOST_OK", resp6.StatusCode, string(body6))
		}
	}

	// 3. External curl subprocess over IPv4 (and IPv6 when bound).
	if curlPath, err := exec.LookPath("curl"); err == nil {
		out, err := exec.Command(curlPath, "-fsS", "--max-time", "5", "-H", "Host: "+s.host, fmt.Sprintf("http://127.0.0.1:%d/%s", a.rt.port, rel)).Output()
		if err != nil || !strings.Contains(string(out), "PEERUID_HOST_OK") {
			t.Fatalf("curl IPv4 GET failed: err=%v out=%q", err, string(out))
		}
		if a.rt.bound != nil && a.rt.bound.v6 != nil {
			out6, err := exec.Command(curlPath, "-fsS", "-g", "--max-time", "5", "-H", "Host: "+s.host, fmt.Sprintf("http://[::1]:%d/%s", a.rt.port, rel)).Output()
			if err != nil || !strings.Contains(string(out6), "PEERUID_HOST_OK") {
				t.Fatalf("curl IPv6 GET failed: err=%v out=%q", err, string(out6))
			}
		}
	}

	// 4. Own client over the HTTP CONNECT tunnel (must still work with b.v4 wrapped and b.tunnel unwrapped).
	conn, err := net.DialTimeout("tcp4", fmt.Sprintf("127.0.0.1:%d", a.rt.port), 5*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	_ = conn.SetDeadline(time.Now().Add(5 * time.Second))

	if _, err := fmt.Fprintf(conn, "CONNECT %s HTTP/1.1\r\nHost: %s\r\n\r\n", s.host, s.host); err != nil {
		t.Fatal(err)
	}
	br := bufio.NewReader(conn)
	cResp, err := http.ReadResponse(br, &http.Request{Method: http.MethodConnect})
	if err != nil || cResp.StatusCode != http.StatusOK {
		t.Fatalf("CONNECT %s = %v, %v; want 200", s.host, cResp, err)
	}
	if _, err := fmt.Fprintf(conn, "GET /%s HTTP/1.1\r\nHost: %s\r\n\r\n", rel, s.host); err != nil {
		t.Fatal(err)
	}
	tResp, err := http.ReadResponse(br, nil)
	if err != nil {
		t.Fatalf("tunneled GET failed: %v", err)
	}
	tBody, _ := io.ReadAll(tResp.Body)
	tResp.Body.Close()
	if tResp.StatusCode != http.StatusOK || !strings.Contains(string(tBody), "PEERUID_HOST_OK") {
		t.Fatalf("tunneled GET = %d %q, want 200 with PEERUID_HOST_OK", tResp.StatusCode, string(tBody))
	}
}

// TestHostRefusesOtherAccountAndLookupErrorAtAccept guards that adoptPort wraps
// b.v4 and b.v6 so a connection refused by peerOwnedBy (either false, nil or an
// error) is closed at accept, logs a refusal line, and leaves the host serving
// subsequent connections from this account.
// Bugs that fail it: adoptPort serving raw b.v4/b.v6 without wrapping, wrapping
// only b.v4 and forgetting b.v6, or letting a lookup error pass through.
func TestHostRefusesOtherAccountAndLookupErrorAtAccept(t *testing.T) {
	home, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	page := filepath.Join(home, "app", "index.html")
	writeTestFile(t, page, "<!doctype html><html><body>SECRET_PAGE</body></html>")

	a := buildTestApp(t, home, t.TempDir())
	logger, logText := diagnosticLog(t)
	a.rt.logger = logger

	var mode atomic.Int32 // 0=allow, 1=refuse, 2=error
	a.rt.peerOwnedBy = func(local, remote netip.AddrPort, want peeruid.Account) (bool, error) {
		switch mode.Load() {
		case 1:
			return false, nil
		case 2:
			return false, errors.New("simulated lookup error")
		default:
			return true, nil
		}
	}
	if !a.startListener() {
		t.Fatal("startListener failed")
	}
	s, rel := a.openForTest(t, page)

	client := &http.Client{
		Timeout:   2 * time.Second,
		Transport: &http.Transport{DisableKeepAlives: true},
	}

	checkRefused := func(t *testing.T, rawURL string) {
		t.Helper()
		req, err := http.NewRequest(http.MethodGet, rawURL, nil)
		if err != nil {
			t.Fatal(err)
		}
		req.Host = s.host
		resp, err := client.Do(req)
		if err == nil {
			body, _ := io.ReadAll(resp.Body)
			resp.Body.Close()
			t.Fatalf("GET %s succeeded with status=%d body=%q; want connection closed at accept", rawURL, resp.StatusCode, string(body))
		}
	}

	v4URL := fmt.Sprintf("http://127.0.0.1:%d/%s", a.rt.port, rel)
	mode.Store(1)
	checkRefused(t, v4URL)
	mode.Store(2)
	checkRefused(t, v4URL)

	if a.rt.bound != nil && a.rt.bound.v6 != nil {
		v6URL := fmt.Sprintf("http://[::1]:%d/%s", a.rt.port, rel)
		mode.Store(1)
		checkRefused(t, v6URL)
		mode.Store(2)
		checkRefused(t, v6URL)
	}

	// Subsequent allowed connection still succeeds (server was not stopped by refusals).
	mode.Store(0)
	req, err := http.NewRequest(http.MethodGet, v4URL, nil)
	if err != nil {
		t.Fatal(err)
	}
	req.Host = s.host
	resp, err := client.Do(req)
	if err != nil {
		t.Fatalf("allowed GET after refusals failed: %v", err)
	}
	body, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK || !strings.Contains(string(body), "SECRET_PAGE") {
		t.Fatalf("allowed GET = %d %q, want 200 with SECRET_PAGE", resp.StatusCode, string(body))
	}

	if !strings.Contains(logText(), "Refused loopback connection") {
		t.Fatalf("expected refusal log line, got:\n%s", logText())
	}
}

// TestFormerAndRecoveryPortsRefuseOtherAccount guards that secondary loopback
// HTTP listeners (startFormerPorts in port_change.go and parkPortTo in
// recovery.go) also close connections from other accounts at accept.
// Bugs that fail it: forgetting to wrap former ports or legacy recovery ports.
func TestFormerAndRecoveryPortsRefuseOtherAccount(t *testing.T) {
	home, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	a := buildTestApp(t, home, t.TempDir())
	var allow atomic.Bool
	a.rt.peerOwnedBy = func(local, remote netip.AddrPort, want peeruid.Account) (bool, error) {
		return allow.Load(), nil
	}
	if !a.startListener() {
		t.Fatal("startListener failed")
	}

	former := freeTestPort(t)
	a.rt.cfg.MovePort(a.rt.port)
	a.rt.cfg.RestorePort(a.rt.port, []int{former})
	a.startFormerPorts()

	legacy := freeTestPort(t)
	if !a.parkPortMode(home, legacy, recoveryPage, recoveryOrdinary) {
		t.Fatalf("parkPortMode(%d) failed", legacy)
	}

	client := &http.Client{
		Timeout:   2 * time.Second,
		Transport: &http.Transport{DisableKeepAlives: true},
	}

	allow.Store(false)
	for _, port := range []int{former, legacy} {
		resp, err := client.Get(fmt.Sprintf("http://127.0.0.1:%d/", port))
		if err == nil {
			resp.Body.Close()
			t.Fatalf("port %d accepted foreign connection with status %d", port, resp.StatusCode)
		}
	}

	allow.Store(true)
	resp, err := client.Get(fmt.Sprintf("http://127.0.0.1:%d/", legacy))
	if err != nil {
		t.Fatalf("legacy recovery port refused allowed connection: %v", err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusNotFound {
		t.Fatalf("legacy recovery port status = %d, want 404", resp.StatusCode)
	}
}
