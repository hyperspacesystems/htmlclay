//go:build darwin || linux

package main

import (
	"bytes"
	"context"
	"crypto/tls"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"slices"
	"strings"
	"testing"

	"golang.org/x/net/html"

	"github.com/panphora/htmlclay/internal/appcore"
	"github.com/panphora/htmlclay/internal/codeset"
	"github.com/panphora/htmlclay/internal/egress"
	"github.com/panphora/htmlclay/internal/htmlfileapps"
)

// fixURL is the address the fix tests hand their own server.
const fixURL = "http://notes.htmlclay.localhost:1212/timer.htmlclay"

// fixCDN starts a TLS server standing in for a CDN, and points the fix at it.
func fixCDN(t *testing.T, serve http.HandlerFunc) *httptest.Server {
	t.Helper()
	srv := httptest.NewTLSServer(serve)
	t.Cleanup(srv.Close)
	oldDial, oldTLS := fixDial, fixTLS
	fixDial = func(ctx context.Context, network, _ string) (net.Conn, error) {
		return (&net.Dialer{}).DialContext(ctx, network, srv.Listener.Addr().String())
	}
	fixTLS = &tls.Config{InsecureSkipVerify: true}
	t.Cleanup(func() { fixDial, fixTLS = oldDial, oldTLS })
	return srv
}

// inlineText is the text of the first inline script holding want.
func inlineText(t *testing.T, doc []byte) []string {
	t.Helper()
	parsed, err := html.Parse(bytes.NewReader(doc))
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	var walk func(*html.Node)
	walk = func(n *html.Node) {
		if n.Type == html.ElementNode && n.Data == "script" && n.Namespace == "" {
			var b strings.Builder
			for c := n.FirstChild; c != nil; c = c.NextSibling {
				if c.Type == html.TextNode {
					b.WriteString(c.Data)
				}
			}
			out = append(out, b.String())
		}
		for c := n.FirstChild; c != nil; c = c.NextSibling {
			walk(c)
		}
	}
	walk(parsed)
	return out
}

// TestPinWritesIntegrityAndKeepsEveryOtherByte: pinning changes only the one
// script tag it pins, keeping its other attributes, and the browser then checks
// that hash. Guards: the fix changes nothing else in the person's file. Bug
// that fails it: startTag dropping boolean attributes, so the async goes.
func TestPinWritesIntegrityAndKeepsEveryOtherByte(t *testing.T) {
	body := []byte("console.log(1)\n")
	srv := fixCDN(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Access-Control-Allow-Origin", "*")
		w.Write(body)
	})
	src := srv.URL + "/lib@1.2.3/lib.js"
	doc := []byte(`<!DOCTYPE html><html><head><!-- a comment -->` +
		`<script   data-x="1"  async  src="` + src + `" ></script>` +
		`<script>var keep = 1;</script></head><body><p>Keep</p></body></html>`)
	oldTag := `<script   data-x="1"  async  src="` + src + `" >`
	fixes := planScriptFixes(context.Background(), doc, []string{src}, "/tmp/timer.htmlclay", fixURL)
	if len(fixes) != 1 || fixes[0].Action != "pin" {
		t.Fatalf("fixes = %+v, want one pin", fixes)
	}
	want := sriOf(body)
	if fixes[0].integrity != want {
		t.Fatalf("integrity = %q, want %q", fixes[0].integrity, want)
	}
	fixed, err := applyScriptFixes(doc, fixes)
	if err != nil {
		t.Fatal(err)
	}
	newTag := `<script data-x="1" async src="` + src + `" integrity="` + want + `" crossorigin="anonymous">`
	if !bytes.Contains(fixed, []byte(newTag)) {
		t.Fatalf("fixed =\n%s\nwant the tag %s", fixed, newTag)
	}
	restOld := bytes.Replace(doc, []byte(oldTag), nil, 1)
	restNew := bytes.Replace(fixed, []byte(newTag), nil, 1)
	if !bytes.Equal(restOld, restNew) {
		t.Fatalf("pinning changed more than the tag:\nold %s\nnew %s", restOld, restNew)
	}
	set, err := codeset.Of(fixed)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Contains(set.Pinned, src) {
		t.Fatalf("Pinned = %q, want %q", set.Pinned, src)
	}
}

