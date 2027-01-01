package clayruntime

import (
	"encoding/base64"
	"net/url"
	"strings"
	"testing"
)

func packedClay(from string) string {
	return "data:text/javascript;charset=utf-8;from=" + url.QueryEscape(from) + ";of=0123456789abcdef;base64," + base64.StdEncoding.EncodeToString([]byte("old()"))
}

func selected() Options {
	return Options{Releases: Releases, SelectedVersion: Selected, DocumentURL: "http://localhost:1212/app.html"}
}

// Catches: an app that somebody downloaded with ClayJS in it and opens in Hyperclay Desktop runs the old copy for years, or two
// copies at once, or cannot start because an app window runs no script from a data address.
func TestClayJSInAFileGivesWayToThisHosts(t *testing.T) {
	const clay = "https://clayjs.com/v1/clay.js?plugins=menu,undo&exclude=source"
	const styles = "https://clayjs.com/v1/fonts/inter.css"
	chart := packedClay("https://cdn.example/chart.js")
	page := func(clay, styles string) string {
		return `<!doctype html><script src="` + clay + `" defer></script><link rel=stylesheet href='` + styles + `'><script src="` + chart + `"></script>`
	}
	local := LocalPrefix + Selected + "/"
	// The address in a packed one is as the page wrote it, with "&" or with "&amp;".
	for _, written := range []string{clay, strings.ReplaceAll(clay, "&", "&amp;")} {
		source := []byte(page(packedClay(written), packedClay(styles)))
		projection := ProjectRuntimeHTML(source, selected())
		if len(projection.Mappings) != 2 || projection.Mappings[0].Original != clay || projection.Mappings[1].Original != styles {
			t.Fatalf("mapped %+v", projection.Mappings)
		}
		for _, want := range []string{
			`src="` + strings.Replace(written, "https://clayjs.com/v1/", local, 1) + `"`,
			`href='` + strings.Replace(styles, "https://clayjs.com/v1/", local, 1) + `'`,
			chart,
		} {
			if !strings.Contains(projection.HTML, want) {
				t.Errorf("%s is not in %s", want, projection.HTML)
			}
		}
		saved := CanonicalizeRuntimeHTML([]byte(projection.HTML), Releases, selected().DocumentURL).HTML
		if want := page(written, styles); saved != want || string(WithHostClayJS(source)) != want {
			t.Errorf("a save writes\n%s\nand the code question reads\n%s\nwant\n%s", saved, WithHostClayJS(source), want)
		}
	}
}

// Catches: a file whose packed address ends the attribute it stands in, so that the page Hyperclay Desktop serves runs a handler that
// the file does not show.
func TestAnAddressThatEndsItsAttributeIsNone(t *testing.T) {
	const clay = "https://clayjs.com/v1/clay.js"
	for quote, tail := range map[string]string{`"`: `" onload="steal()`, `'`: `?a' onload='steal()`, "": `?a onload=steal()`} {
		page := "<!doctype html><script src=" + quote + strings.ReplaceAll(packedClay(clay+tail), "+", "%20") + quote + "></script>"
		if projection := ProjectRuntimeHTML([]byte(page), selected()); projection.HTML != page || string(WithHostClayJS([]byte(page))) != page {
			t.Errorf("%s", projection.HTML)
		}
	}
}

// Catches: half of a page's ClayJS from the file and half from this host, when the file has a release that this host lacks.
func TestClayJSInAFileStaysWhenThisHostHasNoneForIt(t *testing.T) {
	for _, other := range []string{"https://clayjs.com/v9/clay.js", "https://clayjs.com/1.0.1/clay.js", "https://clayjs.com/v1/evil.js"} {
		page := `<script src="` + packedClay("https://clayjs.com/v1/clay.js") + `"></script><script src="` + packedClay(other) + `"></script>`
		projection := ProjectRuntimeHTML([]byte(page), selected())
		if projection.HTML != page || projection.Unavailable == nil || string(WithHostClayJS([]byte(page))) != page {
			t.Errorf("%s: %+v", other, projection)
		}
	}
}
