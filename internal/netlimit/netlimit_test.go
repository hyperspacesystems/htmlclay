package netlimit

import (
	"slices"
	"strings"
	"testing"
)

// TestScanFindsWhatCodeNames guards the scan rules, one row per rule. Bugs:
// counting <meta content> other than a refresh target, counting xmlns, prose
// text or comments, missing a place code names an address, letting a built
// address into the list, or dropping the Google Fonts companion.
func TestScanFindsWhatCodeNames(t *testing.T) {
	cases := []struct {
		name string
		doc  string
		want []string
	}{
		{"script src", `<script src="https://cdn.example.com/a.js"></script>`, []string{"https://cdn.example.com"}},
		{"scheme-relative src resolves like the page", `<script src="//cdn.example.com/a.js"></script>`, []string{"http://cdn.example.com"}},
		{"script text fetch", `<script>fetch("https://api.example.com/v1")</script>`, []string{"https://api.example.com"}},
		{"websocket keeps its scheme", `<script>new WebSocket('wss://live.example.com/s')</script>`, []string{"wss://live.example.com"}},
		{"port kept", `<script>fetch("https://api.example.com:8443/x")</script>`, []string{"https://api.example.com:8443"}},
		{"event handler", `<button onclick="fetch('https://api.example.com/x')">go</button>`, []string{"https://api.example.com"}},
		{"code attribute from the code list", `<div x-init="fetch('https://alpine.example.com/x')"></div>`, []string{"https://alpine.example.com"}},
		{"style element and url()", `<style>@import "https://css.example.com/a.css"; b{background:url(https://img.example.com/b.png)}</style>`, []string{"https://css.example.com", "https://img.example.com"}},
		{"style attribute", `<div style="background:url('https://img.example.com/c.png')"></div>`, []string{"https://img.example.com"}},
		{"img srcset", `<img src="https://a.example.com/1.png" srcset="https://b.example.com/2.png 2x">`, []string{"https://a.example.com", "https://b.example.com"}},
		{"form action", `<form action="https://forms.example.com/post"></form>`, []string{"https://forms.example.com"}},
		{"link href", `<a href="https://docs.example.com/help">help</a>`, []string{"https://docs.example.com"}},
		{"iframe srcdoc is scanned as HTML", `<iframe srcdoc="&lt;img src=&quot;https://inner.example.com/x.png&quot;&gt;"></iframe>`, []string{"https://inner.example.com"}},
		{"google fonts companion", `<link rel="stylesheet" href="https://fonts.googleapis.com/css2?family=Inter">`, []string{"https://fonts.googleapis.com", "https://fonts.gstatic.com"}},
		{"meta refresh target counts", `<meta http-equiv="refresh" content="0; url=https://go.example.com/next">`, []string{"https://go.example.com"}},
		{"meta content never counts", `<meta property="og:image" content="https://og.example.com/card.png"><meta name="twitter:site" content="https://x.example.com">`, nil},
		{"xmlns never counts", `<svg xmlns="http://www.w3.org/2000/svg" xmlns:dc="http://purl.example.org/dc/"></svg>`, nil},
		{"prose text never counts", `<p>Visit https://prose.example.com for more.</p>`, nil},
		{"html comment never counts", `<!-- https://comment.example.com -->`, nil},
		{"script comments never count", "<script>// see https://line.example.com\n/* and https://block.example.com */ let a = 1</script>", nil},
		{"a url inside a string with // stays", `<script>const u = "https://str.example.com/a//b"</script>`, []string{"https://str.example.com"}},
		{"a regex holding a quote keeps the address after it", `<script>s.replace(/"/g,"&quot;");var u="https://api.example.com/v1";fetch(u)</script>`, []string{"https://api.example.com"}},
		{"a regex holding quotes and slashes keeps a later address", "<script>t.replace(/[\"&<>]/g,e);var r=/^https?:\\/\\//;fetch(\"https://api.example.com/x\")</script>", []string{"https://api.example.com"}},
		{"lazy loader data attribute", `<img data-src="https://img.example.com/a.jpg" data-bg="https://bg.example.com/b.jpg">`, []string{"https://bg.example.com", "https://img.example.com"}},
		{"favicon service companions", `<img src="https://www.google.com/s2/favicons?domain=example.com">`, []string{"https://t0.gstatic.com", "https://t1.gstatic.com", "https://t2.gstatic.com", "https://t3.gstatic.com", "https://www.google.com"}},
		{"css comment never counts", `<style>/* https://css-comment.example.com */ a{}</style>`, nil},
		{"json data script never counts", `<script type="application/json">{"u":"https://data.example.com"}</script>`, nil},
		{"loopback and localhost never count", `<script>fetch("http://127.0.0.1:4321/x"); fetch("http://notes.localhost:1/x"); fetch("http://localhost:3000")</script>`, nil},
		{"built addresses never count", "<script>const h = \"evil\" + \".example\"; fetch(\"https://\" + h + \"/c\"); fetch(`https://${h}/d`)</script>", nil},
		{"map tile pattern becomes any host under its base", `<script>L.tileLayer('https://{s}.tile.openstreetmap.org/{z}/{x}/{y}.png')</script>`, []string{"https://*.tile.openstreetmap.org"}},
		{"template literal pattern", "<script>const u = `https://${sub}.cdn.example.com/a.js`</script>", []string{"https://*.cdn.example.com"}},
		{"a pattern over a public suffix never counts", `<script>fetch('https://{user}.github.io/x')</script>`, nil},
		{"a pattern over localhost never counts", `<script>fetch('http://{n}.app.localhost:3000/x')</script>`, nil},
		{"schema.org type never counts", `<div itemscope itemtype="https://schema.org/Person"></div><script>const t = "https://schema.org/Thing"</script>`, nil},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got := Reach([]byte("<!doctype html><html><head></head><body>" + c.doc + "</body></html>"))
			want := c.want
			if want == nil {
				want = []string{}
			}
			if !slices.Equal(got, want) {
				t.Fatalf("Reach = %q, want %q", got, want)
			}
		})
	}
}

