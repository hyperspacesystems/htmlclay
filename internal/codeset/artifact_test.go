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
		t.Fatalf("the lines HTML Clay adds changed the code of the page")
	}
	// Catches: code that hides behind the line and counts as nothing.
	for _, line := range []string{
		`<script src="https://clayjs.com/v1/artifact.js" data-calls="db" onload="steal()"></script>`,
		`<script src="https://clayjs.com/v1/artifact.js?x=1"></script>`,
		`<script src="https://clayjs.com.evil.example/v1/artifact.js"></script>`,
		`<script src="https://clayjs.com/v1/artifact.js">steal()</script>`,
	} {
		if set := with(line); set.Hash == before.Hash || set.HashV2 == before.HashV2 {
			t.Errorf("%s counts as no code", line)
		}
	}
}
