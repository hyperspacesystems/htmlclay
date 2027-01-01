package htmlfileapps

import (
	"encoding/json"
	"reflect"
	"strings"
	"testing"

	"github.com/panphora/htmlclay/internal/codeset"
)

// A declaration is one <script type="text/x-clay-app"> object, at most 16 KiB,
// anywhere in the file, outside <template>. It names the window size and the
// powers the install question may list. Bugs for the planted checks: dropping
// the inTemplate guard, so a declaration hidden in a template counts; cutting
// the file before the tag, so an app with a large data block loses its powers.
func TestParseDeclaration(t *testing.T) {
	valid := `<script type="text/x-clay-app">{"window":{"width":420,"height":560,"minWidth":320,"minHeight":400,"resizable":false},"can":["notifications","full-access","ai","bogus","notifications"]}</script>`
	big := `<script type="text/x-clay-app">{"name":"` + strings.Repeat("a", declarationLimit) + `"}</script>`
	cases := []struct {
		name        string
		doc         string
		wantOK      bool
		wantPowers  []string
		wantWindow  WindowSpec
		wantIgnored []string
	}{
		{name: "none", doc: "<html><body>hi</body></html>"},
		{name: "valid", doc: valid, wantOK: true,
			wantPowers:  []string{"full-access", "notifications"},
			wantWindow:  WindowSpec{Width: 420, Height: 560, MinWidth: 320, MinHeight: 400, Resizable: boolPtr(false)},
			wantIgnored: []string{"bogus"}},
		{name: "in template", doc: "<template>" + valid + "</template>"},
		{name: "doubled", doc: valid + valid},
		{name: "upper type", doc: `<script type=" TEXT/X-Clay-App ">{"can":["files"]}</script>`, wantOK: true, wantPowers: []string{"files"}},
		{name: "array body", doc: `<script type="text/x-clay-app">[]</script>`},
		{name: "too big", doc: big},
		{name: "utf-16 byte order mark", doc: "\xff\xfe" + `<script type="text/x-clay-app">{"can":["full-access"]}</script>`, wantOK: false},
		{name: "after 512k", doc: strings.Repeat("<p>x</p>", 512<<10/8) + `<script type="text/x-clay-app">{"can":["files"]}</script>`, wantOK: true, wantPowers: []string{"files"}},
		{name: "window clamped", doc: `<script type="text/x-clay-app">{"window":{"width":100,"height":5000}}</script>`, wantOK: true},
		{name: "other type", doc: `<script type="application/json">{"can":["files"]}</script>`},
		{name: "a service power", doc: `<script type="text/x-clay-app">{"can":["service:local-search","service:local-search","service:Bad Name","service:open","service:Local-Search","files"]}</script>`, wantOK: true,
			wantPowers:  []string{"files", "service:local-search"},
			wantIgnored: []string{"service:Bad Name", "service:open", "service:Local-Search"}},
		{name: "a service power with no name", doc: `<script type="text/x-clay-app">{"can":["service:"]}</script>`, wantOK: true,
			wantIgnored: []string{"service:"}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			d, ok := ParseDeclaration([]byte(c.doc))
			if ok != c.wantOK {
				t.Fatalf("ok = %v, want %v", ok, c.wantOK)
			}
			if !ok {
				return
			}
			if !reflect.DeepEqual(d.Powers(), c.wantPowers) {
				t.Fatalf("Powers = %v, want %v", d.Powers(), c.wantPowers)
			}
			if !reflect.DeepEqual(d.Window, c.wantWindow) {
				t.Fatalf("Window = %+v, want %+v", d.Window, c.wantWindow)
			}
			if !reflect.DeepEqual(d.Ignored, c.wantIgnored) {
				t.Fatalf("Ignored = %v, want %v", d.Ignored, c.wantIgnored)
			}
		})
	}
}

func boolPtr(b bool) *bool { return &b }