// TestCopyInlinesAndEscapes: a script the browser may not check is copied into
// the file, and the copied bytes cannot end the element; <!-- is escaped only
// beside a <script, so a regular expression with the u flag still parses. Bugs
// that fail it: escapeScript missing an uppercase </SCRIPT, or escaping every
// <!-- (/<!--/u becomes /<\!--/u, a SyntaxError).
func TestCopyInlinesAndEscapes(t *testing.T) {
	bodies := map[string]string{
		"/lower.js": "var a = \"</script><!--<Script>\"; // x\r\n",
		"/upper.js": "var b = \"</SCRIPT>\"; var c = /<!--/u;\n",
	}
	srv := fixCDN(t, func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte(bodies[r.URL.Path]))
	})
	lower, upper := srv.URL+"/lower.js", srv.URL+"/upper.js"
	doc := []byte(`<!DOCTYPE html><html><head><script src="` + lower + `"></script>` +
		`<script src="` + upper + `"></script></head><body>hi</body></html>`)
	fixes := planScriptFixes(context.Background(), doc, []string{lower, upper}, "/tmp/timer.htmlclay", fixURL)
	for _, f := range fixes {
		if f.Action != "copy" {
			t.Fatalf("fixes = %+v, want both copied", fixes)
		}
	}
	fixed, err := applyScriptFixes(doc, fixes)
	if err != nil {
		t.Fatal(err)
	}
	texts := inlineText(t, fixed)
	wantLower := "var a = \"<\\/script><\\!--<Script>\"; // x\n"
	wantUpper := "var b = \"<\\/SCRIPT>\"; var c = /<!--/u;\n"
	if !slices.Contains(texts, wantLower) {
		t.Fatalf("inline scripts = %q, want %q", texts, wantLower)
	}
	if !slices.Contains(texts, wantUpper) {
		t.Fatalf("inline scripts = %q, want %q", texts, wantUpper)
	}
	set, err := codeset.Of(fixed)
	if err != nil {
		t.Fatal(err)
	}
	if slices.Contains(set.Unpinned, lower) || slices.Contains(set.Unpinned, upper) {
		t.Fatalf("Unpinned still holds %q", set.Unpinned)
	}
}

// TestCopyRefusesDeferredAndModuleScripts: a copied script cannot keep its
// async, defer or module meaning, so those plan as cannot/deferred, and a
// server that lets the browser check the hash pins them instead.
func TestCopyRefusesDeferredAndModuleScripts(t *testing.T) {
	srv := fixCDN(t, func(w http.ResponseWriter, r *http.Request) {
		if strings.HasPrefix(r.URL.Path, "/cors/") {
			w.Header().Set("Access-Control-Allow-Origin", "*")
		}
		w.Write([]byte("var x = 1;\n"))
	})
	var tags []string
	var srcs []string
	for _, kind := range []string{"async", "defer", `type="module"`} {
		src := srv.URL + "/plain/" + strings.Trim(kind, `type="`) + "@1.0/" + "x.js"
		tags = append(tags, `<script `+kind+` src="`+src+`"></script>`)
		srcs = append(srcs, src)
	}
	doc := []byte(`<!DOCTYPE html><html><head>` + strings.Join(tags, "") + `</head><body></body></html>`)
	for _, f := range planScriptFixes(context.Background(), doc, srcs, "/tmp/timer.htmlclay", fixURL) {
		if f.Action != "cannot" || f.Why != "deferred" {
			t.Fatalf("fix = %+v, want cannot/deferred", f)
		}
	}

	var corsTags []string
	var corsSrcs []string
	for _, kind := range []string{"async", "defer", `type="module"`} {
		src := srv.URL + "/cors/" + strings.Trim(kind, `type="`) + "@1.0/x.js"
		corsTags = append(corsTags, `<script `+kind+` src="`+src+`"></script>`)
		corsSrcs = append(corsSrcs, src)
	}
	corsDoc := []byte(`<!DOCTYPE html><html><head>` + strings.Join(corsTags, "") + `</head><body></body></html>`)
	for _, f := range planScriptFixes(context.Background(), corsDoc, corsSrcs, "/tmp/timer.htmlclay", fixURL) {
		if f.Action != "pin" {
			t.Fatalf("fix = %+v, want a pin", f)
		}
	}
}

// TestFixRefusedWhenTheFileChanged: the fix writes only the bytes the panel was
// planned from, so a file edited while the question was open is left alone.
// Bug that fails it: fixScripts comparing nothing before it saves.
func TestFixRefusedWhenTheFileChanged(t *testing.T) {
	src := "https://cdn.example/lib@1.2.3/lib.js"
	html := `<!DOCTYPE html><html><head><script type="text/x-clay-app">{"can":["full-access"]}</script>` +
		`<script src="` + src + `"></script></head><body></body></html>`
	r := newBridgeRig(t, html)
	r.a.openForTest(t, r.doc)
	planned := []byte(html)
	fixed, err := applyScriptFixes(planned, []scriptFix{{ScriptFix: htmlfileapps.ScriptFix{Src: src, Action: "copy"}, body: []byte("var x = 1;\n")}})
	if err != nil {
		t.Fatal(err)
	}
	r.rewrite(string(fixed))
	f := []scriptFix{{ScriptFix: htmlfileapps.ScriptFix{Src: src, Action: "pin"}, integrity: "sha384-x"}}
	if err := r.a.fixScripts(context.Background(), r.rec, planned, f); !errors.Is(err, errCannotFix) {
		t.Fatalf("fixScripts = %v, want errCannotFix", err)
	}
	data, err := os.ReadFile(r.doc)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(data, fixed) {
		t.Fatal("the refused fix wrote the file")
	}
}

