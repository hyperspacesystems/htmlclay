package downloadpage

import (
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/panphora/htmlclay/internal/clayruntime"
)

// Catches: the page of a file with a space or a question mark in its name downloads another file, or nothing.
func TestTheAddressNamesThePageOnItsOwnSite(t *testing.T) {
	for _, page := range []string{"http://notes.localhost:1212/club/sign%20up.htmlclay", "http://localhost:1212/a%3Fb&c.html"} {
		address, err := Address(page)
		if err != nil {
			t.Fatal(err)
		}
		u, err := url.Parse(address)
		if err != nil {
			t.Fatal(err)
		}
		if got := u.Scheme + "://" + u.Host + u.Query().Get("page"); got != page || u.Path != Path {
			t.Errorf("%s opens %s, which names %s", page, address, got)
		}
	}
}

// Catches: the page loads the packer of a ClayJS that this Hyperclay Desktop does not carry.
func TestThePageLoadsTheBundledPacker(t *testing.T) {
	get := func(path string) string {
		w := httptest.NewRecorder()
		ServeHTTP(w, httptest.NewRequest("GET", path, nil))
		return w.Body.String()
	}
	page := get(Path + "?page=/x.html")
	if !strings.Contains(page, `data-runtime="`+clayruntime.LocalPrefix+clayruntime.Selected+`/"`) || !strings.Contains(page, `src="`+scriptPath+`"`) {
		t.Errorf("the page names no bundled packer: %s", page)
	}
	if !strings.Contains(get(scriptPath), packer) {
		t.Errorf("the script loads another file than %s, which decides whether the download is offered", packer)
	}
}
