// Package codeset finds the code in an HTML document and hashes it.
//
// The code set is every part of a page that runs a program or steers one:
// scripts that are not JSON data (program and instruction tags included),
// event handler and framework attributes, script URLs, srcdoc, and the tags
// that load or frame other content. Everything else is data, and editing data
// never changes the hash. Hyperclay Desktop's trust list and the ecosystem signature
// both key on the version 1 hash, pinned by the vectors in testdata/vectors.json.
// Installed apps key on the version 2 hash (v2.go), whose code list ClayJS owns.
package codeset

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/panphora/htmlclay/internal/clayruntime"
	"golang.org/x/net/html"
	"golang.org/x/net/html/atom"
)

// Version names the definition below. It is the first field hashed, so a
// future definition can never collide with this one.
const Version = "clay-codeset-v1"

// SignatureMeta is the name of the meta tag that carries an ecosystem
// signature. It is never part of the code set.
const SignatureMeta = "clay-signature"

// artifactScript answers the calls to Claude in a page Claude wrote. Hyperclay Desktop
// writes the line that loads it into such a page, with the first data somebody
// adds there (the service's kept-data.js).
const artifactScript = "https://clayjs.com/v1/artifact.js"

// MaxDocument is the largest document Of reads, Hyperclay Desktop's own save limit.
const MaxDocument = 50 << 20

var (
	activeAttr  = regexp.MustCompile(`^(on|hx-|x-|@|:|v-on:|v-bind:|v-|data-hx-|data-init|data-effect|data-on[-:])`)
	activeTags  = map[string]bool{"iframe": true, "frame": true, "object": true, "embed": true, "base": true, "link": true}
	dataScripts = map[string]bool{"application/json": true, "application/ld+json": true}
	sriToken    = regexp.MustCompile(`^(sha256|sha384|sha512)-[A-Za-z0-9+/_-]+={0,2}(\?\S*)?$`)
	// scriptHosts serve code a signed document may load without integrity:
	// Hyperclay Desktop's own sites, which serve ClayJS.
	scriptHosts = map[string]bool{"clayjs.com": true, "hyperclay.com": true}
)

// Set is what Of found in one document.
type Set struct {
	// Hash is the lowercase hex SHA-256 of the code set.
	Hash string
	// Parts is how many code parts the hash covers.
	Parts int
	// Signatures are the content values of the clay-signature meta tags in the
	// document's head, in document order. A tag anywhere else is ignored.
	Signatures []string
	// Unpinned are the URLs of scripts that load code the hash cannot cover:
	// no integrity a browser checks, and not from https://clayjs.com or
	// https://hyperclay.com. A signature never counts while there are any.
	Unpinned []string
	// Excused are the script sources Unpinned leaves out only because they come
	// from https://clayjs.com or https://hyperclay.com, in document order.
	Excused []string
	// Pinned are the sources of scripts whose integrity a browser checks, in
	// document order.
	Pinned []string
	// HashV2 is the lowercase hex SHA-256 of the version 2 code set.
	HashV2 string
	// PartsV2 is how many distinct code parts HashV2 covers.
	PartsV2 int
	// UnpinnedV2 are the script sources version 2 cannot cover: no integrity a
	// browser checks, and not a ClayJS release path, in document order.
	UnpinnedV2 []string
}

// ErrUTF16 is returned for a file that starts with a UTF-16 byte order mark. A
// browser decodes such a file as UTF-16 whatever the header says, so reading it
// as UTF-8 would hash different code from the code that runs.
var ErrUTF16 = errors.New("codeset: the file starts with a UTF-16 byte order mark")

// parsePage reads data the way a browser reads what Hyperclay Desktop serves of it. ClayJS that a download
// put into the file never runs here: Hyperclay Desktop serves its own in its place, so the page counts as one
// that names ClayJS by its address.
func parsePage(data []byte) (*html.Node, error) {
	return html.Parse(bytes.NewReader(clayruntime.WithHostClayJS(data)))
}

// Of reads data as HTML the way a browser does and returns its code set.
func Of(data []byte) (Set, error) {
	if IsUTF16(data) {
		return Set{}, ErrUTF16
	}
	doc, err := parsePage(data)
	if err != nil {
		return Set{}, err
	}
	w := walker{}
	w.walk(doc, false)
	h := sha256.New()
	h.Write(field(Version))
	for _, p := range w.parts {
		h.Write(field(string(p)))
	}
	hashV2, partsV2, unpinnedV2 := ofV2(doc)
	return Set{Hash: hex.EncodeToString(h.Sum(nil)), Parts: len(w.parts), Signatures: w.signatures,
		Unpinned: w.unpinned, Excused: w.excused, Pinned: w.pinned,
		HashV2: hashV2, PartsV2: partsV2, UnpinnedV2: unpinnedV2}, nil
}

