// Package netlimit finds the outside addresses an app from somewhere else
// names in its code, and builds the policy that limits the app to them.
package netlimit

import (
	"bytes"
	"encoding/json"
	"net/url"
	"regexp"
	"slices"
	"strings"

	"github.com/panphora/htmlclay/internal/codeset"
	"golang.org/x/net/html"
	"golang.org/x/net/publicsuffix"
)

// Found is what Scan reads out of an HTML file: the outside origins its code
// and markup name, and the places where code builds an address from pieces at
// run time. A built address is never an origin, so the app fails closed there.
type Found struct {
	Origins []string
	Built   []string
}

var (
	absURL     = regexp.MustCompile(`(?i)\b(https?|wss?)://[^\s"'<>()\\,;{}` + "`" + `]+`)
	schemeRel  = regexp.MustCompile(`(?i)(^|["'(\s=,])//([a-z0-9-]+\.)+[a-z0-9-]+(:[0-9]+)?`)
	cssURL     = regexp.MustCompile(`(?i)url\(\s*['"]?([^'")\s]+)`)
	cssImport  = regexp.MustCompile(`(?i)@import\s+['"]([^'"]+)`)
	refreshURL = regexp.MustCompile(`(?i)url\s*=\s*['"]?([^'"\s;]+)`)
	// templated is an address whose first host labels are filled in at run
	// time, such as a map's https://{s}.tile.openstreetmap.org/{z}/{x}/{y}.png.
	templated  = regexp.MustCompile(`(?i)\b(https?|wss?)://((?:\$?\{[a-z0-9_]+\}\.)+)([a-z0-9-]+(?:\.[a-z0-9-]+)+)(:[0-9]+)?`)
	builtSites = []*regexp.Regexp{
		regexp.MustCompile(`(?i)["'](https?|wss?):/?/?["']\s*\+`),
		regexp.MustCompile("(?i)`(https?|wss?)://\\$\\{"),
		regexp.MustCompile(`(?i)location\.protocol\s*\+\s*["']//`),
	}
	urlAttrs = map[string]bool{"src": true, "href": true, "action": true, "formaction": true, "poster": true, "data": true,
		"background": true, "srcset": true, "imagesrcset": true, "ping": true, "manifest": true, "codebase": true,
		"cite": true, "longdesc": true, "xlink:href": true}
	// ignored never reach the network from a page: XML namespaces and
	// schema.org type names.
	ignored = map[string]bool{"http://www.w3.org": true, "https://www.w3.org": true, "http://schema.org": true, "https://schema.org": true}
)

