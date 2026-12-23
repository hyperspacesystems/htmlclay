package versions

import (
	"regexp"
	"strings"
	"unicode"
)

// Change is a plain description of what changed between two saved versions of
// an HTML file, worked out from the markup alone. The version panel turns it
// into a sentence, so it is data, not words.
type Change struct {
	First     bool   `json:"first,omitempty"`
	Same      bool   `json:"same,omitempty"`
	Text      bool   `json:"text,omitempty"`
	Other     bool   `json:"other,omitempty"`
	Rows      int    `json:"rows,omitempty"`
	Items     int    `json:"items,omitempty"`
	Images    int    `json:"images,omitempty"`
	Checked   int    `json:"checked,omitempty"`
	Unchecked int    `json:"unchecked,omitempty"`
	Fields    int    `json:"fields,omitempty"`
	Where     string `json:"where,omitempty"`
}

const (
	maxWhere = 60
	// maxDescribe bounds either side of a comparison. A larger pair is not
	// described rather than read again and compared.
	maxDescribe = 1 << 20
)

// spaceClass is Go's unicode.IsSpace plus U+FEFF, as a regular expression
// class, so the attribute patterns agree with isSpace.
const spaceClass = `[\t\n\v\f\r \x{0085}\x{00a0}\x{1680}\x{2000}-\x{200a}\x{2028}\x{2029}\x{202f}\x{205f}\x{3000}\x{feff}]`

var (
	entityRe  = regexp.MustCompile(`(?i)&(#?[a-z0-9]+);`)
	inputType = regexp.MustCompile(`(?i)` + spaceClass + `type` + spaceClass + `*=` + spaceClass + `*["']?([a-z]+)`)
	checkedRe = regexp.MustCompile(`(?i)` + spaceClass + `checked(` + spaceClass + `|=|/?>|$)`)
	valueRe   = regexp.MustCompile(`(?i)` + spaceClass + `value` + spaceClass + `*=` + spaceClass + `*("[^"]*"|'[^']*'|[^` + spaceClass + `>]+)`)
)

var entities = map[string]string{
	"amp":  "&",
	"lt":   "<",
	"gt":   ">",
	"quot": "\"",
	"apos": "'",
	"nbsp": " ",
	"#39":  "'",
}

// labels are the elements that name the text after them, by outline level.
var labels = map[string]int{
	"h1": 1, "h2": 2, "h3": 3, "h4": 4,
	"caption": 5, "legend": 5, "summary": 5,
}

var skipped = map[string]bool{"script": true, "style": true, "template": true, "noscript": true}

func isSpace(r rune) bool { return unicode.IsSpace(r) || r == '\uFEFF' }

// collapse replaces every run of whitespace with one space and trims the ends.
func collapse(text string) string {
	var b strings.Builder
	space := false
	for _, r := range text {
		if isSpace(r) {
			space = true
			continue
		}
		if space && b.Len() > 0 {
			b.WriteByte(' ')
		}
		space = false
		b.WriteRune(r)
	}
	return b.String()
}

func decode(text string) string {
	return entityRe.ReplaceAllStringFunc(text, func(match string) string {
		name := strings.ToLower(match[1 : len(match)-1])
		if value, ok := entities[name]; ok {
			return value
		}
		return match
	})
}

func squash(text string) string { return collapse(decode(text)) }

func indexFrom(s, sub string, from int) int {
	if from > len(s) {
		return -1
	}
	at := strings.Index(s[from:], sub)
	if at == -1 {
		return -1
	}
	return from + at
}

// lowerASCII lowercases only the letters the tag names are made of, so every
// offset in the lowered copy is the offset in the original.
func lowerASCII(s string) string {
	var b []byte
	for i := 0; i < len(s); i++ {
		c := s[i]
		if c < 'A' || c > 'Z' {
			continue
		}
		if b == nil {
			b = []byte(s)
		}
		b[i] = c + 'a' - 'A'
	}
	if b == nil {
		return s
	}
	return string(b)
}

