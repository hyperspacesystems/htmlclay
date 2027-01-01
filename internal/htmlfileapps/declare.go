package htmlfileapps

import (
	"bytes"
	"encoding/json"
	"fmt"
	"math"
	"regexp"
	"slices"
	"strings"
	"unicode/utf8"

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
// app window's size and the powers the app may ask for, or, for a headless
// service, the ops it provides.
type Declaration struct {
	Window WindowSpec `json:"window"`
	Can    []string   `json:"can"`
	// Provides is a windowless service's declaration: what it offers and how
	// long its ops may take.
	Provides *ServiceSpec `json:"provides,omitempty"`
	// Ignored are names in can that are not powers, for the log.
	Ignored []string `json:"-"`
}

// ServiceSpec is what a windowless service declares it provides.
type ServiceSpec struct {
	Name        string            `json:"name"`
	Summary     string            `json:"summary,omitempty"`
	Ops         map[string]OpSpec `json:"ops"`
	KeepRunning bool              `json:"keepRunning,omitempty"`
	IdleMs      int               `json:"idleMs,omitempty"`
}

// OpSpec is one op a service provides, with the shape of its arguments.
type OpSpec struct {
	Label     string               `json:"label"`
	Args      map[string]ArgSchema `json:"args,omitempty"`
	TimeoutMs int                  `json:"timeoutMs,omitempty"`
}

// ArgSchema is the shape of one op argument.
type ArgSchema struct {
	Type      string   `json:"type"`
	Required  bool     `json:"required,omitempty"`
	MaxLength int      `json:"maxLength,omitempty"`
	Min       *float64 `json:"min,omitempty"`
	Max       *float64 `json:"max,omitempty"`
	MaxItems  int      `json:"maxItems,omitempty"`
	Enum      []string `json:"enum,omitempty"`
}

// WindowSpec is the app window's size in points, or "none" for a headless
// service. A number outside 200 to 4000 counts as unset.
type WindowSpec struct {
	None      bool  `json:"-"`
	Width     int   `json:"width,omitempty"`
	Height    int   `json:"height,omitempty"`
	MinWidth  int   `json:"minWidth,omitempty"`
	MinHeight int   `json:"minHeight,omitempty"`
	Resizable *bool `json:"resizable,omitempty"`
}

// windowPlain is WindowSpec without its none spelling, for JSON.
type windowPlain struct {
	Width     int   `json:"width,omitempty"`
	Height    int   `json:"height,omitempty"`
	MinWidth  int   `json:"minWidth,omitempty"`
	MinHeight int   `json:"minHeight,omitempty"`
	Resizable *bool `json:"resizable,omitempty"`
}

// UnmarshalJSON reads either an object of sizes or the string "none".
func (w *WindowSpec) UnmarshalJSON(data []byte) error {
	if raw := bytes.TrimSpace(data); len(raw) > 0 && raw[0] == '"' {
		var word string
		if err := json.Unmarshal(raw, &word); err != nil {
			return err
		}
		if word != "none" {
			return fmt.Errorf("htmlfileapps: unknown window %q", word)
		}
		*w = WindowSpec{None: true}
		return nil
	}
	var p windowPlain
	if err := json.Unmarshal(data, &p); err != nil {
		return err
	}
	*w = WindowSpec{Width: p.Width, Height: p.Height, MinWidth: p.MinWidth, MinHeight: p.MinHeight, Resizable: p.Resizable}
	return nil
}

// MarshalJSON writes "none" for a headless service, and the sizes otherwise.
func (w WindowSpec) MarshalJSON() ([]byte, error) {
	if w.None {
		return []byte(`"none"`), nil
	}
	return json.Marshal(windowPlain{Width: w.Width, Height: w.Height, MinWidth: w.MinWidth, MinHeight: w.MinHeight, Resizable: w.Resizable})
}

// ParseDeclaration reads the declaration from the saved file, never the DOM.
// ok is false when there is none, there are two or more (both are ignored), or
// its JSON is not one object of at most 16 KiB. The tree is parsed the way a
// browser parses it, so a tag inside <template>, <noscript> or a foreign
// namespace is not a declaration, and the whole file is read, up to Hyperclay Desktop's
// save limit, so a large data block ahead of the tag never hides it.
func ParseDeclaration(doc []byte) (d Declaration, ok bool) {
	if codeset.IsUTF16(doc) {
		return Declaration{}, false
	}
	if len(doc) > declarationScan {
		doc = doc[:declarationScan]
	}
	root, err := html.Parse(bytes.NewReader(doc))
	if err != nil {
		return Declaration{}, false
	}
	var found [][]byte
	walkAppElements(root, func(n *html.Node) bool {
		if n.Data != "script" || !attrEqualFold(n, "type", declarationType) {
			return true
		}
		found = append(found, []byte(textContent(n)))
		return false
	})
	if len(found) != 1 {
		return Declaration{}, false
	}
	return decodeDeclaration(found[0])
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
			if d.Window.None && slices.Contains(serviceWindowOnlyPowers, name) {
				if !slices.Contains(d.Ignored, name) {
					d.Ignored = append(d.Ignored, name)
				}
				continue
			}
			if !slices.Contains(d.Can, name) {
				d.Can = append(d.Can, name)
			}
		case name == "ai" || name == "app":
		case !d.Window.None && validServicePower(name):
			if !slices.Contains(d.Can, name) {
				d.Can = append(d.Can, name)
			}
		case d.Window.None && name == "data":
		default:
			d.Ignored = append(d.Ignored, name)
		}
	}
	if !d.Window.None {
		d.Provides = nil
		return d, true
	}
	if !d.validServiceSpec() {
		return Declaration{}, false
	}
	return d, true
}

