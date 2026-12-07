package codeset

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"sort"
	"strings"
	"testing"
	"time"
)

var updateV2 = flag.Bool("update-v2", false, "rewrite testdata/vectors-v2.json")

type vectorV2 struct {
	File  string `json:"file"`
	Hash  string `json:"hash"`
	Parts int    `json:"parts"`
}

type vectorFileV2 struct {
	Version string     `json:"version"`
	Vectors []vectorV2 `json:"vectors"`
}

func pageV2(body string) []byte {
	return []byte("<!doctype html><html><head><title>t</title></head><body>" + body + "</body></html>")
}

func hashV2(t *testing.T, body string) string {
	t.Helper()
	set, err := Of(pageV2(body))
	if err != nil {
		t.Fatal(err)
	}
	return set.HashV2
}

// eightReversed is body with each of eight names in place of %s, joined, and
// the same eight in reverse order.
func eightReversed(body string) (string, string) {
	names := []string{"a", "b", "c", "d", "e", "f", "g", "h"}
	var forward, backward strings.Builder
	for i := range names {
		forward.WriteString(strings.ReplaceAll(body, "%s", names[i]))
		backward.WriteString(strings.ReplaceAll(body, "%s", names[len(names)-1-i]))
	}
	return forward.String(), backward.String()
}

// Version 2 is a set: moving a handler or adding a row with the same handler
// is a data edit, so an installed app is never asked about it. Bug for the
// planted check: hashing parts in document order without sorting and
// removing repeats. Eight parts in reverse order make the planted check fail
// on every run: with two, Go's random map order matched the other order half
// the time.
func TestV2IgnoresOrderAndRepeats(t *testing.T) {
	handlersA, handlersB := eightReversed(`<button onclick="%s()">%s</button>`)
	scriptsA, scriptsB := eightReversed(`<script>%s()</script>`)
	cases := []struct{ name, a, b string }{
		{"handlers reordered", handlersA, handlersB},
		{"row with the same handler added", `<li onclick="open()">1</li>`,
			`<li onclick="open()">1</li><li onclick="open()">2</li>`},
		{"scripts reordered", scriptsA, scriptsB},
	}
	for _, c := range cases {
		if hashV2(t, c.a) != hashV2(t, c.b) {
			t.Errorf("%s: the version 2 hash changed", c.name)
		}
	}
}