// Scan reads data as a browser parses it and lists what its code and markup
// name: script text and code attributes (without comments), <style> and style
// attributes, and URL attributes. Prose text, comments, xmlns declarations and
// <meta content> (except a refresh target) never count.
func Scan(data []byte) Found {
	doc, err := html.Parse(bytes.NewReader(data))
	if err != nil {
		return Found{}
	}
	origins := map[string]bool{}
	var built []string
	addURLs := func(s string) {
		for _, m := range absURL.FindAllString(s, -1) {
			addOrigin(origins, m)
		}
		for _, m := range schemeRel.FindAllStringSubmatch(s, -1) {
			host := strings.TrimLeft(m[0], `"'(=,`+" \t\r\n\f")
			addOrigin(origins, "http:"+host)
		}
		for _, m := range templated.FindAllStringSubmatch(s, -1) {
			if o := patternOrigin(m[1], m[3], strings.TrimPrefix(m[4], ":")); o != "" {
				origins[o] = true
			}
		}
	}
	addCSS := func(s string) {
		s = stripBlockComments(s)
		addURLs(s)
		for _, m := range cssURL.FindAllStringSubmatch(s, -1) {
			addURLs(" " + m[1])
		}
		for _, m := range cssImport.FindAllStringSubmatch(s, -1) {
			addURLs(" " + m[1])
		}
	}
	addCode := func(s string) {
		s = stripJSComments(s)
		addURLs(s)
		for _, re := range builtSites {
			for _, loc := range re.FindAllStringIndex(s, -1) {
				from, to := max(loc[0]-30, 0), min(loc[1]+30, len(s))
				built = append(built, strings.Join(strings.Fields(s[from:to]), " "))
			}
		}
	}
	sapRoot := codeset.SapRoot()
	var walk func(n *html.Node, inSap bool)
	walk = func(n *html.Node, inSap bool) {
		if n.Type == html.ElementNode {
			tag := strings.ToLower(n.Data)
			for _, a := range n.Attr {
				if strings.EqualFold(a.Key, sapRoot) && a.Namespace == "" {
					inSap = true
				}
			}
			if tag == "script" || tag == "style" {
				var b strings.Builder
				for c := n.FirstChild; c != nil; c = c.NextSibling {
					if c.Type == html.TextNode {
						b.WriteString(c.Data)
					}
				}
				if tag == "style" {
					addCSS(b.String())
				} else if !dataScript(n) {
					addCode(b.String())
				}
			}
			if tag == "meta" {
				if equiv, ok := attr(n, "http-equiv"); ok && strings.EqualFold(strings.TrimSpace(equiv), "refresh") {
					if content, ok := attr(n, "content"); ok {
						if m := refreshURL.FindStringSubmatch(content); m != nil {
							addURLs(" " + m[1])
						}
					}
				}
			}
			for _, a := range n.Attr {
				name := strings.ToLower(a.Key)
				if a.Namespace != "" {
					name = a.Namespace + ":" + name
				}
				switch {
				case name == "style":
					addCSS(a.Val)
				case name == "srcdoc":
					inner := Scan([]byte(a.Val))
					for _, o := range inner.Origins {
						origins[o] = true
					}
					built = append(built, inner.Built...)
				case urlAttrs[name]:
					addURLs(" " + a.Val)
				case codeset.CodeAttr(name, inSap):
					addCode(a.Val)
				case strings.HasPrefix(name, "data-"):
					// Lazy loaders keep the real address in data-src, data-bg and
					// the like until the image scrolls into view.
					addURLs(" " + a.Val)
				}
			}
		}
		for c := n.FirstChild; c != nil; c = c.NextSibling {
			walk(c, inSap)
		}
	}
	walk(doc, false)
	out := make([]string, 0, len(origins))
	for o := range origins {
		out = append(out, o)
	}
	slices.Sort(out)
	return Found{Origins: out, Built: built}
}

// companions are the origins a found origin always sends the browser on to:
// a Google Fonts stylesheet loads its fonts from fonts.gstatic.com, Google's
// favicon service and a GitHub avatar redirect to their image hosts. The
// policy checks each redirect's target, so without these they are refused.
var companions = map[string][]string{
	"https://fonts.googleapis.com": {"https://fonts.gstatic.com"},
	"http://fonts.googleapis.com":  {"https://fonts.gstatic.com"},
	"https://www.google.com":       {"https://t0.gstatic.com", "https://t1.gstatic.com", "https://t2.gstatic.com", "https://t3.gstatic.com"},
	"https://github.com":           {"https://avatars.githubusercontent.com"},
}

// Companions adds the origins a found origin always needs (companions).
func Companions(origins []string) []string {
	out := slices.Clone(origins)
	for _, o := range origins {
		out = append(out, companions[o]...)
	}
	slices.Sort(out)
	return slices.Compact(out)
}

// Reach is the origin list an app from somewhere else keeps on its record:
// what Scan finds in data, with its companions. Never nil.
func Reach(data []byte) []string {
	out := Companions(Scan(data).Origins)
	if out == nil {
		out = []string{}
	}
	return out
}