func isNameStart(c byte) bool {
	return (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z')
}

func isNameChar(c byte) bool {
	return isNameStart(c) || (c >= '0' && c <= '9') || c == '-'
}

// textRun is one piece of visible text. label is set when the text is part of
// a heading, and where is the heading before it.
type textRun struct {
	text  string
	where string
	label *labelState
}

type labelState struct {
	name string
	text string
}

type scanResult struct {
	rows   int
	items  int
	images int
	boxes  []bool
	fields []string
	runs   []textRun
}

// scan reads one document in a single forward pass, with every search
// remembered so no character is looked at twice.
func scan(html string) scanResult {
	lower := lowerASCII(html)
	var out scanResult
	where := ""
	var label *labelState
	var text strings.Builder
	flush := func() {
		run := squash(text.String())
		text.Reset()
		if run == "" {
			return
		}
		if label != nil {
			if label.text != "" {
				label.text += " "
			}
			label.text += run
		}
		out.runs = append(out.runs, textRun{text: run, where: where, label: label})
	}
	nextGt, nextLt := -1, -1
	i := 0
	for i < len(html) {
		if nextLt < i {
			nextLt = indexFrom(html, "<", i)
		}
		if nextLt == -1 {
			text.WriteString(html[i:])
			break
		}
		text.WriteString(html[i:nextLt])
		i = nextLt
		if strings.HasPrefix(lower[i:], "<!--") {
			if end := indexFrom(html, "-->", i+4); end == -1 {
				i = len(html)
			} else {
				i = end + 3
			}
			continue
		}
		closing := i+1 < len(html) && html[i+1] == '/'
		j, start := i+1, i+1
		if closing {
			j, start = i+2, i+2
		}
		if j >= len(html) || !isNameStart(html[j]) {
			text.WriteByte('<')
			i++
			continue
		}
		for j < len(html) && isNameChar(html[j]) {
			j++
		}
		name := lower[start:j]
		if nextGt < j {
			if nextGt = indexFrom(html, ">", j); nextGt == -1 {
				nextGt = len(html)
			}
		}
		nextLt = indexFrom(html, "<", i+1)
		if nextGt == len(html) || (nextLt != -1 && nextLt < nextGt) {
			text.WriteByte('<')
			i++
			continue
		}
		tag := html[i : nextGt+1]
		i = nextGt + 1
		flush()
		if closing {
			if label != nil && label.name == name {
				where = cutRunes(label.text, maxWhere)
				label = nil
			}
			continue
		}
		if skipped[name] || name == "textarea" {
			end := indexFrom(lower, "</"+name, i)
			inner := html[i:]
			if end != -1 {
				inner = html[i:end]
			}
			if name == "textarea" {
				out.fields = append(out.fields, inner)
				text.WriteString(inner)
			}
			if end == -1 {
				i = len(html)
				break
			}
			if close := indexFrom(html, ">", end); close == -1 {
				i = len(html)
			} else {
				i = close + 1
			}
			if name == "textarea" {
				flush()
			}
			continue
		}
		switch name {
		case "tr":
			out.rows++
		case "li":
			out.items++
		case "img":
			out.images++
		case "input":
			kind := "text"
			if m := inputType.FindStringSubmatch(tag); m != nil {
				kind = strings.ToLower(m[1])
			}
			if kind == "checkbox" {
				out.boxes = append(out.boxes, checkedRe.MatchString(tag))
			} else if kind != "radio" && kind != "hidden" && kind != "submit" && kind != "button" {
				value := ""
				if m := valueRe.FindStringSubmatch(tag); m != nil {
					value = m[1]
				}
				out.fields = append(out.fields, value)
			}
		}
		if labels[name] > 0 {
			label = &labelState{name: name}
		}
	}
	flush()
	return out
}

func cutRunes(text string, n int) string {
	r := []rune(text)
	if len(r) > n {
		r = r[:n]
	}
	return strings.TrimSpace(string(r))
}

func sameRuns(a, b []textRun) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i].text != b[i].text {
			return false
		}
	}
	return true
}

// placeOf names the heading a text change belongs to. A section added or
// removed whole is named by its own heading, and text that only left is
// described from the version that still had it.
func placeOf(was, now []textRun) string {
	shared := min(len(was), len(now))
	start := 0
	for start < shared && was[start].text == now[start].text {
		start++
	}
	end := 0
	for end < shared-start && was[len(was)-1-end].text == now[len(now)-1-end].text {
		end++
	}
	runs := was
	if len(now)-end > start {
		runs = now
	}
	first := runs[start]
	if len(was)-end > start && len(now)-end > start {
		return first.where
	}
	if first.label != nil {
		return cutRunes(first.label.text, maxWhere)
	}
	inner := 0
	for _, run := range runs[start : len(runs)-end] {
		if run.label != nil {
			inner = labels[run.label.name]
			break
		}
	}
	if inner == 0 {
		return first.where
	}
	for i := start - 1; i >= 0; i-- {
		if label := runs[i].label; label != nil && labels[label.name] < inner {
			return cutRunes(label.text, maxWhere)
		}
	}
	return ""
}

func countOn(states []bool) int {
	n := 0
	for _, on := range states {
		if on {
			n++
		}
	}
	return n
}

// Describe reports what changed from before to after. hasBefore is false when
// there is no earlier version, which makes after the first one. ok is false when
// either side is over maxDescribe, so nothing is described.
func Describe(before []byte, hasBefore bool, after []byte) (Change, bool) {
	if len(after) > maxDescribe || (hasBefore && len(before) > maxDescribe) {
		return Change{}, false
	}
	if !hasBefore {
		return Change{First: true}, true
	}
	b := string(before)
	a := string(after)
	if collapse(b) == collapse(a) {
		return Change{Same: true}, true
	}
	was := scan(b)
	now := scan(a)
	var change Change
	if d := now.rows - was.rows; d != 0 {
		change.Rows = d
	}
	if d := now.items - was.items; d != 0 {
		change.Items = d
	}
	if d := now.images - was.images; d != 0 {
		change.Images = d
	}
	checked, unchecked := 0, 0
	if len(was.boxes) == len(now.boxes) {
		for i := range now.boxes {
			if now.boxes[i] && !was.boxes[i] {
				checked++
			}
			if !now.boxes[i] && was.boxes[i] {
				unchecked++
			}
		}
	} else if d := countOn(now.boxes) - countOn(was.boxes); d > 0 {
		checked = d
	} else {
		unchecked = -d
	}
	if checked != 0 {
		change.Checked = checked
	}
	if unchecked != 0 {
		change.Unchecked = unchecked
	}
	if len(was.fields) == len(now.fields) {
		fields := 0
		for i := range now.fields {
			if now.fields[i] != was.fields[i] {
				fields++
			}
		}
		if fields != 0 {
			change.Fields = fields
		}
	}
	if !sameRuns(was.runs, now.runs) {
		change.Text = true
		change.Where = placeOf(was.runs, now.runs)
	}
	if change == (Change{}) {
		change.Other = true
	}
	return change, true
}
