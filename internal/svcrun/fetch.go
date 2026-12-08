package svcrun

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"syscall"
	"time"
)

const (
	maxFetchRequestBody  = 4 << 20
	maxFetchResponseBody = 16 << 20
)

var (
	errRedirectBlocked = errors.New("svcrun: redirects are blocked")
	errPrivateAddress  = errors.New("svcrun: the address is private")
)

// blockedFetchNets are the networks a headless service may never reach, beyond
// the ones the standard library's IP predicates already name.
var blockedFetchNets = mustCIDRs(
	"100.64.0.0/10",
	"198.18.0.0/15",
	"0.0.0.0/8",
	"127.0.0.0/8",
	"169.254.0.0/16",
	"10.0.0.0/8",
	"172.16.0.0/12",
	"192.168.0.0/16",
	"::1/128",
	"::/128",
	"fc00::/7",
	"fe80::/10",
	"fec0::/10",
	"64:ff9b::/96",
)

func mustCIDRs(nets ...string) []*net.IPNet {
	out := make([]*net.IPNet, 0, len(nets))
	for _, s := range nets {
		_, ipnet, err := net.ParseCIDR(s)
		if err != nil {
			panic("svcrun: bad blocked network " + s)
		}
		out = append(out, ipnet)
	}
	return out
}

// isBlockedIP reports whether ip names this computer, a private network, or a
// metadata/benchmark/NAT64 range a service must not reach.
func isBlockedIP(ip net.IP) bool {
	if ip == nil {
		return true
	}
	if v4 := ip.To4(); v4 != nil {
		ip = v4
	} else if len(ip) == net.IPv6len {
		zeros := true
		for i := 0; i < 12; i++ {
			if ip[i] != 0 {
				zeros = false
				break
			}
		}
		if zeros && !(ip[12] == 0 && ip[13] == 0 && ip[14] == 0 && ip[15] == 0) {
			ip = net.IPv4(ip[12], ip[13], ip[14], ip[15])
		}
	}
	if ip.IsLoopback() || ip.IsPrivate() || ip.IsLinkLocalUnicast() || ip.IsLinkLocalMulticast() ||
		ip.IsUnspecified() || ip.IsMulticast() {
		return true
	}
	for _, n := range blockedFetchNets {
		if n.Contains(ip) {
			return true
		}
	}
	return false
}

// blockPrivateAddr double-checks the address a dial finally reached.
func blockPrivateAddr(network, address string, c syscall.RawConn) error {
	host, _, err := net.SplitHostPort(address)
	if err != nil {
		return err
	}
	if isBlockedIP(net.ParseIP(host)) {
		return errPrivateAddress
	}
	return nil
}

// dialPublicOnly resolves a host, checks every address it names, and dials the
// verified address directly, so no DNS answer or redirect can route a service
// back to this computer or a private network.
func dialPublicOnly(ctx context.Context, network, address string) (net.Conn, error) {
	host, port, err := net.SplitHostPort(address)
	if err != nil {
		return nil, err
	}
	addrs, err := net.DefaultResolver.LookupIPAddr(ctx, host)
	if err != nil {
		return nil, err
	}
	var lastErr error
	for _, addr := range addrs {
		if isBlockedIP(addr.IP) {
			lastErr = errPrivateAddress
			continue
		}
		dialer := &net.Dialer{Timeout: 10 * time.Second, Control: blockPrivateAddr}
		conn, err := dialer.DialContext(ctx, network, net.JoinHostPort(addr.IP.String(), port))
		if err == nil {
			return conn, nil
		}
		lastErr = err
	}
	if lastErr == nil {
		lastErr = errors.New("svcrun: the host has no address a service may reach")
	}
	return nil, lastErr
}

// isBlockedHostName refuses a host spelling that names this computer before a
// resolver ever sees it, including numeric IPv4 spellings and a trailing dot.
func isBlockedHostName(host string) bool {
	h := strings.TrimSuffix(strings.ToLower(strings.TrimSpace(host)), ".")
	if h == "" {
		return true
	}
	if h == "localhost" || strings.HasSuffix(h, ".localhost") {
		return true
	}
	if ip := net.ParseIP(h); ip != nil {
		return isBlockedIP(ip)
	}
	var value uint64
	var err error
	switch {
	case strings.HasPrefix(h, "0x"):
		value, err = strconv.ParseUint(h[2:], 16, 32)
	case len(h) > 1 && h[0] == '0':
		value, err = strconv.ParseUint(h[1:], 8, 32)
	case allDigits(h):
		value, err = strconv.ParseUint(h, 10, 32)
	default:
		return false
	}
	if err != nil {
		return false
	}
	return isBlockedIP(net.IPv4(byte(value>>24), byte(value>>16), byte(value>>8), byte(value)))
}