// Policy is the Content-Security-Policy of an app from somewhere else at
// documentURL: every fetch directive, form-action and frame-src allow the app's
// own address and reach, nothing else. It is its own header, so a full-access
// app's script policy still applies beside it. A script or a style sheet that a
// download put into the file reaches nothing, so "data:" is allowed. An entry that is not a plain
// origin is dropped, so a stored list can never add a directive.
func Policy(documentURL string, reach []string) string {
	base, err := url.Parse(documentURL)
	if err != nil || (base.Scheme != "http" && base.Scheme != "https") || base.Host == "" {
		return "default-src 'none'; object-src 'none'; base-uri 'none'; form-action 'none'"
	}
	list := []string{"'self'"}
	for _, o := range reach {
		if ValidOrigin(o) && !slices.Contains(list, o) {
			list = append(list, o)
		}
	}
	sources := strings.Join(list, " ")
	socket := "ws://" + base.Host
	if base.Scheme == "https" {
		socket = "wss://" + base.Host
	}
	return strings.Join([]string{
		"default-src " + sources,
		"script-src " + sources + " data: blob: 'unsafe-inline' 'unsafe-eval' 'wasm-unsafe-eval'",
		"style-src " + sources + " data: 'unsafe-inline'",
		"img-src " + sources + " data: blob:",
		"font-src " + sources + " data:",
		"media-src " + sources + " data: blob:",
		"connect-src " + sources + " " + socket + " data: blob:",
		"worker-src 'self' blob:",
		"frame-src " + sources + " blob:",
		"form-action " + sources,
		"object-src 'none'",
		"base-uri 'self'",
		"report-uri " + ReportPath,
	}, "; ")
}

// ReportPath is where a page under Policy reports what it blocked, on the
// page's own address.
const ReportPath = "/_/blocked"

// BlockedLocal reads a violation report (the report-uri form, or the
// Reporting API's list) and returns the origin it blocked when that origin is
// a service on this computer: localhost, a *.localhost name or a loopback
// address. Anything else gives "".
func BlockedLocal(report []byte) string {
	var one struct {
		Report struct {
			Blocked string `json:"blocked-uri"`
		} `json:"csp-report"`
	}
	var list []struct {
		Body struct {
			Blocked string `json:"blockedURL"`
		} `json:"body"`
	}
	var blocked []string
	if json.Unmarshal(report, &one) == nil && one.Report.Blocked != "" {
		blocked = append(blocked, one.Report.Blocked)
	} else if json.Unmarshal(report, &list) == nil {
		for _, r := range list {
			blocked = append(blocked, r.Body.Blocked)
		}
	}
	for _, raw := range blocked {
		u, err := url.Parse(raw)
		if err != nil || u.Host == "" {
			continue
		}
		host := strings.ToLower(u.Hostname())
		if host == "localhost" || strings.HasSuffix(host, ".localhost") || loopbackLiteral(host) {
			return strings.ToLower(u.Scheme) + "://" + strings.ToLower(u.Host)
		}
	}
	return ""
}

// ValidOrigin reports a plain origin: http, https, ws or wss, a host, an
// optional port, nothing else, in the lower-case form Scan writes. A pattern
// origin (scheme://*.host) is valid when host is not itself a public suffix.
func ValidOrigin(s string) bool {
	if scheme, rest, ok := strings.Cut(s, "://*."); ok {
		host, _, _ := strings.Cut(rest, ":")
		return plainOrigin(scheme+"://"+rest) && !strings.Contains(rest, "*") && !publicSuffix(host)
	}
	return plainOrigin(s)
}

func plainOrigin(s string) bool {
	u, err := url.Parse(s)
	if err != nil || u.User != nil || u.Path != "" || u.RawQuery != "" || u.Fragment != "" || u.Opaque != "" || u.Host == "" {
		return false
	}
	switch u.Scheme {
	case "http", "https", "ws", "wss":
	default:
		return false
	}
	if strings.ContainsAny(s, " \t\r\n\f,;'\"*") {
		return false
	}
	return s == strings.ToLower(u.Scheme+"://"+u.Host)
}

// patternOrigin is the origin for a templated address: any host under base,
// as scheme://*.base[:port]. A base that is a public suffix (github.io, co.uk)
// would cover every site under it, so it gives none.
func patternOrigin(scheme, base, port string) string {
	scheme, base = strings.ToLower(scheme), strings.ToLower(base)
	if base == "localhost" || strings.HasSuffix(base, ".localhost") || loopbackLiteral(base) {
		return ""
	}
	origin := scheme + "://*." + base
	if port != "" {
		origin += ":" + port
	}
	if ignored[scheme+"://"+base] || !ValidOrigin(origin) {
		return ""
	}
	return origin
}

func publicSuffix(host string) bool {
	suffix, _ := publicsuffix.PublicSuffix(host)
	return suffix == host
}

