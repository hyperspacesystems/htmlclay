package codeset

import (
	"bytes"
	"strconv"
	"strings"

	"golang.org/x/net/html"
)

// Readable returns each code part Of hashes, in document order, as text a
// person can read: a first line naming the part ("script type=module",
// "tag iframe src=…", "button onclick=…"), then a script's text. The hash
// does not change; this is only what HTML Clay shows and diffs when an app's
// code changes.
func Readable(data []byte) ([]string, error) {
	doc, err := html.Parse(bytes.NewReader(data))
	if err != nil {
		return nil, err
	}
	w := walker{}
	w.walk(doc, false)
	out := make([]string, 0, len(w.fields))
	for _, f := range w.fields {
		out = append(out, readablePart(f))
	}
	return out, nil
}

// PartsV2 returns each distinct version 2 code part Of hashes, in document
// order, formatted as readable blocks for "Show what changed".
func PartsV2(data []byte) ([]string, error) {
	if IsUTF16(data) {
		return nil, ErrUTF16
	}
	doc, err := html.Parse(bytes.NewReader(data))
	if err != nil {
		return nil, err
	}
	w := &walkerV2{parts: map[string]bool{}, keepFields: true}
	w.sap = findSap(doc)
	w.walk(doc, sapState{in: w.sap.everywhere})
	w.execAttrs()
	out := make([]string, 0, len(w.fields))
	for _, f := range w.fields {
		out = append(out, readablePart(f))
	}
	return out, nil
}

// PartKind is "script", "tag" or "attr" for one Readable or PartsV2 block.
func PartKind(block string) string {
	head, _, _ := strings.Cut(block, "\n")
	switch {
	case head == "script" || strings.HasPrefix(head, "script ") ||
		head == "data-script" || head == "tool" || strings.HasPrefix(head, "tool "):
		return "script"
	case strings.HasPrefix(head, "tag "):
		return "tag"
	}
	return "attr"
}

func readablePart(f []string) string {
	switch f[0] {
	case "script":
		return withText("script"+pairs(f[2:]), f[1]+packedText(f[2:]))
	case "data-script":
		if f[1] == "" {
			return "data-script"
		}
		return "data-script\n" + f[1]
	case "tool":
		var b strings.Builder
		b.WriteString("tool")
		for i := 1; i+1 < len(f); i += 2 {
			if f[i+1] != "" {
				b.WriteString("\n" + f[i] + ": " + f[i+1])
			}
		}
		return b.String()
	case "tag":
		return withText("tag "+f[1]+pairs(f[2:]), packedText(f[2:]))
	}
	return f[1] + " " + f[2] + "=" + strconv.Quote(f[3])
}

func withText(head, text string) string {
	if text == "" {
		return head
	}
	return head + "\n" + text
}

func pairs(kv []string) string {
	var b strings.Builder
	for i := 0; i+1 < len(kv); i += 2 {
		value := kv[i+1]
		if file, ok := readPacked(value); ok {
			value, _ = file.inWords()
		}
		b.WriteString(" " + kv[i] + "=" + strconv.Quote(value))
	}
	return b.String()
}

func packedText(kv []string) string {
	var b strings.Builder
	for i := 1; i < len(kv); i += 2 {
		if file, ok := readPacked(kv[i]); ok {
			_, text := file.inWords()
			b.WriteString(text)
		}
	}
	return b.String()
}