func allDigits(s string) bool {
	if s == "" {
		return false
	}
	for i := 0; i < len(s); i++ {
		if s[i] < '0' || s[i] > '9' {
			return false
		}
	}
	return true
}

// brokerFetch is a headless service's fetch: it reaches public http and https
// itself, never following a redirect and never letting the service name an
// address on this computer or a private network.
func brokerFetch(ctx context.Context, rawArgs json.RawMessage) PowerReply {
	var args struct {
		URL        string            `json:"url"`
		Method     string            `json:"method"`
		Headers    map[string]string `json:"headers"`
		BodyBase64 string            `json:"bodyBase64"`
	}
	if len(rawArgs) > 0 {
		if err := json.Unmarshal(rawArgs, &args); err != nil {
			return PowerReply{Code: "ERR_ACCESS_DENIED", Message: "The fetch arguments cannot be read."}
		}
	}
	parsed, err := url.Parse(args.URL)
	if err != nil || (parsed.Scheme != "http" && parsed.Scheme != "https") || parsed.Hostname() == "" {
		return PowerReply{Code: "ERR_ACCESS_DENIED", Message: "Headless service apps may only fetch http and https URLs."}
	}
	if isBlockedHostName(parsed.Hostname()) {
		return PowerReply{Code: "ERR_ACCESS_DENIED", Message: "Headless service apps may not reach this computer or a private network."}
	}
	body, err := base64.StdEncoding.DecodeString(args.BodyBase64)
	if err != nil {
		return PowerReply{Code: "ERR_ACCESS_DENIED", Message: "The fetch body is not readable."}
	}
	if len(body) > maxFetchRequestBody {
		return PowerReply{Code: CodeTooLarge, Message: "The fetch body is larger than a call may carry."}
	}
	method := args.Method
	if method == "" {
		method = http.MethodGet
	}
	req, err := http.NewRequestWithContext(ctx, method, parsed.String(), bytes.NewReader(body))
	if err != nil {
		return PowerReply{Code: "ERR_ACCESS_DENIED", Message: "The fetch request cannot be made."}
	}
	for key, value := range args.Headers {
		req.Header.Set(key, value)
	}
	client := &http.Client{
		CheckRedirect: func(*http.Request, []*http.Request) error { return errRedirectBlocked },
		Transport: &http.Transport{
			Proxy:                 nil,
			DisableKeepAlives:     true,
			DialContext:           dialPublicOnly,
			TLSHandshakeTimeout:   10 * time.Second,
			ResponseHeaderTimeout: 30 * time.Second,
		},
	}
	resp, err := client.Do(req)
	if err != nil {
		if errors.Is(err, errRedirectBlocked) {
			return PowerReply{Code: "ERR_ACCESS_DENIED", Message: "Redirects are blocked in headless service fetch."}
		}
		if errors.Is(err, errPrivateAddress) {
			return PowerReply{Code: "ERR_ACCESS_DENIED", Message: "Headless service apps may not reach this computer or a private network."}
		}
		return PowerReply{Code: CodeFailed, Message: "The fetch failed: " + err.Error()}
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(io.LimitReader(resp.Body, maxFetchResponseBody+1))
	if err != nil {
		return PowerReply{Code: CodeFailed, Message: "The fetch body could not be read: " + err.Error()}
	}
	if len(data) > maxFetchResponseBody {
		return PowerReply{Code: CodeTooLarge, Message: "The fetch answered a body larger than HTML Clay accepts."}
	}
	headers := map[string]string{}
	for key, values := range resp.Header {
		headers[key] = strings.Join(values, ", ")
	}
	statusText := strings.TrimSpace(strings.TrimPrefix(resp.Status, fmt.Sprintf("%d", resp.StatusCode)))
	value, err := json.Marshal(map[string]any{
		"status":     resp.StatusCode,
		"statusText": statusText,
		"url":        resp.Request.URL.String(),
		"headers":    headers,
		"bodyBase64": base64.StdEncoding.EncodeToString(data),
	})
	if err != nil {
		return PowerReply{Code: CodeFailed, Message: "The fetch reply could not be encoded."}
	}
	return PowerReply{OK: true, Value: value}
}