// A windowless declaration is a service: "window": "none" with a provides
// block. Its window-only powers are dropped into the log, its gated powers stay
// as they are, ai, app and data need no listing, and the declaration's timeouts
// and idle window are clamped. Bugs that fail it: rejecting "window": "none",
// or letting a headless service keep menu-bar, shortcuts or always-on-top.
func TestParseDeclarationService(t *testing.T) {
	doc := `<script type="text/x-clay-app">{"window":"none","can":["files","full-access","clipboard","menu-bar","shortcuts","always-on-top","ai","app","data","bogus"],"provides":{"name":"local-search","summary":"  Find   things  ","keepRunning":true,"idleMs":10,"ops":{"search":{"label":"","args":{"q":{"type":"string","required":true,"maxLength":100}},"timeoutMs":90000000},"ping":{"label":"Ping","timeoutMs":0}}}} </script>`
	d, ok := ParseDeclaration([]byte(doc))
	if !ok || !d.IsService() {
		t.Fatalf("ok = %v, IsService = %v, want a service", ok, d.IsService())
	}
	if !d.Window.None || d.Window.Set() {
		t.Fatalf("window = %+v, want none and unset", d.Window)
	}
	if got, want := d.Powers(), []string{"full-access", "files", "clipboard"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("Powers = %v, want %v", got, want)
	}
	if !reflect.DeepEqual(d.Ignored, []string{"menu-bar", "shortcuts", "always-on-top", "bogus"}) {
		t.Fatalf("Ignored = %v, want the window-only and unknown names", d.Ignored)
	}
	if d.Provides.Name != "local-search" || d.Provides.Summary != "Find things" || !d.Provides.KeepRunning {
		t.Fatalf("provides = %+v, want the name, a cleaned summary and keepRunning", d.Provides)
	}
	if d.Provides.IdleMs != MinServiceIdleMs {
		t.Fatalf("idleMs = %d, want it clamped to %d", d.Provides.IdleMs, MinServiceIdleMs)
	}
	search := d.Provides.Ops["search"]
	if search.Label != "search" {
		t.Fatalf("an op with no label = %q, want its name", search.Label)
	}
	if search.TimeoutMs != MaxServiceOpTimeoutMs {
		t.Fatalf("timeoutMs = %d, want it clamped to %d", search.TimeoutMs, MaxServiceOpTimeoutMs)
	}
	if d.Provides.Ops["ping"].TimeoutMs != DefaultServiceOpTimeoutMs {
		t.Fatalf("a timeout of 0 = %d, want the default", d.Provides.Ops["ping"].TimeoutMs)
	}
	if out, err := json.Marshal(d.Window); err != nil || string(out) != `"none"` {
		t.Fatalf("a windowless window wrote %s, %v", out, err)
	}
	back, err := json.Marshal(d)
	if err != nil || !strings.Contains(string(back), `"provides"`) {
		t.Fatalf("a service declaration wrote %s, %v", back, err)
	}
}

// A windowless declaration that names no service, a reserved one, an invalid
// slug, no ops, more than 64 ops, or an op or argument no one can call is no
// declaration at all. Bug: letting a service take clay.use("agent")'s name, or
// declaring a service with nothing to call.
func TestParseDeclarationServiceRefusals(t *testing.T) {
	provides := func(body string) string {
		return `<script type="text/x-clay-app">{"window":"none","provides":` + body + `}</script>`
	}
	cases := []struct{ name, doc string }{
		{name: "no provides", doc: `<script type="text/x-clay-app">{"window":"none"}</script>`},
		{name: "reserved name", doc: provides(`{"name":"agent","ops":{"a":{"label":"A"}}}`)},
		{name: "reserved power name", doc: provides(`{"name":"full-access","ops":{"a":{"label":"A"}}}`)},
		{name: "reserved services name", doc: provides(`{"name":"services","ops":{"a":{"label":"A"}}}`)},
		{name: "bad slug", doc: provides(`{"name":"Local Search","ops":{"a":{"label":"A"}}}`)},
		{name: "short slug", doc: provides(`{"name":"ab","ops":{"a":{"label":"A"}}}`)},
		{name: "no ops", doc: provides(`{"name":"local-search","ops":{}}`)},
		{name: "bad op name", doc: provides(`{"name":"local-search","ops":{"1a":{"label":"A"}}}`)},
		{name: "bad arg type", doc: provides(`{"name":"local-search","ops":{"a":{"label":"A","args":{"q":{"type":"date"}}}}}`)},
		{name: "negative maxLength", doc: provides(`{"name":"local-search","ops":{"a":{"label":"A","args":{"q":{"type":"string","maxLength":-1}}}}}`)},
		{name: "other window word", doc: `<script type="text/x-clay-app">{"window":"tiny","provides":{"name":"local-search","ops":{"a":{"label":"A"}}}}</script>`},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if d, ok := ParseDeclaration([]byte(c.doc)); ok {
				t.Fatalf("ok with %+v, want a refusal", d)
			}
		})
	}
	ops := map[string]OpSpec{}
	for i := 0; i < MaxServiceOps+1; i++ {
		ops["op"+string(rune('a'+i%26))+string(rune('0'+i/26))] = OpSpec{Label: "A"}
	}
	tooMany, err := json.Marshal(map[string]any{"window": "none", "provides": map[string]any{"name": "local-search", "ops": ops}})
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := ParseDeclaration([]byte(`<script type="text/x-clay-app">` + string(tooMany) + `</script>`)); ok {
		t.Fatal("a service with more than 64 ops parsed, want a refusal")
	}
}

