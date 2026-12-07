package htmlfileapps

import (
	"bytes"
	"encoding/json"
	"slices"
	"strings"

	"golang.org/x/net/html"

	"github.com/panphora/htmlclay/internal/codeset"
)

const (
	declarationType  = "text/x-clay-app"
	declarationScan  = codeset.MaxDocument
	declarationLimit = 16 << 10
	windowMin        = 200
	windowMax        = 4000
)

// gatedPowers are the powers a declaration can list that ask before first use,
// in the order the install question names them. "ai" and "app" are free and
// need no listing.
var gatedPowers = []string{"full-access", "files", "menu-bar", "shortcuts", "clipboard", "notifications", "always-on-top"}

// Declaration is an HTML file's one <script type="text/x-clay-app"> tag: the
// app window's size and the powers the app may ask for.
type Declaration struct {
	Window WindowSpec `json:"window"`
	Can    []string   `json:"can"`
	// Ignored are names in can that are not powers, for the log.
	Ignored []string `json:"-"`
}

// WindowSpec is the app window's size in points. A number outside 200 to 4000
// counts as unset.
type WindowSpec struct {
	Width     int   `json:"width,omitempty"`
	Height    int   `json:"height,omitempty"`
	MinWidth  int   `json:"minWidth,omitempty"`
	MinHeight int   `json:"minHeight,omitempty"`
	Resizable *bool `json:"resizable,omitempty"`
}

// ParseDeclaration reads the declaration from the saved file, never the DOM.
// ok is false when there is none, there are two or more (both are ignored), or
// its JSON is not one object of at most 16 KiB. The whole file is read, up to
// HTML Clay's save limit, so a large data block ahead of the tag never hides
// it, and a tag inside <template> is not a declaration.
func ParseDeclaration(doc []byte) (d Declaration, ok bool) {
	if codeset.IsUTF16(doc) {
		return Declaration{}, false
	}
	if len(doc) > declarationScan {
		doc = doc[:declarationScan]
	}
	z := html.NewTokenizer(bytes.NewReader(doc))
	var found [][]byte
	inTemplate := 0
	for {
		switch z.Next() {
		case html.ErrorToken:
			if len(found) != 1 {
				return Declaration{}, false
			}
			return decodeDeclaration(found[0])
		case html.StartTagToken:
			name, hasAttr := z.TagName()
			switch string(name) {
			case "template":
				inTemplate++
			case "script":
				if inTemplate > 0 || !hasAttr || !declarationTag(z) {
					continue
				}
				var body []byte
				if z.Next() == html.TextToken {
					body = slices.Clone(z.Text())
				}
				found = append(found, body)
			}
		case html.EndTagToken:
			if name, _ := z.TagName(); string(name) == "template" && inTemplate > 0 {
				inTemplate--
			}
		}
	}
}

func declarationTag(z *html.Tokenizer) bool {
	for {
		key, val, more := z.TagAttr()
		if string(key) == "type" && strings.EqualFold(strings.TrimSpace(string(val)), declarationType) {
			return true
		}
		if !more {
			return false
		}
	}
}

func decodeDeclaration(raw []byte) (Declaration, bool) {
	raw = bytes.TrimSpace(raw)
	if len(raw) == 0 || len(raw) > declarationLimit || raw[0] != '{' {
		return Declaration{}, false
	}
	var d Declaration
	if err := json.Unmarshal(raw, &d); err != nil {
		return Declaration{}, false
	}
	d.Window = d.Window.clamped()
	listed := d.Can
	d.Can = nil
	for _, name := range listed {
		switch {
		case slices.Contains(gatedPowers, name):
			if !slices.Contains(d.Can, name) {
				d.Can = append(d.Can, name)
			}
		case name == "ai" || name == "app":
		default:
			d.Ignored = append(d.Ignored, name)
		}
	}
	return d, true
}

func (w WindowSpec) clamped() WindowSpec {
	fit := func(n int) int {
		if n < windowMin || n > windowMax {
			return 0
		}
		return n
	}
	w.Width, w.Height, w.MinWidth, w.MinHeight = fit(w.Width), fit(w.Height), fit(w.MinWidth), fit(w.MinHeight)
	return w
}

// Set reports whether the declaration sets anything about the window.
func (w WindowSpec) Set() bool {
	return w.Width > 0 || w.Height > 0 || w.MinWidth > 0 || w.MinHeight > 0 || w.Resizable != nil
}

// Lists reports whether the declaration lists power.
func (d Declaration) Lists(power string) bool { return slices.Contains(d.Can, power) }

// Powers is the gated powers the declaration lists, in the order the install
// question names them.
func (d Declaration) Powers() []string {
	var out []string
	for _, p := range gatedPowers {
		if d.Lists(p) {
			out = append(out, p)
		}
	}
	return out
}