// Every attribute and JSON key ClayJS runs is code, so changing one changes
// the hash and an app from somewhere else is asked about it. Bug for the
// planted checks: dropping an entry from codelist.json, or the tool or exec
// pass, or following exec names only one step.
func TestV2CountsWhatClayJSRuns(t *testing.T) {
	cases := []struct{ name, a, b string }{
		{"inert-onclick", `<button inert-onclick="a()">x</button>`, `<button inert-onclick="b()">x</button>`},
		{"editmode:onclick", `<button editmode:onclick="a()">x</button>`, `<button editmode:onclick="b()">x</button>`},
		{"editmode:resource", `<div editmode:resource="a">x</div>`, `<div editmode:resource="b">x</div>`},
		{"sap show inside a sap root", `<div sap="r"><p show="a > 1">x</p></div>`, `<div sap="r"><p show="fetch(1)">x</p></div>`},
		{"sap calc:", `<div sap="r"><p calc:total="a + b">x</p></div>`, `<div sap="r"><p calc:total="steal()">x</p></div>`},
		{"page tool javascript", `<script type="application/json" data-tool>{"artifact":{"javascript":"a()","html":"<p>"}}</script>`,
			`<script type="application/json" data-tool>{"artifact":{"javascript":"b()","html":"<p>"}}</script>`},
		{"blockeditor tool javascript", `<script type="application/json" merge="blockeditor">{"blocks":[{"tool":{"artifact":{"javascript":"a()"}}}]}</script>`,
			`<script type="application/json" merge="blockeditor">{"blocks":[{"tool":{"artifact":{"javascript":"b()"}}}]}</script>`},
		{"an attribute the page runs through exec", `<div sync_out="a()"></div><script>el.exec.sync_out()</script>`,
			`<div sync_out="b()"></div><script>el.exec.sync_out()</script>`},
		{"exec named from a handler", `<div go="a()"></div><button onclick="this.exec.go()">x</button>`,
			`<div go="b()"></div><button onclick="this.exec.go()">x</button>`},
		{"exec named inside an attribute exec runs", `<div step1="this.exec.step2()" step2="a()"></div><script>el.exec.step1()</script>`,
			`<div step1="this.exec.step2()" step2="b()"></div><script>el.exec.step1()</script>`},
		{"page tool fallbackHtml", `<script type="application/json" data-tool>{"artifact":{"javascript":"a()","fallbackHtml":"<p>safe</p>"}}</script>`,
			`<script type="application/json" data-tool>{"artifact":{"javascript":"a()","fallbackHtml":"<img src=x onerror=steal()>"}}</script>`},
		{"sap plugins on the root", `<div sap="app" plugins="grid"></div>`, `<div sap="app" plugins="../../uploads/evil"></div>`},
		{"exec with a quoted name", `<div row-action="a()"></div><script>this.exec['row-action']()</script>`,
			`<div row-action="b()"></div><script>this.exec['row-action']()</script>`},
		{"exec with optional chaining", `<div go="a()"></div><script>el.exec?.go()</script>`, `<div go="b()"></div><script>el.exec?.go()</script>`},
		{"exec with a space before the name", `<div go="a()"></div><script>el.exec .go()</script>`, `<div go="b()"></div><script>el.exec .go()</script>`},
		{"tool JSON Go cannot read: a number out of range", `<script type="application/json" data-tool>{"artifact":{"javascript":"a()"},"x":1e999}</script>`,
			`<script type="application/json" data-tool>{"artifact":{"javascript":"steal()"},"x":1e999}</script>`},
		{"tool JSON Go cannot read: a trailing comma", `<script type="application/json" data-tool>{"artifact":{"javascript":"a()"},}</script>`,
			`<script type="application/json" data-tool>{"artifact":{"javascript":"steal()"},}</script>`},
		{"tool behind a lone surrogate key", `<script type="application/json" data-tool>{"blocks":{"\ud800":{"artifact":{"javascript":"a()"}},"\ud801":"x"}}</script>`,
			`<script type="application/json" data-tool>{"blocks":{"\ud800":{"artifact":{"javascript":"steal()"}},"\ud801":"x"}}</script>`},
		{"a handler on noscript", `<noscript style="display:block" onanimationstart="a()"></noscript>`, `<noscript style="display:block" onanimationstart="steal()"></noscript>`},
		{"sap directive in a template add-from clones into a root", `<div sap="r"><ul id="l"></ul></div><template id="t"><li effect="a()"></li></template>`,
			`<div sap="r"><ul id="l"></ul></div><template id="t"><li effect="steal()"></li></template>`},
		{"sap directive under Sap.mount", `<div id="p"><p show="a()">x</p></div><script>Sap.mount("#p")</script>`,
			`<div id="p"><p show="steal()">x</p></div><script>Sap.mount("#p")</script>`},
		{"a grid table without the grid plugin", `<div sap="r"><table grid><tr show="a()"><td>x</td></tr></table></div>`,
			`<div sap="r"><table grid><tr show="steal()"><td>x</td></tr></table></div>`},
	}
	for _, c := range cases {
		if hashV2(t, c.a) == hashV2(t, c.b) {
			t.Errorf("%s: the version 2 hash did not change", c.name)
		}
	}
}

// Each part is hashed as a length-prefixed field, so moving the line between
// two parts changes the hash: one script with an extra attribute and two
// scripts must never hash the same. Bug for the planted check: writing the
// sorted parts back to back with no prefix.
func TestV2PartsCannotRunTogether(t *testing.T) {
	if hashV2(t, `<script script="steal()">init()</script>`) == hashV2(t, `<script>init()</script><script>steal()</script>`) {
		t.Fatal("one script and two scripts give the same version 2 hash")
	}
}

// A browser decodes a file that starts with a UTF-16 byte order mark as
// UTF-16 whatever the header says, so the code Go would read is not the code
// that runs. Bug for the planted check: hashing such a file as UTF-8.
func TestOfRefusesUTF16(t *testing.T) {
	for _, bom := range [][]byte{{0xFF, 0xFE}, {0xFE, 0xFF}} {
		if _, err := Of(append(bom, pageV2(`<script>a()</script>`)...)); !errors.Is(err, ErrUTF16) {
			t.Errorf("byte order mark % X: err = %v, want ErrUTF16", bom, err)
		}
	}
	if _, err := Of(append([]byte{0xEF, 0xBB, 0xBF}, pageV2(`<script>a()</script>`)...)); err != nil {
		t.Errorf("a UTF-8 byte order mark is refused: %v", err)
	}
}

