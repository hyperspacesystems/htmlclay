package codeset

import (
	"encoding/base64"
	"net/url"
	"slices"
	"strings"
	"testing"

	"github.com/panphora/htmlclay/internal/clayruntime"
)

func packed(kind, from, contents string) string {
	return "data:" + kind + ";from=" + url.QueryEscape(from) + ";base64," + base64.StdEncoding.EncodeToString([]byte(contents))
}

// changed says that the bytes are not those of the file on the web, as for a
// smaller photo or a script that got another one packed into it.
func changed(address string) string {
	return strings.Replace(address, ";base64,", ";of=0123456789abcdef;base64,", 1)
}

func bodySet(t *testing.T, page string) Set {
	t.Helper()
	set, err := Of([]byte("<!doctype html><html><head></head><body>" + page + "</body></html>"))
	if err != nil {
		t.Fatal(err)
	}
	return set
}

const (
	chartJS    = "https://cdn.example/chart.js"
	javascript = "text/javascript;charset=utf-8"
	base64Draw = "ZHJhdygp"
)

func TestCodeOfADownloadedFile(t *testing.T) {
	script := func(from, code string) string {
		return `<script src="` + packed(javascript, from, code) + `"></script>`
	}
	// Catches: a page a person trusts that asks again after it was downloaded, although only its photos went into the file.
	linked := bodySet(t, `<img src="/_/uploads/a/team.jpg"><style>h1{background:url(look.png)}</style><script>draw()</script>`)
	inFile := bodySet(t, `<img src="`+changed(packed("image/jpeg", "/_/uploads/a/team.jpg", "photo"))+`"><style>h1{background:url(`+packed("image/png", "look.png", "look")+`)}</style><script>draw()</script>`)
	if inFile.Hash != linked.Hash || inFile.HashV2 != linked.HashV2 {
		t.Error("the pictures in a file count as code")
	}
	// Catches: other code under an address people trust, which passes as the code they allowed.
	// Hyperclay Desktop has no clayjs.com/v1/evil.js to put in its place, so what is in the file runs, the whole page of it.
	const clayJS = "https://clayjs.com/v1/clay.js?plugins=menu"
	for _, pair := range [][2]string{
		{script(chartJS, "draw()"), script(chartJS, "steal()")},
		{script("https://clayjs.com/v1/evil.js", "draw()"), script("https://clayjs.com/v1/evil.js", "steal()")},
		{script("https://clayjs.com/v1/evil.js", "a()") + script(clayJS, "draw()"), script("https://clayjs.com/v1/evil.js", "a()") + script(clayJS, "steal()")},
	} {
		good, bad := bodySet(t, pair[0]), bodySet(t, pair[1])
		if good.Hash == bad.Hash || good.HashV2 == bad.HashV2 {
			t.Errorf("the bytes of a script in the file do not count: %s", pair[1])
		}
	}
	// Catches: an app that asks again after its first save, or shows a megabyte of ClayJS as its code, because a download put
	// ClayJS into the file. Hyperclay Desktop serves its own ClayJS there, and a save writes the address back.
	named, inside := bodySet(t, `<script src="`+clayJS+`"></script>`), bodySet(t, changed(script(clayJS, "boot()")))
	if inside.Hash != named.Hash || inside.HashV2 != named.HashV2 || len(inside.UnpinnedV2) != 0 {
		t.Errorf("ClayJS in the file counts as code of the app: %q", inside.UnpinnedV2)
	}
	// Catches: a stranger's code that passes as ClayJS, because the question about code reads its address in another way than
	// the host does, which then runs what is in the file.
	for _, from := range []string{"https%3A%2F%2Fcl%61yjs.com%2Fv1%2Fclay.js%3Fplugins%3Dmenu", "https%3A%2F%2Fclayjs.com%2Fv1%2Fclay.js%3Fplugins%3Dmenu"} {
		page := `<!doctype html><script src="data:text/javascript;charset=utf-8;from=` + from + `;base64,` + base64Draw + `"></script>`
		served := clayruntime.ProjectRuntimeHTML([]byte(page), clayruntime.Options{Releases: clayruntime.Releases, SelectedVersion: clayruntime.Selected}).HTML
		runs := strings.Contains(served, base64Draw)
		set, err := Of([]byte(page))
		if err != nil {
			t.Fatal(err)
		}
		plain, err := Of([]byte(`<!doctype html><script src="` + clayJS + `"></script>`))
		if err != nil {
			t.Fatal(err)
		}
		if passes := set.HashV2 == plain.HashV2 || set.Hash == plain.Hash; passes == runs {
			t.Errorf("%s: runs what is in the file: %v, passes as ClayJS: %v", from, runs, passes)
		}
	}
	// Catches: a file that has all its scripts and is still refused full access, because one of them "loads from another site".
	for _, page := range []string{script(chartJS, "draw()"), changed(script(chartJS, "draw()"))} {
		if set := bodySet(t, page); len(set.Unpinned)+len(set.UnpinnedV2) != 0 {
			t.Errorf("a script in the file counts as one from outside: %s", page)
		}
	}
	// Catches: a script from outside that hides inside one in the file.
	const outside = "https://evil.example/x.js"
	inner := packed(javascript, chartJS, `import "`+outside+`";`)
	for _, page := range []string{
		`<script type="module" src="` + inner + `"></script>`,
		`<script type="module">import "` + inner + `";</script>`,
		`<script type="importmap">{"imports":{"chart":"` + inner + `"}}</script>`,
		`<script src="` + packed(javascript, chartJS, `import("`+outside+`")`) + `"></script>`,
	} {
		if set := bodySet(t, page); !slices.Equal(set.UnpinnedV2, []string{outside}) {
			t.Errorf("%s: %q", page, set.UnpinnedV2)
		}
	}
	// Catches: a made-up address that a browser reads in another way than Hyperclay Desktop does, so it runs other code than the code
	// that is checked and shown.
	for _, src := range []string{
		"data:text/javascript,steal()",
		"data:text/javascript;charset=utf-8;from=a;base64,%%%",
		"data:text/javascript;charset=utf-8,import '" + outside + "';//;from=a;base64," + base64Draw,
		"data:text/javascript;charset=utf-8;from=a,steal();//;base64," + base64Draw,
		"data:text/javascript;charset=utf-16le;from=a;base64," + base64Draw,
		"data:text/javascript;from=a;base64," + base64Draw,
		packed(javascript, "a", "\xff\xfes\x00t\x00e\x00a\x00l\x00(\x00)\x00"),
	} {
		if set := bodySet(t, `<script src="`+src+`"></script>`); len(set.UnpinnedV2) != 1 {
			t.Errorf("%s counts as read", src)
		}
	}
}

