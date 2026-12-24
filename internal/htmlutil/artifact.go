package htmlutil

import (
	"bytes"
	"regexp"
)

// callsClaude holds the patterns ClayJS's artifactIn looks for in the code of a page:
// CLAUDE, STORAGE and CLAUDE_NAME of its src/server/artifact/check.js.
var callsClaude = regexp.MustCompile(`\bwindow\s*\??\.\s*(?:claude|storage)\b|\bclaude\s*\??\.\s*(?:use|complete)\b|\bclaude\b[^{}]{0,300}\}\s*=\s*window\b|(?i:\bname\s*=\s*["']?claude:)`)

// CallsClaude reports whether data may be a page that Claude wrote and that calls Claude.
// It asks nobody, so a page that only has the word in its text costs nothing. The
// service makes the whole test.
func CallsClaude(data []byte) bool {
	return (bytes.Contains(data, []byte("claude")) || bytes.Contains(data, []byte("storage"))) && callsClaude.Match(data)
}