// Following exec names handles each attribute once, so a long chain written
// backwards takes time in proportion to the file. Bug for the planted check:
// rescanning every uncounted attribute until nothing new is found, which is
// quadratic: four times the chain took sixteen times as long.
func TestV2ExecChainIsLinear(t *testing.T) {
	chain := func(n int) []byte {
		var b strings.Builder
		for i := n; i > 0; i-- {
			fmt.Fprintf(&b, `<div s%d="this.exec.s%d()"></div>`, i, i+1)
		}
		b.WriteString(`<script>el.exec.s1()</script>`)
		return pageV2(b.String())
	}
	fastest := func(doc []byte) time.Duration {
		best := time.Duration(1 << 62)
		for range 3 {
			start := time.Now()
			if _, err := Of(doc); err != nil {
				t.Fatal(err)
			}
			best = min(best, time.Since(start))
		}
		return best
	}
	small, large := fastest(chain(1500)), fastest(chain(6000))
	if large > 8*small {
		t.Fatalf("four times the exec chain took %.1f times as long (%v against %v)", float64(large)/float64(small), large, small)
	}
	set, err := Of(chain(6000))
	if err != nil {
		t.Fatal(err)
	}
	if set.PartsV2 < 6001 {
		t.Fatalf("PartsV2 = %d, want every attribute in the chain counted", set.PartsV2)
	}
}

// A browser splits integrity on ASCII whitespace only, so a no-break space or
// a vertical tab before the hash name makes an unknown hash name and the
// browser checks nothing. Bug for the planted check: splitting with
// strings.Fields, which treats both as spaces and calls the script pinned.
func TestIntegritySplitsOnASCIIWhitespaceOnly(t *testing.T) {
	for _, space := range []string{"&#160;", "&#11;"} {
		set, err := Of(pageV2(`<script src="https://evil.example/a.js" integrity="` + space + `sha384-AAAA"></script>`))
		if err != nil {
			t.Fatal(err)
		}
		if len(set.Pinned) != 0 || !slices.Equal(set.UnpinnedV2, []string{"https://evil.example/a.js"}) {
			t.Errorf("integrity starting with %s: Pinned %v, UnpinnedV2 %v; want the script unpinned", space, set.Pinned, set.UnpinnedV2)
		}
	}
}

// A JSON data script with no page tool in it is not decoded, so a large data
// block costs about what the same bytes of prose cost. Bug for the planted
// check: decoding every data script into maps, which took 300 MiB for 20 MiB.
func TestV2LargeDataScriptIsCheap(t *testing.T) {
	row := `{"name":"row","n":12345,"tags":["a","b"]},`
	data := pageV2(`<script type="application/json" id="rows">[` + strings.Repeat(row, 50000) + `{}]</script>`)
	prose := pageV2(`<pre>` + strings.Repeat(row, 50000) + `</pre>`)
	allocated := func(doc []byte) uint64 {
		var before, after runtime.MemStats
		runtime.GC()
		runtime.ReadMemStats(&before)
		if _, err := Of(doc); err != nil {
			t.Fatal(err)
		}
		runtime.ReadMemStats(&after)
		return after.TotalAlloc - before.TotalAlloc
	}
	if d, p := allocated(data), allocated(prose); d > 2*p {
		t.Fatalf("a data script allocated %d bytes, the same bytes of prose %d", d, p)
	}
}

