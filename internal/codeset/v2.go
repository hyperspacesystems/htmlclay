package codeset

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net/url"
	"path"
	"regexp"
	"slices"
	"strings"

	"golang.org/x/net/html"
)

// Version2 names the second definition: the distinct code parts in sorted
// order, as the code list counts them. Moving or repeating a part leaves the
// hash alone, so reordering cards or adding a row with the same handler is a
// data edit.
const Version2 = "clay-codeset-v2"

// execCall finds elem.exec.<name>() in code, also written elem.exec?.<name>(),
// elem.exec['<name>']() or with spaces around the dots. ClayJS runs the value
// of the attribute <name> on the nearest element that has it
// (src/dom/dom-helpers.js), so an attribute a page calls this way is code. A
// name built at run time is not found; A1's console warning covers it.
var execCall = regexp.MustCompile(`\.\s*exec\s*(?:\?\.|\.)\s*([A-Za-z_$][A-Za-z0-9_$]*)|\.\s*exec\s*(?:\?\.)?\s*\[\s*(?:'([^'\\]+)'|"([^"\\]+)"|` + "`([^`\\\\$]+)`" + `)\s*\]`)

type attrRef struct {
	tag, name, value string
	counted          bool
}

type walkerV2 struct {
	sap        sapScope
	depth      int
	parts      map[string]bool
	keepFields bool
	fields     [][]string
	unpinned   []string
	codeText   []string
	rest       []attrRef
}

// sapScope says where SapJS compiles its directive attributes.
type sapScope struct {
	// page: the page uses SapJS, so a template's contents can be cloned into a
	// root (add-from) and compiled there.
	page bool
	// everywhere: a script calls Sap.mount, which mounts any element, root or
	// not.
	everywhere bool
}