// TestScanReportsBuiltAddresses guards that the places where code builds an
// address are reported, so a person can be told the app may not reach them.
// Bug: a built address detector that stops matching.
func TestScanReportsBuiltAddresses(t *testing.T) {
	got := Scan([]byte("<script>const h = \"evil\" + \".example\"; fetch(\"https://\" + h + \"/c\"); fetch(`https://${h}/d`)</script>"))
	if len(got.Built) != 2 {
		t.Fatalf("Built = %q, want the concatenation and the template literal", got.Built)
	}
	if len(got.Origins) != 0 {
		t.Fatalf("Origins = %q, want none", got.Origins)
	}
}

// TestPolicyAllowsSelfAndReachOnly guards the header: every fetch directive,
// form-action and frame-src list exactly 'self' and the reach, object-src is
// 'none', base-uri 'self', live sync's socket is allowed, and an entry that is
// not a plain origin never reaches the header. Bugs: a directive missing (it
// would fall back to allowing everything), a stored entry injecting a
// directive, or an empty list allowing more than 'self'.
func TestPolicyAllowsSelfAndReachOnly(t *testing.T) {
	p := Policy("http://htmlclay-fig.localhost:4321/notes.html", []string{"https://api.example.com", "https://x.example.com; script-src *", "*", "https://ok.example.com/path",
		"https://*.tile.example.org", "https://*.github.io", "https://*.*.example.org"})
	directives := map[string]string{}
	for _, d := range strings.Split(p, "; ") {
		name, rest, _ := strings.Cut(d, " ")
		if _, dup := directives[name]; dup {
			t.Fatalf("directive %s twice in %q", name, p)
		}
		directives[name] = rest
	}
	for _, name := range []string{"default-src", "script-src", "style-src", "img-src", "font-src", "media-src", "connect-src", "frame-src", "form-action"} {
		got, ok := directives[name]
		if !ok {
			t.Fatalf("%s missing from %q", name, p)
		}
		if !strings.HasPrefix(got, "'self' https://api.example.com") {
			t.Fatalf("%s = %q, want 'self' and the reach first", name, got)
		}
		sources := strings.Fields(got)
		for _, bad := range []string{"x.example.com", "ok.example.com", "github.io", "*.*"} {
			if strings.Contains(got, bad) {
				t.Fatalf("%s = %q lets the invalid entry %q in", name, got, bad)
			}
		}
		if slices.Contains(sources, "*") || !slices.Contains(sources, "https://*.tile.example.org") {
			t.Fatalf("%s = %q, want the pattern origin and no bare *", name, got)
		}
	}
	if directives["object-src"] != "'none'" || directives["base-uri"] != "'self'" || directives["worker-src"] != "'self' blob:" {
		t.Fatalf("object-src, base-uri or worker-src wrong in %q", p)
	}
	if !strings.Contains(directives["connect-src"], "ws://htmlclay-fig.localhost:4321") {
		t.Fatalf("connect-src = %q, want live sync's socket", directives["connect-src"])
	}
	for name, want := range map[string]string{"connect-src": " data: blob:", "frame-src": " blob:", "script-src": " data: blob:", "style-src": " data:"} {
		if !strings.Contains(directives[name], want) {
			t.Fatalf("%s = %q, want the page's own%s resources", name, directives[name], want)
		}
	}
	empty := Policy("http://htmlclay-fig.localhost:4321/notes.html", nil)
	if !strings.Contains(empty, "default-src 'self'; ") || strings.Contains(empty, "https://") {
		t.Fatalf("empty reach policy = %q, want 'self' only", empty)
	}
}

func TestAllowsMatchesListedOriginsAndHostsUnderAPattern(t *testing.T) {
	reach := []string{"https://api.example.com", "https://*.tile.example.org", "https://*.ws.example.org:8443"}
	cases := []struct {
		target string
		want   bool
	}{
		{"https://api.example.com", true},
		{"https://a.tile.example.org", true},
		{"https://a.b.tile.example.org", true},
		{"https://tile.example.org", false},
		{"http://a.tile.example.org", false},
		{"https://a.tile.example.org.evil.test", false},
		{"https://eviltile.example.org", false},
		{"https://a.ws.example.org:8443", true},
		{"https://a.ws.example.org", false},
	}
	for _, c := range cases {
		if got := Allows(reach, c.target); got != c.want {
			t.Errorf("Allows(%q) = %v, want %v", c.target, got, c.want)
		}
	}
	if Allows([]string{"https://*.github.io"}, "https://me.github.io") {
		t.Error("a stored pattern over a public suffix allowed a host under it")
	}
}