// Allows reports whether target, an origin in the lower-case form Scan
// writes, is on reach: listed as it is, or under a pattern origin.
func Allows(reach []string, target string) bool {
	scheme, host, ok := strings.Cut(target, "://")
	if !ok || host == "" {
		return false
	}
	for _, entry := range reach {
		if entry == target {
			return true
		}
		eScheme, rest, ok := strings.Cut(entry, "://*.")
		if !ok || eScheme != scheme || !ValidOrigin(entry) {
			continue
		}
		base, port, _ := strings.Cut(rest, ":")
		tHost, tPort, _ := strings.Cut(host, ":")
		if tPort == port && strings.HasSuffix(tHost, "."+base) {
			return true
		}
	}
	return false
}

func addOrigin(set map[string]bool, raw string) {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || u.Host == "" {
		return
	}
	scheme := strings.ToLower(u.Scheme)
	switch scheme {
	case "http", "https", "ws", "wss":
	default:
		return
	}
	host := strings.ToLower(u.Hostname())
	if host == "" || !strings.Contains(host, ".") || host == "localhost" || strings.HasSuffix(host, ".localhost") ||
		strings.HasPrefix(host, ".") || strings.HasSuffix(host, ".") {
		return
	}
	if loopbackLiteral(host) {
		return
	}
	origin := scheme + "://" + host
	if p := u.Port(); p != "" {
		origin += ":" + p
	}
	if ignored[origin] || !ValidOrigin(origin) {
		return
	}
	set[origin] = true
}

// loopbackLiteral reports a literal loopback or unspecified address: an app
// from somewhere else never reaches this computer's own services.
func loopbackLiteral(host string) bool {
	h := strings.Trim(host, "[]")
	return strings.HasPrefix(h, "127.") || h == "::1" || h == "0.0.0.0"
}

func attr(n *html.Node, key string) (string, bool) {
	for _, a := range n.Attr {
		if strings.EqualFold(a.Key, key) && a.Namespace == "" {
			return a.Val, true
		}
	}
	return "", false
}

func dataScript(n *html.Node) bool {
	typ, _ := attr(n, "type")
	typ = strings.ToLower(strings.TrimSpace(typ))
	return typ == "application/json" || typ == "application/ld+json"
}

// stripJSComments blanks // and /* */ comments outside string and template
// literals. A regular expression literal holding a quote can make it misread
// what follows as a string, so "//" opens a comment only where a comment can
// start (commentMayStart).
func stripJSComments(s string) string {
	var b strings.Builder
	b.Grow(len(s))
	for i := 0; i < len(s); i++ {
		c := s[i]
		switch {
		case c == '"' || c == '\'' || c == '`':
			j := i + 1
			for j < len(s) && s[j] != c {
				if s[j] == '\\' {
					j++
				} else if s[j] == '\n' && c != '`' {
					break
				}
				j++
			}
			end := min(j+1, len(s))
			b.WriteString(s[i:end])
			i = end - 1
		case c == '/' && i+1 < len(s) && s[i+1] == '/' && commentMayStart(s, i):
			j := strings.IndexByte(s[i:], '\n')
			if j < 0 {
				return b.String()
			}
			b.WriteByte(' ')
			i += j - 1
		case c == '/' && i+1 < len(s) && s[i+1] == '*':
			j := strings.Index(s[i+2:], "*/")
			if j < 0 {
				return b.String()
			}
			b.WriteByte(' ')
			i += j + 3
		default:
			b.WriteByte(c)
		}
	}
	return b.String()
}

// commentMayStart reports whether "//" at i can open a line comment: at the
// start of the text, or after a line break, a space or one of ;{},) as code
// written by people or minifiers puts it. Anywhere else ("https://" in a
// string the stripper lost track of, the end of /^https?:\/\// ) it is not
// one, so an address after it is never cut off.
func commentMayStart(s string, i int) bool {
	if i == 0 {
		return true
	}
	return strings.IndexByte(" \t\r\n;{},)", s[i-1]) >= 0
}

func stripBlockComments(s string) string {
	for {
		i := strings.Index(s, "/*")
		if i < 0 {
			return s
		}
		j := strings.Index(s[i+2:], "*/")
		if j < 0 {
			return s[:i]
		}
		s = s[:i] + " " + s[i+2+j+2:]
	}
}