// ofV2 hashes the parsed document with the version 2 definition.
func ofV2(doc *html.Node) (hash string, parts int, unpinned []string) {
	w := &walkerV2{parts: map[string]bool{}}
	w.sap = findSap(doc)
	w.walk(doc, sapState{in: w.sap.everywhere})
	w.execAttrs()
	keys := make([]string, 0, len(w.parts))
	for k := range w.parts {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	h := sha256.New()
	h.Write(field(Version2))
	for _, k := range keys {
		h.Write(field(k))
	}
	return hex.EncodeToString(h.Sum(nil)), len(keys), w.unpinned
}

func (w *walkerV2) add(fields ...string) {
	var b bytes.Buffer
	for _, f := range fields {
		b.Write(field(f))
	}
	key := b.String()
	if w.keepFields && !w.parts[key] {
		w.fields = append(w.fields, slices.Clone(fields))
	}
	w.parts[key] = true
}

// sapState is where the walk is: inside a place SapJS compiles; whether the
// nearest root carries the grid plugin, whose tables SapJS leaves alone; and
// whether the walk is inside a part SapJS leaves alone, where a template stays
// left alone too.
type sapState struct {
	in, grid, opaque bool
}

// findSap reports whether the page uses SapJS at all, and whether a script
// mounts elements by hand.
func findSap(doc *html.Node) sapScope {
	var s sapScope
	var visit func(*html.Node)
	visit = func(n *html.Node) {
		if n.Type == html.ElementNode {
			if hasAttr(n, list.SapRoot) {
				s.page = true
			}
			if tagName(n) == "script" && strings.Contains(textContent(n), "Sap.mount") {
				s.page, s.everywhere = true, true
			}
		}
		for c := n.FirstChild; c != nil; c = c.NextSibling {
			visit(c)
		}
	}
	visit(doc)
	return s
}

func (w *walkerV2) walk(n *html.Node, st sapState) {
	if n.Type == html.ElementNode {
		tag := tagName(n)
		if isSignatureMeta(n, tag) || isArtifactLine(n, tag) || isKeptTag(n, tag) {
			return
		}
		if n.Namespace == "" {
			switch {
			case hasAttr(n, "sap-ignore"), tag == "table" && hasAttr(n, "grid") && st.grid && !hasAttr(n, list.SapRoot):
				st.in, st.opaque = false, true
			case tag == "template" && w.sap.page && !st.opaque:
				st.in = true
			}
		}
		if hasAttr(n, list.SapRoot) {
			st = sapState{in: true, grid: slices.Contains(strings.Fields(attr(n, "plugins")), "grid")}
		}
		w.element(n, tag, st.in)
		if tag == "noscript" && n.Namespace == "" {
			return
		}
	}
	for c := n.FirstChild; c != nil; c = c.NextSibling {
		w.walk(c, st)
	}
}

func (w *walkerV2) element(n *html.Node, tag string, inSap bool) {
	attrs := editModeAttrs(n, tag)
	switch {
	case tag == "script":
		text := textContent(n)
		if slices.Contains(list.DataScriptTypes, mediaType(attr(n, "type"))) {
			w.tools(text)
		} else {
			w.add(append([]string{"script", text}, attrs...)...)
			w.codeText = append(w.codeText, text)
			w.scriptSources(n)
		}
	case slices.Contains(list.ActiveTags, tag), tag == "meta" && hasAttr(n, "http-equiv"),
		(tag == "animate" || tag == "set") && strings.Contains(strings.ToLower(attr(n, "attributename")), "href"):
		w.add(append([]string{"tag", tag}, attrs...)...)
	}
	for i := 0; i < len(attrs); i += 2 {
		name, value := attrs[i], attrs[i+1]
		if list.codeAttr(name, inSap) || IsScriptURL(value) {
			w.add("attr", tag, name, value)
			w.codeText = append(w.codeText, value)
		} else {
			w.rest = append(w.rest, attrRef{tag: tag, name: name, value: value})
		}
		if name == "srcdoc" {
			w.embeddedHTMLSources(value)
		}
	}
}

// editModeAttrs is sortedAttrs with ClayJS's edit-mode save rewrites undone, so
// the first save of an app written in its active form changes no hash. On an
// element with editmode:onclick, a save moves onclick to inert-onclick
// (src/core/admin-onclick.js); on a style, link or script with
// editmode:resource, a save prefixes the type with inert/ and an active script
// written as type="javascript" comes back as text/javascript
// (src/core/admin-resources.js). Both forms run the same code in edit mode.
func editModeAttrs(n *html.Node, tag string) []string {
	attrs := sortedAttrs(n)
	onclick := hasAttr(n, "editmode:onclick")
	resource := hasAttr(n, "editmode:resource") && n.Namespace == "" && (tag == "script" || tag == "link" || tag == "style")
	if !onclick && !resource {
		return attrs
	}
	type kv struct{ k, v string }
	var list []kv
	for i := 0; i < len(attrs); i += 2 {
		k, v := attrs[i], attrs[i+1]
		switch {
		case onclick && k == "inert-onclick":
			k = "onclick"
		case resource && k == "type":
			v = strings.TrimPrefix(v, "inert/")
			if tag == "script" && (v == "javascript" || v == "text/javascript") {
				v = ""
			}
			if v == "" {
				continue
			}
		}
		list = append(list, kv{k, v})
	}
	slices.SortStableFunc(list, func(a, b kv) int { return strings.Compare(a.k, b.k) })
	out := make([]string, 0, 2*len(list))
	for _, e := range list {
		out = append(out, e.k, e.v)
	}
	return out
}

// execAttrs counts every attribute the page's code calls through exec, and
// keeps going while a counted attribute's own code names another. Each name is
// followed once and each attribute counted once, so a long chain of exec calls
// takes time in proportion to the file, not its square.
func (w *walkerV2) execAttrs() {
	byName := map[string][]int{}
	for i, a := range w.rest {
		byName[a.name] = append(byName[a.name], i)
	}
	seen := map[string]bool{}
	var queue []string
	scan := func(text string) {
		for _, m := range execCall.FindAllStringSubmatch(text, -1) {
			name := strings.ToLower(m[1] + m[2] + m[3] + m[4])
			if !seen[name] {
				seen[name] = true
				queue = append(queue, name)
			}
		}
	}
	for _, text := range w.codeText {
		scan(text)
	}
	for len(queue) > 0 {
		name := queue[0]
		queue = queue[1:]
		for _, i := range byName[name] {
			a := w.rest[i]
			w.add("attr", a.tag, a.name, a.value)
			scan(a.value)
		}
	}
}

// surrogateEscape finds a \uD800 to \uDFFF escape. Go reads every lone
// surrogate as U+FFFD, so two keys a browser keeps apart become one and the
// later one hides the earlier tool; such JSON is counted whole.
var surrogateEscape = regexp.MustCompile(`\\u[dD][89a-fA-F][0-9a-fA-F]{2}`)

// tools counts the code of every page tool a JSON data script carries: each
// object holding an "artifact" object, whose code keys are strings ClayJS runs
// (src/page/rich/tool-runtime.js). The rest of the JSON is data. JSON Go cannot
// read but a browser might (a number out of range, deep nesting, a page
// store's trailing commas or comments) is counted whole, as a script is.
func (w *walkerV2) tools(text string) {
	if !strings.Contains(text, "artifact") && !strings.Contains(text, `\u`) {
		return
	}
	var v any
	d := json.NewDecoder(strings.NewReader(text))
	d.UseNumber()
	if surrogateEscape.MatchString(text) || d.Decode(&v) != nil || d.More() {
		w.add("data-script", text)
		w.codeText = append(w.codeText, text)
		return
	}
	var visit func(any)
	visit = func(x any) {
		switch t := x.(type) {
		case map[string]any:
			if art, ok := t["artifact"].(map[string]any); ok {
				fields := []string{"tool"}
				for _, k := range list.ToolArtifactKeys {
					s, _ := art[k].(string)
					fields = append(fields, k, s)
					w.codeText = append(w.codeText, s)
				}
				w.add(fields...)
				for _, k := range []string{"html", "fallbackHtml"} {
					if s, ok := art[k].(string); ok && s != "" {
						w.embeddedHTMLSources(s)
					}
				}
			}
			for _, c := range t {
				visit(c)
			}
		case []any:
			for _, c := range t {
				visit(c)
			}
		}
	}
	visit(v)
}

// scriptSources lists the script's sources that load code version 2 cannot
// cover: no integrity a browser checks, and not a ClayJS release path.
func (w *walkerV2) scriptSources(n *html.Node) {
	var sources []string
	for _, name := range []string{"src", "href", "xlink:href"} {
		if src, ok := attrValue(n, name); ok {
			sources = append(sources, src)
		}
	}
	if n.Namespace == "" {
		for _, token := range sriTokens(attr(n, "integrity")) {
			if sriToken.MatchString(token) {
				return
			}
		}
	}
	for _, src := range sources {
		if !excusedSource(src) {
			w.unpinned = append(w.unpinned, src)
		}
	}
	if len(sources) == 0 {
		w.inlineScriptSources(n)
	}
}

// excusedSource reports whether src is a ClayJS release path, read the way a
// browser reads it: scheme and host in any case, and the path with its "." and
// ".." segments resolved, so https://clayjs.com/v1/../evil.js is
// https://clayjs.com/evil.js and is not excused. A path with a backslash, which
// a browser reads as a slash, is never excused.
func excusedSource(src string) bool {
	u, err := url.Parse(strings.TrimSpace(src))
	lower := strings.ToLower(src)
	if err != nil || u.User != nil || strings.Contains(u.Path, `\`) || strings.Contains(lower, "%2f") || strings.Contains(lower, "%5c") {
		return false
	}
	return list.excused.MatchString(strings.ToLower(u.Scheme+"://"+u.Host) + path.Clean("/"+u.Path))
}