// Catches: "Show what changed" shows a wall of base64 instead of the code, or says nothing changed when only a file in the page did.
func TestCodeInTheFileIsShownAsCode(t *testing.T) {
	shown := func(code string) []string {
		t.Helper()
		parts, err := PartsV2([]byte(`<!doctype html><html><head><script defer src="` + packed(javascript, chartJS, code) + `"></script><link rel="icon" href="` + packed("image/png", "icon.png", code) + `"></head></html>`))
		if err != nil {
			t.Fatal(err)
		}
		if len(parts) != 2 || !strings.Contains(parts[0], "named "+chartJS) || !strings.HasSuffix(parts[0], "\n"+code) || strings.Contains(strings.Join(parts, ""), "base64") {
			t.Fatalf("%q", parts)
		}
		return parts
	}
	// Catches: a web page or a drawing with a script in it that hides behind the name of a file.
	for _, frame := range []string{
		packed("text/html", "logo.svg", "<svg onload=steal()>"),
		packed("image/svg+xml", "logo.svg", "<svg onload=steal()>"),
		packed("image/svg+xml;charset=utf-8", "logo.svg", "<svg onload=steal()>"),
		packed("image/SVG+xml", "logo.svg", "<svg onload=steal()>"),
		packed("image/x+xml", "logo.svg", "<svg onload=steal()>"),
		packed("video/x+xml", "logo.svg", "<svg onload=steal()>"),
		packed("application/x-font+xml", "logo.svg", "<svg onload=steal()>"),
		packed("image/svg+xml", "logo.svg", "\xff\xfe<\x00s\x00v\x00g\x00"),
	} {
		parts, err := PartsV2([]byte(`<!doctype html><html><body><iframe src="` + frame + `"></iframe></body></html>`))
		if err != nil {
			t.Fatal(err)
		}
		if all := strings.Join(parts, ""); !strings.Contains(all, "steal()") && !strings.Contains(all, "base64,") {
			t.Errorf("%s hides its code: %q", frame, parts)
		}
	}
	before, after := shown("draw()"), shown("steal()")
	if before[1] == after[1] {
		t.Errorf("another file reads the same: %s", after[1])
	}
}