// ValidateOpArgs holds a call to the op's schema: a missing required argument,
// a fractional integer, a string past maxLength, a number outside min and max,
// too many array items, a value outside enum, and an unknown key all fail.
func TestValidateOpArgs(t *testing.T) {
	op := OpSpec{Label: "Search", Args: map[string]ArgSchema{
		"q":      {Type: "string", Required: true, MaxLength: 5},
		"limit":  {Type: "integer", Min: floatPtr(1), Max: floatPtr(10)},
		"ratio":  {Type: "number"},
		"deep":   {Type: "boolean"},
		"tags":   {Type: "array", MaxItems: 2},
		"filter": {Type: "object"},
		"sort":   {Type: "string", Enum: []string{"new", "old"}},
	}}
	good := []string{
		`{"q":"abc"}`,
		`{"q":"abc","limit":10,"ratio":1.5,"deep":true,"tags":["a","b"],"filter":{},"sort":"new"}`,
		`{"q":"abc","limit":null}`,
	}
	for _, raw := range good {
		if err := ValidateOpArgs(op, json.RawMessage(raw)); err != nil {
			t.Errorf("%s = %v, want it accepted", raw, err)
		}
	}
	bad := []string{
		`{}`,
		``,
		`null`,
		`{"q":"toolong"}`,
		`{"q":"abc","limit":1.5}`,
		`{"q":"abc","limit":0}`,
		`{"q":"abc","limit":11}`,
		`{"q":"abc","ratio":"1"}`,
		`{"q":"abc","deep":"yes"}`,
		`{"q":"abc","tags":["a","b","c"]}`,
		`{"q":"abc","filter":[]}`,
		`{"q":"abc","sort":"newest"}`,
		`{"q":"abc","extra":1}`,
		`["q"]`,
	}
	for _, raw := range bad {
		if err := ValidateOpArgs(op, json.RawMessage(raw)); err == nil {
			t.Errorf("%s was accepted, want a refusal", raw)
		}
	}
}

func floatPtr(f float64) *float64 { return &f }

// The service's code is the text of its own script tags, never one inside a
// template and never one in a src file: the code a person installs is the code
// Hyperclay Desktop hashed.
func TestExtractServiceScript(t *testing.T) {
	doc := `<!doctype html><title>Search</title>
<script type="text/x-clay-service">globalThis.clay.provide('one', async () => 1);</script>
<script type="text/x-clay-service">globalThis.clay.provide('two', async () => 2);</script>`
	code, ok := ExtractServiceScript([]byte(doc))
	if !ok || !strings.Contains(code, "'one'") || !strings.Contains(code, "'two'") || !strings.Contains(code, "\n") {
		t.Fatalf("code = %q, %v, want both scripts joined", code, ok)
	}
	if code, ok := ExtractServiceScript([]byte(`<template><script type="text/x-clay-service">x()</script></template>`)); ok || code != "" {
		t.Fatalf("a script in a template = %q, %v, want nothing", code, ok)
	}
	if code, ok := ExtractServiceScript([]byte(`<script type="text/x-clay-service" src="svc.js"></script>`)); ok || code != "" {
		t.Fatalf("a src service = %q, %v, want nothing", code, ok)
	}
	if code, ok := ExtractServiceScript([]byte(`<script type="text/x-clay-service">   </script>`)); ok || code != "" {
		t.Fatalf("an empty service = %q, %v, want nothing", code, ok)
	}
	if _, ok := ExtractServiceScript([]byte("\xff\xfe" + doc)); ok {
		t.Fatal("a UTF-16 file parsed, want nothing")
	}
}

