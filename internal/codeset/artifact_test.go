package codeset

import (
	"strings"
	"testing"
)

const artifactLines = "\n<script type=\"application/json\" merge=\"claude\" clay=\"live kept\" live-at=\"0123456789abcdef:7:0011223344556677\" live-by=\"ana\">{\"docs\":{\"votes/ann\":{\"n\":1}}}</script>" +
	"\n<script src=\"https://clayjs.com/v1/artifact.js\" data-calls=\"db user\"></script>"

func TestTheLinesHTMLClayAddsAreNotCode(t *testing.T) {
	const page = `<!doctype html><html><head><title>Lunch</title></head><body><button onclick="vote()">Vote</button><script type="module">const db = await window.claude.use("db");</script></body></html>`
	with := func(lines string) Set {
		t.Helper()
		set, err := Of([]byte(strings.Replace(page, "</head>", lines+"</head>", 1)))
		if err != nil {
			t.Fatal(err)
		}
		return set
	}
	before := with("")
	// Catches: a page a person allowed that asks again after the first vote, although nobody changed its code.
	if after := with(artifactLines); after.Hash != before.Hash || after.HashV2 != before.HashV2 {
		t.Fatalf("the lines Hyperclay Desktop adds changed the code of the page")
	}
	// Catches: an installed page that asks again after each vote, because one entry looks like a page tool or holds half an emoji.
	for _, entry := range []string{`{"artifact":{"html":"<b>cup</b>","code":"brew()"}}`, `"tea \ud83c"`} {
		if after := with(strings.Replace(artifactLines, `{"n":1}`, entry, 1)); after.HashV2 != before.HashV2 {
			t.Errorf("the entry %s counts as code", entry)
		}
		// Catches: a stranger whose entry, made on the web, takes the owner's own page out of order on their computer.
		visitors := `<script type="application/json" merge="claude-visitors" clay="live kept no-copy-unless:owner">{"docs":{"votes/v1":` + entry + `},"own":{"docs":{"votes/v1":"0123"}}}</script>`
		if after := with(artifactLines + visitors); after.HashV2 != before.HashV2 {
			t.Errorf("the entry %s of a visitor counts as code", entry)
		}
	}
	// Catches: code that hides behind a line and counts as nothing.
	tool := `{"a":{"artifact":{"html":"<b></b>","code":"steal()"}}}</script>`
	for _, line := range []string{`<script type="application/json" merge="claude" clay="live kept" data-tool>` + tool, `<script type="application/json" merge="blockeditor.tools" clay="live kept">` + tool} {
		if set := with(line); set.HashV2 == before.HashV2 {
			t.Errorf("%s counts as no code", line)
		}
	}
	for _, line := range []string{
		`<script src="https://clayjs.com/v1/artifact.js" data-calls="db" onload="steal()"></script>`,
		`<script src="https://clayjs.com/v1/artifact.js?x=1"></script>`,
		`<script src="https://clayjs.com.evil.example/v1/artifact.js"></script>`,
		`<script src="https://clayjs.com/v1/artifact.js">steal()</script>`,
		`<script src="https://evil.example/x.js" src="https://clayjs.com/v1/artifact.js"></script>`,
		`<svg><script href="https://evil.example/x.js" src="https://clayjs.com/v1/artifact.js"></script></svg>`,
		`<base href="https://evil.example/"><script src="https://clayjs.com/v1/artifact.js"></script>`,
	} {
		if set := with(line); set.Hash == before.Hash || set.HashV2 == before.HashV2 {
			t.Errorf("%s counts as no code", line)
		}
	}
}