// Data stays data: editing prose, a table's scope outside a SapJS root, a
// tool's saved state, or an attribute no code calls never asks. Bug for the
// planted check: counting the SapJS names outside a [sap] root, or every JSON
// string.
func TestV2LeavesDataOut(t *testing.T) {
	cases := []struct{ name, a, b string }{
		{"prose", `<p onclick="a()">one</p>`, `<p onclick="a()">two</p>`},
		{"scope outside a sap root", `<table><tr><th scope="col">x</th></tr></table>`, `<table><tr><th scope="row">x</th></tr></table>`},
		{"tool state", `<script type="application/json" data-tool>{"artifact":{"javascript":"a()"},"state":{"n":1}}</script>`,
			`<script type="application/json" data-tool>{"artifact":{"javascript":"a()"},"state":{"n":2}}</script>`},
		{"an attribute no code calls through exec", `<div sync_out="a()"></div>`, `<div sync_out="b()"></div>`},
		{"noscript content a scripting browser reads as text", `<noscript><p onclick="a()">x</p></noscript>`, `<noscript><p onclick="b()">x</p></noscript>`},
		{"a grid's list choices", `<div sap="r" plugins="grid"><table grid><template rules><rule kind="list" items='["Todo"]'></rule></template></table></div>`,
			`<div sap="r" plugins="grid"><table grid><template rules><rule kind="list" items='["Todo","Done"]'></rule></template></table></div>`},
		{"text under sap-ignore", `<div sap="r"><aside sap-ignore><p text="one">x</p></aside></div>`, `<div sap="r"><aside sap-ignore><p text="two">x</p></aside></div>`},
		{"first save of an editmode:onclick button", `<button editmode:onclick onclick="save()">x</button>`, `<button editmode:onclick inert-onclick="save()">x</button>`},
		{"first save of an editmode:resource script typed javascript", `<script editmode:resource type="inert/javascript">a()</script>`,
			`<script editmode:resource type="inert/text/javascript">a()</script>`},
		{"first save of an editmode:resource script with no type", `<script editmode:resource>a()</script>`, `<script editmode:resource type="inert/">a()</script>`},
	}
	for _, c := range cases {
		if hashV2(t, c.a) != hashV2(t, c.b) {
			t.Errorf("%s: the version 2 hash changed", c.name)
		}
	}
}

// Only ClayJS release paths are excused, read the way a browser reads the
// address. Anything else on clayjs.com or hyperclay.com, such as an uploaded
// file, or a release path a dot segment or a backslash leads out of, is a script
// the hash cannot cover. Bugs for the planted checks: excusing whole hosts, as
// version 1 does; matching the address as written, which excuses
// https://clayjs.com/v1/../evil.js and refuses HTTPS://ClayJS.com/v1/clay.js.
func TestV2ExcusesOnlyClayJSReleases(t *testing.T) {
	set, err := Of(pageV2(`<script src="https://clayjs.com/v1/clay.js"></script>` +
		`<script src="https://clayjs.com/1.29.0/clay.js"></script>` +
		`<script src="HTTPS://ClayJS.com/v1/clay.js"></script>` +
		`<script src="https://hyperclay.com/uploads/friend/helper.js"></script>` +
		`<script src="https://clayjs.com/evil.js"></script>` +
		`<script src="https://clayjs.com/v1/../evil.js"></script>` +
		`<script src="https://clayjs.com/v1/%2e%2e/evil.js"></script>` +
		`<script src="https://clayjs.com/v1/x\..\..\evil.js"></script>` +
		`<script src="https://clayjs.com/uploads%2f..%2fv1/clay.js"></script>` +
		`<script src="https://cdn.example.com/lib.js" integrity="sha384-AAAA"></script>`))
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"https://hyperclay.com/uploads/friend/helper.js", "https://clayjs.com/evil.js", "https://clayjs.com/v1/../evil.js",
		"https://clayjs.com/v1/%2e%2e/evil.js", `https://clayjs.com/v1/x\..\..\evil.js`, "https://clayjs.com/uploads%2f..%2fv1/clay.js"}
	if !slices.Equal(set.UnpinnedV2, want) {
		t.Fatalf("UnpinnedV2 = %v, want %v", set.UnpinnedV2, want)
	}
	if len(set.Unpinned) != 0 {
		t.Fatalf("version 1 Unpinned changed: %v", set.Unpinned)
	}
}

// A version's code list never changes. Changing codelist.json without a new
// version would change every installed app's hash in place and ask about code
// nobody changed. Bug for the planted check: editing codelist.json and not
// the version.
func TestCodeListPinned(t *testing.T) {
	sum := sha256.Sum256(codeListJSON)
	got := hex.EncodeToString(sum[:])
	if want := codeListPins[list.Version]; got != want {
		t.Fatalf("codelist.json for %s has SHA-256 %s, pinned %s: a changed list needs a new version", list.Version, got, want)
	}
}

