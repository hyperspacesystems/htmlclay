package served

import "testing"

// TestHTMLRouteIgnoresLetterCase: a served folder serves a name like Notes.HTML
// as an HTML file, the same way the home folder's extractFilePath does, and
// never serves .htm. Bug that fails it: the pattern without (?i).
func TestHTMLRouteIgnoresLetterCase(t *testing.T) {
	for _, c := range []struct {
		path string
		want bool
	}{
		{"/Notes.HTML", true},
		{"/notes.HtmlClay/x", true},
		{"/notes.htm", false},
	} {
		if got := htmlRoutePattern.MatchString(c.path); got != c.want {
			t.Errorf("htmlRoutePattern.MatchString(%q) = %v, want %v", c.path, got, c.want)
		}
	}
}
