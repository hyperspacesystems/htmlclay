package codeset

import (
	"encoding/json"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"

	"golang.org/x/net/html"
)

const (
	maxEmbeddedHTMLDepth   = 4
	unparsedModuleSentinel = "inline-module:unparsed"
)

// inlineScriptSources appends outside module and import-map addresses from an
// inline <script> to w.unpinned without changing HashV2.
func (w *walkerV2) inlineScriptSources(n *html.Node) {
	text := textContent(n)
	if text == "" {
		return
	}
	kind := scriptTypeV2(n)
	var specs []string
	clean := true
	switch {
	case kind == "importmap":
		specs = scanImportMapSources(text)
	case kind == "module":
		specs, clean = scanModuleSpecifiers(text, true)
	case isClassicJSType(kind):
		specs, _ = scanModuleSpecifiers(text, false)
	default:
		return
	}
	for _, spec := range specs {
		if isOutsideModuleSource(spec) && !excusedSource(spec) {
			w.unpinned = append(w.unpinned, spec)
		}
	}
	if kind == "module" && !clean {
		w.unpinned = append(w.unpinned, unparsedModuleSentinel)
	}
}

func scriptTypeV2(n *html.Node) string {
	raw := strings.ToLower(strings.TrimSpace(attr(n, "type")))
	if hasAttr(n, "editmode:resource") && n.Namespace == "" {
		raw = strings.TrimPrefix(raw, "inert/")
	}
	return raw
}

func isClassicJSType(kind string) bool {
	if kind == "" {
		return true
	}
	switch mediaType(kind) {
	case "text/javascript", "application/javascript", "text/ecmascript", "application/ecmascript",
		"application/x-javascript", "application/x-ecmascript", "text/javascript1.0", "text/javascript1.1",
		"text/javascript1.2", "text/javascript1.3", "text/javascript1.4", "text/javascript1.5",
		"text/jscript", "text/livescript", "javascript":
		return true
	}
	return false
}