// validServicePower reports whether a windowed app's can entry asks for one
// installed background service: "service:<slug>", with a name a service may
// take.
func validServicePower(power string) bool {
	slug, ok := strings.CutPrefix(power, "service:")
	return ok && serviceNameRe.MatchString(slug) && !slices.Contains(reservedServiceNames, slug)
}

// Service declaration limits, checked when an HTML file declares a headless
// service.
const (
	DefaultServiceOpTimeoutMs = 60000
	MaxServiceOpTimeoutMs     = 15 * 60 * 1000
	MinServiceIdleMs          = 5000
	MaxServiceIdleMs          = 60 * 60 * 1000
	MaxServiceOps             = 64
)

var (
	serviceNameRe   = regexp.MustCompile("^[a-z][a-z0-9-]{1,30}[a-z0-9]$")
	serviceOpNameRe = regexp.MustCompile("^[a-zA-Z][a-zA-Z0-9_.-]{0,63}$")
	// reservedServiceNames are the names Hyperclay Desktop itself answers for, so no
	// service may take them.
	reservedServiceNames = []string{"open", "wire", "data", "ai-edit", "live-room", "agent", "app", "ai", "files", "full-access", "clipboard", "notifications", "shortcuts", "menu-bar", "always-on-top", "services", "service"}
	// serviceWindowOnlyPowers are powers that only mean something with a
	// window, refused for a headless service.
	serviceWindowOnlyPowers = []string{"menu-bar", "shortcuts", "always-on-top"}
)

// argTypes are the argument shapes an op may declare.
var argTypes = []string{"string", "number", "integer", "boolean", "array", "object"}

