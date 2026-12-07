package winapi

import (
	"encoding/json"
	"fmt"
	"net/url"
	"strings"
)

// WebRTCDisableScript removes the WebRTC peer connection constructors before
// page scripts run, in the top frame and in child frames.
const WebRTCDisableScript = `(() => { for (const n of ["RTCPeerConnection", "webkitRTCPeerConnection"]) { try { delete window[n]; } catch (_) {} } })();`

// HasBackslashPath reports whether u carries a raw or percent-encoded
// backslash in its path, which Chromium normalizes to "/" while Go does not.
func HasBackslashPath(u *url.URL) bool {
	if u == nil {
		return false
	}
	if strings.Contains(u.Path, `\`) || strings.Contains(u.RawPath, `\`) {
		return true
	}
	return strings.Contains(strings.ToLower(u.RawPath), "%5c")
}

// NormalizedOrigin returns scheme://host[:port] for an http, https, ws or wss
// URL with lowercase scheme and host, no trailing dot on host, IPv6 bracketed,
// and the scheme's default port omitted. Any other URL or userinfo yields "".
func NormalizedOrigin(u *url.URL) string {
	if u == nil || u.User != nil {
		return ""
	}
	scheme := strings.ToLower(u.Scheme)
	var defaultPort string
	switch scheme {
	case "http", "ws":
		defaultPort = "80"
	case "https", "wss":
		defaultPort = "443"
	default:
		return ""
	}
	host := strings.TrimSuffix(strings.ToLower(u.Hostname()), ".")
	if host == "" {
		return ""
	}
	if strings.Contains(host, ":") {
		host = "[" + host + "]"
	}
	port := u.Port()
	if port != "" {
		for i := 0; i < len(port); i++ {
			if port[i] < '0' || port[i] > '9' {
				return ""
			}
		}
	}
	if port == "" || port == defaultPort {
		return scheme + "://" + host
	}
	return scheme + "://" + host + ":" + port
}

// NormalizedOriginString parses raw and returns its NormalizedOrigin, or "".
func NormalizedOriginString(raw string) string {
	if raw == "" {
		return ""
	}
	u, err := url.Parse(raw)
	if err != nil {
		return ""
	}
	return NormalizedOrigin(u)
}

// CleanDocumentPath normalizes a decoded URL document path to start with "/"
// with "." and ".." segments resolved.
func CleanDocumentPath(p string) string {
	var stack []string
	for _, seg := range strings.Split(p, "/") {
		switch seg {
		case "", ".":
			continue
		case "..":
			if len(stack) > 0 {
				stack = stack[:len(stack)-1]
			}
		default:
			stack = append(stack, seg)
		}
	}
	return "/" + strings.Join(stack, "/")
}

// MatchesDocumentPath reports whether u's path is docPath or a sub-path under
// docPath/ (after history.pushState), rejecting backslash or %2f smuggling.
func MatchesDocumentPath(u *url.URL, docPath string) bool {
	if u == nil || docPath == "" || HasBackslashPath(u) {
		return false
	}
	if strings.Contains(strings.ToLower(u.RawPath), "%2f") {
		return false
	}
	cleanDoc := CleanDocumentPath(docPath)
	cleanTarget := CleanDocumentPath(u.Path)
	if cleanTarget == cleanDoc {
		return true
	}
	return cleanDoc != "/" && strings.HasPrefix(cleanTarget, cleanDoc+"/")
}

// MatchesDocumentURL reports whether rawURL has appOrigin and matches docPath
// (or a history.pushState sub-path under docPath).
func MatchesDocumentURL(rawURL, appOrigin, docPath string) bool {
	u, err := url.Parse(rawURL)
	if err != nil {
		return false
	}
	want := NormalizedOriginString(appOrigin)
	return want != "" && NormalizedOrigin(u) == want && MatchesDocumentPath(u, docPath)
}

// RewriteDocumentURL replaces oldDocPath with newDocPath on rawURL when rawURL
// matches appOrigin and oldDocPath, preserving any pushState sub-path, query
// and fragment.
func RewriteDocumentURL(rawURL, appOrigin, oldDocPath, newDocPath string) (string, bool) {
	if !MatchesDocumentURL(rawURL, appOrigin, oldDocPath) {
		return "", false
	}
	u, err := url.Parse(rawURL)
	if err != nil {
		return "", false
	}
	oldClean := CleanDocumentPath(oldDocPath)
	newClean := CleanDocumentPath(newDocPath)
	curClean := CleanDocumentPath(u.Path)
	suffix := ""
	if oldClean != "/" && strings.HasPrefix(curClean, oldClean+"/") {
		suffix = curClean[len(oldClean):]
	}
	u.Path = newClean + suffix
	u.RawPath = ""
	return u.String(), true
}

// ReplacePathScript returns a top-frame script that updates window.location in
// place via history.replaceState when an open HTML file moves.
func ReplacePathScript(oldDocPath, newDocPath string) string {
	oldClean := CleanDocumentPath(oldDocPath)
	newEsc := (&url.URL{Path: CleanDocumentPath(newDocPath)}).EscapedPath()
	oldJSON, _ := json.Marshal(oldClean)
	newJSON, _ := json.Marshal(newEsc)
	return fmt.Sprintf(`(() => {
  if (window !== window.top) return;
  const prev = %s, next = %s;
  const cur = window.location.pathname;
  const dec = (s) => { try { return decodeURIComponent(s); } catch (_) { return s; } };
  let suffix = "";
  if (prev !== "/" && cur.startsWith("/")) {
    const prevSegs = prev.slice(1).split("/");
    const curSegs = cur.slice(1).split("/");
    if (curSegs.length > prevSegs.length && prevSegs.every((seg, i) => dec(curSegs[i]) === seg)) {
      suffix = "/" + curSegs.slice(prevSegs.length).join("/");
    }
  }
  window.history.replaceState(window.history.state, "", next + suffix + window.location.search + window.location.hash);
})();`, oldJSON, newJSON)
}

// WindowCookieHost returns the lowercase host-only cookie domain for rawURL
// (with no leading or trailing dot, IPv6 bracketed), or "" if rawURL is not a
// valid http or https address.
func WindowCookieHost(rawURL string) string {
	u, err := url.Parse(rawURL)
	if err != nil || u.User != nil {
		return ""
	}
	switch strings.ToLower(u.Scheme) {
	case "http", "https":
	default:
		return ""
	}
	host := strings.TrimSuffix(strings.ToLower(u.Hostname()), ".")
	if host == "" {
		return ""
	}
	if strings.Contains(host, ":") {
		return "[" + host + "]"
	}
	return host
}
