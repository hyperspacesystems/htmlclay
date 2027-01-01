package htmlfileapps

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"strings"

	"golang.org/x/net/html"

	"github.com/panphora/htmlclay/internal/codeset"
)

// serviceScriptType is the script tag whose text is a headless service's code.
const serviceScriptType = "text/x-clay-service"

// ExtractServiceScript reads the code from the saved file, never the DOM: the
// text of every <script type="text/x-clay-service"> tag, in document order,
// joined by newlines. The tree is parsed the way a browser parses it, so a tag
// inside <template>, <noscript> or a foreign namespace is not code, and a
// service whose code lives in a src file is refused, because the code a person
// installs must be the code in the file Hyperclay Desktop hashed.
func ExtractServiceScript(doc []byte) (string, bool) {
	if codeset.IsUTF16(doc) {
		return "", false
	}
	if len(doc) > declarationScan {
		doc = doc[:declarationScan]
	}
	root, err := html.Parse(bytes.NewReader(doc))
	if err != nil {
		return "", false
	}
	var parts []string
	src := false
	walkAppElements(root, func(n *html.Node) bool {
		if n.Data != "script" || !attrEqualFold(n, "type", serviceScriptType) {
			return true
		}
		if hasAttr(n, "src") {
			src = true
			return false
		}
		parts = append(parts, textContent(n))
		return false
	})
	if src {
		return "", false
	}
	joined := strings.Join(parts, "\n")
	if strings.TrimSpace(joined) == "" {
		return "", false
	}
	return joined, true
}

// ServiceCodeHash names the exact code an installed service would run: the
// code set hash, the ordered service script text, and the canonical declaration
// it provides. Swapping two service script tags, changing one, or changing what
// the declaration provides always answers a different hash.
func ServiceCodeHash(doc []byte) string {
	set, err := codeset.Of(doc)
	if err != nil || set.HashV2 == "" {
		return ""
	}
	script, ok := ExtractServiceScript(doc)
	if !ok {
		return ""
	}
	decl, ok := ParseDeclaration(doc)
	if !ok || !decl.IsService() {
		return ""
	}
	provides, err := json.Marshal(decl.Provides)
	if err != nil {
		return ""
	}
	h := sha256.New()
	h.Write([]byte(set.HashV2))
	h.Write([]byte{0})
	h.Write([]byte(script))
	h.Write([]byte{0})
	h.Write(provides)
	return hex.EncodeToString(h.Sum(nil))
}

// walkAppElements visits every HTML element in document order, skipping the
// subtree of <template>, <noscript> and every foreign namespace element, as a
// browser keeps their contents out of the page's own scripts. visit answers
// whether to descend into the element.
func walkAppElements(n *html.Node, visit func(*html.Node) bool) {
	if n == nil {
		return
	}
	if n.Type == html.ElementNode {
		if n.Namespace != "" || n.Data == "template" || n.Data == "noscript" {
			return
		}
		if !visit(n) {
			return
		}
	}
	for c := n.FirstChild; c != nil; c = c.NextSibling {
		walkAppElements(c, visit)
	}
}

func textContent(n *html.Node) string {
	var b strings.Builder
	for c := n.FirstChild; c != nil; c = c.NextSibling {
		if c.Type == html.TextNode {
			b.WriteString(c.Data)
		}
	}
	return b.String()
}

func hasAttr(n *html.Node, name string) bool {
	for _, a := range n.Attr {
		if strings.EqualFold(a.Key, name) {
			return true
		}
	}
	return false
}

func attrEqualFold(n *html.Node, name, want string) bool {
	for _, a := range n.Attr {
		if strings.EqualFold(a.Key, name) {
			return strings.EqualFold(strings.TrimSpace(a.Val), want)
		}
	}
	return false
}
