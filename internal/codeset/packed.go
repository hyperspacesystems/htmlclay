package codeset

import (
	"crypto/sha256"
	"encoding/base64"
	"fmt"
	"net/url"
	"regexp"
	"unicode/utf8"
)

// packedFile is a file that is in the page itself. ClayJS puts what a page shows
// from the web into a downloaded page as "data:<kind>;from=<address>;base64,…",
// with ";of=<hash>" after the address when the file was made smaller. Both are
// only what the page says about where the file was.
type packedFile struct {
	kind, from, data string
}

// packedStart is the start ClayJS writes, letter for letter, for the kinds of
// files it packs. A browser reads a data address its own way: the contents begin
// at the first comma, so anything more that this let through could run other code
// than the code read here. A drawing is the only kind with "+xml" in it, because
// a browser runs the scripts of every such file in a frame.
var packedStart = regexp.MustCompile(`^data:((?:image|font|audio|video)/[a-z0-9.-]+|image/svg\+xml|application/[a-z0-9.-]*font[a-z0-9.-]*|text/vtt|text/(?:css|javascript);charset=utf-8);from=([\w.%-]+)(?:;of=[0-9a-f]{16})?;base64,`)

func readPacked(src string) (packedFile, bool) {
	start := packedStart.FindStringSubmatch(src)
	if start == nil {
		return packedFile{}, false
	}
	from, err := url.PathUnescape(start[2])
	if err != nil {
		return packedFile{}, false
	}
	bytes, err := base64.StdEncoding.DecodeString(src[len(start[0]):])
	if err != nil {
		return packedFile{}, false
	}
	file := packedFile{kind: start[1], from: from, data: string(bytes)}
	// Bytes that are not UTF-8 may start with a mark that makes a browser read
	// other letters than the ones shown here.
	if file.hasCode() && !utf8.Valid(bytes) {
		return packedFile{}, false
	}
	return file, true
}

const packedScript = "text/javascript;charset=utf-8"

// hasCode reports whether the file is a text that can hold code.
func (f packedFile) hasCode() bool {
	return f.kind == packedScript || f.kind == "text/css;charset=utf-8" || f.kind == "image/svg+xml"
}

// packedCode reads a script that is in the page itself. The hash covers its
// bytes, as it covers a script between tags. Any other data address answers
// false and is judged like an address outside the page.
func packedCode(src string) (string, bool) {
	file, ok := readPacked(src)
	return file.data, ok && file.kind == packedScript
}

// inWords names a packed file where its address stood, with the start of its
// hash so a changed file never reads the same, and gives its text when a person
// can read it.
func (f packedFile) inWords() (name, text string) {
	if f.hasCode() {
		text = f.data
	}
	sum := sha256.Sum256([]byte(f.data))
	return fmt.Sprintf("in this file, named %s, %x", f.from, sum[:4]), text
}

// load adds a script's address to the unpinned sources. A script in the page is
// read for the addresses it loads itself.
func (w *walkerV2) load(src, kind string) {
	if text, ok := packedCode(src); ok {
		w.textSources(text, kind)
	} else if !excusedSource(src) {
		w.unpinned = append(w.unpinned, src)
	}
}
