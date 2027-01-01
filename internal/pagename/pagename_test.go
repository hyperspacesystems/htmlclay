package pagename

import (
	"encoding/json"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
)

// The same list of example names is tested in every repo.
func TestNames(t *testing.T) {
	data, err := os.ReadFile("testdata/names.json")
	if err != nil {
		t.Fatal(err)
	}
	var names struct {
		Pages       map[string]string
		NotPages    []string
		LookupOrder []string
		NewEnding   string
	}
	if err := json.Unmarshal(data, &names); err != nil {
		t.Fatal(err)
	}
	if len(names.Pages) == 0 || len(names.NotPages) == 0 {
		t.Fatal("the list of names is empty")
	}
	for name, stem := range names.Pages {
		if !Is(name) || Stem(name) != stem || stem+Of(name) != name {
			t.Errorf("%q: page %v, stem %q, ending %q, want stem %q", name, Is(name), Stem(name), Of(name), stem)
		}
	}
	for _, name := range names.NotPages {
		if Is(name) || IsApp(name) || Stem(name) != name {
			t.Errorf("%q counts as a page", name)
		}
	}
	if !slices.Equal(Endings, names.LookupOrder) || New != names.NewEnding {
		t.Errorf("Endings %q and New %q, want %q and %q", Endings, New, names.LookupOrder, names.NewEnding)
	}
}

func TestKinds(t *testing.T) {
	for name, want := range map[string][2]bool{
		"a.html": {false, true}, "a.htm": {false, true}, "a.HTMLCLAY": {true, true}, "a.hyperclay": {true, true},
		`C:\notes\.hyperclay`: {false, false}, ".htm": {false, false}, "a.txt": {false, false},
	} {
		if got := [2]bool{IsApp(name), IsHTML(name)}; got != want {
			t.Errorf("%q: app and HTML %v, want %v", name, got, want)
		}
	}
	if got := strings.Join(Globs(), " "); got != "*.hyperclay *.htmlclay *.html *.htm" {
		t.Errorf("Globs = %q", got)
	}
}

func TestOtherNames(t *testing.T) {
	for name, want := range map[string]string{"a/x.htmlclay": "a/x.hyperclay", "x.hyperclay": "x.htmlclay", "x.HTMLClay": "x.hyperclay", "x.html": "", "x.css": ""} {
		if got := strings.Join(OtherNames(name), " "); got != want {
			t.Errorf("OtherNames(%q) = %q, want %q", name, got, want)
		}
	}
	for name, want := range map[string]string{"x.hyperclay": "x.hyperclay x.html x.htmlclay", "x.css": "x.css"} {
		if got := strings.Join(SameNames(name), " "); got != want {
			t.Errorf("SameNames(%q) = %q, want %q", name, got, want)
		}
	}
}

func TestRoute(t *testing.T) {
	route := regexp.MustCompile(Route)
	for path, want := range map[string]string{
		"notes.hyperclay": "notes.hyperclay", "notes.hyperclay/settings": "notes.hyperclay", "a/Notes.HTMLCLAY/x/y": "a/Notes.HTMLCLAY",
		"notes.html.v2.html": "notes.html.v2.html", "notes.hyperclayx": "", ".hyperclay/versions/a.css": "", "app/.hyperclay/x": "",
		".hyperclay/versions/a.html": ".hyperclay/versions/a.html",
	} {
		got := ""
		if m := route.FindStringSubmatch(path); m != nil {
			got = m[1]
		}
		if got != want {
			t.Errorf("%q names %q, want %q", path, got, want)
		}
	}
}

// Anywhere else in the host, a list of these endings is a place the next one is missed.
func TestEndingsAreSpelledOutHereOnly(t *testing.T) {
	list := regexp.MustCompile(`"\.?htmlclay", *"\.?html|"\.?html", *("\.?htm", *)?"\.?htmlclay|html\??\|htmlclay|html\(\?:clay\)|"\.htmlclay":|EqualFold\([^\n]*"\.htmlclay"|\*\.htmlclay[ ;]`)
	seen := 0
	for _, root := range []string{"../../cmd", "../../internal"} {
		err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
			if err != nil {
				return err
			}
			if d.IsDir() || !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") || strings.Contains(filepath.ToSlash(path), "/pagename/") {
				return nil
			}
			data, err := os.ReadFile(path)
			if err != nil {
				return err
			}
			seen++
			for i, line := range strings.Split(string(data), "\n") {
				if list.MatchString(line) {
					t.Errorf("%s:%d spells the endings out: %s", path, i+1, strings.TrimSpace(line))
				}
			}
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	if seen < 200 {
		t.Fatalf("read %d files, want the whole host", seen)
	}
}
