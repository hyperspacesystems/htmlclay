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

// PartKind is "script", "tag" or "attr" for one Readable block.
func PartKind(block string) string {
	head, _, _ := strings.Cut(block, "\n")
	switch {
	case head == "script" || strings.HasPrefix(head, "script "):
		return "script"
	case strings.HasPrefix(head, "tag "):
		return "tag"
	}
	return "attr"
}

func readablePart(f []string) string {
	switch f[0] {
	case "script":
		head := "script" + pairs(f[2:])
		if f[1] == "" {
			return head
		}
		return head + "\n" + f[1]
	case "tag":
		return "tag " + f[1] + pairs(f[2:])
	}
	return f[1] + " " + f[2] + "=" + strconv.Quote(f[3])
}

func pairs(kv []string) string {
	var b strings.Builder
	for i := 0; i+1 < len(kv); i += 2 {
		b.WriteString(" " + kv[i] + "=" + strconv.Quote(kv[i+1]))
	}
	return b.String()
}