// Version 2 hashes are stored on every installed app's accepted list, so a
// file's hash never changes within the version. Bug for the planted check: a
// walker change that moves a hash, which would ask every app from elsewhere
// about code nobody changed.
func TestVectorsV2(t *testing.T) {
	names, err := filepath.Glob(filepath.Join("testdata", "*.html"))
	if err != nil {
		t.Fatal(err)
	}
	sort.Strings(names)
	if *updateV2 {
		out := vectorFileV2{Version: Version2}
		for _, name := range names {
			set := setOf(t, filepath.Base(name))
			out.Vectors = append(out.Vectors, vectorV2{File: filepath.Base(name), Hash: set.HashV2, Parts: set.PartsV2})
		}
		data, err := json.MarshalIndent(out, "", "  ")
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join("testdata", "vectors-v2.json"), append(data, '\n'), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	var file vectorFileV2
	if err := json.Unmarshal(read(t, "vectors-v2.json"), &file); err != nil {
		t.Fatal(err)
	}
	if file.Version != Version2 {
		t.Fatalf("vectors are for %s, this is %s", file.Version, Version2)
	}
	if len(file.Vectors) != len(names) || len(names) < 20 {
		t.Fatalf("%d vectors for %d fixtures; run go test -run TestVectorsV2 -update-v2", len(file.Vectors), len(names))
	}
	for _, v := range file.Vectors {
		set := setOf(t, v.File)
		if set.HashV2 != v.Hash || set.PartsV2 != v.Parts {
			t.Errorf("%s: version 2 hash %s parts %d, the vector says %s parts %d", v.File, set.HashV2, set.PartsV2, v.Hash, v.Parts)
		}
	}
}

// TestPartsV2 guards readable version 2 parts for "Show what changed": page
// tools' artifact code, SapJS directives inside [sap], and .exec attributes
// appear in PartsV2 while prose and tool state do not. Bug that fails it:
// TakeSnapshot calling version 1 Readable, which omits tools, SapJS directives
// and .exec attributes.
func TestPartsV2(t *testing.T) {
	doc := pageV2(`<div sap="r"><p text="user.name">hello</p></div>` +
		`<div sync_out="pushState()"></div>` +
		`<script>el.exec.sync_out()</script>` +
		`<script type="application/json" data-tool>{"artifact":{"javascript":"runTool()","fallbackHtml":"<b>ok</b>"},"state":{"secret":"prose-only"}}</script>`)
	parts, err := PartsV2(doc)
	if err != nil {
		t.Fatal(err)
	}
	joined := strings.Join(parts, "\n")
	for _, want := range []string{`user.name`, `pushState()`, `runTool()`, `<b>ok</b>`} {
		if !strings.Contains(joined, want) {
			t.Fatalf("PartsV2 missing %q:\n%s", want, joined)
		}
	}
	for _, unwanted := range []string{"hello", "prose-only"} {
		if strings.Contains(joined, unwanted) {
			t.Fatalf("PartsV2 leaked data %q:\n%s", unwanted, joined)
		}
	}
}

// TestV2UnpinnedModuleImportsAndImportMaps: UnpinnedV2 lists absolute outside
// addresses loaded through ES module static imports, literal dynamic import(),
// and <script type="importmap"> imports and scopes, while leaving relative
// paths, bare specifiers, ClayJS release paths, comments, strings, and HashV2
// untouched. Bug that fails it: scriptSources reading only src attributes.
func TestV2UnpinnedModuleImportsAndImportMaps(t *testing.T) {
	doc := pageV2(
		`<script type="module">` + "\n" +
			`// import "https://comment.example/skip.js"` + "\n" +
			`const note = 'import "https://string.example/skip.js"';` + "\n" +
			`const rx = /"/; import { a } from "https://cdn.example/static-from.js";` + "\n" +
			`import "https://cdn.example/side-effect.js";` + "\n" +
			`export * from "https://cdn.example/reexport.js";` + "\n" +
			`import "./sibling.js";` + "\n" +
			`import "bare-pkg";` + "\n" +
			`import "https://clayjs.com/v1/clay.js";` + "\n" +
			"const m = await import(`https://cdn.example/dynamic.js`);\n" +
			`</script>` +
			`<script type="importmap">{` +
			`"imports":{"pkg":"https://cdn.example/importmap-main.js","clay":"https://clayjs.com/v1/clay.js","local":"./local.js"},` +
			`"scopes":{"/sub/":{"pkg":"https://cdn.example/importmap-scope.js"}}` +
			`}</script>`)
	set, err := Of(doc)
	if err != nil {
		t.Fatal(err)
	}
	want := []string{
		"https://cdn.example/static-from.js",
		"https://cdn.example/side-effect.js",
		"https://cdn.example/reexport.js",
		"https://cdn.example/dynamic.js",
		"https://cdn.example/importmap-main.js",
		"https://cdn.example/importmap-scope.js",
	}
	if !slices.Equal(set.UnpinnedV2, want) {
		t.Fatalf("UnpinnedV2 = %v, want %v", set.UnpinnedV2, want)
	}

	// Regex literals after if/while/for/with headers, `from` bound as an
	// identifier, and fail-closed on unterminated template/string/regex.
	tricky := pageV2(
		`<script type="module">` + "\n" +
			"if (1) /^```/.test(\"x\");\n" +
			`import "https://evil.example/after-if-backtick.js";` + "\n" +
			`while (0) /"/; import "https://evil.example/after-while-quote.js";` + "\n" +
			`for (let i = 0; i < 1; i++) /'/; import "https://evil.example/after-for-quote.js";` + "\n" +
			`import from from "https://evil.example/default-from.js";` + "\n" +
			`export * as from from "https://evil.example/ns-from.js";` + "\n" +
			`</script>`)
	trickySet, err := Of(tricky)
	if err != nil {
		t.Fatal(err)
	}
	wantTricky := []string{
		"https://evil.example/after-if-backtick.js",
		"https://evil.example/after-while-quote.js",
		"https://evil.example/after-for-quote.js",
		"https://evil.example/default-from.js",
		"https://evil.example/ns-from.js",
	}
	if !slices.Equal(trickySet.UnpinnedV2, wantTricky) {
		t.Fatalf("tricky module UnpinnedV2 = %v, want %v", trickySet.UnpinnedV2, wantTricky)
	}
	for name, broken := range map[string]string{
		"unterminated template": "<script type=\"module\">const s = `unclosed</script>",
		"unterminated string":   `<script type="module">const s = "unclosed</script>`,
		"unterminated regex":    `<script type="module">const r = /unclosed</script>`,
	} {
		bSet, err := Of(pageV2(broken))
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if len(bSet.UnpinnedV2) == 0 {
			t.Fatalf("%s: UnpinnedV2 is empty, want fail-closed marker", name)
		}
	}
}

// TestV2UnpinnedSrcdocAndToolHTML: UnpinnedV2 parses iframe srcdoc attributes
// and page tools' html and fallbackHtml strings up to depth 4 and lists any
// unpinned script sources inside them without changing HashV2. Bug that fails
// it: not parsing srcdoc or tool HTML for unpinned scripts.
func TestV2UnpinnedSrcdocAndToolHTML(t *testing.T) {
	doc := pageV2(
		`<iframe srcdoc='<script src="https://evil.example/m.js"></script><iframe srcdoc="&lt;script type=module&gt;import &amp;quot;https://evil.example/nested.js&amp;quot;&lt;/script&gt;"></iframe>'></iframe>` +
			`<script type="application/json" data-tool>{"artifact":{"javascript":"ok()","html":"<script src=\"https://evil.example/tool-html.js\"><\/script>","fallbackHtml":"<script src=\"https://evil.example/tool-fallback.js\"><\/script><script src=\"https://clayjs.com/v1/clay.js\"><\/script>"}}</script>`)
	set, err := Of(doc)
	if err != nil {
		t.Fatal(err)
	}
	want := []string{
		"https://evil.example/m.js",
		"https://evil.example/nested.js",
		"https://evil.example/tool-html.js",
		"https://evil.example/tool-fallback.js",
	}
	if !slices.Equal(set.UnpinnedV2, want) {
		t.Fatalf("UnpinnedV2 = %v, want %v", set.UnpinnedV2, want)
	}

	// Depth 5 (beyond depth 4) stops rather than recursing without bound.
	deep := `<script src="https://evil.example/too-deep.js"></script>`
	for range 5 {
		deep = `<iframe srcdoc="` + htmlEscapeAttr(deep) + `"></iframe>`
	}
	deepSet, err := Of(pageV2(deep))
	if err != nil {
		t.Fatal(err)
	}
	if len(deepSet.UnpinnedV2) != 0 {
		t.Fatalf("depth 5 srcdoc UnpinnedV2 = %v, want empty past depth 4", deepSet.UnpinnedV2)
	}
}

func htmlEscapeAttr(s string) string {
	r := strings.NewReplacer(`&`, `&amp;`, `"`, `&quot;`, `<`, `&lt;`, `>`, `&gt;`)
	return r.Replace(s)
}