// validServiceSpec checks and cleans a windowless declaration's provides block
// in place. It reports false when no service can be made of it.
func (d *Declaration) validServiceSpec() bool {
	s := d.Provides
	if s == nil || !serviceNameRe.MatchString(s.Name) || slices.Contains(reservedServiceNames, s.Name) {
		return false
	}
	s.Summary = cleanServiceText(s.Summary, 200)
	if len(s.Ops) == 0 || len(s.Ops) > MaxServiceOps {
		return false
	}
	for name, op := range s.Ops {
		if !serviceOpNameRe.MatchString(name) {
			return false
		}
		op.Label = cleanServiceText(op.Label, 120)
		if op.Label == "" {
			op.Label = name
		}
		switch {
		case op.TimeoutMs <= 0:
			op.TimeoutMs = DefaultServiceOpTimeoutMs
		case op.TimeoutMs > MaxServiceOpTimeoutMs:
			op.TimeoutMs = MaxServiceOpTimeoutMs
		}
		for key, arg := range op.Args {
			if key == "" || len(key) > 64 || !slices.Contains(argTypes, arg.Type) || arg.MaxLength < 0 || arg.MaxItems < 0 {
				return false
			}
		}
		s.Ops[name] = op
	}
	switch {
	case s.IdleMs < 0:
		s.IdleMs = 0
	case s.IdleMs > 0 && s.IdleMs < MinServiceIdleMs:
		s.IdleMs = MinServiceIdleMs
	case s.IdleMs > MaxServiceIdleMs:
		s.IdleMs = MaxServiceIdleMs
	}
	return true
}

// cleanServiceText drops hidden characters, collapses whitespace and keeps at
// most max runes.
func cleanServiceText(s string, max int) string {
	clean := strings.Map(func(r rune) rune {
		if HiddenRune(r) {
			return -1
		}
		if r == '\t' || r == '\n' || r == '\r' {
			return ' '
		}
		return r
	}, s)
	clean = strings.Join(strings.Fields(clean), " ")
	if runes := []rune(clean); len(runes) > max {
		clean = strings.TrimSpace(string(runes[:max]))
	}
	return clean
}

// IsService reports whether the declaration is a headless service's.
func (d Declaration) IsService() bool { return d.Window.None && d.Provides != nil }

// ValidateOpArgs checks raw against the op's argument schemas. A missing body
// and null both mean no arguments.
func ValidateOpArgs(op OpSpec, raw json.RawMessage) error {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || string(trimmed) == "null" {
		trimmed = []byte("{}")
	}
	var obj map[string]any
	if err := json.Unmarshal(trimmed, &obj); err != nil {
		return fmt.Errorf("arguments must be an object")
	}
	for key := range obj {
		if _, ok := op.Args[key]; !ok {
			return fmt.Errorf("unknown argument %q", key)
		}
	}
	for key, schema := range op.Args {
		val, ok := obj[key]
		if !ok || val == nil {
			if schema.Required {
				return fmt.Errorf("argument %q is required", key)
			}
			continue
		}
		if err := validateArgValue(key, schema, val); err != nil {
			return err
		}
	}
	return nil
}

func validateArgValue(key string, schema ArgSchema, val any) error {
	bad := func(why string) error { return fmt.Errorf("argument %q %s", key, why) }
	switch schema.Type {
	case "string":
		s, ok := val.(string)
		if !ok {
			return bad("must be a string")
		}
		if schema.MaxLength > 0 && utf8.RuneCountInString(s) > schema.MaxLength {
			return bad("is too long")
		}
		if len(schema.Enum) > 0 && !slices.Contains(schema.Enum, s) {
			return bad("is not one of the allowed values")
		}
	case "boolean":
		if _, ok := val.(bool); !ok {
			return bad("must be true or false")
		}
	case "number", "integer":
		n, ok := val.(float64)
		if !ok || math.IsNaN(n) || math.IsInf(n, 0) {
			return bad("must be a number")
		}
		if schema.Type == "integer" && math.Trunc(n) != n {
			return bad("must be a whole number")
		}
		if schema.Min != nil && n < *schema.Min {
			return bad("is below the minimum")
		}
		if schema.Max != nil && n > *schema.Max {
			return bad("is above the maximum")
		}
	case "array":
		arr, ok := val.([]any)
		if !ok {
			return bad("must be an array")
		}
		if schema.MaxItems > 0 && len(arr) > schema.MaxItems {
			return bad("has too many items")
		}
	case "object":
		if _, ok := val.(map[string]any); !ok {
			return bad("must be an object")
		}
	default:
		return bad("has an unknown type")
	}
	return nil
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
	if w.None {
		return false
	}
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
	for _, p := range d.Can {
		if strings.HasPrefix(p, "service:") {
			out = append(out, p)
		}
	}
	return out
}