// The codeset hashes a service's script tag like any other script: a change to
// the service code is a code change. Bug: adding text/x-clay-service to
// DataScriptTypes, which would leave a service's own code unhashed.
func TestServiceScriptIsHashed(t *testing.T) {
	a := `<html><script type="text/x-clay-service">clay.provide('a', () => 1)</script></html>`
	b := `<html><script type="text/x-clay-service">clay.provide('a', () => 2)</script></html>`
	ha, err := codeset.Of([]byte(a))
	if err != nil {
		t.Fatal(err)
	}
	hb, err := codeset.Of([]byte(b))
	if err != nil {
		t.Fatal(err)
	}
	if ha.HashV2 == hb.HashV2 {
		t.Fatal("one byte of service code changed and the hash did not")
	}
}

// A self-closing <template/> is a template that never closes, so the browser
// puts everything after it inside a template: a declaration or service script
// there is not one. Bugs that fail it: a tokenizer walk that treats </template>
// as the only way out, or a parser walk that does not skip the subtree.
func TestSelfClosingTemplateHidesScripts(t *testing.T) {
	const declaration = `{"window":"none","provides":{"name":"local-search","ops":{"a":{"label":"A"}}}}`
	doc := `<!doctype html><template/><script type="text/x-clay-app">` + declaration +
		`</script><script type="text/x-clay-service">clay.provide('a', () => 1)</script>`
	if d, ok := ParseDeclaration([]byte(doc)); ok {
		t.Fatalf("a declaration inside an unclosed template parsed: %+v", d)
	}
	if code, ok := ExtractServiceScript([]byte(doc)); ok {
		t.Fatalf("a service script inside an unclosed template parsed: %q", code)
	}
	if hash := ServiceCodeHash([]byte(doc)); hash != "" {
		t.Fatalf("ServiceCodeHash of a hidden service = %q, want empty", hash)
	}
}

// Swapping two service script tags, or changing what the declaration provides,
// always changes ServiceCodeHash, because it hashes the ordered script text and
// the canonical provides block as well as the code set. Bug: hashing only
// codeset.HashV2, which sorts the parts and so ignores the swap.
func TestServiceCodeHash(t *testing.T) {
	declaration := `{"window":"none","provides":{"name":"local-search","ops":{"a":{"label":"A"}}}}`
	other := `{"window":"none","provides":{"name":"local-search","ops":{"a":{"label":"B"}}}}`
	doc := func(d, first, second string) string {
		return `<!doctype html><script type="text/x-clay-app">` + d + `</script>` +
			`<script type="text/x-clay-service">` + first + `</script>` +
			`<script type="text/x-clay-service">` + second + `</script>`
	}
	a := doc(declaration, "clay.provide('one', () => 1)", "clay.provide('two', () => 2)")
	swapped := doc(declaration, "clay.provide('two', () => 2)", "clay.provide('one', () => 1)")
	changed := doc(other, "clay.provide('one', () => 1)", "clay.provide('two', () => 2)")
	hashA := ServiceCodeHash([]byte(a))
	if hashA == "" {
		t.Fatal("ServiceCodeHash of a service is empty")
	}
	if again := ServiceCodeHash([]byte(a)); again != hashA {
		t.Fatalf("ServiceCodeHash is not stable: %q, then %q", hashA, again)
	}
	if got := ServiceCodeHash([]byte(swapped)); got == hashA {
		t.Fatal("swapping two service scripts did not change ServiceCodeHash")
	}
	if got := ServiceCodeHash([]byte(changed)); got == hashA {
		t.Fatal("changing what the declaration provides did not change ServiceCodeHash")
	}
}