type walker struct {
	parts      [][]byte
	fields     [][]string
	signatures []string
	unpinned   []string
	pinned     []string
	excused    []string
}

func (w *walker) walk(n *html.Node, inHead bool) {
	if n.Type == html.ElementNode {
		tag := tagName(n)
		if tag == "noscript" && n.Namespace == "" {
			return
		}
		if isSignatureMeta(n, tag) {
			if inHead {
				w.signatures = append(w.signatures, attr(n, "content"))
			}
			return
		}
		if isArtifactLine(n, tag) {
			return
		}
		w.element(n, tag)
		if n.DataAtom == atom.Head && n.Namespace == "" {
			inHead = true
		}
	}
	for c := n.FirstChild; c != nil; c = c.NextSibling {
		w.walk(c, inHead)
	}
}

// isSignatureMeta reports whether n is a clay-signature meta with nothing but a
// name and a content. Any other attribute, such as http-equiv, could act, so
// such a tag is code like any other and never a signature.
func isSignatureMeta(n *html.Node, tag string) bool {
	if tag != "meta" || !strings.EqualFold(strings.TrimSpace(attr(n, "name")), SignatureMeta) {
		return false
	}
	for _, a := range n.Attr {
		if name := attrName(a); name != "name" && name != "content" {
			return false
		}
	}
	return true
}

// isArtifactLine reports whether n is the line Hyperclay Desktop adds, and nothing more.
// It is not part of the code set: counting it would take back what a person
// allowed, although nobody changed the page. Any other attribute, or text in
// it, makes it a script like any other.
func isArtifactLine(n *html.Node, tag string) bool {
	if tag != "script" || n.Namespace != "" || n.FirstChild != nil || attr(n, "src") != artifactScript {
		return false
	}
	for _, a := range n.Attr {
		if name := attrName(a); name != "src" && name != "data-calls" {
			return false
		}
	}
	return true
}

// isKeptTag reports whether n holds what people added to a page Claude wrote,
// with or without an account, and nothing more. ClayJS takes no page tool from
// it, so an entry that looks like one is data, as is half an emoji of a title
// that a page cut short.
func isKeptTag(n *html.Node, tag string) bool {
	if tag != "script" || n.Namespace != "" || attr(n, "type") != "application/json" || !slices.Contains([]string{"claude", "claude-visitors"}, attr(n, "merge")) {
		return false
	}
	return !slices.ContainsFunc(n.Attr, func(a html.Attribute) bool {
		return !slices.Contains([]string{"type", "merge", "clay", "live-at", "live-by"}, attrName(a))
	})
}

func (w *walker) element(n *html.Node, tag string) {
	attrs := sortedAttrs(n)
	switch {
	case tag == "script":
		if !dataScripts[mediaType(attr(n, "type"))] {
			w.add(append([]string{"script", textContent(n)}, attrs...)...)
			pinned, unpinned, excused := scriptSources(n)
			w.pinned = append(w.pinned, pinned...)
			w.unpinned = append(w.unpinned, unpinned...)
			w.excused = append(w.excused, excused...)
		}
	case activeTags[tag], tag == "meta" && hasAttr(n, "http-equiv"),
		(tag == "animate" || tag == "set") && strings.Contains(strings.ToLower(attr(n, "attributename")), "href"):
		w.add(append([]string{"tag", tag}, attrs...)...)
	}
	for i := 0; i < len(attrs); i += 2 {
		name, value := attrs[i], attrs[i+1]
		if activeAttr.MatchString(name) || name == "srcdoc" || IsScriptURL(value) {
			w.add("attr", tag, name, value)
		}
	}
}

// scriptSources sorts the script's source URLs. An HTML script loads src; an SVG
// script loads href or xlink:href. Only an HTML script's integrity is checked by
// a browser, and only a well-formed sha256, sha384 or sha512 value pins, so an
// SVG script never counts as pinned. A source that is not pinned is excused when
// it comes from Hyperclay Desktop's own sites, and left out when the file has the
// script itself.
func scriptSources(n *html.Node) (pinned, unpinned, excused []string) {
	var sources []string
	for _, name := range []string{"src", "href", "xlink:href"} {
		if src, ok := attrValue(n, name); ok {
			sources = append(sources, src)
		}
	}
	if n.Namespace == "" {
		for _, token := range sriTokens(attr(n, "integrity")) {
			if sriToken.MatchString(token) {
				return sources, nil, nil
			}
		}
	}
	for _, src := range sources {
		if _, ok := packedCode(src); ok {
			continue
		}
		if fromScriptHost(src) {
			excused = append(excused, src)
		} else {
			unpinned = append(unpinned, src)
		}
	}
	return nil, unpinned, excused
}