// TestPlanNeverFetchesPrivateAddresses: page text cannot make the host reach
// this computer. Guards: D8's fetch goes through the public egress rule. Bug
// that fails it: fetchScript using http.DefaultClient.
func TestPlanNeverFetchesPrivateAddresses(t *testing.T) {
	oldDial, oldTLS := fixDial, fixTLS
	fixDial, fixTLS = egress.DialPublic, nil
	t.Cleanup(func() { fixDial, fixTLS = oldDial, oldTLS })
	asked := false
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		asked = true
		w.Header().Set("Access-Control-Allow-Origin", "*")
		w.Write([]byte("var x = 1;\n"))
	}))
	t.Cleanup(srv.Close)
	src := srv.URL + "/lib@1.2.3/lib.js"
	doc := []byte(`<!DOCTYPE html><html><head><script src="` + src + `"></script></head><body></body></html>`)
	fixes := planScriptFixes(context.Background(), doc, []string{src}, "/tmp/timer.htmlclay", fixURL)
	if len(fixes) != 1 || fixes[0].Action != "cannot" || fixes[0].Why != "unreadable" {
		t.Fatalf("fixes = %+v, want cannot/unreadable", fixes)
	}
	if asked {
		t.Fatal("the fix reached this computer")
	}
}

// TestRefusalPanelOffersTheFixOnlyOnMine: only a file that is the person's
// offers to fix its scripts; anyone else's lists them and refuses. Bug that
// fails it: offerScriptFix planning fixes for every file.
func TestRefusalPanelOffersTheFixOnlyOnMine(t *testing.T) {
	body := []byte("var x = 1;\n")
	srv := fixCDN(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Access-Control-Allow-Origin", "*")
		w.Write(body)
	})
	src := srv.URL + "/lib@1.2.3/lib.js"
	html := `<!DOCTYPE html><html><head><script type="text/x-clay-app">{"can":["full-access"]}</script>` +
		`<script src="` + src + `"></script></head><body></body></html>`

	// Someone else's file: the panel lists the script and cannot fix it.
	other := newBridgeRig(t, html)
	if err := other.a.tierStore().Deny(other.doc); err != nil {
		t.Fatal(err)
	}
	other.freshLoad()
	go other.sess.offerScriptFix(other.rec)
	ask := other.answer(appcore.RequestAppUnpinned, "deny")
	if !slices.Equal(ask.Answers, []string{"deny"}) {
		t.Fatalf("answers = %q, want only deny", ask.Answers)
	}
	if len(ask.Fixes) != 1 || ask.Fixes[0].Why != "not-yours" {
		t.Fatalf("fixes = %+v, want one not-yours", ask.Fixes)
	}

	// The person's own file: the panel offers to pin it.
	mine := newBridgeRig(t, html)
	madeHere(t, mine.a, mine.doc)
	mine.freshLoad()
	go mine.sess.offerScriptFix(mine.rec)
	ask = mine.answer(appcore.RequestAppUnpinned, "fix-scripts")
	if !slices.Equal(ask.Answers, []string{"deny", "fix-scripts"}) {
		t.Fatalf("answers = %q, want the fix offered", ask.Answers)
	}
	mine.waitPush("reload")
	data, err := os.ReadFile(mine.doc)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Contains(data, []byte("integrity=\"sha384-")) {
		t.Fatalf("the fixed file holds no integrity:\n%s", data)
	}
}

// TestFixWarnsWhenTheAddressHasNoVersion: an address without a version number
// is marked, so the panel can warn that it will move.
func TestFixWarnsWhenTheAddressHasNoVersion(t *testing.T) {
	oldDial, oldTLS := fixDial, fixTLS
	fixDial = func(context.Context, string, string) (net.Conn, error) { return nil, errors.New("offline") }
	fixTLS = nil
	t.Cleanup(func() { fixDial, fixTLS = oldDial, oldTLS })
	plain, versioned := "https://cdn.example/lib.js", "https://cdn.example/lib@1.2.3/lib.js"
	doc := []byte(`<!DOCTYPE html><html><head><script src="` + plain + `"></script>` +
		`<script src="` + versioned + `"></script></head><body></body></html>`)
	fixes := planScriptFixes(context.Background(), doc, []string{plain, versioned}, "/tmp/timer.htmlclay", fixURL)
	if len(fixes) != 2 {
		t.Fatalf("fixes = %+v, want two", fixes)
	}
	if !fixes[0].NoVersion || fixes[1].NoVersion {
		t.Fatalf("noVersion = %v, %v, want true then false", fixes[0].NoVersion, fixes[1].NoVersion)
	}
}
