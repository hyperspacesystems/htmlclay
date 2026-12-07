package htmlfileapps

import (
	"reflect"
	"strings"
	"testing"
)

// A declaration is one <script type="text/x-clay-app"> object, at most 16 KiB,
// anywhere in the file, outside <template>. It names the window size and the
// powers the install question may list. Bugs for the planted checks: dropping
// the inTemplate guard, so a declaration hidden in a template counts; cutting
// the file before the tag, so an app with a large data block loses its powers.
func TestParseDeclaration(t *testing.T) {
	valid := `<script type="text/x-clay-app">{"window":{"width":420,"height":560,"minWidth":320,"minHeight":400,"resizable":false},"can":["notifications","full-access","ai","bogus","notifications"]}</script>`
	big := `<script type="text/x-clay-app">{"name":"` + strings.Repeat("a", declarationLimit) + `"}</script>`
	cases := []struct {
		name        string
		doc         string
		wantOK      bool
		wantPowers  []string
		wantWindow  WindowSpec
		wantIgnored []string
	}{
		{name: "none", doc: "<html><body>hi</body></html>"},
		{name: "valid", doc: valid, wantOK: true,
			wantPowers:  []string{"full-access", "notifications"},
			wantWindow:  WindowSpec{Width: 420, Height: 560, MinWidth: 320, MinHeight: 400, Resizable: boolPtr(false)},
			wantIgnored: []string{"bogus"}},
		{name: "in template", doc: "<template>" + valid + "</template>"},
		{name: "doubled", doc: valid + valid},
		{name: "upper type", doc: `<script type=" TEXT/X-Clay-App ">{"can":["files"]}</script>`, wantOK: true, wantPowers: []string{"files"}},
		{name: "array body", doc: `<script type="text/x-clay-app">[]</script>`},
		{name: "too big", doc: big},
		{name: "utf-16 byte order mark", doc: "\xff\xfe" + `<script type="text/x-clay-app">{"can":["full-access"]}</script>`, wantOK: false},
		{name: "after 512k", doc: strings.Repeat("<p>x</p>", 512<<10/8) + `<script type="text/x-clay-app">{"can":["files"]}</script>`, wantOK: true, wantPowers: []string{"files"}},
		{name: "window clamped", doc: `<script type="text/x-clay-app">{"window":{"width":100,"height":5000}}</script>`, wantOK: true},
		{name: "other type", doc: `<script type="application/json">{"can":["files"]}</script>`},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			d, ok := ParseDeclaration([]byte(c.doc))
			if ok != c.wantOK {
				t.Fatalf("ok = %v, want %v", ok, c.wantOK)
			}
			if !ok {
				return
			}
			if !reflect.DeepEqual(d.Powers(), c.wantPowers) {
				t.Fatalf("Powers = %v, want %v", d.Powers(), c.wantPowers)
			}
			if !reflect.DeepEqual(d.Window, c.wantWindow) {
				t.Fatalf("Window = %+v, want %+v", d.Window, c.wantWindow)
			}
			if !reflect.DeepEqual(d.Ignored, c.wantIgnored) {
				t.Fatalf("Ignored = %v, want %v", d.Ignored, c.wantIgnored)
			}
		})
	}
}

func boolPtr(b bool) *bool { return &b }