func fromScriptHost(src string) bool {
	u, err := url.Parse(strings.TrimSpace(src))
	return err == nil && u.Scheme == "https" && u.User == nil && u.Port() == "" && scriptHosts[strings.ToLower(u.Hostname())]
}

func (w *walker) add(fields ...string) {
	var b bytes.Buffer
	for _, f := range fields {
		b.Write(field(f))
	}
	w.parts = append(w.parts, b.Bytes())
	w.fields = append(w.fields, fields)
}

// sriTokens splits an integrity value the way a browser does, on ASCII
// whitespace only. A no-break space or a vertical tab is part of a token, so
// "\u00a0sha384-..." is an unknown hash name and the browser checks nothing.
func sriTokens(s string) []string {
	return strings.FieldsFunc(s, func(r rune) bool {
		return r == ' ' || r == '\t' || r == '\n' || r == '\f' || r == '\r'
	})
}

// IsUTF16 reports whether data starts with a UTF-16 byte order mark.
func IsUTF16(data []byte) bool {
	return bytes.HasPrefix(data, []byte{0xFE, 0xFF}) || bytes.HasPrefix(data, []byte{0xFF, 0xFE})
}

// field writes s as its byte length, a colon, its bytes and a comma, so no
// sequence of fields can be read two ways.
func field(s string) []byte {
	return []byte(strconv.Itoa(len(s)) + ":" + s + ",")
}

// IsScriptURL reports whether value runs as a script when used as a URL. URL
// parsing drops tab, CR and LF anywhere and control characters and spaces at
// the start, so "java&#9;script:" still counts.
func IsScriptURL(value string) bool {
	v := strings.Map(func(r rune) rune {
		if r == '\t' || r == '\n' || r == '\r' {
			return -1
		}
		return r
	}, value)
	v = strings.ToLower(strings.TrimLeft(v, "\x00\x01\x02\x03\x04\x05\x06\x07\x08\x0b\x0c\x0e\x0f\x10\x11\x12\x13\x14\x15\x16\x17\x18\x19\x1a\x1b\x1c\x1d\x1e\x1f "))
	return strings.HasPrefix(v, "javascript:") || strings.HasPrefix(v, "vbscript:") || strings.HasPrefix(v, "data:text/html")
}

func tagName(n *html.Node) string {
	return strings.ToLower(n.Data)
}

func attrName(a html.Attribute) string {
	if a.Namespace != "" {
		return strings.ToLower(a.Namespace + ":" + a.Key)
	}
	return strings.ToLower(a.Key)
}

func attr(n *html.Node, name string) string {
	v, _ := attrValue(n, name)
	return v
}

func attrValue(n *html.Node, name string) (string, bool) {
	for _, a := range n.Attr {
		if attrName(a) == name {
			return a.Val, true
		}
	}
	return "", false
}

func hasAttr(n *html.Node, name string) bool {
	for _, a := range n.Attr {
		if attrName(a) == name {
			return true
		}
	}
	return false
}

// sortedAttrs returns name, value pairs sorted by name as raw bytes.
func sortedAttrs(n *html.Node) []string {
	type kv struct{ k, v string }
	list := make([]kv, 0, len(n.Attr))
	for _, a := range n.Attr {
		list = append(list, kv{attrName(a), a.Val})
	}
	slices.SortStableFunc(list, func(a, b kv) int { return strings.Compare(a.k, b.k) })
	out := make([]string, 0, 2*len(list))
	for _, e := range list {
		out = append(out, e.k, e.v)
	}
	return out
}

// mediaType is a script type without parameters, trimmed and lowercased.
func mediaType(t string) string {
	t, _, _ = strings.Cut(t, ";")
	return strings.ToLower(strings.TrimSpace(t))
}

// textContent is the DOM's textContent: every descendant text node in order.
func textContent(n *html.Node) string {
	var b strings.Builder
	var visit func(*html.Node)
	visit = func(n *html.Node) {
		for c := n.FirstChild; c != nil; c = c.NextSibling {
			switch c.Type {
			case html.TextNode:
				b.WriteString(c.Data)
			case html.ElementNode:
				visit(c)
			}
		}
	}
	visit(n)
	return b.String()
}
