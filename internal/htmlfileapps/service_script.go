package htmlfileapps

import (
	"bytes"
	"slices"
	"strings"

	"golang.org/x/net/html"

	"github.com/panphora/htmlclay/internal/codeset"
)

// serviceScriptType is the script tag whose text is a headless service's code.
const serviceScriptType = "text/x-clay-service"

// ExtractServiceScript reads the code from the saved file, never the DOM: the
// text of every <script type="text/x-clay-service"> tag, joined by newlines. A
// tag inside <template> is not code, and a service whose code lives in a src
// file is refused, because the code a person installs must be the code in the
// file HTML Clay hashed.
func ExtractServiceScript(doc []byte) (string, bool) {
	if codeset.IsUTF16(doc) {
		return "", false
	}
	if len(doc) > declarationScan {
		doc = doc[:declarationScan]
	}
	z := html.NewTokenizer(bytes.NewReader(doc))
	var parts []string
	inTemplate := 0
	for {
		switch z.Next() {
		case html.ErrorToken:
			joined := strings.Join(parts, "\n")
			if strings.TrimSpace(joined) == "" {
				return "", false
			}
			return joined, true
		case html.StartTagToken:
			name, hasAttr := z.TagName()
			switch string(name) {
			case "template":
				inTemplate++
			case "script":
				if inTemplate > 0 || !hasAttr {
					continue
				}
				service, src := serviceScriptTag(z)
				if !service {
					continue
				}
				if src {
					return "", false
				}
				var body []byte
				if z.Next() == html.TextToken {
					body = slices.Clone(z.Text())
				}
				parts = append(parts, string(body))
			}
		case html.EndTagToken:
			if name, _ := z.TagName(); string(name) == "template" && inTemplate > 0 {
				inTemplate--
			}
		}
	}
}

// serviceScriptTag reports whether the tag is a service script and whether it
// names a src file.
func serviceScriptTag(z *html.Tokenizer) (service, src bool) {
	for {
		key, val, more := z.TagAttr()
		switch string(key) {
		case "type":
			if strings.EqualFold(strings.TrimSpace(string(val)), serviceScriptType) {
				service = true
			}
		case "src":
			src = true
		}
		if !more {
			return service, src
		}
	}
}