// isOutsideModuleSource reports whether a module or import-map specifier names
// an absolute or scheme-relative URL rather than a relative path or bare name.
func isOutsideModuleSource(spec string) bool {
	s := strings.TrimSpace(spec)
	if strings.HasPrefix(s, "//") {
		return true
	}
	if strings.HasPrefix(s, "/") || strings.HasPrefix(s, "./") || strings.HasPrefix(s, "../") || s == "." || s == ".." {
		return false
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		switch {
		case c == ':':
			return i > 0
		case (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z'):
		case i > 0 && ((c >= '0' && c <= '9') || c == '+' || c == '-' || c == '.'):
		default:
			return false
		}
	}
	return false
}

// embeddedHTMLSources parses an embedded HTML string (srcdoc or a page tool's
// html / fallbackHtml) up to depth 4 and appends its unpinned script sources.
func (w *walkerV2) embeddedHTMLSources(fragment string) {
	if w.depth >= maxEmbeddedHTMLDepth || fragment == "" {
		return
	}
	doc, err := html.Parse(strings.NewReader(fragment))
	if err != nil {
		return
	}
	sub := &walkerV2{depth: w.depth + 1}
	sub.walkUnpinnedOnly(doc)
	w.unpinned = append(w.unpinned, sub.unpinned...)
}

func (w *walkerV2) walkUnpinnedOnly(n *html.Node) {
	if n.Type == html.ElementNode {
		tag := tagName(n)
		if isSignatureMeta(n, tag) {
			return
		}
		if tag == "noscript" && n.Namespace == "" {
			return
		}
		if tag == "script" {
			text := textContent(n)
			if slices.Contains(list.DataScriptTypes, mediaType(attr(n, "type"))) {
				w.toolHTMLSourcesOnly(text)
			} else {
				w.scriptSources(n)
			}
		}
		for _, a := range n.Attr {
			if attrName(a) == "srcdoc" {
				w.embeddedHTMLSources(a.Val)
			}
		}
	}
	for c := n.FirstChild; c != nil; c = c.NextSibling {
		w.walkUnpinnedOnly(c)
	}
}

func (w *walkerV2) toolHTMLSourcesOnly(text string) {
	if w.depth >= maxEmbeddedHTMLDepth {
		return
	}
	if !strings.Contains(text, "artifact") && !strings.Contains(text, `\u`) {
		return
	}
	var v any
	d := json.NewDecoder(strings.NewReader(text))
	d.UseNumber()
	if surrogateEscape.MatchString(text) || d.Decode(&v) != nil || d.More() {
		return
	}
	var visit func(any)
	visit = func(x any) {
		switch t := x.(type) {
		case map[string]any:
			if art, ok := t["artifact"].(map[string]any); ok {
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

// scanImportMapSources extracts string target values from the top-level
// "imports" object and "scopes" nested objects of an importmap JSON body in
// document order.
func scanImportMapSources(text string) []string {
	dec := json.NewDecoder(strings.NewReader(text))
	tok, err := dec.Token()
	if err != nil || tok != json.Delim('{') {
		return nil
	}
	var out []string
	for dec.More() {
		keyTok, err := dec.Token()
		if err != nil {
			return out
		}
		key, ok := keyTok.(string)
		if !ok {
			return out
		}
		switch key {
		case "imports":
			out = append(out, readStringMapValues(dec)...)
		case "scopes":
			t, err := dec.Token()
			if err != nil {
				return out
			}
			if t != json.Delim('{') {
				skipJSONRest(dec, t)
				continue
			}
			for dec.More() {
				if _, err := dec.Token(); err != nil {
					return out
				}
				out = append(out, readStringMapValues(dec)...)
			}
			_, _ = dec.Token()
		default:
			t, err := dec.Token()
			if err != nil {
				return out
			}
			skipJSONRest(dec, t)
		}
	}
	return out
}

func readStringMapValues(dec *json.Decoder) []string {
	t, err := dec.Token()
	if err != nil {
		return nil
	}
	if t != json.Delim('{') {
		skipJSONRest(dec, t)
		return nil
	}
	var out []string
	for dec.More() {
		if _, err := dec.Token(); err != nil {
			return out
		}
		valTok, err := dec.Token()
		if err != nil {
			return out
		}
		if s, ok := valTok.(string); ok {
			out = append(out, s)
		} else {
			skipJSONRest(dec, valTok)
		}
	}
	_, _ = dec.Token()
	return out
}

func skipJSONRest(dec *json.Decoder, first json.Token) {
	delim, ok := first.(json.Delim)
	if !ok || (delim != '{' && delim != '[') {
		return
	}
	depth := 1
	for depth > 0 {
		t, err := dec.Token()
		if err != nil {
			return
		}
		if d, ok := t.(json.Delim); ok {
			switch d {
			case '{', '[':
				depth++
			case '}', ']':
				depth--
			}
		}
	}
}

type jsTokKind uint8

const (
	jsIdent jsTokKind = iota + 1
	jsString
	jsTemplateNoSub
	jsRegex
	jsPunct
)

type jsTok struct {
	kind      jsTokKind
	val       string
	stmtClose bool // true on ')' closing an if/while/for/with header
}

// scanModuleSpecifiers extracts literal module specifiers from JavaScript:
// dynamic import("...") / import(`...`) in all scripts, plus static
// import ... from "...", import "...", and export ... from "..." in modules.
// clean is false when the lexer could not finish cleanly (unterminated string,
// template, regex, or block comment), so module callers fail closed.
func scanModuleSpecifiers(code string, module bool) ([]string, bool) {
	toks, clean := tokenizeJS(code)
	var out []string
	for i := 0; i < len(toks); i++ {
		tok := toks[i]
		if tok.kind != jsIdent {
			continue
		}
		if i > 0 && toks[i-1].kind == jsPunct && (toks[i-1].val == "." || toks[i-1].val == "?.") {
			continue
		}
		switch tok.val {
		case "import":
			if i+2 < len(toks) && toks[i+1].kind == jsPunct && toks[i+1].val == "(" {
				arg := toks[i+2]
				if arg.kind == jsString || arg.kind == jsTemplateNoSub {
					if i+3 < len(toks) && toks[i+3].kind == jsPunct && (toks[i+3].val == ")" || toks[i+3].val == ",") {
						out = append(out, arg.val)
					}
				}
				continue
			}
			if !module || i+1 >= len(toks) {
				continue
			}
			if toks[i+1].kind == jsString {
				out = append(out, toks[i+1].val)
				i++
				continue
			}
			if spec, end, ok := matchFromClause(toks, i+1, true); ok {
				out = append(out, spec)
				i = end
			}
		case "export":
			if !module || i+1 >= len(toks) {
				continue
			}
			if spec, end, ok := matchFromClause(toks, i+1, false); ok {
				out = append(out, spec)
				i = end
			}
		}
	}
	return out, clean
}

func matchFromClause(toks []jsTok, start int, allowDefault bool) (string, int, bool) {
	j := start
	if !allowDefault {
		if j >= len(toks) {
			return "", 0, false
		}
		if toks[j].kind == jsIdent && toks[j].val == "type" && j+1 < len(toks) {
			j++
		}
		if toks[j].kind != jsPunct || (toks[j].val != "*" && toks[j].val != "{") {
			return "", 0, false
		}
	}
	depth := 0
	for j < len(toks) {
		t := toks[j]
		if depth == 0 && t.kind == jsIdent && t.val == "from" {
			if j+1 < len(toks) && toks[j+1].kind == jsString {
				return toks[j+1].val, j + 1, true
			}
			j++
			continue
		}
		if t.kind == jsPunct {
			switch t.val {
			case "{":
				depth++
			case "}":
				if depth == 0 {
					return "", 0, false
				}
				depth--
			case ";", "(", ")":
				if depth == 0 {
					return "", 0, false
				}
			}
		}
		j++
	}
	return "", 0, false
}

func isStmtHeaderParen(toks []jsTok) bool {
	if len(toks) == 0 {
		return false
	}
	idx := len(toks) - 1
	if toks[idx].kind == jsIdent && toks[idx].val == "await" && idx > 0 && toks[idx-1].kind == jsIdent && toks[idx-1].val == "for" {
		idx--
	}
	if toks[idx].kind != jsIdent {
		return false
	}
	switch toks[idx].val {
	case "if", "while", "for", "with":
	default:
		return false
	}
	if idx > 0 && toks[idx-1].kind == jsPunct && (toks[idx-1].val == "." || toks[idx-1].val == "?.") {
		return false
	}
	return true
}

func tokenizeJS(src string) ([]jsTok, bool) {
	var toks []jsTok
	var braceStack []bool // true when '}' resumes a template literal
	var parenStack []bool // true when ')' closes an if/while/for/with header
	clean := true
	n := len(src)
	i := 0

	canStartRegex := func() bool {
		if len(toks) == 0 {
			return true
		}
		prev := toks[len(toks)-1]
		if prev.kind == jsPunct {
			if prev.val == ")" {
				return prev.stmtClose
			}
			return prev.val != "]" && prev.val != "++" && prev.val != "--"
		}
		if prev.kind == jsIdent {
			switch prev.val {
			case "return", "throw", "case", "typeof", "void", "delete", "in", "instanceof", "of", "await", "yield", "new", "else", "do":
				return true
			}
		}
		return false
	}

	for i < n {
		c := src[i]
		if c == ' ' || c == '\t' || c == '\n' || c == '\r' || c == '\f' || c == '\v' {
			i++
			continue
		}
		if c == '/' && i+1 < n && src[i+1] == '/' {
			i += 2
			for i < n && src[i] != '\n' && src[i] != '\r' {
				i++
			}
			continue
		}
		if c == '/' && i+1 < n && src[i+1] == '*' {
			i += 2
			closed := false
			for i+1 < n {
				if src[i] == '*' && src[i+1] == '/' {
					i += 2
					closed = true
					break
				}
				i++
			}
			if !closed {
				clean = false
				break
			}
			continue
		}
		if c == '<' && i+3 < n && src[i+1] == '!' && src[i+2] == '-' && src[i+3] == '-' {
			i += 4
			for i < n && src[i] != '\n' && src[i] != '\r' {
				i++
			}
			continue
		}
		if c == '\'' || c == '"' {
			val, next, closed := readJSString(src, i, c)
			if !closed {
				clean = false
			}
			toks = append(toks, jsTok{kind: jsString, val: val})
			i = next
			continue
		}
		if c == '`' {
			val, hasSub, next, closed := readJSTemplatePart(src, i+1)
			if !closed {
				clean = false
			}
			if hasSub {
				toks = append(toks, jsTok{kind: jsPunct, val: "${"})
				braceStack = append(braceStack, true)
			} else {
				toks = append(toks, jsTok{kind: jsTemplateNoSub, val: val})
			}
			i = next
			continue
		}
		if c == '}' && len(braceStack) > 0 && braceStack[len(braceStack)-1] {
			braceStack = braceStack[:len(braceStack)-1]
			_, hasSub, next, closed := readJSTemplatePart(src, i+1)
			if !closed {
				clean = false
			}
			if hasSub {
				toks = append(toks, jsTok{kind: jsPunct, val: "${"})
				braceStack = append(braceStack, true)
			} else {
				toks = append(toks, jsTok{kind: jsPunct, val: "`"})
			}
			i = next
			continue
		}
		if c == '{' {
			braceStack = append(braceStack, false)
			toks = append(toks, jsTok{kind: jsPunct, val: "{"})
			i++
			continue
		}
		if c == '}' {
			if len(braceStack) > 0 {
				braceStack = braceStack[:len(braceStack)-1]
			}
			toks = append(toks, jsTok{kind: jsPunct, val: "}"})
			i++
			continue
		}
		if c == '(' {
			parenStack = append(parenStack, isStmtHeaderParen(toks))
			toks = append(toks, jsTok{kind: jsPunct, val: "("})
			i++
			continue
		}
		if c == ')' {
			stmtClose := false
			if len(parenStack) > 0 {
				stmtClose = parenStack[len(parenStack)-1]
				parenStack = parenStack[:len(parenStack)-1]
			}
			toks = append(toks, jsTok{kind: jsPunct, val: ")", stmtClose: stmtClose})
			i++
			continue
		}
		if c == '/' && canStartRegex() {
			next, closed := skipJSRegex(src, i+1)
			if !closed {
				clean = false
			}
			i = next
			toks = append(toks, jsTok{kind: jsRegex})
			continue
		}
		if isJSIdentStart(c) || (c == '\\' && i+1 < n && src[i+1] == 'u') {
			start := i
			i++
			for i < n && isJSIdentPart(src[i]) {
				i++
			}
			toks = append(toks, jsTok{kind: jsIdent, val: src[start:i]})
			continue
		}
		if c == '?' && i+1 < n && src[i+1] == '.' && (i+2 >= n || src[i+2] < '0' || src[i+2] > '9') {
			toks = append(toks, jsTok{kind: jsPunct, val: "?."})
			i += 2
			continue
		}
		if (c == '+' && i+1 < n && src[i+1] == '+') || (c == '-' && i+1 < n && src[i+1] == '-') {
			toks = append(toks, jsTok{kind: jsPunct, val: src[i : i+2]})
			i += 2
			continue
		}
		toks = append(toks, jsTok{kind: jsPunct, val: src[i : i+1]})
		i++
	}
	for _, inTpl := range braceStack {
		if inTpl {
			clean = false
			break
		}
	}
	return toks, clean
}

func isJSIdentStart(c byte) bool {
	return (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || c == '_' || c == '$' || c >= 0x80
}

func isJSIdentPart(c byte) bool {
	return isJSIdentStart(c) || (c >= '0' && c <= '9')
}

func skipJSRegex(src string, i int) (int, bool) {
	n := len(src)
	inClass := false
	for i < n {
		c := src[i]
		if c == '\\' {
			if i+1 >= n || src[i+1] == '\n' || src[i+1] == '\r' {
				return i + 1, false
			}
			i += 2
			continue
		}
		if c == '\n' || c == '\r' {
			return i, false
		}
		if c == '[' {
			inClass = true
		} else if c == ']' {
			inClass = false
		} else if c == '/' && !inClass {
			i++
			for i < n && isJSIdentPart(src[i]) {
				i++
			}
			return i, true
		}
		i++
	}
	return n, false
}

func readJSString(src string, start int, quote byte) (string, int, bool) {
	var b strings.Builder
	n := len(src)
	i := start + 1
	for i < n {
		c := src[i]
		if c == quote {
			return b.String(), i + 1, true
		}
		if c == '\n' || c == '\r' {
			return b.String(), i, false
		}
		if c == '\\' {
			if i+1 >= n {
				return b.String(), n, false
			}
			r, hasRune, next := decodeJSEscape(src, i+1)
			if hasRune {
				b.WriteRune(r)
			}
			i = next
			continue
		}
		r, width := utf8.DecodeRuneInString(src[i:])
		b.WriteRune(r)
		i += width
	}
	return b.String(), n, false
}

func readJSTemplatePart(src string, start int) (val string, hasSub bool, next int, closed bool) {
	var b strings.Builder
	n := len(src)
	i := start
	for i < n {
		c := src[i]
		if c == '`' {
			return b.String(), false, i + 1, true
		}
		if c == '$' && i+1 < n && src[i+1] == '{' {
			return b.String(), true, i + 2, true
		}
		if c == '\\' {
			if i+1 >= n {
				return b.String(), false, n, false
			}
			r, hasRune, nx := decodeJSEscape(src, i+1)
			if hasRune {
				b.WriteRune(r)
			}
			i = nx
			continue
		}
		r, width := utf8.DecodeRuneInString(src[i:])
		b.WriteRune(r)
		i += width
	}
	return b.String(), false, n, false
}

func decodeJSEscape(src string, i int) (rune, bool, int) {
	if i >= len(src) {
		return 0, false, i
	}
	c := src[i]
	switch c {
	case '\n':
		return 0, false, i + 1
	case '\r':
		if i+1 < len(src) && src[i+1] == '\n' {
			return 0, false, i + 2
		}
		return 0, false, i + 1
	case 'n':
		return '\n', true, i + 1
	case 'r':
		return '\r', true, i + 1
	case 't':
		return '\t', true, i + 1
	case 'b':
		return '\b', true, i + 1
	case 'f':
		return '\f', true, i + 1
	case 'v':
		return '\v', true, i + 1
	case '0':
		return 0, true, i + 1
	case 'x':
		if i+3 <= len(src) {
			if v, err := strconv.ParseUint(src[i+1:i+3], 16, 32); err == nil {
				return rune(v), true, i + 3
			}
		}
		return 'x', true, i + 1
	case 'u':
		if i+1 < len(src) && src[i+1] == '{' {
			if end := strings.IndexByte(src[i+2:], '}'); end > 0 && end <= 6 {
				if v, err := strconv.ParseUint(src[i+2:i+2+end], 16, 32); err == nil && v <= utf8.MaxRune {
					return rune(v), true, i + 2 + end + 1
				}
			}
		}
		if i+5 <= len(src) {
			if v, err := strconv.ParseUint(src[i+1:i+5], 16, 32); err == nil {
				return rune(v), true, i + 5
			}
		}
		return 'u', true, i + 1
	default:
		r, width := utf8.DecodeRuneInString(src[i:])
		return r, true, i + width
	}
}
